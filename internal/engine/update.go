package engine

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

// DownloadAppUpdate downloads a release asset zip (expected to contain
// RcloneManager.exe) and extracts the exe to
// destDir/RcloneManager_new.exe, ready for SwapInUpdate. The zip is only
// used if its SHA-256 matches asset.Name's entry in sums, the release's
// SHA256SUMS asset; otherwise an error is returned and nothing is
// written. An empty sums (the release has no checksum file) is an error.
//
// This replaces the Python version's download_app_release(), which could
// only ever save the update file for the user to swap in manually — a
// running Windows exe can't be overwritten in place. SwapInUpdate below
// solves that with the rename trick instead.
func DownloadAppUpdate(client *http.Client, destDir string, asset, sums ReleaseAsset) (newExePath string, err error) {
	if client == nil {
		client = defaultDownloadClient
	}

	data, err := downloadVerified(client, asset.DownloadURL, sums.DownloadURL, asset.Name)
	if err != nil {
		return "", err
	}
	exeData, err := extractFileFromZip(data, "RcloneManager.exe")
	if err != nil {
		return "", err
	}
	// SwapInUpdate가 이 파일을 곧바로 실행 파일 자리에 옮기므로, 디스크에
	// 동기화한 임시 파일을 이름만 바꿔 둔다(InstallRcloneExe와 같은 방식).
	tmp, err := writeTempSynced(destDir, "RcloneManager-*.exe.tmp", exeData)
	if err != nil {
		return "", err
	}
	newExePath = filepath.Join(destDir, "RcloneManager_new.exe")
	if err := renameFile(tmp, newExePath); err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	return newExePath, nil
}

// launchFn starts the (newly updated) exe. It's a package var so tests can
// substitute a no-op instead of actually spawning a process.
var launchFn = func(exePath string) error {
	cmd := exec.Command(exePath)
	ConfigureBackgroundProcess(cmd)
	return cmd.Start()
}

// CleanupPreviousExe removes the .old backup SwapInUpdate leaves behind
// after a successful update. Safe to call unconditionally on every
// startup — a missing .old file is simply ignored, not an error.
//
// Retries with a short backoff instead of trying once: the new process
// launches almost immediately after SwapInUpdate renames the *running*
// old process's own exe to .old, so the old process is often still in
// the middle of shutting down (and therefore still holding that file
// open) at the exact moment the new process's very first startup code
// tries to delete it. A single attempt makes cleanup succeed or fail
// depending on exactly how fast the old process happens to exit — that's
// the "sometimes it's there, sometimes it isn't" behavior. Call this from
// a goroutine, not inline in startup — see main.go.
func CleanupPreviousExe(currentExe string) {
	old := currentExe + ".old"
	for i := 0; i < 10; i++ {
		err := os.Remove(old)
		if err == nil || os.IsNotExist(err) {
			return
		}
		time.Sleep(300 * time.Millisecond)
	}
}

// SwapInUpdate puts newExePath in place as currentExe without launching
// it yet. Windows allows renaming (but not overwriting) a running
// executable, so:
//  1. currentExe -> currentExe+".old" (frees up the original name)
//  2. newExePath -> currentExe (the update takes its place)
//
// If step 2 fails, step 1 is undone. Nothing else changes, so the caller
// can swap before it stops any mounts, and give up cleanly if this fails.
// Call LaunchUpdated next.
func SwapInUpdate(currentExe, newExePath string) error {
	old := currentExe + ".old"
	_ = os.Remove(old) // clean up a leftover from a previous update, if any

	if err := os.Rename(currentExe, old); err != nil {
		return err
	}
	if err := os.Rename(newExePath, currentExe); err != nil {
		_ = os.Rename(old, currentExe) // best-effort rollback
		return err
	}
	return nil
}

// LaunchUpdated starts the exe SwapInUpdate put in place. If it can't be
// started, the swap is undone (see rollbackUpdate) so the user keeps the
// version that was running, and the error says whether that worked too.
//
// The caller should exit shortly after this returns successfully — the
// new process is now running independently.
func LaunchUpdated(currentExe, newExePath string) error {
	err := launchFn(currentExe)
	if err == nil {
		return nil
	}
	if rbErr := rollbackUpdate(currentExe, newExePath); rbErr != nil {
		return errors.Join(err, fmt.Errorf("could not roll back the update: %w", rbErr))
	}
	return err
}

// rollbackUpdate reverses SwapInUpdate: the update goes back to
// newExePath and currentExe+".old" back to currentExe. If the .old backup
// is gone, nothing is moved, so the update at least stays runnable where
// it is.
func rollbackUpdate(currentExe, newExePath string) error {
	old := currentExe + ".old"
	if _, err := os.Stat(old); err != nil {
		return err
	}
	if err := os.Rename(currentExe, newExePath); err != nil {
		return err
	}
	if err := os.Rename(old, currentExe); err != nil {
		_ = os.Rename(newExePath, currentExe) // keep something at currentExe
		return err
	}
	return nil
}

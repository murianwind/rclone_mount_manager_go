package engine

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

// defaultDownloadClient has a bounded timeout — http.DefaultClient's
// Timeout is 0 (unlimited), which meant a stalled connection would hang
// this call forever with no error and nothing to log. 2 minutes is
// generous for a few-MB exe/zip even on a slow connection.
var defaultDownloadClient = &http.Client{Timeout: 2 * time.Minute}

// maxDownloadBytes / maxExtractedBytes cap how much a release download
// and the exe unpacked from it may take in memory, so an oversized
// response or a zip bomb fails with an error instead of exhausting RAM.
// Both can be held at once, so the worst case is their sum (300MB).
// Today's rclone release (v1.76.0-341, Windows) is about 33MB zipped and
// 87MB unpacked, so each cap leaves more than twice that room. They're
// vars (not consts) only so tests can lower them.
var (
	maxDownloadBytes  int64 = 100 << 20
	maxExtractedBytes int64 = 200 << 20
)

// Download status values mirror download_rclone()'s return convention
// (True / "manual" / error string), just as Go constants + an error
// instead of Python's mixed-type return.
const (
	DownloadStatusInstalled = "installed" // replaced rclone.exe directly
	DownloadStatusManual    = "manual"    // saved alongside; needs manual swap
)

// rcloneReleaseURLFn builds the download URL of one asset of a wiserain
// fork release. It's a package var (not a plain function) so tests can
// redirect it at an httptest server instead of the real GitHub releases
// CDN.
var rcloneReleaseURLFn = func(version, asset string) string {
	return fmt.Sprintf("https://github.com/wiserain/rclone/releases/download/v%s/%s", version, asset)
}

// rcloneZipName is the Windows build's asset name in a wiserain release.
func rcloneZipName(version string) string {
	return fmt.Sprintf("rclone-v%s-windows-amd64.zip", version)
}

// DownloadRclone downloads the given rclone version and installs it as
// rclone.exe in destDir, mirroring download_rclone(). It is FetchRclone
// followed by InstallRcloneExe; callers that must stop mounts before the
// install (the GUI) call the two steps separately, so a failed download
// never leaves the mounts stopped.
func DownloadRclone(client *http.Client, destDir, version string) (status string, err error) {
	exeData, err := FetchRclone(client, version)
	if err != nil {
		return "", err
	}
	return InstallRcloneExe(destDir, exeData)
}

// FetchRclone downloads the given rclone version and returns the
// rclone.exe it contains, writing nothing. The zip is checked against the
// release's SHA256SUMS first; if that file is missing, has no entry for
// the zip, or lists a different hash, an error is returned.
func FetchRclone(client *http.Client, version string) ([]byte, error) {
	if client == nil {
		client = defaultDownloadClient
	}
	zipName := rcloneZipName(version)
	data, err := downloadVerified(client,
		rcloneReleaseURLFn(version, zipName),
		rcloneReleaseURLFn(version, SHA256SumsAssetName),
		zipName)
	if err != nil {
		return nil, err
	}
	return extractRcloneExeFromZip(data)
}

// renameFile replaces one file with another. A package var only so tests
// can simulate Windows refusing to replace an exe that is still running.
var renameFile = os.Rename

// InstallRcloneExe puts exeData in place as destDir/rclone.exe. It writes
// a temporary file in the same folder, flushes it to disk and renames it
// over rclone.exe, so an interrupted write (full disk, power loss) can
// never leave a truncated rclone.exe behind.
//
// If the rename fails because rclone.exe is in use — a mount process still
// holds it, the situation the Python version specifically handles — the
// new binary is kept as destDir/rclone_new.exe and DownloadStatusManual is
// returned so the caller can prompt the user for a manual swap. Any other
// error is returned as is.
func InstallRcloneExe(destDir string, exeData []byte) (string, error) {
	tmp, err := writeTempSynced(destDir, "rclone-*.exe.tmp", exeData)
	if err != nil {
		return "", err
	}
	target := filepath.Join(destDir, "rclone.exe")
	if err := renameFile(tmp, target); err != nil {
		if !isFileInUse(err) {
			_ = os.Remove(tmp)
			return "", err
		}
		fallback := filepath.Join(destDir, "rclone_new.exe")
		if ferr := renameFile(tmp, fallback); ferr != nil {
			_ = os.Remove(tmp)
			return "", ferr
		}
		return DownloadStatusManual, nil
	}
	return DownloadStatusInstalled, nil
}

// writeTempSynced writes data to a new temporary file in dir (named after
// pattern, as in os.CreateTemp), syncs it to disk and returns its path.
// The file is removed again if anything fails.
func writeTempSynced(dir, pattern string, data []byte) (string, error) {
	f, err := os.CreateTemp(dir, pattern)
	if err != nil {
		return "", err
	}
	name := f.Name()
	_, werr := f.Write(data)
	if werr == nil {
		werr = f.Sync()
	}
	cerr := f.Close()
	if werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Chmod(name, 0o755)
	}
	if werr != nil {
		_ = os.Remove(name)
		return "", werr
	}
	return name, nil
}

func extractRcloneExeFromZip(data []byte) ([]byte, error) {
	return extractFileFromZip(data, "rclone.exe")
}

// extractFileFromZip returns the contents of the first regular file in
// the zip whose base name is exactly name, whatever folder it sits in.
// Directory entries and files that merely end with name (e.g.
// "xrclone.exe" for "rclone.exe") are skipped.
func extractFileFromZip(data []byte, name string) ([]byte, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, err
	}
	for _, f := range zr.File {
		if !isZipEntryNamed(f, name) {
			continue
		}
		if f.UncompressedSize64 > uint64(maxExtractedBytes) {
			return nil, fmt.Errorf("%s in archive is too large (%d bytes, limit %d)", name, f.UncompressedSize64, maxExtractedBytes)
		}
		rc, err := f.Open()
		if err != nil {
			return nil, err
		}
		defer rc.Close()
		return readAllLimited(rc, maxExtractedBytes, name)
	}
	return nil, fmt.Errorf("%s not found in downloaded archive", name)
}

// isZipEntryNamed reports whether f is a regular file whose base name is
// exactly name. Backslashes are treated as separators too, since zips
// made on Windows sometimes store paths that way.
func isZipEntryNamed(f *zip.File, name string) bool {
	if !f.Mode().IsRegular() {
		return false
	}
	return path.Base(strings.ReplaceAll(f.Name, `\`, "/")) == name
}

func httpGetBytes(client *http.Client, url string) ([]byte, error) {
	return httpGetBytesLimited(client, url, maxDownloadBytes)
}

// httpGetBytesLimited is httpGetBytes with its own size limit, for
// downloads that should be much smaller than a release zip.
func httpGetBytesLimited(client *http.Client, url string, limit int64) ([]byte, error) {
	if client == nil {
		client = defaultDownloadClient
	}
	resp, err := client.Get(url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("unexpected status %d from %s", resp.StatusCode, url)
	}
	if resp.ContentLength > limit {
		return nil, fmt.Errorf("download from %s is too large (%d bytes, limit %d)", url, resp.ContentLength, limit)
	}
	return readAllLimited(resp.Body, limit, url)
}

// readAllLimited reads r to the end like io.ReadAll, but fails once more
// than limit bytes arrive. It reads one byte past the limit so that a
// stream exactly at the limit still succeeds. what names the source in
// the error message.
func readAllLimited(r io.Reader, limit int64, what string) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%s exceeds the size limit of %d bytes", what, limit)
	}
	return data, nil
}

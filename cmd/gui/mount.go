package main

import (
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/dialog"

	"github.com/Murianwind/rclone-manager-go/internal/engine"
)

// mount starts rclone for m, unless the mount entry is already reserved by a
// live or starting process. Reservation happens before cmd.Start(), so two
// concurrent callers cannot both pass the isRunning check and spawn duplicate
// rclone processes for the same mount.
func (rm *rcloneManager) mount(m engine.Mount) {
	rm.mountWithOrigin(m, false)
}

// rcloneMissingKey identifies "rclone.exe could not be found" — one
// app-wide condition rather than a per-mount one, so it shares a single
// backoff entry and a single alert.
const rcloneMissingKey = "rclone-missing"

// mountWithOrigin is mount()'s real implementation. auto marks the attempt
// as machine-triggered (autoMountAll(), not a direct user action) — this is
// what lets waitForMountExit apply the offline-grace suppression and the
// auto-mount backoff instead of treating every failure like a button click.
// See networkmonitor.go for the auto side.
func (rm *rcloneManager) mountWithOrigin(m engine.Mount, auto bool) {
	exe, ok := rm.rcloneExePath()
	if !ok {
		rm.reportRcloneMissing(m, auto)
		return
	}
	rm.backoff.reset(rcloneMissingKey)

	args := engine.BuildCmd(exe, m)
	cmd := exec.Command(args[0], args[1:]...)
	engine.ConfigureBackgroundProcess(cmd) // hide console window, own process group/console
	stderrBuf := newCappedBuffer(maxRcloneStderrBytes)
	cmd.Stderr = stderrBuf
	done := make(chan struct{})
	started := make(chan struct{})
	running := &runningMount{cmd: cmd, done: done, started: started, autoTriggered: auto, startedAt: time.Now()}

	// Reserve the mount before Start(). This closes the race between
	// startup auto-mount, network-monitor transitions, and manual mounting.
	rm.activeMu.Lock()
	if rm.mountHolds > 0 {
		rm.activeMu.Unlock()
		rm.reportMountsHeld(m, auto)
		return
	}
	if _, exists := rm.active[m.ID]; exists {
		rm.activeMu.Unlock()
		return
	}
	// Checked under activeMu: networkTick sets linkDown before it collects
	// the mounts to stop, so an automatic mount is either collected or
	// refused here. A manual mount stays allowed.
	if auto && rm.linkDown.Load() {
		rm.activeMu.Unlock()
		rm.logf("INFO", "[마운트] %s:%s 네트워크가 끊겨 자동 마운트를 시작하지 않음", m.Remote, m.RemotePath)
		return
	}
	rm.active[m.ID] = running
	rm.activeMu.Unlock()

	err := rm.startProcess(cmd)
	close(started) // stopMountAndWait waits for this
	if err != nil {
		rm.activeMu.Lock()
		if rm.active[m.ID] == running {
			delete(rm.active, m.ID)
		}
		rm.activeMu.Unlock()
		rm.logf("ERROR", "[마운트] %s:%s 프로세스 시작 실패: %v", m.Remote, m.RemotePath, err)
		if auto {
			rm.backoff.recordExit(m.ID, true, 0, time.Now())
		}
		fyne.Do(func() { rm.showGatedError("start:"+m.ID, err) })
		return
	}

	rm.logf("INFO", "[마운트] %s:%s → %s 시작 (pid %d)", m.Remote, m.RemotePath, m.Drive, cmd.Process.Pid)
	if err := engine.TieProcessToApp(cmd.Process.Pid); err != nil {
		rm.logf("WARN", "[마운트] %s:%s 프로세스를 앱 종료와 묶지 못함(앱이 비정상 종료되면 남을 수 있음): %v", m.Remote, m.RemotePath, err)
	}
	fyne.Do(func() { rm.table.Refresh(); rm.refreshTrayMenu() })

	go rm.guard("mount-exit", func() { rm.waitForMountExit(m, cmd, done, stderrBuf) })
}

// startProcess starts a new rclone process.
func (rm *rcloneManager) startProcess(cmd *exec.Cmd) error {
	if rm.startCmd != nil {
		return rm.startCmd(cmd)
	}
	return cmd.Start()
}

// reportMountsHeld explains a mount that didn't start because the app is
// quitting or updating. Only a direct user action gets a message — the
// automatic paths simply try again later.
func (rm *rcloneManager) reportMountsHeld(m engine.Mount, auto bool) {
	rm.logf("INFO", "[마운트] %s:%s 종료·업데이트 중이라 시작하지 않음", m.Remote, m.RemotePath)
	if auto {
		return
	}
	fyne.Do(func() {
		rm.showGatedInfo("mounts-held", "알림", "업데이트나 종료를 진행하는 중이라 지금은 마운트할 수 없습니다. 끝난 뒤 다시 시도해 주세요.")
	})
}

// reportRcloneMissing logs and alerts that rclone.exe can't be found.
// Automatic attempts back off and the alert is shown once at a time —
// otherwise the 10-second auto-mount poll would log and pop up the same
// message forever.
func (rm *rcloneManager) reportRcloneMissing(m engine.Mount, auto bool) {
	if auto {
		now := time.Now()
		if rm.backoff.shouldSkip(rcloneMissingKey, now) {
			return
		}
		rm.backoff.recordExit(rcloneMissingKey, true, 0, now)
	}
	rm.logf("ERROR", "[마운트] %s:%s 실패 — rclone.exe를 찾을 수 없음", m.Remote, m.RemotePath)
	fyne.Do(func() {
		rm.showGatedInfo(rcloneMissingKey, "알림", "rclone.exe를 찾을 수 없습니다. 먼저 rclone 경로를 등록해 주세요.")
	})
}

// exitKind classifies how an rclone process ended.
type exitKind int

const (
	exitClean     exitKind = iota // exited without error
	exitRequested                 // non-zero exit, but we asked it to stop
	exitFailed                    // any other failure
)

// mountExit is everything waitForMountExit learns about one process exit.
type mountExit struct {
	err           error
	stoppedByUs   bool
	autoTriggered bool
	ranFor        time.Duration
	detail        string // rclone's captured stderr, trimmed
}

// classifyMountExit tells a genuine failure apart from a normal,
// user-requested unmount (both make the process exit, often with a
// non-zero code). Pure, for testing — see mountexit_test.go.
func classifyMountExit(err error, stoppedByUs bool) exitKind {
	switch {
	case err == nil:
		return exitClean
	case stoppedByUs:
		return exitRequested
	default:
		return exitFailed
	}
}

// waitForMountExit owns the one legal cmd.Wait() call for this process. It
// only surfaces a failure dialog for a genuine failure (see
// classifyMountExit). An auto-triggered failure during a short, known
// network outage is also kept silent — see shouldSuppressAutoMountFailure
// — since it's expected to succeed on its own once the network monitor
// retries. Each step is its own function so the decisions stay testable.
func (rm *rcloneManager) waitForMountExit(m engine.Mount, cmd *exec.Cmd, done chan struct{}, stderrBuf *cappedBuffer) {
	err := cmd.Wait()
	close(done)

	ex := rm.collectMountExit(m.ID, err, stderrBuf)
	kind := classifyMountExit(ex.err, ex.stoppedByUs)
	rm.logMountExit(m, kind, ex)
	report := rm.resolveFailureReport(m, kind, ex)

	fyne.Do(func() {
		rm.table.Refresh()
		rm.refreshTrayMenu()
		if report {
			rm.showMountFailureDialog(m, ex.detail)
		}
	})
}

// collectMountExit gathers the exit's context and removes the mount from
// the active set — in one critical section, so no other goroutine can see
// a half-finished state.
func (rm *rcloneManager) collectMountExit(id string, err error, stderrBuf *cappedBuffer) mountExit {
	ex := mountExit{err: err}
	rm.activeMu.Lock()
	if running := rm.active[id]; running != nil {
		ex.stoppedByUs = running.stoppedByUs
		ex.autoTriggered = running.autoTriggered
		ex.ranFor = time.Since(running.startedAt)
	}
	delete(rm.active, id)
	rm.activeMu.Unlock()
	ex.detail = strings.TrimSpace(stderrBuf.String())
	return ex
}

func (rm *rcloneManager) logMountExit(m engine.Mount, kind exitKind, ex mountExit) {
	switch kind {
	case exitRequested:
		// 우리가 직접 중지시킨(정상 종료 신호 또는 타임아웃 후 강제 종료)
		// 프로세스는 0이 아닌 코드로 끝나는 경우가 흔하다 — 예상된 결과라
		// WARN이 아니라 INFO로 남긴다. (강제 종료 시 Windows가 자주 보고하는
		// exit status 0x40010004(DBG_TERMINATE_PROCESS)가 대표적인 예:
		// 실제로는 우리가 요청한 종료가 성공한 것뿐인데, 이걸 WARN으로 찍으면
		// 로그를 볼 때마다 진짜 문제와 구분이 안 된다.)
		rm.logf("INFO", "[마운트] %s:%s 프로세스 종료 (요청에 의한 종료, 코드: %v)", m.Remote, m.RemotePath, ex.err)
	case exitFailed:
		rm.logf("WARN", "[마운트] %s:%s 프로세스 종료 (오류 종료: %v)", m.Remote, m.RemotePath, ex.err)
		if ex.detail != "" {
			rm.logf("ERROR", "[마운트] %s:%s 오류 상세: %s", m.Remote, m.RemotePath, ex.detail)
		}
	default:
		rm.logf("INFO", "[마운트] %s:%s 프로세스 종료", m.Remote, m.RemotePath)
	}
}

// resolveFailureReport decides whether this exit should interrupt the
// user, schedules the stale-mountpoint retry when that's the cause, and
// records the outcome for the auto-mount backoff.
func (rm *rcloneManager) resolveFailureReport(m engine.Mount, kind exitKind, ex mountExit) bool {
	report := shouldReportMountFailure(ex.err, ex.stoppedByUs)
	if report && ex.autoTriggered && shouldSuppressAutoMountFailure(rm.getOfflineSince(), time.Now(), autoMountFailureGrace) {
		rm.logf("INFO", "[마운트] %s:%s 자동 마운트 실패했지만 오프라인 유예 기간(%v) 이내라 알림 생략", m.Remote, m.RemotePath, autoMountFailureGrace)
		report = false
	}
	if report && isStaleMountpointError(ex.detail) {
		used, allowed := rm.noteStaleMountRetry(m.ID)
		if allowed {
			rm.logf("WARN", "[마운트] %s:%s 마운트포인트가 아직 정리되지 않은 것으로 보임 — %v 후 재시도 (%d/%d)",
				m.Remote, m.RemotePath, staleMountRetryDelay, used, maxStaleMountRetries)
			report = false
			go rm.guard("stale-retry", func() { rm.retryStaleMount(m, ex.autoTriggered) })
		} else {
			rm.logf("ERROR", "[마운트] %s:%s 마운트포인트 정리 재시도 %d회 모두 실패", m.Remote, m.RemotePath, maxStaleMountRetries)
		}
	} else {
		// 이번 종료는 stale 마운트포인트 문제가 아니었다(정상 종료든 다른
		// 이유의 실패든) — 다음에 이 마운트가 진짜로 stale 문제를 겪으면
		// 처음(1/3)부터 다시 셀 수 있도록 카운터를 리셋한다.
		rm.clearStaleMountRetries(m.ID)
	}
	rm.recordAutoMountOutcome(m.ID, kind, ex)
	return report
}

// recordAutoMountOutcome feeds the auto-mount backoff. Only *automatic*
// attempts that fail while we're online count toward it: a manual attempt
// resets the mount's history (the user is driving), and a failure during
// an outage is expected to resolve itself — counting it would make the
// mount wait out a backoff it never deserved right after the network
// returns.
func (rm *rcloneManager) recordAutoMountOutcome(id string, kind exitKind, ex mountExit) {
	if !ex.stoppedByUs {
		// A stop we asked for (a disconnect, an update) is exactly what the
		// reconnect set remembers, whatever exit code rclone returned.
		rm.forgetReconnectAfterExit(id, kind, ex.ranFor)
	}
	if !ex.autoTriggered {
		rm.backoff.reset(id)
		return
	}
	failed := kind == exitFailed
	if failed && !rm.getOfflineSince().IsZero() {
		return
	}
	rm.backoff.recordExit(id, failed, ex.ranFor, time.Now())
}

// shouldReportMountFailure decides whether an rclone process exit is worth
// interrupting the user for. Pulled out as a pure function for testing —
// see mount_test.go.
func shouldReportMountFailure(exitErr error, stoppedByUs bool) bool {
	return classifyMountExit(exitErr, stoppedByUs) == exitFailed
}

// unmount asks a running mount to stop, without blocking the caller (safe
// to call from a UI button handler). See stopMountAndWait for the actual
// stop logic — this just fires it off in a goroutine.
func (rm *rcloneManager) unmount(mountID string) {
	go rm.guard("unmount", func() { rm.stopMountAndWait(mountID) })
}

// stopMountAndWait gracefully stops a running mount and does not return until
// the rclone process has actually exited. If the graceful signal is rejected
// or the process does not exit in time, it falls back to Kill() and still
// waits for cmd.Wait() to finish. This prevents the application from quitting
// while rclone.exe is still holding a WinFsp mountpoint.
func (rm *rcloneManager) stopMountAndWait(mountID string) {
	rm.activeMu.Lock()
	running, ok := rm.active[mountID]
	if ok {
		running.stoppedByUs = true
	}
	rm.activeMu.Unlock()
	if !ok {
		return
	}
	// A mount still inside cmd.Start would otherwise come up after we
	// returned and keep rclone.exe and the drive busy.
	if running.started != nil {
		<-running.started
	}
	if running.cmd.Process == nil {
		return
	}

	if err := engine.SignalGracefulStop(running.cmd.Process.Pid); err != nil {
		rm.logf("WARN", "[언마운트] 정상 종료 신호 실패(%v) → 강제 종료", err)
		_ = running.cmd.Process.Kill()
		rm.waitForStoppedProcess(running.done)
		return
	}

	select {
	case <-running.done:
		// rclone handled CTRL_BREAK and completed its WinFsp unmount.
	case <-time.After(5 * time.Second):
		rm.logf("WARN", "[언마운트] 5초 내 종료 안 됨 → 강제 종료")
		_ = running.cmd.Process.Kill()
		rm.waitForStoppedProcess(running.done)
	}
}

// waitForStoppedProcess gives cmd.Wait() time to observe the killed process.
// The goroutine that owns cmd.Wait() closes done, so this never calls Wait a
// second time and therefore cannot race with waitForMountExit.
func (rm *rcloneManager) waitForStoppedProcess(done <-chan struct{}) {
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		rm.logf("ERROR", "[언마운트] 강제 종료 후에도 rclone 프로세스 종료 확인 실패")
	}
}

// unmountAllAndWait stops every currently-active mount concurrently and
// blocks until all of them are actually gone. Used before the app exits
// (quitGracefully) or restarts itself (self-update).
func (rm *rcloneManager) unmountAllAndWait() {
	rm.activeMu.Lock()
	ids := make([]string, 0, len(rm.active))
	for id := range rm.active {
		ids = append(ids, id)
	}
	rm.activeMu.Unlock()

	var wg sync.WaitGroup
	for _, id := range ids {
		wg.Add(1)
		go func(mountID string) {
			defer wg.Done()
			rm.guard("unmount-all", func() { rm.stopMountAndWait(mountID) })
		}(id)
	}
	wg.Wait()
}

// quitGracefully unmounts everything currently active and waits for it to
// finish before actually quitting the app. This is the only place that
// should ever call fyne.CurrentApp().Quit() — quitting directly (as the
// tray "종료" item used to) left rclone.exe processes orphaned and still
// holding their drives.
func (rm *rcloneManager) quitGracefully() {
	rm.saveWindowSize()
	rm.holdMounts() // never released: nothing may start while we quit
	active := rm.activeMountsSnapshot()
	if len(active) == 0 {
		fyne.CurrentApp().Quit()
		return
	}
	rm.logf("INFO", "[종료] 마운트 %d개 해제 후 종료", len(active))
	go rm.guard("quit", func() {
		rm.unmountAllAndWait()
		fyne.Do(func() { fyne.CurrentApp().Quit() })
	})
}

// testMountConnection runs `rclone lsf <remote>:<path> --max-depth 1` to
// verify the remote/path is actually reachable, before the user commits
// to saving the mount. Mirrors the Python version's MountDialog._test().
func (rm *rcloneManager) testMountConnection(remote, path string) {
	exe, ok := rm.rcloneExePath()
	if !ok {
		dialog.ShowInformation("알림", "rclone 경로가 등록되어 있지 않습니다.", rm.win)
		return
	}
	target := remote + ":" + strings.Trim(path, "/")

	go rm.guard("connection-test", func() {
		cmd := exec.Command(exe, "lsf", target, "--max-depth", "1")
		engine.ConfigureBackgroundProcess(cmd)
		out, err := cmd.CombinedOutput()
		fyne.Do(func() {
			if err == nil {
				dialog.ShowInformation("성공", "연결 확인 완료!", rm.win)
				return
			}
			rm.logf("ERROR", "[연결 테스트] %s 실패: %v", target, err)
			dialog.ShowInformation("연결 실패", fmt.Sprintf("연결 불가:\n%s", strings.TrimSpace(string(out))), rm.win)
		})
	})
}

// detectLocalRcloneVersion runs `rclone version` and formats the result
// for the version label.
func detectLocalRcloneVersion(exe string) string {
	cmd := exec.Command(exe, "version")
	engine.ConfigureBackgroundProcess(cmd)
	out, err := cmd.CombinedOutput()
	return formatRcloneVersionLabel(string(out), err)
}

func formatRcloneVersionLabel(output string, runErr error) string {
	if runErr == nil {
		if ver, found := engine.ParseLocalRcloneVersion(output); found {
			return "rclone v" + ver
		}
	}
	return "v알 수 없음"
}

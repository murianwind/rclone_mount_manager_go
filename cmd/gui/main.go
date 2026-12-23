// Command gui is RcloneManager's Windows desktop app: a Fyne front end
// over the internal/engine package.
//
// File layout (by concern, not by widget type):
//
//	main.go         - entrypoint, app/window bootstrap
//	model.go        - rcloneManager state, small shared helpers (logf, persist, isRunning)
//	rows.go         - combined 원본/마운트 table row model
//	layout.go       - top-level window layout (header, path row, options row)
//	table.go        - the mount list table
//	dialogs.go      - add/edit/delete/mount-failure dialogs
//	confimport.go   - rclone.conf import dialog
//	reorder.go      - 위/아래 list reordering
//	mount.go        - mount/unmount process lifecycle, auto-mount, network monitor
//	update.go       - app self-update check/download/apply
//	rcloneupdate.go - rclone.exe install/update check/download/apply
//	tray.go         - system tray icon + menu
//	crashlog_windows.go / crashlog_other.go - redirect stderr to a file so
//	                  an unrecovered panic's stack trace is actually
//	                  captured, instead of vanishing (no console on a
//	                  -H=windowsgui build)
package main

import (
	"errors"
	"os"
	"path/filepath"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/app"
	"fyne.io/fyne/v2/dialog"

	"github.com/Murianwind/rclone-manager-go/internal/engine"
)

const appVersion = "1.0.11"
const issueURL = "https://github.com/Murianwind/rclone_mount_manager_go/issues/new"

// 컬럼 합(약 686px) + 창 여백/스크롤바를 감안해 기본 창 너비에 여유를 둔다 —
// 정확히 맞추면 창 테두리에 마지막 컬럼이 잘려 보인다.
const defaultWindowWidth = 820
const defaultWindowHeight = 520

// singleInstanceName names the "already running" marker (one per Windows
// user session).
const singleInstanceName = "com.murianwind.rclonemanager.instance"

// singleInstanceWait is how long a new start waits for a running copy to
// quit. A self-update starts the new exe just before the old one exits.
const singleInstanceWait = 15 * time.Second

func main() {
	appDir := mustAppDir()

	// Before anything touches files or processes: a second copy would
	// otherwise fight the first over mounts.json and its drives.
	if err := engine.AcquireSingleInstance(singleInstanceName, singleInstanceWait); err != nil {
		exit, msg := singleInstanceDecision(err)
		_ = engine.RotatingLog{Path: filepath.Join(appDir, "RcloneManager.log"), MaxLines: 1000}.Write("WARN", msg)
		if exit {
			return
		}
	}

	crashLogPath := filepath.Join(appDir, "RcloneManager.crash.log")
	archivedCrash, hadCrash := archivePreviousCrashLog(crashLogPath, time.Now())
	redirectStderrToFile(crashLogPath)

	log := engine.RotatingLog{Path: filepath.Join(appDir, "RcloneManager.log"), MaxLines: 1000}

	if exe, err := os.Executable(); err == nil {
		go engine.CleanupPreviousExe(exe)
	}

	fyneApp := app.NewWithID("com.murianwind.rclonemanager")
	fyneApp.SetIcon(appIcon)
	fyneApp.Settings().SetTheme(newWindowsFontTheme(fyneApp.Settings().Theme()))
	win := fyneApp.NewWindow("RcloneManager")
	win.SetIcon(appIcon)

	rm := newRcloneManager(appDir, log, win)
	rm.logf("INFO", "[시작] RcloneManager v%s 시작됨", appVersion)
	if hadCrash {
		rm.logf("WARN", "[크래시] 이전 실행이 예기치 않게 종료된 기록이 있습니다 — %s 파일을 확인해 주세요", archivedCrash)
	}

	if fixed, err := engine.CheckAndFixStartup(); err != nil {
		rm.logf("WARN", "[시작프로그램] 경로 재등록 확인 실패: %v", err)
	} else if fixed {
		rm.logf("INFO", "[시작프로그램] 등록된 경로가 실행 파일과 달라 재등록함")
	}

	cfg, err := rm.store.Load()
	if err != nil {
		rm.cfgUnreadable.Store(true)
		rm.logf("ERROR", "[설정] mounts.json 로드 실패: %v", err)
		rm.revealWindow()
		dialog.ShowError(err, win)
	}
	rm.cfg = cfg

	win.Resize(fyne.NewSize(savedOr(cfg.WindowWidth, defaultWindowWidth), savedOr(cfg.WindowHeight, defaultWindowHeight)))

	rm.build()
	rm.refreshVersionLabel()
	rm.startNetworkMonitor()
	rm.startScheduleMonitor()
	enforceMinWindowSize(win)

	rm.installCloseIntercept()

	// Everything below needs Fyne's event loop to actually be running, so it
	// lives in the app-started hook (which runs on the main thread, before
	// the loop's first turn):
	//   - prepareNativeWindow: gives a tray-only (hidden) window its native
	//     handle, so Fyne's system-theme handler can't hit a window without
	//     one — see startupwindow.go. Must come first.
	//   - setupTray: registering the tray icon talks to Windows' shell
	//     (explorer.exe), which isn't always ready at very-early auto-start;
	//     doing it before Run() could block main() so the message loop never
	//     started (Windows logged "Application Hang: Top level window is
	//     idle").
	//   - the two update checks need the loop for their dialogs. They run
	//     again whenever the window comes back from the tray (see
	//     updatecheck.go).
	startMode := windowStartModeFor(rm.cfgSnapshot().StartMinimized)
	if startMode != startWindowShown {
		rm.markWindowHidden()
	}
	fyneApp.Lifecycle().SetOnStarted(func() {
		prepareNativeWindow(win, startMode)
		rm.setupTray(fyneApp)
		rm.checkUpdatesQuietly()
	})

	if startMode == startWindowShown {
		win.Show()
	}
	fyneApp.Run()
}

// singleInstanceDecision says what main does when the single-instance
// check fails: quit only when another copy really is running. Any other
// error (the check itself couldn't run) is logged and the app starts
// anyway, since refusing to start with no window and no message would be
// worse than the rare duplicate it guards against.
func singleInstanceDecision(err error) (exit bool, logMsg string) {
	if errors.Is(err, engine.ErrAlreadyRunning) {
		return true, "[시작] 이미 실행 중인 RcloneManager가 있어 새로 시작하지 않음"
	}
	return false, "[시작] 중복 실행 확인 실패, 그대로 시작함: " + err.Error()
}

func mustAppDir() string {
	exe, err := os.Executable()
	if err != nil {
		return "."
	}
	return filepath.Dir(exe)
}

func savedOr(saved, fallback float32) float32 {
	if saved > 0 {
		return saved
	}
	return fallback
}

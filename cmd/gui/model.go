package main

import (
	"fmt"
	"os/exec"
	"sync"
	"sync/atomic"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/widget"

	"github.com/Murianwind/rclone-manager-go/internal/engine"
)

// runningMount tracks a live rclone mount process. done is closed by the
// single goroutine that owns cmd.Wait() — unmount() waits on it (with a
// timeout) instead of calling Wait() itself, since exec.Cmd.Wait() may
// only be called once. stoppedByUs distinguishes a failure from a normal
// unmount (both make the process exit, often with a non-zero code).
// rclone's stderr is captured by a cappedBuffer that goes straight to
// waitForMountExit, so a failed mount can show *why* it failed instead of
// just going quietly back to "해제됨".
type runningMount struct {
	cmd  *exec.Cmd
	done chan struct{}
	// started is closed once cmd.Start has returned, after which cmd.Process
	// is safe to read (nil if the start failed). Nil means already started.
	started       chan struct{}
	stoppedByUs   bool
	autoTriggered bool      // started by autoMountAll(), not a direct user action
	startedAt     time.Time // lets the exit handler tell a quick failure from a long healthy run
}

// rcloneManager is the single owner of all app state — config, running
// mount processes, and the widgets that need to be refreshed when either
// changes. One instance is created in main() and threaded through every
// UI callback and background goroutine.
type rcloneManager struct {
	appDir string
	log    engine.RotatingLog
	store  engine.Store
	win    fyne.Window

	// cfg holds mounts.json's contents. Guarded by cfgMu because it's read
	// from goroutines that never go through fyne.Do: the network monitor
	// (autoMountAll, every ~10s while connected) and the rclone-update
	// check (activeMountsSnapshot) both read cfg.Mounts directly on their
	// own goroutines, while UI actions (add/edit/delete/reorder a mount,
	// import remotes, toggle a checkbox) mutate the same slices on the
	// Fyne main thread. Without a lock, an add/delete racing a network
	// poll is a real, ordinary Go data race (one goroutine ranging over a
	// slice while another reassigns it).
	//
	// Use cfgSnapshot() for any read spanning more than a single field,
	// and withCfg() for any mutation — both take the lock for exactly the
	// duration of the copy/edit, never longer.
	cfgMu sync.RWMutex
	cfg   engine.Config

	table         *widget.Table
	rcPathEntry   *widget.Entry
	rcVersionText *widget.Button // clickable — tapping checks for a newer rclone

	selectedRow int // -1 = nothing selected; used by the 위/아래 이동 buttons

	activeMu sync.Mutex
	active   map[string]*runningMount
	// mountHolds counts reasons no new rclone may start right now (app
	// quitting, app update, rclone update) — see holdMounts. Guarded by
	// activeMu so the check and the reservation in mountWithOrigin are one
	// step: a mount can't slip in after unmountAllAndWait collected its IDs.
	mountHolds int

	// offlineMu guards offlineSince — when connectivity was last observed
	// down (zero value = currently believed connected). Used to suppress
	// mount-failure dialogs for auto-triggered attempts during a short,
	// expected outage; see shouldSuppressAutoMountFailure.
	offlineMu    sync.Mutex
	offlineSince time.Time

	// linkDown is the network monitor's confirmed verdict (see
	// disconnectAfterFailures), unlike offlineSince which is already set by
	// the first failed probe. The schedule monitor doesn't mount while it
	// is set.
	linkDown atomic.Bool
	// netChecked is closed once the network monitor's first check is done.
	// The schedule monitor waits for it, since linkDown means nothing before.
	netChecked chan struct{}

	// appUpdateAvailable/rcloneUpdateAvailable drive the tray tooltip's
	// status text (see updateTrayTooltip). Only ever touched from the
	// Fyne UI thread (inside fyne.Do), so no separate mutex.
	appUpdateAvailable    bool
	rcloneUpdateAvailable bool

	// trayReady is set once setupTray has actually run. setupTray is
	// deferred to the app's "started" lifecycle hook (see main.go), but
	// autoMountAll's background goroutine can succeed and call
	// refreshTrayMenu before that hook has fired — refreshTrayMenu checks
	// this and skips itself in that case, since there's nothing yet for
	// SetSystemTrayMenu to attach to, and setupTray will build the menu
	// with current data anyway once it does run.
	trayReady bool

	// updatingRclone is set for the duration of installOrUpdateRclone —
	// see autoMountAll's doc comment for why this needs to be atomic
	// (read from the network-monitor goroutine, written from the update
	// goroutine).
	updatingRclone atomic.Bool

	// staleMu guards staleRetries — how many times each mount ID has been
	// automatically retried after a "mountpoint path already exists"
	// failure (see isStaleMountpointError). This is what a fresh reboot
	// can leave behind: WinFsp/Windows sometimes hasn't fully released a
	// drive letter's previous mountpoint registration by the moment this
	// app auto-mounts at startup, even though nothing is actually still
	// using it. A short, capped retry clears up on its own; without it,
	// the user saw a mount failure every time purely due to boot timing.
	staleMu      sync.Mutex
	staleRetries map[string]int

	// scheduleSkipMu guards scheduleSkip — see schedule.go.
	scheduleSkipMu sync.Mutex
	scheduleSkip   map[string]bool

	// userStopped/reconnect feed the auto-mount policy — see automount.go.
	userStopped idSet
	reconnect   idSet

	// cfgUnreadable is set when mounts.json existed but couldn't be read at
	// startup: rm.cfg then came from the backup or defaults, so persist
	// must keep the original before writing over it — see persist.
	cfgUnreadable atomic.Bool

	// startCmd replaces cmd.Start for a new rclone in tests (nil = real).
	startCmd func(*exec.Cmd) error

	// onViewsRefreshed, when set (tests only), runs after refreshViews.
	onViewsRefreshed func()

	// probe replaces the real connectivity check in tests (nil = real).
	// probeFailures counts failed probes in a row; only the network
	// monitor's goroutine touches it.
	probe         func() bool
	probeFailures int

	// backoff throttles automatic (re)mount attempts for mounts that keep
	// failing — see automountbackoff.go.
	backoff backoffTracker

	// dialogGate keeps the same alert from stacking up — see dialoggate.go.
	dialogGate keyedGate
	// offerGate does the same for the update offers, without dialogGate's
	// expiry: an offer left open while the window sits in the tray must
	// still block the next check from stacking a second one on top.
	offerGate keyedGate

	// Background update checks — see updatecheck.go. windowHidden is true
	// while the window sits in the tray; the *Busy flags stop a quiet
	// check from starting while the previous one or an update of the same
	// kind is still running; quiet checks also skip while an update of
	// their kind is in progress, so accepting an offer can't bring the
	// same offer back mid-download.
	windowHidden     atomic.Bool
	appCheckBusy     atomic.Bool
	rcloneCheckBusy  atomic.Bool
	appUpdating      atomic.Bool // performUpdate is downloading/applying
	rcloneInstalling atomic.Bool // installOrUpdateRclone is running

	// quietChecks replaces checkUpdatesQuietly in tests (nil = real).
	quietChecks func()
}

func (rm *rcloneManager) isUpdatingRclone() bool { return rm.updatingRclone.Load() }

// holdMounts stops every path (button, tray, auto-mount, schedule, stale
// retry) from starting a new rclone until the returned release is called.
// Quitting, the app update and the rclone update take a hold before they
// stop the running mounts, so nothing restarts behind their back. release
// is safe to call more than once.
func (rm *rcloneManager) holdMounts() (release func()) {
	rm.activeMu.Lock()
	rm.mountHolds++
	rm.activeMu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			rm.activeMu.Lock()
			rm.mountHolds--
			rm.activeMu.Unlock()
		})
	}
}

// cfgSnapshot returns a copy of rm.cfg safe to read from any goroutine —
// the Mounts/Remotes slices are cloned, not shared, so the caller can
// range over the result without holding any lock and without racing a
// concurrent mutation.
func (rm *rcloneManager) cfgSnapshot() engine.Config {
	rm.cfgMu.RLock()
	defer rm.cfgMu.RUnlock()
	cfg := rm.cfg
	cfg.Mounts = append([]engine.Mount(nil), rm.cfg.Mounts...)
	cfg.Remotes = append([]engine.Remote(nil), rm.cfg.Remotes...)
	return cfg
}

// withCfg runs fn with exclusive access to rm.cfg for the duration of the
// call — the only way any code should mutate rm.cfg. Keep fn to just the
// mutation itself (no dialogs, no I/O) so the lock is never held longer
// than necessary.
func (rm *rcloneManager) withCfg(fn func(cfg *engine.Config)) {
	rm.cfgMu.Lock()
	defer rm.cfgMu.Unlock()
	fn(&rm.cfg)
}

func newRcloneManager(appDir string, log engine.RotatingLog, win fyne.Window) *rcloneManager {
	return &rcloneManager{
		appDir:       appDir,
		log:          log,
		store:        engine.Store{Dir: appDir, Log: func(level, msg string) { _ = log.Write(level, msg) }},
		win:          win,
		active:       map[string]*runningMount{},
		netChecked:   make(chan struct{}),
		staleRetries: map[string]int{},
		scheduleSkip: map[string]bool{},
		dialogGate:   keyedGate{maxHold: dialogGateMaxHold},
		selectedRow:  -1,
	}
}

// logf writes one line to RcloneManager.log. Logging failures are
// deliberately ignored here (never let a broken log stop the app) — same
// intent as the Python version's write_log().
func (rm *rcloneManager) logf(level, format string, args ...any) {
	_ = rm.log.Write(level, fmt.Sprintf(format, args...))
}

func (rm *rcloneManager) isRunning(mountID string) bool {
	rm.activeMu.Lock()
	defer rm.activeMu.Unlock()
	_, running := rm.active[mountID]
	return running
}

// persist saves the current config to mounts.json and refreshes every
// view that shows mount state (the table and the tray menu) — the single
// place both need to stay in sync, so nothing calls store.Save directly.
//
// The views are refreshed even when the save is held back or fails: rm.cfg
// has already changed, and a stale row (say, a mount just deleted) would
// keep buttons that act on a mount that no longer exists.
func (rm *rcloneManager) persist() {
	defer rm.refreshViews()
	if !rm.preserveUnreadableConfig() {
		return
	}
	if err := rm.store.Save(rm.cfgSnapshot()); err != nil {
		rm.logf("ERROR", "[설정] mounts.json 저장 실패: %v", err)
		rm.revealWindow()
		dialog.ShowError(err, rm.win)
	}
}

// refreshViews redraws the table and the tray menu from rm.cfg.
func (rm *rcloneManager) refreshViews() {
	rm.table.Refresh()
	rm.refreshTrayMenu()
	if rm.onViewsRefreshed != nil {
		rm.onViewsRefreshed()
	}
}

// preserveUnreadableConfig reports whether saving may go ahead. After a
// failed startup read it first copies the original mounts.json aside, and
// refuses the save for as long as that copy can't be made, so the only
// good copy of the user's config is never overwritten.
func (rm *rcloneManager) preserveUnreadableConfig() bool {
	if !rm.cfgUnreadable.Load() {
		return true
	}
	kept, err := rm.store.PreserveUnreadable(time.Now())
	if err != nil {
		rm.logf("ERROR", "[설정] 읽지 못한 mounts.json을 아직 보존할 수 없어 저장하지 않음: %v", err)
		rm.showGatedInfo("config-unreadable", "설정 저장 보류",
			"시작할 때 mounts.json을 읽지 못해, 원본을 지키려고 지금은 설정을 저장하지 않았습니다.\n"+
				"파일을 잡고 있는 프로그램(백업·동기화 등)을 닫은 뒤 다시 시도하거나 프로그램을 다시 시작해 주세요.")
		return false
	}
	rm.cfgUnreadable.Store(false)
	if kept != "" {
		rm.logf("WARN", "[설정] 읽지 못했던 mounts.json 원본을 %s 로 보존한 뒤 저장함", kept)
	}
	return true
}

// saveWindowSize records the window's current size so it's restored on
// the next launch. Called on hide-to-tray and before quitting — the app
// never has a plain "on close" event otherwise, since the titlebar X is
// intercepted to hide rather than close.
func (rm *rcloneManager) saveWindowSize() {
	size := rm.win.Canvas().Size()
	rm.withCfg(func(cfg *engine.Config) {
		cfg.WindowWidth = size.Width
		cfg.WindowHeight = size.Height
	})
	rm.persist()
}

// revealWindow brings the main window to the front regardless of the
// "시작 시 트레이로 최소화" setting or its current hidden/minimized
// state. Call this right before showing any dialog that represents a
// real problem (a failed mount, a save error, ...) — a dialog rendered
// on a hidden window's canvas is itself invisible, so without this a
// user running minimized-to-tray would never know anything went wrong.
func (rm *rcloneManager) revealWindow() {
	// Showing the window for our own dialog isn't the user bringing it
	// back from the tray, so it must not start another update check.
	rm.windowHidden.Store(false)
	rm.win.Show()
	rm.win.RequestFocus()
}

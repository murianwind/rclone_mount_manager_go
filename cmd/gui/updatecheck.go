package main

import "sync/atomic"

// Background update checks run when the app starts and each time the user
// brings the window back from the tray (left-click on the tray icon or the
// tray menu's 열기) — the moments the user is looking at the app. Each
// kind (app, rclone) runs at most one quiet check at a time, and the offer
// dialogs are gated by key, so a check never stacks a second dialog on an
// open one.

const (
	appUpdateOfferKey    = "app-update-offer"
	rcloneUpdateOfferKey = "rclone-update-offer"
)

// checkUpdatesQuietly starts both background checks.
func (rm *rcloneManager) checkUpdatesQuietly() {
	if rm.quietChecks != nil {
		rm.quietChecks()
		return
	}
	rm.checkForUpdate(false)
	rm.checkRcloneUpdate(false)
}

// markWindowHidden records that the window went to the tray.
func (rm *rcloneManager) markWindowHidden() {
	rm.windowHidden.Store(true)
}

// windowShownFromTray runs when the user opens the window from the tray.
// It only checks when the window was actually hidden, so clicking the tray
// icon while the window is already open doesn't start another check.
func (rm *rcloneManager) windowShownFromTray() {
	if !rm.windowHidden.Swap(false) {
		return
	}
	rm.refreshVersionLabel()
	rm.checkUpdatesQuietly()
}

// beginCheck claims busy for a quiet check and returns the function that
// releases it. A quiet check doesn't start while updating is set. A
// manual check (the user clicked a version label) always runs and claims
// nothing.
func beginCheck(busy, updating *atomic.Bool, manual bool) (end func(), ok bool) {
	if manual {
		return func() {}, true
	}
	if updating.Load() || !busy.CompareAndSwap(false, true) {
		return nil, false
	}
	return func() { busy.Store(false) }, true
}

// shouldOffer decides, when a check's result arrives, whether to show the
// offer. A quiet check that started before the user accepted the same
// update elsewhere must not show it again over the progress dialog.
func shouldOffer(manual bool, updating *atomic.Bool) bool {
	return manual || !updating.Load()
}

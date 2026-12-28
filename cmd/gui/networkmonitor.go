package main

import (
	"time"

	"github.com/Murianwind/rclone-manager-go/internal/engine"
)

// autoMountFailureGrace is how long a known network outage has to persist
// before an auto-triggered mount failure is worth interrupting the user
// for — a brief blip is expected to resolve itself on the next retry.
const autoMountFailureGrace = 5 * time.Minute

// shouldSuppressAutoMountFailure decides whether an auto-triggered mount
// failure should stay silent. offlineSince is when connectivity was last
// observed down (zero if we currently believe we're connected). Suppressed
// only while a *known* outage is still within the grace period — a failure
// while we think we're online, or after an outage that's dragged on past
// the grace period, is shown normally, since at that point it's more
// likely a real, unrelated problem worth surfacing. Pulled out as a pure
// function for testing — see mount_test.go.
func shouldSuppressAutoMountFailure(offlineSince, now time.Time, grace time.Duration) bool {
	if offlineSince.IsZero() {
		return false
	}
	return now.Sub(offlineSince) < grace
}

// getOfflineSince/setOfflineSince guard offlineSince — written from the
// network-monitor goroutine, read from whichever goroutine is finishing up
// a mount attempt in waitForMountExit.
func (rm *rcloneManager) getOfflineSince() time.Time {
	rm.offlineMu.Lock()
	defer rm.offlineMu.Unlock()
	return rm.offlineSince
}

func (rm *rcloneManager) setOfflineSince(t time.Time) {
	rm.offlineMu.Lock()
	rm.offlineSince = t
	rm.offlineMu.Unlock()
}

// autoMountAll starts every mount the auto-mount policy wants (see
// automount.go: the "시작 시 자동 마운트" option, the mount's own "자동"
// box, the reconnect set and manual stops). The network monitor owns
// the initial connectivity transition as well as later reconnects, so there
// is exactly one startup trigger for this operation.
//
// Skipped entirely while an rclone.exe update is in progress (see
// rcloneupdate.go): the network monitor now retries this every 10s while
// connected, and without this guard it could start a fresh mount with the
// *old* rclone.exe in the brief window right after installOrUpdateRclone
// unmounts everything to free the file — locking rclone.exe again right
// before we try to overwrite it, and turning what should be an automatic
// replace into "rclone.exe가 사용 중이라 자동 교체하지 못했습니다."
func (rm *rcloneManager) autoMountAll() {
	if rm.isUpdatingRclone() {
		return
	}
	for _, m := range rm.dueForAutoMount(time.Now()) {
		rm.mountWithOrigin(m, true)
	}
}

// unmountAllOnDisconnect unmounts every currently-active mount — regardless
// of its AutoMount flag — since a mount whose remote just went unreachable
// can hang the drive if left alone. The IDs it stops join the reconnect
// set, which is what a reconnect brings back when "시작 시 자동 마운트" is
// off. They are added, not swapped in: a mount still waiting to come back
// from an earlier drop must not be forgotten by a second drop. These stops are the app's, not the user's, so they are not
// recorded as manual stops.
func (rm *rcloneManager) unmountAllOnDisconnect() {
	rm.activeMu.Lock()
	ids := make([]string, 0, len(rm.active))
	for id := range rm.active {
		ids = append(ids, id)
	}
	rm.activeMu.Unlock()
	rm.reconnect.addAll(ids)

	for _, id := range ids {
		rm.unmount(id)
	}
}

// startNetworkMonitor polls connectivity every 10s. While connected, it
// repeatedly calls autoMountAll() (not just once on the reconnect edge) —
// mount() already no-ops instantly for anything already active, so this is
// cheap, and it matters because a genuine retry can otherwise be lost:
// rclone can take well over a minute to actually fail when there's no
// network, so a mount slot can still be "reserved" (occupied by the old,
// not-yet-failed attempt) at the exact moment connectivity returns. A
// one-shot edge trigger would silently lose that retry forever; polling
// while connected picks it up on the next cycle instead. Disconnection is
// still handled once per edge, since there's nothing to retry there.
// It is called from the Fyne app-started lifecycle hook so all UI work is safe.
func (rm *rcloneManager) startNetworkMonitor() {
	go func() {
		var connected bool
		rm.guard("network-monitor/init", func() {
			defer close(rm.netChecked) // even if the check panics
			connected = rm.networkStart()
		})
		wasConnected := connected

		for {
			time.Sleep(10 * time.Second)
			rm.guard("network-monitor", func() {
				connected = rm.networkTick(wasConnected)
			})
			wasConnected = connected
		}
	}()
}

// networkStart is the monitor's first poll and returns whether we're
// connected.
func (rm *rcloneManager) networkStart() (connected bool) {
	connected = rm.probeNetwork()
	if connected {
		rm.setOfflineSince(time.Time{})
		rm.autoMountAll()
	} else {
		rm.setOfflineSince(time.Now())
	}
	rm.linkDown.Store(!connected)
	return connected
}

// disconnectAfterFailures is how many polls in a row must fail before the
// network counts as down. One failed probe (a dropped packet, a slow
// router) must not unmount every drive mid-transfer.
const disconnectAfterFailures = 3

// probeNetwork checks connectivity once. rm.probe replaces it in tests.
func (rm *rcloneManager) probeNetwork() bool {
	if rm.probe != nil {
		return rm.probe()
	}
	return engine.IsAnyReachable(engine.ConnectivityProbeAddrs, 3*time.Second)
}

// nextLinkState folds one probe result into the monitor's state. Going
// offline needs disconnectAfterFailures failed probes in a row; one
// success brings the link back at once. Pure, for testing.
func nextLinkState(wasConnected bool, failures int, probeOK bool) (connected bool, newFailures int) {
	if probeOK {
		return true, 0
	}
	failures++
	if wasConnected && failures < disconnectAfterFailures {
		return true, failures
	}
	return false, failures
}

// networkTick runs one poll of the network monitor and returns whether
// we're connected now. Only the unmount waits for disconnectAfterFailures
// failed probes in a row: the first failed probe already counts as
// "offline" for the mount-failure grace and the backoff (see
// shouldSuppressAutoMountFailure and recordAutoMountOutcome), so a mount
// that dies during a short blip neither alerts nor builds up backoff.
// The first good probe after any failure clears that state and every
// mount's backoff, so anything that was only failing because we were
// offline retries immediately.
func (rm *rcloneManager) networkTick(wasConnected bool) (connected bool) {
	ok := rm.probeNetwork()
	connected, rm.probeFailures = nextLinkState(wasConnected, rm.probeFailures, ok)
	// Set before unmountAllOnDisconnect collects what's running, so the
	// schedule monitor doesn't start a mount behind its back.
	rm.linkDown.Store(!connected)
	if ok {
		if !rm.getOfflineSince().IsZero() || !wasConnected {
			rm.setOfflineSince(time.Time{})
			rm.backoff.resetAll()
		}
		rm.autoMountAll()
		return connected
	}
	if rm.getOfflineSince().IsZero() {
		rm.setOfflineSince(time.Now())
	}
	if wasConnected && !connected {
		rm.unmountAllOnDisconnect()
	}
	return connected
}

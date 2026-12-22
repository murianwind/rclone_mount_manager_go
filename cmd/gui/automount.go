package main

import (
	"time"

	"github.com/Murianwind/rclone-manager-go/internal/engine"
)

// autoMountPolicy is everything that decides whether the network monitor
// may start a mount on its own, besides the backoff.
//
//   - startupAutoMount is Config.AutoMount ("시작 시 자동 마운트"). When on,
//     mounts with their own "자동" box ticked are mounted at startup and
//     kept mounted while the network is up. When off, they are not.
//   - reconnect holds the mounts that were live right before the last
//     network drop. With the option off, a reconnect brings back only
//     these (user decision: 끊기기 직전 마운트돼 있던 것만 다시 마운트).
//     An entry leaves the set once its mount has run stably and then
//     exits (see forgetReconnectAfterExit), so the set covers only the
//     reconnect itself, not later crashes.
//   - userStopped holds mounts the user unmounted by hand; they are never
//     auto-mounted until the user mounts them directly again or the app
//     restarts.
//
// Mounts with schedules are left to the schedule monitor entirely, so
// they are never auto-mounted here.
type autoMountPolicy struct {
	startupAutoMount bool
	reconnect        map[string]bool
	userStopped      map[string]bool
}

func (p autoMountPolicy) wants(m engine.Mount) bool {
	if len(m.Schedules) > 0 || p.userStopped[m.ID] {
		return false
	}
	if p.startupAutoMount {
		return m.AutoMount
	}
	return p.reconnect[m.ID]
}

// dueForAutoMount picks the mounts autoMountAll should try right now.
func (rm *rcloneManager) dueForAutoMount(now time.Time) []engine.Mount {
	cfg := rm.cfgSnapshot()
	policy := autoMountPolicy{
		startupAutoMount: cfg.AutoMount,
		reconnect:        rm.reconnect.snapshot(),
		userStopped:      rm.userStopped.snapshot(),
	}
	return mountsDueForAutoMount(cfg.Mounts, policy, &rm.backoff, now)
}

// userMount is the mount action behind the table's 마운트 button and the
// tray menu: a direct mount also lifts an earlier manual stop and the
// schedule-window skip that stop set.
func (rm *rcloneManager) userMount(m engine.Mount) {
	rm.clearUserStop(m.ID)
	rm.setScheduleSkip(m.ID, false)
	rm.mount(m)
}

func (rm *rcloneManager) clearUserStop(id string) {
	rm.userStopped.remove(id)
}

// userUnmount is the one unmount action shared by the table's 해제 button
// and the tray menu. Besides stopping the process it records that the
// user wants this mount off: inside a schedule window that window is
// skipped, and the network monitor stops auto-mounting it.
func (rm *rcloneManager) userUnmount(m engine.Mount) {
	rm.userUnmountAt(m, time.Now())
}

func (rm *rcloneManager) userUnmountAt(m engine.Mount, now time.Time) {
	if len(m.Schedules) > 0 && engine.IsWithinSchedule(m.Schedules, now) {
		rm.setScheduleSkip(m.ID, true)
	}
	rm.userStopped.add(m.ID)
	rm.reconnect.remove(m.ID)
	rm.unmount(m.ID)
}

// reconnectStableRun is how long a mount must have run before a failure
// counts as a new problem rather than a reconnect that hasn't worked yet.
// It is longer than autoMountStableRun because rclone can take over a
// minute to give up when the remote is still unreachable (DNS or a VPN
// not ready yet right after the network returns).
const reconnectStableRun = 5 * time.Minute

// forgetReconnectAfterExit drops id from the reconnect set when its process
// ended on its own after a clean exit or a stable run: the reconnect it
// was kept for has happened. An earlier failure keeps the entry so the
// next poll retries, and a stop we asked for (a disconnect, an update)
// keeps it because that stop is exactly what the set remembers.
func (rm *rcloneManager) forgetReconnectAfterExit(id string, kind exitKind, ranFor time.Duration) {
	switch {
	case kind == exitClean:
		rm.reconnect.remove(id)
	case kind == exitFailed && ranFor >= reconnectStableRun:
		rm.reconnect.remove(id)
	}
}

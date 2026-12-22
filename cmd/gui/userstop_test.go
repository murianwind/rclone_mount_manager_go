package main

import (
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	fynetest "fyne.io/fyne/v2/test"

	"github.com/Murianwind/rclone-manager-go/internal/engine"
)

// newTestManager builds an rcloneManager whose store and log live in a
// temp dir and whose widgets exist, so persist()/refreshTrayMenu() can run.
func newTestManager(t *testing.T, mounts ...engine.Mount) *rcloneManager {
	t.Helper()
	app := fynetest.NewApp()
	dir := t.TempDir()
	rm := newRcloneManager(dir, engine.RotatingLog{Path: filepath.Join(dir, "x.log"), MaxLines: 50}, app.NewWindow("test"))
	rm.cfg.Mounts = append([]engine.Mount(nil), mounts...)
	rm.build()
	return rm
}

// markRunning registers a fake live mount: stopMountAndWait returns at once
// for a cmd with no Process, so no real rclone is needed.
func markRunning(rm *rcloneManager, id string) {
	rm.activeMu.Lock()
	rm.active[id] = &runningMount{cmd: &exec.Cmd{}, done: make(chan struct{})}
	rm.activeMu.Unlock()
}

func dueIDs(rm *rcloneManager) map[string]bool {
	got := map[string]bool{}
	for _, m := range rm.dueForAutoMount(time.Now()) {
		got[m.ID] = true
	}
	return got
}

func TestUserUnmountKeepsAutoMountOff(t *testing.T) {
	auto := engine.Mount{ID: "a", Remote: "gds", Drive: "G:", AutoMount: true}

	Scenario(t, "GIVEN '자동' 마운트를 표에서 직접 해제함 WHEN 네트워크 모니터가 자동 마운트 대상을 고름 THEN 그 마운트는 대상에서 빠진다 (#15 회귀 테스트)", func(t *testing.T) {
		rm := newTestManager(t, auto)
		rm.cfg.AutoMount = true
		markRunning(rm, "a")

		rm.userUnmount(auto)

		if dueIDs(rm)["a"] {
			t.Fatalf("직접 해제한 자동 마운트가 다시 자동 마운트 대상이 됨")
		}
	})

	Scenario(t, "GIVEN 직접 해제한 '자동' 마운트 WHEN 사용자가 직접 다시 마운트 THEN 다시 자동 마운트 대상이 된다", func(t *testing.T) {
		rm := newTestManager(t, auto)
		rm.cfg.AutoMount = true
		rm.userUnmount(auto)

		rm.clearUserStop(auto.ID) // userMount가 프로세스를 띄우기 전에 하는 일

		if !dueIDs(rm)["a"] {
			t.Fatalf("직접 마운트한 뒤에도 자동 마운트 대상에서 빠져 있음")
		}
	})

	Scenario(t, "GIVEN 네트워크가 끊겨 앱이 마운트를 해제함 WHEN 자동 마운트 대상을 고름 THEN 사용자 해제로 기록되지 않아 그대로 대상이다 (부정 케이스)", func(t *testing.T) {
		rm := newTestManager(t, auto)
		rm.cfg.AutoMount = true
		markRunning(rm, "a")

		rm.unmountAllOnDisconnect()

		if !dueIDs(rm)["a"] {
			t.Fatalf("네트워크 끊김 해제가 사용자 해제처럼 기록됨")
		}
	})
}

func TestTrayUnmountSetsScheduleSkip(t *testing.T) {
	now := time.Now()
	// 오늘 요일에 지금을 포함하는 일정(00:00~24:00 대신 넉넉한 구간)을 만든다.
	allDay := engine.Schedule{StartHour: 0, StartMinute: 0, EndHour: 23, EndMinute: 59, Days: []int{int(now.Weekday())}}
	scheduled := engine.Mount{ID: "s", Remote: "gds", Drive: "S:", Schedules: []engine.Schedule{allDay}}

	Scenario(t, "GIVEN 일정 구간 안에서 마운트돼 있는 일정 마운트 WHEN 트레이 메뉴로 해제 THEN 표의 해제 버튼처럼 이번 구간 건너뛰기가 기록된다 (#16 회귀 테스트)", func(t *testing.T) {
		if !engine.IsWithinSchedule(scheduled.Schedules, now) {
			t.Skip("23:59 한 분 동안은 이 일정 밖이라 건너뜀")
		}
		rm := newTestManager(t, scheduled)
		markRunning(rm, "s")

		rm.toggleFromTray(scheduled)

		if !rm.getScheduleSkip("s") {
			t.Fatalf("트레이로 해제했는데 일정 건너뛰기가 기록되지 않음 — 다음 분에 다시 마운트됨")
		}
	})

	Scenario(t, "GIVEN 일정 구간 밖의 일정 마운트 WHEN 사용자가 해제 THEN 건너뛰기는 기록되지 않는다 (부정 케이스)", func(t *testing.T) {
		other := engine.Schedule{StartHour: 0, StartMinute: 0, EndHour: 23, EndMinute: 59, Days: []int{(int(now.Weekday()) + 3) % 7}}
		m := engine.Mount{ID: "o", Remote: "gds", Schedules: []engine.Schedule{other}}
		rm := newTestManager(t, m)
		markRunning(rm, "o")

		rm.userUnmountAt(m, now)

		if rm.getScheduleSkip("o") {
			t.Fatalf("구간 밖인데 건너뛰기가 기록됨")
		}
	})
}

func TestStartupAutoMountOption(t *testing.T) {
	auto := engine.Mount{ID: "a", Remote: "gds", AutoMount: true}
	manual := engine.Mount{ID: "m", Remote: "nas"}

	Scenario(t, "GIVEN '시작 시 자동 마운트' 옵션이 꺼짐 WHEN 자동 마운트 대상을 고름 THEN '자동' 체크된 마운트도 마운트하지 않는다 (#19 회귀 테스트)", func(t *testing.T) {
		rm := newTestManager(t, auto, manual)
		rm.cfg.AutoMount = false

		if got := dueIDs(rm); len(got) != 0 {
			t.Fatalf("옵션이 꺼졌는데 자동 마운트 대상이 있음: %v", got)
		}
	})

	Scenario(t, "GIVEN '시작 시 자동 마운트' 옵션이 켜짐 WHEN 자동 마운트 대상을 고름 THEN '자동' 체크된 마운트만 대상이다", func(t *testing.T) {
		rm := newTestManager(t, auto, manual)
		rm.cfg.AutoMount = true

		got := dueIDs(rm)
		if !got["a"] || got["m"] {
			t.Fatalf("자동 체크된 a만 대상이어야 하는데 %v", got)
		}
	})

	Scenario(t, "GIVEN 옵션이 꺼진 상태에서 a(자동)는 꺼져 있고 m(수동)만 마운트돼 있음 WHEN 네트워크가 끊겼다가 다시 연결 THEN 끊기기 직전 마운트돼 있던 m만 다시 마운트 대상이다 (사용자 결정 Q12)", func(t *testing.T) {
		rm := newTestManager(t, auto, manual)
		rm.cfg.AutoMount = false
		markRunning(rm, "m")

		rm.unmountAllOnDisconnect()

		got := dueIDs(rm)
		if !got["m"] || got["a"] {
			t.Fatalf("끊기기 직전 마운트돼 있던 m만 대상이어야 하는데 %v", got)
		}
	})

	Scenario(t, "GIVEN 옵션이 꺼진 상태에서 재연결 대상인 m WHEN 사용자가 직접 해제 THEN 재연결 대상에서도 빠진다 (경계 케이스)", func(t *testing.T) {
		rm := newTestManager(t, auto, manual)
		rm.cfg.AutoMount = false
		markRunning(rm, "m")
		rm.unmountAllOnDisconnect()

		rm.userUnmount(manual)

		if dueIDs(rm)["m"] {
			t.Fatalf("직접 해제한 m이 재연결 대상으로 남음")
		}
	})
}

func TestReconnectSetLimits(t *testing.T) {
	now := time.Now()
	window := engine.Schedule{StartHour: 0, EndHour: 23, EndMinute: 59, Days: []int{int(now.Weekday())}}
	scheduled := engine.Mount{ID: "s", Remote: "gds", Schedules: []engine.Schedule{window}}
	manual := engine.Mount{ID: "m", Remote: "nas"}

	Scenario(t, "GIVEN 옵션 꺼짐, 일정 마운트가 마운트돼 있음 WHEN 끊김 뒤 재연결 THEN 일정 마운트는 자동 마운트 대상이 아니다 (일정 모니터가 맡음)", func(t *testing.T) {
		rm := newTestManager(t, scheduled, manual)
		markRunning(rm, "s")
		markRunning(rm, "m")

		rm.unmountAllOnDisconnect()

		got := dueIDs(rm)
		if got["s"] || !got["m"] {
			t.Fatalf("일정 마운트는 빠지고 m만 대상이어야 하는데 %v", got)
		}
	})

	Scenario(t, "GIVEN 옵션 꺼짐, 재연결로 복구된 m WHEN 안정적으로 돌다가 스스로 종료 THEN 재연결 목록에서 빠져 다시 자동 마운트되지 않는다", func(t *testing.T) {
		rm := newTestManager(t, manual)
		markRunning(rm, "m")
		rm.unmountAllOnDisconnect()

		rm.recordAutoMountOutcome("m", exitFailed, mountExit{autoTriggered: true, ranFor: reconnectStableRun})

		if dueIDs(rm)["m"] {
			t.Fatalf("안정 실행 후 종료한 m이 계속 재연결 대상으로 남음")
		}
	})

	Scenario(t, "GIVEN 옵션 꺼짐, 재연결 직후 m WHEN 금방 실패 THEN 다음 확인 때 재시도할 수 있게 목록에 남는다 (경계 케이스)", func(t *testing.T) {
		rm := newTestManager(t, manual)
		markRunning(rm, "m")
		rm.unmountAllOnDisconnect()

		rm.recordAutoMountOutcome("m", exitFailed, mountExit{autoTriggered: true, ranFor: time.Second})

		if !rm.reconnect.snapshot()["m"] {
			t.Fatalf("재연결 직후 실패한 m이 목록에서 빠짐 — 재시도 못 함")
		}
	})

	Scenario(t, "GIVEN 옵션 꺼짐, 재연결 직후 m이 금방 실패해 재시도 대기 WHEN 다시 끊겼다가 연결 THEN m은 여전히 자동 마운트 대상이다", func(t *testing.T) {
		rm := newTestManager(t, manual)
		markRunning(rm, "m")
		rm.unmountAllOnDisconnect()
		rm.activeMu.Lock()
		delete(rm.active, "m") // 재마운트가 금방 실패해 지금은 꺼져 있음
		rm.activeMu.Unlock()
		rm.recordAutoMountOutcome("m", exitFailed, mountExit{autoTriggered: true, ranFor: time.Second})
		rm.backoff.resetAll() // 재연결 때 networkTick이 하는 일

		rm.unmountAllOnDisconnect() // 두 번째 끊김: 지금 켜진 마운트는 없음

		if !dueIDs(rm)["m"] {
			t.Fatalf("두 번째 끊김 뒤 m이 재연결 대상에서 사라짐")
		}
	})

	Scenario(t, "GIVEN 옵션 꺼짐, 재연결 직후 m WHEN 1분 뒤 실패(리모트에 아직 닿지 않음) THEN 다음 확인 때 다시 시도하도록 목록에 남는다", func(t *testing.T) {
		rm := newTestManager(t, manual)
		markRunning(rm, "m")
		rm.unmountAllOnDisconnect()

		rm.recordAutoMountOutcome("m", exitFailed, mountExit{autoTriggered: true, ranFor: time.Minute})

		if !rm.reconnect.snapshot()["m"] {
			t.Fatalf("1분 뒤 실패한 재연결을 안정 실행으로 보고 목록에서 뺌")
		}
	})

	Scenario(t, "GIVEN 끊김으로 앱이 m을 해제함 WHEN 그 프로세스가 '요청에 의한 종료'로 끝남 THEN 재연결 목록에서 빠지지 않는다 (부정 케이스)", func(t *testing.T) {
		rm := newTestManager(t, manual)
		markRunning(rm, "m")
		rm.unmountAllOnDisconnect()

		rm.recordAutoMountOutcome("m", exitRequested, mountExit{ranFor: time.Hour})

		if !rm.reconnect.snapshot()["m"] {
			t.Fatalf("끊김으로 해제한 m이 재연결 목록에서 빠짐")
		}
	})

	Scenario(t, "GIVEN 옵션 꺼짐, 끊김으로 앱이 m을 해제함 WHEN rclone이 종료 코드 0으로 끝남 THEN m은 재연결 대상으로 남는다", func(t *testing.T) {
		rm := newTestManager(t, manual)
		markRunning(rm, "m")
		rm.unmountAllOnDisconnect()

		rm.recordAutoMountOutcome("m", exitClean, mountExit{stoppedByUs: true, ranFor: time.Hour})

		if !rm.reconnect.snapshot()["m"] {
			t.Fatalf("요청한 종료가 코드 0으로 끝나자 재연결 목록에서 빠짐")
		}
	})

	Scenario(t, "GIVEN 일정 구간 안에서 직접 해제한 일정 마운트 WHEN 사용자가 직접 다시 마운트 THEN 건너뛰기 기록이 지워진다", func(t *testing.T) {
		if !engine.IsWithinSchedule(scheduled.Schedules, now) {
			t.Skip("23:59 한 분 동안은 이 일정 밖이라 건너뜀")
		}
		rm := newTestManager(t, scheduled)
		markRunning(rm, "s")
		rm.userUnmountAt(scheduled, now)

		rm.userMount(scheduled)

		if rm.getScheduleSkip("s") {
			t.Fatalf("직접 다시 마운트했는데 건너뛰기가 남아 rclone이 죽으면 구간 안에서 복구되지 않음")
		}
	})
}

func TestTrayMenuHasSingleGracefulQuit(t *testing.T) {
	Scenario(t, "GIVEN 트레이 메뉴 WHEN 메뉴를 만듦 THEN 마지막 항목이 IsQuit이고 동작이 있어 Fyne가 기본 Quit 항목을 덧붙이지 않는다 (#24 회귀 테스트)", func(t *testing.T) {
		rm := newTestManager(t, engine.Mount{ID: "a", Remote: "gds"})

		menu := rm.buildTrayMenu()

		quits := 0
		for _, item := range menu.Items {
			if item.IsQuit {
				quits++
			}
		}
		last := menu.Items[len(menu.Items)-1]
		if quits != 1 || !last.IsQuit || last.Action == nil {
			t.Fatalf("종료 항목은 마지막 하나뿐이고 IsQuit·Action이 있어야 함 (IsQuit 수 %d, 마지막 IsQuit %v, Action 있음 %v)", quits, last.IsQuit, last.Action != nil)
		}
	})
}

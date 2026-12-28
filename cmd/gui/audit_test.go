package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Murianwind/rclone-manager-go/internal/engine"
)

// ── 키워드 ──

// weekWindow는 오늘을 뺀 요일 하나(outside=true) 또는 오늘 하루 전체의 일정이다.
func weekWindow(outside bool) engine.Schedule {
	day := int(time.Now().Weekday())
	if outside {
		day = (day + 3) % 7
	}
	return engine.Schedule{EndHour: 23, EndMinute: 59, Days: []int{day}}
}

// givenFakeRclone은 30초 동안 떠 있는 가짜 rclone을 등록한다.
func givenFakeRclone(t *testing.T, rm *rcloneManager) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("셸 스크립트 가짜 rclone을 쓰는 테스트")
	}
	exe := filepath.Join(rm.appDir, "rclone")
	if err := os.WriteFile(exe, []byte("#!/bin/sh\nexec sleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	rm.cfg.RclonePath = exe
}

// countStarts는 rclone을 띄우려는 시도만 세고 실제로는 띄우지 않는다.
func countStarts(rm *rcloneManager) *atomic.Int32 {
	var n atomic.Int32
	rm.startCmd = func(*exec.Cmd) error {
		n.Add(1)
		return errors.New("test: not started")
	}
	return &n
}

// givenProbe는 연결 확인 결과를 up이 가리키는 값으로 대신한다.
func givenProbe(rm *rcloneManager, up *atomic.Bool) {
	rm.probe = up.Load
}

func whenPolled(rm *rcloneManager, connected bool, times int) bool {
	for range times {
		connected = rm.networkTick(connected)
	}
	return connected
}

func TestScheduleWhileNetworkDown(t *testing.T) {
	scheduled := engine.Mount{ID: "s", Remote: "gds", Drive: "S:", Schedules: []engine.Schedule{weekWindow(false)}}

	setup := func(t *testing.T) (*rcloneManager, *atomic.Bool, *atomic.Int32) {
		if !engine.IsWithinSchedule(scheduled.Schedules, time.Now()) {
			t.Skip("23:59 한 분 동안은 이 일정 밖이라 건너뜀")
		}
		rm := newTestManager(t, scheduled)
		givenFakeRclone(t, rm)
		up := &atomic.Bool{}
		givenProbe(rm, up)
		return rm, up, countStarts(rm)
	}

	Scenario(t, "GIVEN 네트워크 끊김이 확정됨 WHEN 일정 확인 THEN 일정 시간 안이어도 마운트하지 않는다 (#48 회귀 테스트)", func(t *testing.T) {
		rm, _, starts := setup(t)
		whenPolled(rm, true, disconnectAfterFailures)

		rm.tickSchedules()

		if got := starts.Load(); got != 0 {
			t.Fatalf("오프라인인데 마운트를 %d번 시도함", got)
		}
	})

	Scenario(t, "GIVEN 앱을 켤 때부터 오프라인 WHEN 일정 확인 THEN 마운트하지 않는다 (#48 회귀 테스트)", func(t *testing.T) {
		rm, _, starts := setup(t)
		rm.networkStart()

		rm.tickSchedules()

		if got := starts.Load(); got != 0 {
			t.Fatalf("오프라인인데 마운트를 %d번 시도함", got)
		}
	})

	Scenario(t, "GIVEN 끊겼던 네트워크가 돌아옴 WHEN 일정 확인 THEN 다시 마운트한다", func(t *testing.T) {
		rm, up, starts := setup(t)
		connected := whenPolled(rm, true, disconnectAfterFailures)
		up.Store(true)
		whenPolled(rm, connected, 1)

		rm.tickSchedules()

		if got := starts.Load(); got != 1 {
			t.Fatalf("재연결 뒤 마운트 시도 %d번, 기대값 1", got)
		}
	})

	Scenario(t, "GIVEN 확인이 한 번만 실패함(끊김 확정 전) WHEN 일정 확인 THEN 평소처럼 마운트한다 (경계 케이스)", func(t *testing.T) {
		rm, _, starts := setup(t)
		whenPolled(rm, true, 1)

		rm.tickSchedules()

		if got := starts.Load(); got != 1 {
			t.Fatalf("마운트 시도 %d번, 기대값 1", got)
		}
	})

	Scenario(t, "GIVEN 끊김 상태에서 일정 시간이 끝난 마운트가 떠 있음 WHEN 일정 확인 THEN 해제는 그대로 한다", func(t *testing.T) {
		m := engine.Mount{ID: "o", Remote: "gds", Schedules: []engine.Schedule{weekWindow(true)}}
		rm := newTestManager(t, m)
		up := &atomic.Bool{}
		givenProbe(rm, up)
		whenPolled(rm, true, disconnectAfterFailures)
		markRunning(rm, "o")

		rm.tickSchedules()

		deadline := time.Now().Add(5 * time.Second)
		for {
			rm.activeMu.Lock()
			stopped := rm.active["o"].stoppedByUs
			rm.activeMu.Unlock()
			if stopped {
				return
			}
			if time.Now().After(deadline) {
				t.Fatal("끊김 중에 일정 해제가 실행되지 않음")
			}
			time.Sleep(10 * time.Millisecond)
		}
	})
}

func TestStopWhileMountIsStarting(t *testing.T) {
	m := engine.Mount{ID: "a", Remote: "gds", Drive: "G:"}

	// givenStartingMount는 cmd.Start 직전에 멈춰 있는 마운트를 만든다.
	// release를 닫으면 start가 이어지고, mounted는 마운트 호출이 끝나면 닫힌다.
	givenStartingMount := func(t *testing.T, start func(*exec.Cmd) error) (rm *rcloneManager, release, mounted chan struct{}) {
		rm = newTestManager(t, m)
		givenFakeRclone(t, rm)
		entered := make(chan struct{})
		release, mounted = make(chan struct{}), make(chan struct{})
		rm.startCmd = func(cmd *exec.Cmd) error {
			close(entered)
			<-release
			return start(cmd)
		}
		go func() {
			defer close(mounted)
			rm.mountWithOrigin(m, false)
		}()
		<-entered
		return rm, release, mounted
	}
	whenStopping := func(rm *rcloneManager) <-chan struct{} {
		stopped := make(chan struct{})
		go func() {
			defer close(stopped)
			rm.stopMountAndWait("a")
		}()
		return stopped
	}
	thenStillWaiting := func(t *testing.T, stopped <-chan struct{}) {
		t.Helper()
		select {
		case <-stopped:
			t.Fatal("rclone이 아직 시작 중인데 해제가 끝남 — 해제 뒤에 떠서 남는다")
		case <-time.After(300 * time.Millisecond):
		}
	}
	thenReturns := func(t *testing.T, ch <-chan struct{}) {
		t.Helper()
		select {
		case <-ch:
		case <-time.After(15 * time.Second):
			t.Fatal("끝나지 않음")
		}
	}

	Scenario(t, "GIVEN rclone이 시작되는 중 WHEN 해제 요청 THEN 시작을 기다렸다가 그 프로세스를 끝낸 뒤 돌아온다 (#49 회귀 테스트)", func(t *testing.T) {
		var proc *exec.Cmd
		rm, release, mounted := givenStartingMount(t, func(cmd *exec.Cmd) error {
			proc = cmd
			return cmd.Start()
		})
		t.Cleanup(func() {
			if proc != nil && proc.Process != nil {
				_ = proc.Process.Kill()
			}
		})

		stopped := whenStopping(rm)
		thenStillWaiting(t, stopped)
		close(release)
		thenReturns(t, mounted)
		thenReturns(t, stopped)

		deadline := time.Now().Add(5 * time.Second)
		for rm.isRunning("a") {
			if time.Now().After(deadline) {
				t.Fatal("해제했는데 마운트가 active에 남음")
			}
			time.Sleep(10 * time.Millisecond)
		}
	})

	Scenario(t, "GIVEN rclone이 시작되는 중 WHEN 해제 요청 뒤 시작이 실패 THEN 해제도 끝난다 (부정 케이스)", func(t *testing.T) {
		rm, release, mounted := givenStartingMount(t, func(*exec.Cmd) error { return errors.New("test: start failed") })

		stopped := whenStopping(rm)
		thenStillWaiting(t, stopped)
		close(release)

		thenReturns(t, mounted)
		thenReturns(t, stopped)
		if rm.isRunning("a") {
			t.Fatal("시작에 실패한 마운트가 active에 남음")
		}
	})
}

func TestScheduleAtStartupAndDisconnectRace(t *testing.T) {
	scheduled := engine.Mount{ID: "s", Remote: "gds", Drive: "S:", Schedules: []engine.Schedule{weekWindow(false)}}

	setup := func(t *testing.T) (*rcloneManager, *atomic.Int32) {
		if !engine.IsWithinSchedule(scheduled.Schedules, time.Now()) {
			t.Skip("23:59 한 분 동안은 이 일정 밖이라 건너뜀")
		}
		rm := newTestManager(t, scheduled)
		givenFakeRclone(t, rm)
		return rm, countStarts(rm)
	}
	// whenStartedLikeMain은 main과 같은 순서로 두 모니터를 켠다. 첫 연결
	// 확인은 release를 닫을 때까지 끝나지 않고, online을 돌려준다.
	whenStartedLikeMain := func(rm *rcloneManager, online bool) (release chan struct{}) {
		release = make(chan struct{})
		rm.probe = func() bool {
			<-release
			return online
		}
		rm.startNetworkMonitor()
		rm.startScheduleMonitor()
		return release
	}
	thenNoStarts := func(t *testing.T, starts *atomic.Int32, when string) {
		t.Helper()
		time.Sleep(300 * time.Millisecond)
		if got := starts.Load(); got != 0 {
			t.Fatalf("%s 마운트를 %d번 시도함", when, got)
		}
	}

	Scenario(t, "GIVEN 오프라인으로 앱을 켜고 첫 연결 확인이 아직 안 끝남 WHEN 두 모니터가 시작됨 THEN 확인 전에도 뒤에도 일정 마운트를 하지 않는다 (#48 회귀 테스트)", func(t *testing.T) {
		rm, starts := setup(t)

		release := whenStartedLikeMain(rm, false)

		thenNoStarts(t, starts, "연결 확인 전에")
		close(release)
		thenNoStarts(t, starts, "오프라인 확인 뒤에")
	})

	Scenario(t, "GIVEN 온라인으로 앱을 켬 WHEN 첫 연결 확인이 끝남 THEN 1분을 기다리지 않고 일정 마운트를 한다", func(t *testing.T) {
		rm, starts := setup(t)

		release := whenStartedLikeMain(rm, true)
		close(release)

		deadline := time.Now().Add(5 * time.Second)
		for starts.Load() == 0 {
			if time.Now().After(deadline) {
				t.Fatal("일정 마운트를 시도하지 않음")
			}
			time.Sleep(10 * time.Millisecond)
		}
	})

	Scenario(t, "GIVEN 일정 확인이 온라인이라고 본 직후 끊김이 확정됨 WHEN 자동 마운트가 뒤늦게 예약하려 함 THEN 시작하지 않는다 (#48 회귀 테스트)", func(t *testing.T) {
		rm, starts := setup(t)
		up := &atomic.Bool{}
		givenProbe(rm, up)
		whenPolled(rm, true, disconnectAfterFailures)

		rm.mountWithOrigin(scheduled, true)

		if got := starts.Load(); got != 0 || rm.isRunning("s") {
			t.Fatalf("끊김 확정 뒤에 자동 마운트를 %d번 시도함", got)
		}
	})

	Scenario(t, "GIVEN 끊김이 확정됨 WHEN 사용자가 직접 마운트 THEN 시도한다 (부정 케이스)", func(t *testing.T) {
		rm, starts := setup(t)
		up := &atomic.Bool{}
		givenProbe(rm, up)
		whenPolled(rm, true, disconnectAfterFailures)

		rm.mountWithOrigin(scheduled, false)

		if got := starts.Load(); got != 1 {
			t.Fatalf("직접 마운트 시도 %d번, 기대값 1", got)
		}
	})
}

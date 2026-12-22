package main

import (
	"testing"

	"github.com/Murianwind/rclone-manager-go/internal/engine"
)

func TestNextLinkState(t *testing.T) {
	Scenario(t, "GIVEN 연결된 상태 WHEN 확인이 한 번 실패 THEN 아직 끊김으로 보지 않는다 (#28 회귀 테스트)", func(t *testing.T) {
		if connected, _ := nextLinkState(true, 0, false); !connected {
			t.Fatal("한 번 실패로 끊김 처리됨")
		}
	})

	Scenario(t, "GIVEN 연결된 상태 WHEN 연속 3번 실패 THEN 끊김으로 본다", func(t *testing.T) {
		connected, failures := true, 0
		for i := 0; i < disconnectAfterFailures; i++ {
			connected, failures = nextLinkState(connected, failures, false)
		}
		if connected {
			t.Fatalf("%d번 연속 실패했는데 연결로 남음", disconnectAfterFailures)
		}
	})

	Scenario(t, "GIVEN 두 번 실패한 뒤 WHEN 한 번 성공 THEN 실패 횟수가 처음부터 다시 센다", func(t *testing.T) {
		connected, failures := nextLinkState(true, 2, true)
		if !connected || failures != 0 {
			t.Fatalf("connected=%v failures=%d", connected, failures)
		}
	})

	Scenario(t, "GIVEN 끊긴 상태 WHEN 확인 실패 THEN 계속 끊김이다 (부정 케이스)", func(t *testing.T) {
		if connected, _ := nextLinkState(false, 0, false); connected {
			t.Fatal("끊긴 상태가 실패로 연결이 됨")
		}
	})
}

func TestNetworkTickNeedsRepeatedFailures(t *testing.T) {
	Scenario(t, "GIVEN 마운트가 켜져 있고 연결된 상태 WHEN 확인이 한 번만 실패 THEN 마운트를 해제하지 않는다 (#28 회귀 테스트)", func(t *testing.T) {
		rm := newTestManager(t, engine.Mount{ID: "a", Remote: "gds"})
		rm.probe = func() bool { return false }
		markRunning(rm, "a")

		connected := rm.networkTick(true)

		if !connected || !rm.isRunning("a") {
			t.Fatalf("한 번 실패로 해제함 (connected=%v)", connected)
		}
	})

	Scenario(t, "GIVEN 마운트가 켜져 있음 WHEN 확인이 연속 3번 실패 THEN 끊김으로 보고 재연결 목록에 남긴다", func(t *testing.T) {
		rm := newTestManager(t, engine.Mount{ID: "a", Remote: "gds"})
		rm.probe = func() bool { return false }
		markRunning(rm, "a")

		connected := true
		for i := 0; i < disconnectAfterFailures; i++ {
			connected = rm.networkTick(connected)
		}

		if connected || !rm.reconnect.snapshot()["a"] {
			t.Fatalf("connected=%v reconnect=%v", connected, rm.reconnect.snapshot())
		}
	})
}

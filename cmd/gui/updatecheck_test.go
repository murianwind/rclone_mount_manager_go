package main

import (
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"fyne.io/fyne/v2/dialog"
	fynetest "fyne.io/fyne/v2/test"

	"github.com/Murianwind/rclone-manager-go/internal/engine"
)

func TestBeginCheck(t *testing.T) {
	Scenario(t, "GIVEN 조용한 확인이 진행 중 WHEN 또 조용한 확인을 시작 THEN 시작하지 않는다 (#33: 확인창 중복 방지)", func(t *testing.T) {
		var busy, updating atomic.Bool
		end, ok := beginCheck(&busy, &updating, false)
		if !ok {
			t.Fatal("첫 확인은 시작돼야 함")
		}
		if _, ok := beginCheck(&busy, &updating, false); ok {
			t.Fatal("진행 중인데 두 번째 확인이 시작됨")
		}
		end()
		if _, ok := beginCheck(&busy, &updating, false); !ok {
			t.Fatal("끝난 뒤에는 다시 시작돼야 함")
		}
	})

	Scenario(t, "GIVEN 조용한 확인이 진행 중 WHEN 사용자가 버전 표시를 눌러 확인 THEN 수동 확인은 그대로 진행한다 (부정 케이스)", func(t *testing.T) {
		var busy, updating atomic.Bool
		busy.Store(true)
		updating.Store(true)
		if _, ok := beginCheck(&busy, &updating, true); !ok {
			t.Fatal("수동 확인이 막힘")
		}
		if !busy.Load() {
			t.Fatal("수동 확인이 진행 중 표시를 지움")
		}
	})
}

func TestBeginCheckDuringUpdate(t *testing.T) {
	Scenario(t, "GIVEN 업데이트를 받는 중 WHEN 창이 트레이에서 돌아와 조용한 확인 THEN 같은 업데이트를 다시 권하지 않도록 확인하지 않는다", func(t *testing.T) {
		var busy, updating atomic.Bool
		updating.Store(true)
		if _, ok := beginCheck(&busy, &updating, false); ok {
			t.Fatal("업데이트 중인데 조용한 확인이 시작됨")
		}
	})
}

func newWindowTestManager(t *testing.T) *rcloneManager {
	t.Helper()
	app := fynetest.NewApp()
	dir := t.TempDir()
	rm := newRcloneManager(dir, engine.RotatingLog{Path: filepath.Join(dir, "x.log"), MaxLines: 20}, app.NewWindow("test"))
	rm.build()
	// 테스트가 네트워크로 나가지 않게 확인 자체를 바꿔 둔다.
	rm.quietChecks = func() {}
	return rm
}

func TestWindowShownFromTray(t *testing.T) {
	Scenario(t, "GIVEN 창이 트레이로 들어감 WHEN 트레이에서 창을 엶 THEN 한 번만 '트레이에서 돌아옴'으로 본다 (#33)", func(t *testing.T) {
		rm := newWindowTestManager(t)
		rm.markWindowHidden()

		rm.showFromTray()

		if rm.windowHidden.Load() {
			t.Fatal("돌아온 뒤에도 숨김 상태로 남음 — 창이 열린 채 트레이를 누를 때마다 확인하게 됨")
		}
	})

	Scenario(t, "GIVEN 숨김 상태 WHEN 트레이에서 열기 THEN 확인을 1번 하고, 이미 열린 창에서 트레이를 다시 누르면 0번이다", func(t *testing.T) {
		rm := newWindowTestManager(t)
		checks := 0
		rm.quietChecks = func() { checks++ }
		rm.markWindowHidden()

		rm.showFromTray()
		rm.showFromTray()

		if checks != 1 {
			t.Fatalf("확인 횟수 = %d, 기대값 1", checks)
		}
	})

	Scenario(t, "GIVEN 앱이 띄운 알림 때문에 창이 나타남 WHEN 창이 활성화 THEN 트레이에서 돌아온 것으로 보지 않는다 (부정 케이스)", func(t *testing.T) {
		rm := newWindowTestManager(t)
		rm.markWindowHidden()

		rm.revealWindow()

		if rm.windowHidden.Load() {
			t.Fatal("revealWindow 뒤에도 숨김 상태라 곧바로 확인이 또 돎")
		}
	})

	Scenario(t, "GIVEN 창 닫기(X) WHEN 닫기 처리 THEN 창을 숨기고 트레이로 들어간 것으로 기록한다", func(t *testing.T) {
		rm := newWindowTestManager(t)

		rm.hideToTray() // 닫기(X) 가로채기가 부르는 처리

		if !rm.windowHidden.Load() {
			t.Fatal("창을 닫아 트레이로 보냈는데 숨김으로 기록되지 않음")
		}
	})
}

func TestUpdateOffers(t *testing.T) {
	Scenario(t, "GIVEN 업데이트 알림이 열린 채 30분이 넘음 WHEN 다시 확인해 알림을 띄우려 함 THEN 두 번째 알림은 막힌다", func(t *testing.T) {
		var g keyedGate // offerGate와 같은, 만료 없는 게이트
		start := time.Now()
		if !g.tryAcquireAt(appUpdateOfferKey, start) {
			t.Fatal("첫 알림이 막힘")
		}
		if g.tryAcquireAt(appUpdateOfferKey, start.Add(dialogGateMaxHold+time.Hour)) {
			t.Fatal("만료 시간이 지나자 같은 알림이 또 열림")
		}
	})

	Scenario(t, "GIVEN 조용한 확인이 진행 중에 사용자가 업데이트를 시작함 WHEN 늦게 끝난 확인이 새 버전을 찾음 THEN 알림을 띄우지 않는다", func(t *testing.T) {
		var updating atomic.Bool
		updating.Store(true)
		if shouldOffer(false, &updating) {
			t.Fatal("업데이트 중인데 조용한 확인이 알림을 띄움")
		}
		if !shouldOffer(true, &updating) {
			t.Fatal("수동 확인은 결과를 보여 줘야 함")
		}
	})

	Scenario(t, "GIVEN 새 관리자 WHEN 업데이트 알림 게이트를 봄 THEN 만료 없는 게이트다", func(t *testing.T) {
		rm := newRcloneManager(t.TempDir(), engine.RotatingLog{}, nil)
		if rm.offerGate.maxHold != 0 {
			t.Fatalf("offerGate.maxHold = %v", rm.offerGate.maxHold)
		}
	})
}

func TestShowOfferUsesOfferGate(t *testing.T) {
	Scenario(t, "GIVEN 업데이트 알림 키를 이미 잡고 있음 WHEN showOffer THEN 새 알림을 만들지 않는다", func(t *testing.T) {
		rm := newWindowTestManager(t)
		rm.offerGate.tryAcquire(appUpdateOfferKey)
		built := 0

		rm.showOffer(appUpdateOfferKey, func() dialog.Dialog { built++; return dialog.NewInformation("t", "m", rm.win) })

		if built != 0 {
			t.Fatal("이미 열린 알림이 있는데 또 만듦")
		}
	})

	Scenario(t, "GIVEN showOffer로 띄운 알림 WHEN 닫은 뒤 같은 키로 다시 호출 THEN 새 알림이 뜬다", func(t *testing.T) {
		rm := newWindowTestManager(t)
		var shown dialog.Dialog
		built := 0
		build := func() dialog.Dialog {
			built++
			shown = dialog.NewInformation("t", "m", rm.win)
			return shown
		}
		rm.showOffer(appUpdateOfferKey, build)

		shown.Hide()
		rm.showOffer(appUpdateOfferKey, build)

		if built != 2 {
			t.Fatalf("닫은 뒤 다시 띄우지 못함 (만든 횟수 %d)", built)
		}
	})
}

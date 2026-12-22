package main

import (
	"path/filepath"
	"sync/atomic"
	"testing"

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
	// 테스트가 네트워크로 나가지 않게 두 확인을 진행 중으로 막아 둔다.
	rm.appCheckBusy.Store(true)
	rm.rcloneCheckBusy.Store(true)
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

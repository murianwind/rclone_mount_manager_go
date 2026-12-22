package main

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/Murianwind/rclone-manager-go/internal/engine"
)

// TestCfgConcurrentAccess is a direct regression test for a real, confirmed
// data race: rm.cfg.Mounts used to be read directly (no lock) by the
// network-monitor goroutine (autoMountAll) and the rclone-update-check
// goroutine (activeMountsSnapshot), while UI actions (add/edit/delete/
// reorder a mount) mutated the same slice on the Fyne main thread with no
// synchronization at all. This simulates exactly that: one goroutine
// repeatedly reading via cfgSnapshot() while another repeatedly mutates
// via withCfg() — run with -race, this must report nothing.
func TestCfgConcurrentAccess(t *testing.T) {
	Scenario(t, "GIVEN 한 고루틴은 계속 cfgSnapshot()으로 읽고 다른 고루틴은 계속 withCfg()로 mounts를 수정함 WHEN 동시에 오래 실행 THEN -race 기준으로 데이터 레이스가 없다 (회귀 테스트)", func(t *testing.T) {
		rm := &rcloneManager{}
		rm.cfg.Mounts = []engine.Mount{{ID: "seed", Remote: "gds", RemotePath: "x"}}

		const iterations = 2000
		var wg sync.WaitGroup
		wg.Add(2)

		// 네트워크 감시/업데이트 확인 고루틴을 흉내내는 쪽 — 계속 읽기만 한다.
		go func() {
			defer wg.Done()
			for i := 0; i < iterations; i++ {
				snap := rm.cfgSnapshot()
				_ = len(snap.Mounts) // 슬라이스를 실제로 훑어봐야 레이스가 드러남
				for _, m := range snap.Mounts {
					_ = m.ID
				}
			}
		}()

		// UI 액션(추가/삭제/편집)을 흉내내는 쪽 — 계속 mounts를 바꾼다.
		go func() {
			defer wg.Done()
			for i := 0; i < iterations; i++ {
				rm.withCfg(func(cfg *engine.Config) {
					cfg.Mounts = append(cfg.Mounts, engine.Mount{ID: "x"})
					if len(cfg.Mounts) > 5 {
						cfg.Mounts = cfg.Mounts[:1]
					}
				})
			}
		}()

		wg.Wait()
	})
}

func TestPersistKeepsUnreadableOriginal(t *testing.T) {
	Scenario(t, "GIVEN 시작할 때 읽지 못한 mounts.json이 아직 잠겨 있음 WHEN 설정 저장 THEN 원본을 덮어쓰지 않는다 (#21 회귀 테스트)", func(t *testing.T) {
		rm := newTestManager(t)
		cfgPath := filepath.Join(rm.appDir, "mounts.json")
		_ = os.Mkdir(cfgPath, 0o755) // 읽을 수 없는 상태를 재현
		rm.cfgUnreadable.Store(true)

		rm.persist()

		if info, err := os.Stat(cfgPath); err != nil || !info.IsDir() {
			t.Fatal("읽을 수 없는 원본 자리에 저장함")
		}
		if !rm.cfgUnreadable.Load() {
			t.Fatal("보존하지 못했는데 저장 막기가 풀림")
		}
	})

	Scenario(t, "GIVEN 원본을 아직 보존할 수 없음 WHEN 마운트를 지우고 저장 THEN 저장은 보류돼도 표와 트레이는 다시 그린다", func(t *testing.T) {
		rm := newTestManager(t, engine.Mount{ID: "a", Remote: "gds"})
		_ = os.Mkdir(filepath.Join(rm.appDir, "mounts.json"), 0o755)
		rm.cfgUnreadable.Store(true)
		refreshed := 0
		rm.onViewsRefreshed = func() { refreshed++ }
		rm.withCfg(func(cfg *engine.Config) { cfg.Mounts = nil })

		rm.persist()

		if refreshed != 1 {
			t.Fatalf("저장을 보류하면서 화면을 갱신하지 않음 (%d회)", refreshed)
		}
	})

	Scenario(t, "GIVEN 읽지 못했던 원본을 이제 읽을 수 있음 WHEN 설정 저장 THEN 원본을 따로 남긴 뒤 저장한다 (#21 회귀 테스트)", func(t *testing.T) {
		rm := newTestManager(t, engine.Mount{ID: "new", Remote: "gds"})
		cfgPath := filepath.Join(rm.appDir, "mounts.json")
		_ = os.WriteFile(cfgPath, []byte(`{"mounts":[{"id":"orig"}]}`), 0o644)
		rm.cfgUnreadable.Store(true)

		rm.persist()
		rm.persist() // 두 번째 저장이 .bak까지 바꿔도 원본 복사본은 남아야 함

		kept, _ := filepath.Glob(filepath.Join(rm.appDir, "mounts.json.unreadable-*"))
		if len(kept) != 1 {
			t.Fatalf("원본 복사본이 %d개", len(kept))
		}
		if data, _ := os.ReadFile(kept[0]); !strings.Contains(string(data), `"orig"`) {
			t.Errorf("복사본에 원본이 없음: %s", data)
		}
		if data, _ := os.ReadFile(cfgPath); !strings.Contains(string(data), `"new"`) {
			t.Errorf("현재 설정이 저장되지 않음: %s", data)
		}
	})
}

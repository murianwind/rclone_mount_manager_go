package main

import (
	"testing"

	"fyne.io/fyne/v2/container"

	"github.com/Murianwind/rclone-manager-go/internal/engine"
)

func mountByID(rm *rcloneManager, id string) (engine.Mount, bool) {
	for _, m := range rm.cfgSnapshot().Mounts {
		if m.ID == id {
			return m, true
		}
	}
	return engine.Mount{}, false
}

func TestReusedAutoCheckCell(t *testing.T) {
	a := engine.Mount{ID: "a", Remote: "gds", AutoMount: false}
	b := engine.Mount{ID: "b", Remote: "nas", AutoMount: true}

	Scenario(t, "GIVEN a 행을 그렸던 '자동' 셀 WHEN 같은 셀을 재사용해 자동이 켜진 b 행을 그림 THEN a의 설정은 바뀌지 않는다 (#14 회귀 테스트)", func(t *testing.T) {
		rm := newTestManager(t, a, b)
		cell := container.NewStack()
		rm.updateMountRowCell(colAuto, cell, a, false)

		rm.updateMountRowCell(colAuto, cell, b, false)

		got, _ := mountByID(rm, "a")
		if got.AutoMount {
			t.Fatalf("b 행을 그렸을 뿐인데 a의 자동 설정이 켜짐")
		}
	})

	Scenario(t, "GIVEN 재사용된 셀에 b가 그려짐 WHEN 사용자가 체크박스를 끔 THEN b만 바뀐다", func(t *testing.T) {
		rm := newTestManager(t, a, b)
		cell := container.NewStack()
		rm.updateMountRowCell(colAuto, cell, a, false)
		rm.updateMountRowCell(colAuto, cell, b, false)

		rm.cellCheck(cell).SetChecked(false)

		gotA, _ := mountByID(rm, "a")
		gotB, _ := mountByID(rm, "b")
		if gotA.AutoMount || gotB.AutoMount {
			t.Fatalf("b만 꺼져야 함: a=%v b=%v", gotA.AutoMount, gotB.AutoMount)
		}
	})

	Scenario(t, "GIVEN 방금 삭제한 마운트의 체크박스 핸들러 WHEN 체크가 바뀜 THEN 삭제한 마운트를 목록에 다시 넣지 않는다 (경계 케이스)", func(t *testing.T) {
		rm := newTestManager(t, a, b)
		cell := container.NewStack()
		rm.updateMountRowCell(colAuto, cell, a, false)
		rm.withCfg(func(cfg *engine.Config) { cfg.Mounts = []engine.Mount{b} })

		rm.cellCheck(cell).SetChecked(true)

		if _, found := mountByID(rm, "a"); found {
			t.Fatalf("삭제한 마운트 a가 다시 추가됨")
		}
	})
}

package main

import (
	"errors"
	"strings"
	"testing"

	"github.com/Murianwind/rclone-manager-go/internal/engine"
)

func TestFindAsset(t *testing.T) {
	assets := []engine.ReleaseAsset{
		{Name: "checksums.txt", DownloadURL: "https://example.com/checksums.txt"},
		{Name: "RcloneManager.zip", DownloadURL: "https://example.com/RcloneManager.zip"},
	}

	Scenario(t, "GIVEN 릴리스 자산 목록에 원하는 이름이 있음 WHEN 자산 검색 THEN 그 자산(이름과 다운로드 URL)을 반환한다", func(t *testing.T) {
		got, ok := findAsset(assets, "RcloneManager.zip")
		if !ok || got != assets[1] {
			t.Errorf("got %+v, %v — RcloneManager.zip 자산이어야 함", got, ok)
		}
	})

	// 부정 케이스: 릴리스가 발행됐지만 원하는 자산 이름이 없는 상황
	// (예: 빌드 워크플로가 다른 이름으로 올린 경우).
	Scenario(t, "GIVEN 원하는 이름의 자산이 목록에 없음 WHEN 자산 검색 THEN 찾지 못했다고 반환한다 (부정 케이스)", func(t *testing.T) {
		if got, ok := findAsset(assets, "does-not-exist.zip"); ok {
			t.Errorf("got %+v, 찾는 자산이 없으면 ok=false여야 함", got)
		}
	})

	Scenario(t, "GIVEN 자산 목록 자체가 nil임(릴리스에 자산이 아예 없음) WHEN 자산 검색 THEN 찾지 못했다고 반환한다 (부정 케이스)", func(t *testing.T) {
		if got, ok := findAsset(nil, "RcloneManager.zip"); ok {
			t.Errorf("got %+v, 자산이 없으면 ok=false여야 함", got)
		}
	})
}

func TestPickUpdateAssets(t *testing.T) {
	zipAsset := engine.ReleaseAsset{Name: updateAssetName, DownloadURL: "https://example.com/RcloneManager.zip"}
	sumsAsset := engine.ReleaseAsset{Name: engine.SHA256SumsAssetName, DownloadURL: "https://example.com/SHA256SUMS"}

	Scenario(t, "GIVEN 릴리스에 업데이트 zip과 SHA256SUMS가 모두 있음 WHEN 업데이트 자산 고르기 THEN 둘 다 돌려주고 빠진 것이 없다", func(t *testing.T) {
		zip, sums, missing := pickUpdateAssets([]engine.ReleaseAsset{sumsAsset, zipAsset})
		if zip != zipAsset || sums != sumsAsset || missing != "" {
			t.Errorf("got %+v, %+v, missing=%q", zip, sums, missing)
		}
	})

	Scenario(t, "GIVEN 릴리스에 SHA256SUMS가 없음 WHEN 업데이트 자산 고르기 THEN 빠진 파일로 SHA256SUMS를 알려준다 (부정 케이스)", func(t *testing.T) {
		if _, _, missing := pickUpdateAssets([]engine.ReleaseAsset{zipAsset}); missing != engine.SHA256SumsAssetName {
			t.Errorf("missing = %q, 기대값 %q", missing, engine.SHA256SumsAssetName)
		}
	})

	Scenario(t, "GIVEN 릴리스에 업데이트 zip이 없음 WHEN 업데이트 자산 고르기 THEN 빠진 파일로 zip 이름을 알려준다 (부정 케이스)", func(t *testing.T) {
		if _, _, missing := pickUpdateAssets([]engine.ReleaseAsset{sumsAsset}); missing != updateAssetName {
			t.Errorf("missing = %q, 기대값 %q", missing, updateAssetName)
		}
	})
}

func TestMissingAssetMessage(t *testing.T) {
	Scenario(t, "GIVEN SHA256SUMS가 빠짐 WHEN 안내 문구 구성 THEN 체크섬 파일이 없어 업데이트하지 않는다고 알린다", func(t *testing.T) {
		msg := missingAssetMessage("1.2.0", engine.SHA256SumsAssetName)
		for _, want := range []string{"1.2.0", engine.SHA256SumsAssetName, "체크섬"} {
			if !strings.Contains(msg, want) {
				t.Errorf("%q 가 포함돼야 함: %q", want, msg)
			}
		}
	})

	Scenario(t, "GIVEN 업데이트 zip이 빠짐 WHEN 안내 문구 구성 THEN 다운로드 파일을 찾지 못했다고 알린다", func(t *testing.T) {
		msg := missingAssetMessage("1.2.0", updateAssetName)
		for _, want := range []string{"1.2.0", updateAssetName, "다운로드 파일"} {
			if !strings.Contains(msg, want) {
				t.Errorf("%q 가 포함돼야 함: %q", want, msg)
			}
		}
	})
}

func TestFormatUpdateConfirmMessage(t *testing.T) {
	Scenario(t, "GIVEN 릴리스 본문이 있음 WHEN 메시지 구성 THEN 그 내용이 포함된다", func(t *testing.T) {
		msg := formatUpdateConfirmMessage("1.2.0", "- 뭔가 고쳤습니다")
		if !strings.Contains(msg, "1.2.0") {
			t.Errorf("버전이 포함돼야 하는데 없음: %q", msg)
		}
		if !strings.Contains(msg, "뭔가 고쳤습니다") {
			t.Errorf("릴리스 본문이 포함돼야 하는데 없음: %q", msg)
		}
	})

	// 부정 케이스: 릴리스 본문이 비어있는 경우(과거 릴리스 등) — 버전
	// 안내만 나오고 깨지면 안 된다.
	Scenario(t, "GIVEN 릴리스 본문이 비어있음 WHEN 메시지 구성 THEN 버전 안내만 나온다 (부정 케이스)", func(t *testing.T) {
		msg := formatUpdateConfirmMessage("1.2.0", "")
		if !strings.Contains(msg, "1.2.0") {
			t.Errorf("버전이 포함돼야 하는데 없음: %q", msg)
		}
		if strings.Count(msg, "\n\n") > 1 {
			t.Errorf("본문이 없는데 빈 문단이 남아있는 것으로 보임: %q", msg)
		}
	})

	// 경계 케이스: 다이얼로그가 이제 스크롤되므로, 아주 긴 본문도 잘리지
	// 않고 그대로 다 포함돼야 한다.
	Scenario(t, "GIVEN 릴리스 본문이 매우 긺 WHEN 메시지 구성 THEN 잘리지 않고 전부 포함된다 (경계 케이스 — 다이얼로그가 스크롤되므로)", func(t *testing.T) {
		longBody := strings.Repeat("가", 2000)
		msg := formatUpdateConfirmMessage("1.2.0", longBody)
		if !strings.Contains(msg, longBody) {
			t.Errorf("긴 본문이 잘린 것으로 보임 (메시지 길이 %d, 본문 길이 %d)", len(msg), len(longBody))
		}
	})
}

// fakeUpdateSteps는 applyDownloadedUpdate가 부르는 단계를 순서대로
// 기록한다.
type fakeUpdateSteps struct {
	calls     []string
	swapErr   error
	launchErr error
	mounts    []engine.Mount
}

func (f *fakeUpdateSteps) steps() updateSteps {
	return updateSteps{
		swap: func() error { f.calls = append(f.calls, "swap"); return f.swapErr },
		hold: func() func() {
			f.calls = append(f.calls, "hold")
			return func() { f.calls = append(f.calls, "release") }
		},
		active:  func() []engine.Mount { f.calls = append(f.calls, "active"); return f.mounts },
		unmount: func() { f.calls = append(f.calls, "unmount") },
		launch:  func() error { f.calls = append(f.calls, "launch"); return f.launchErr },
		remount: func(m engine.Mount) { f.calls = append(f.calls, "remount:"+m.ID) },
	}
}

func TestApplyDownloadedUpdate(t *testing.T) {
	mounts := []engine.Mount{{ID: "a"}, {ID: "b"}}

	Scenario(t, "GIVEN 마운트 2개가 켜져 있음 WHEN 업데이트 적용 성공 THEN exe 교체, 마운트 해제, 새 exe 실행 순서로 진행하고 다시 마운트하지 않는다", func(t *testing.T) {
		f := &fakeUpdateSteps{mounts: mounts}
		if err := applyDownloadedUpdate(f.steps()); err != nil {
			t.Fatalf("예상치 못한 오류: %v", err)
		}
		thenCalls(t, f.calls, "swap", "hold", "active", "unmount", "launch")
	})

	Scenario(t, "GIVEN 켜진 마운트가 없음 WHEN 업데이트 적용 THEN 마운트 해제 없이 교체하고 실행한다", func(t *testing.T) {
		f := &fakeUpdateSteps{}
		if err := applyDownloadedUpdate(f.steps()); err != nil {
			t.Fatalf("예상치 못한 오류: %v", err)
		}
		thenCalls(t, f.calls, "swap", "hold", "active", "launch")
	})

	// 이슈 #4: 교체가 실패하면 마운트를 건드리지 않아야 한다.
	Scenario(t, "GIVEN exe 교체가 실패함 WHEN 업데이트 적용 THEN 오류를 돌려주고 마운트는 해제하지 않는다 (부정 케이스)", func(t *testing.T) {
		f := &fakeUpdateSteps{mounts: mounts, swapErr: errors.New("swap failed")}
		if err := applyDownloadedUpdate(f.steps()); err == nil {
			t.Fatalf("교체가 실패하면 오류가 나야 함")
		}
		thenCalls(t, f.calls, "swap")
	})

	// 이슈 #4: 새 exe가 실행되지 않으면 해제했던 마운트를 다시 연결한다.
	Scenario(t, "GIVEN 새 exe 실행이 실패함 WHEN 업데이트 적용 THEN 오류를 돌려주고 해제했던 마운트를 모두 다시 연결한다 (부정 케이스)", func(t *testing.T) {
		f := &fakeUpdateSteps{mounts: mounts, launchErr: errors.New("launch failed")}
		if err := applyDownloadedUpdate(f.steps()); !errors.Is(err, f.launchErr) {
			t.Fatalf("실행 오류를 그대로 돌려줘야 함, got %v", err)
		}
		thenCalls(t, f.calls, "swap", "hold", "active", "unmount", "launch", "release", "remount:a", "remount:b")
	})
}

func thenCalls(t *testing.T, got []string, want ...string) {
	t.Helper()
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("호출 순서 = %v, 기대값 %v", got, want)
	}
}

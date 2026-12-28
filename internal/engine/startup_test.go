package engine

import (
	"errors"
	"strings"
	"testing"
)

// ── 키워드 ──

// withStartupFns는 CheckAndFixStartup이 내부적으로 호출하는 함수들을
// 테스트용으로 바꿔치기한다 — 실제 레지스트리 없이도 분기 로직을
// 검증하기 위한 키워드 주도 테스트의 "테스트 대역(더블)" 역할.
func withStartupFns(t *testing.T, pathFn func() string, setFn func(bool) error, exeFn func() (string, error)) {
	t.Helper()
	origPath, origSet, origExe := startupPathFn, setStartupFn, currentExePathFn
	startupPathFn, setStartupFn, currentExePathFn = pathFn, setFn, exeFn
	t.Cleanup(func() {
		startupPathFn, setStartupFn, currentExePathFn = origPath, origSet, origExe
	})
}

func TestGetCurrentExePath(t *testing.T) {
	Scenario(t, "GIVEN 현재 실행 파일 경로 WHEN 조회 THEN 레지스트리 Run 키 형식에 맞게 큰따옴표로 감싼 값을 반환한다", func(t *testing.T) {
		path, err := GetCurrentExePath()
		thenNoError(t, err)
		if !strings.HasPrefix(path, `"`) || !strings.HasSuffix(path, `"`) {
			t.Errorf("따옴표로 감싼 경로를 기대했는데 %q", path)
		}
	})
}

func TestCheckAndFixStartup(t *testing.T) {
	Scenario(t, "GIVEN 시작프로그램에 등록된 적이 없음 WHEN 확인·수정 시도 THEN 아무것도 하지 않는다", func(t *testing.T) {
		withStartupFns(t,
			func() string { return "" },
			func(bool) error { return nil },
			func() (string, error) { return "current", nil },
		)
		changed, err := CheckAndFixStartup()
		thenNoError(t, err)
		if changed {
			t.Errorf("등록된 적이 없으면 변경이 없어야 함")
		}
	})

	Scenario(t, "GIVEN 등록된 경로가 현재 실행 파일 경로와 일치함 WHEN 확인·수정 시도 THEN 재등록하지 않는다", func(t *testing.T) {
		withStartupFns(t,
			func() string { return "samepath" },
			func(bool) error { t.Fatalf("경로가 일치하면 SetStartup이 호출되면 안 됨"); return nil },
			func() (string, error) { return "samepath", nil },
		)
		changed, err := CheckAndFixStartup()
		thenNoError(t, err)
		if changed {
			t.Errorf("경로가 이미 일치하면 변경이 없어야 함")
		}
	})

	Scenario(t, "GIVEN 등록된 경로가 현재 실행 파일 경로와 다름(exe 이동/업데이트됨) WHEN 확인·수정 시도 THEN 새 경로로 재등록한다", func(t *testing.T) {
		var setCalledWith *bool
		withStartupFns(t,
			func() string { return "old" },
			func(enable bool) error { setCalledWith = &enable; return nil },
			func() (string, error) { return "new", nil },
		)
		changed, err := CheckAndFixStartup()
		thenNoError(t, err)
		if !changed {
			t.Errorf("경로가 다르면 재등록(변경)이 일어나야 함")
		}
		if setCalledWith == nil || *setCalledWith != true {
			t.Errorf("SetStartup(true)로 호출됐어야 함")
		}
	})

	// 부정 케이스: 레지스트리 쓰기 자체가 실패하는 상황(권한 문제 등).
	Scenario(t, "GIVEN 재등록이 필요한데 SetStartup 자체가 실패함 WHEN 확인·수정 시도 THEN 그 오류가 그대로 호출자에게 전달된다 (부정 케이스)", func(t *testing.T) {
		wantErr := errors.New("boom")
		withStartupFns(t,
			func() string { return "old" },
			func(bool) error { return wantErr },
			func() (string, error) { return "new", nil },
		)
		_, err := CheckAndFixStartup()
		if !errors.Is(err, wantErr) {
			t.Errorf("내부 오류가 그대로 전파돼야 하는데 %v", err)
		}
	})
}

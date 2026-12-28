//go:build windows

package engine

import (
	"testing"

	"golang.org/x/sys/windows/registry"
)

// ── 키워드 ──

// preserveRunValue는 테스트가 바꾸는 Run 키 값을 끝난 뒤 원래대로 돌려놓는다.
// 개발자 PC에서 돌려도 시작프로그램 등록이 그대로 남는다.
func preserveRunValue(t *testing.T) {
	t.Helper()
	// 새로 만든 계정(CI 러너)에는 Run 키가 아직 없을 수 있어, 없으면 만든다.
	key, _, err := registry.CreateKey(registry.CURRENT_USER, runKeyPath, registry.QUERY_VALUE|registry.SET_VALUE)
	thenNoError(t, err)
	original, _, readErr := key.GetStringValue(startupValueName)
	t.Cleanup(func() {
		defer key.Close()
		if readErr != nil {
			_ = key.DeleteValue(startupValueName)
			return
		}
		if err := key.SetStringValue(startupValueName, original); err != nil {
			t.Errorf("원래 시작프로그램 값을 되돌리지 못함: %v", err)
		}
	})
}

func TestStartupRegistry_Windows(t *testing.T) {
	preserveRunValue(t)

	Scenario(t, "GIVEN Windows WHEN 시작프로그램에 등록 THEN 따옴표로 감싼 현재 실행 파일 경로가 Run 키에 남는다", func(t *testing.T) {
		thenNoError(t, SetStartup(true))

		want, err := GetCurrentExePath()
		thenNoError(t, err)
		if !IsStartupEnabled() || GetStartupPath() != want {
			t.Errorf("enabled=%v path=%q, 기대값 %q", IsStartupEnabled(), GetStartupPath(), want)
		}
	})

	Scenario(t, "GIVEN 등록된 상태 WHEN 해제를 두 번 THEN 값이 없어지고 두 번째도 오류가 아니다", func(t *testing.T) {
		thenNoError(t, SetStartup(true))

		thenNoError(t, SetStartup(false))
		thenNoError(t, SetStartup(false))

		if IsStartupEnabled() || GetStartupPath() != "" {
			t.Errorf("해제 뒤에도 남아 있음: %q", GetStartupPath())
		}
	})
}

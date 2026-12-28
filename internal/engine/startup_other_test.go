//go:build !windows

package engine

import "testing"

// 이 CI의 Linux 러너에서는 빌드 태그로 선택되는 구현이 !windows
// 스텁(startup_other.go)이다 — Python 테스트가 rclone_manager.winreg를
// None으로 패치해서 검증하던 것과 같은 역할이다. 실제 Windows 빌드에서는
// startup_windows.go가 대신 컴파일되어 진짜 레지스트리 경로를 탄다.

// ── 키워드 ──

func whenCheckingStartupEnabled() bool { return IsStartupEnabled() }

func whenReadingStartupPath() string { return GetStartupPath() }

func whenSettingStartup(enable bool) error { return SetStartup(enable) }

func TestStartupRegistry_NoRegistryOnThisPlatform(t *testing.T) {
	// 부정 케이스 3종: 이 플랫폼엔 진짜 레지스트리가 없으므로 셋 다
	// "안전하게 실패"해야 한다 — panic도, 거짓 성공도 없어야 함.
	Scenario(t, "GIVEN 이 플랫폼엔 Windows 레지스트리가 없음 WHEN 등록 여부 확인 THEN false를 반환한다", func(t *testing.T) {
		if whenCheckingStartupEnabled() {
			t.Errorf("실제 Windows 레지스트리가 없으니 false여야 함")
		}
	})

	Scenario(t, "GIVEN 이 플랫폼엔 Windows 레지스트리가 없음 WHEN 등록된 경로 조회 THEN 빈 문자열을 반환한다", func(t *testing.T) {
		if got := whenReadingStartupPath(); got != "" {
			t.Errorf("GetStartupPath() = %q, 기대값 \"\"", got)
		}
	})

	Scenario(t, "GIVEN 이 플랫폼엔 Windows 레지스트리가 없음 WHEN 시작프로그램 등록 시도 THEN 오류를 반환한다", func(t *testing.T) {
		if err := whenSettingStartup(true); err == nil {
			t.Errorf("실제 레지스트리가 없으니 오류가 나야 함")
		}
	})
}

package engine

import "testing"

// ── keywords ──
// Small, named steps so each scenario reads as a script rather than raw
// assertions — the "키워드 주도" half of the convention. These are
// intentionally trivial; the value is in the vocabulary, not the logic.

func givenRawExtraFlags(s string) string { return s }

func whenNormalized(raw string) string { return NormalizeFlags(raw) }

func thenNormalizesTo(t *testing.T, got, want string) {
	t.Helper()
	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestNormalizeFlags(t *testing.T) {
	Scenario(t, "GIVEN an empty flags string WHEN normalized THEN it stays empty", func(t *testing.T) {
		raw := givenRawExtraFlags("")
		got := whenNormalized(raw)
		thenNormalizesTo(t, got, "")
	})

	Scenario(t, "GIVEN a whitespace-only flags string WHEN normalized THEN it becomes empty", func(t *testing.T) {
		raw := givenRawExtraFlags("   ")
		got := whenNormalized(raw)
		thenNormalizesTo(t, got, "")
	})

	Scenario(t, "GIVEN flags that already have no value WHEN normalized THEN they pass through unchanged", func(t *testing.T) {
		raw := givenRawExtraFlags("--links;--fast-list")
		got := whenNormalized(raw)
		thenNormalizesTo(t, got, "--links;--fast-list")
	})

	Scenario(t, "GIVEN a space-separated flag and value WHEN normalized THEN it becomes the --flag=value form", func(t *testing.T) {
		raw := givenRawExtraFlags("--read-only; --bwlimit 10M")
		got := whenNormalized(raw)
		thenNormalizesTo(t, got, "--read-only;--bwlimit=10M")
	})

	Scenario(t, "GIVEN multiple flags packed into one semicolon-separated chunk WHEN normalized THEN each becomes its own entry", func(t *testing.T) {
		raw := givenRawExtraFlags("--no-modtime --no-checksum")
		got := whenNormalized(raw)
		thenNormalizesTo(t, got, "--no-modtime;--no-checksum")
	})

	Scenario(t, "GIVEN newline-separated flags (as pasted from a multi-line box) WHEN normalized THEN they're joined with semicolons", func(t *testing.T) {
		raw := givenRawExtraFlags("--flag value\n--flag2=value2")
		got := whenNormalized(raw)
		thenNormalizesTo(t, got, "--flag=value;--flag2=value2")
	})
}

func TestParseExtraFlagsIssue29(t *testing.T) {
	Scenario(t, "GIVEN 값에 공백이 든 '--cache-dir C:\\My Folder' WHEN 정규화 THEN 공백 뒤 나머지 전체가 값이 된다 (#29 회귀 테스트)", func(t *testing.T) {
		thenNormalizesTo(t, whenNormalized(`--cache-dir C:\My Folder`), `--cache-dir=C:\My Folder`)
	})

	Scenario(t, "GIVEN '--volname My Drive' WHEN 정규화 THEN '--volname=My Drive'로 저장돼 볼륨 이름으로 쓰인다 (#29 회귀 테스트)", func(t *testing.T) {
		got := whenNormalized("--volname My Drive")
		thenNormalizesTo(t, got, "--volname=My Drive")
		if v := GetVolname(Mount{Remote: "gds", ExtraFlags: got}); v != "My Drive" {
			t.Errorf("볼륨 이름 = %q, 기대값 %q", v, "My Drive")
		}
	})

	Scenario(t, "GIVEN 단독으로 쓴 짧은 플래그 '-v' WHEN 정규화 THEN 사라지지 않고 남는다 (#29 회귀 테스트)", func(t *testing.T) {
		thenNormalizesTo(t, whenNormalized("-v --fast-list"), "-v;--fast-list")
	})

	Scenario(t, "GIVEN 값 안에 '--'가 든 경로 WHEN 정규화 THEN 공백 뒤가 아닌 '--'에서는 자르지 않는다 (#29 회귀 테스트)", func(t *testing.T) {
		thenNormalizesTo(t, whenNormalized(`--cache-dir D:\a--b --read-only`), `--cache-dir=D:\a--b;--read-only`)
	})

	Scenario(t, "GIVEN 플래그가 아닌 글자로 시작하는 입력 WHEN 분석 THEN 그 토큰을 지원하지 않는 입력으로 알려 준다", func(t *testing.T) {
		normalized, unsupported := ParseExtraFlags("bwlimit 10M; --read-only")
		if normalized != "--read-only" || len(unsupported) != 2 || unsupported[0] != "bwlimit" || unsupported[1] != "10M" {
			t.Errorf("normalized=%q unsupported=%v", normalized, unsupported)
		}
	})

	Scenario(t, "GIVEN '-Folder'처럼 긴 단일 대시 단어가 값에 있음 WHEN 정규화 THEN 새 플래그로 자르지 않는다 (경계 케이스)", func(t *testing.T) {
		thenNormalizesTo(t, whenNormalized("--volname My -Folder"), "--volname=My -Folder")
	})

	Scenario(t, "GIVEN '='로 값을 붙인 플래그에 공백이 이어짐 WHEN 정규화 THEN 쓴 그대로 둔다", func(t *testing.T) {
		thenNormalizesTo(t, whenNormalized("--volname=My Drive"), "--volname=My Drive")
	})
}

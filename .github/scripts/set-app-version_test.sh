#!/usr/bin/env bash
# set-app-version.sh 시나리오 테스트. ci.yml 에서 실행한다.
# 실행: bash .github/scripts/set-app-version_test.sh
set -uo pipefail

here="$(cd "$(dirname "$0")" && pwd)"
script="$here/set-app-version.sh"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
failures=0
count=0

check() {
  local name="$1" ok="$2"
  count=$((count + 1))
  if [ "$ok" = 1 ]; then echo "ok: $name"; else echo "FAIL: $name"; failures=$((failures + 1)); fi
}

# GIVEN LF 줄 끝 파일 WHEN 1.0.12로 바꿈 THEN appVersion 줄만 바뀌고 다른 줄은 그대로
printf 'package main\n\nconst appVersion = "1.0.11"\n\nfunc main() {}\n' > "$work/lf.go"
bash "$script" "$work/lf.go" 1.0.12 > /dev/null 2>&1
code=$?
want="$(printf 'package main\n\nconst appVersion = "1.0.12"\n\nfunc main() {}\n')"
[ "$code" = 0 ] && [ "$(cat "$work/lf.go")" = "$want" ] && r=1 || r=0
check "GIVEN LF 파일 WHEN 1.0.12로 바꿈 THEN appVersion 줄만 바뀜" "$r"

# GIVEN CRLF 줄 끝 파일(Windows 체크아웃) WHEN 바꿈 THEN 성공하고 CRLF 유지
printf 'package main\r\n\r\nconst appVersion = "1.0.11"\r\n' > "$work/crlf.go"
bash "$script" "$work/crlf.go" 1.0.12 > /dev/null 2>&1
code=$?
want="$(printf 'package main\r\n\r\nconst appVersion = "1.0.12"\r\n')"
[ "$code" = 0 ] && [ "$(cat "$work/crlf.go")" = "$want" ] && r=1 || r=0
check "GIVEN CRLF 파일 WHEN 바꿈 THEN 성공하고 줄 끝 유지" "$r"

# GIVEN appVersion 줄이 없는 파일 WHEN 바꿈 THEN 실패
printf 'package main\n' > "$work/none.go"
if bash "$script" "$work/none.go" 1.0.12 > /dev/null 2>&1; then r=0; else r=1; fi
check "GIVEN appVersion 줄 없음 WHEN 바꿈 THEN 실패" "$r"

# GIVEN 버전이 X.Y.Z가 아님 WHEN 바꿈 THEN 실패하고 파일은 그대로
printf 'const appVersion = "1.0.11"\n' > "$work/bad.go"
bash "$script" "$work/bad.go" '1.0.12"; evil' > /dev/null 2>&1
code=$?
[ "$code" -ne 0 ] && [ "$(cat "$work/bad.go")" = 'const appVersion = "1.0.11"' ] && r=1 || r=0
check "GIVEN 잘못된 버전 WHEN 바꿈 THEN 실패하고 파일 그대로" "$r"

# GIVEN 파일 WHEN 읽기 모드(get) THEN 현재 버전 출력
printf 'package main\r\nconst appVersion = "1.0.11"\r\n' > "$work/get.go"
out="$(bash "$script" "$work/get.go" 2>/dev/null)"
[ "$out" = "1.0.11" ] && r=1 || r=0
check "GIVEN CRLF 파일 WHEN 버전 없이 실행 THEN 현재 버전 출력" "$r"

echo "$count개 중 실패 $failures개"
[ "$failures" -eq 0 ]

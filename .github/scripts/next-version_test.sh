#!/usr/bin/env bash
# next-version.sh 시나리오 테스트. ci.yml 에서 실행한다.
# 실행: bash .github/scripts/next-version_test.sh
set -uo pipefail

here="$(cd "$(dirname "$0")" && pwd)"
script="$here/next-version.sh"
failures=0
count=0

# scenario "설명" <기대 종료 코드> <기대 출력(실패면 무시)> <bump> <appVersion> <stdin 태그 목록>
scenario() {
  local name="$1" want_code="$2" want_out="$3" bump="$4" app="$5" tags="$6"
  local out code
  count=$((count + 1))
  out="$(printf '%s' "$tags" | bash "$script" "$bump" "$app" 2>/dev/null)"
  code=$?
  if [ "$code" != "$want_code" ]; then
    echo "FAIL: $name — 종료 코드 $code (기대 $want_code), 출력 '$out'"
    failures=$((failures + 1))
    return
  fi
  if [ "$want_code" = 0 ] && [ "$out" != "$want_out" ]; then
    echo "FAIL: $name — 출력 '$out' (기대 '$want_out')"
    failures=$((failures + 1))
    return
  fi
  echo "ok: $name"
}

scenario "GIVEN 지난 릴리스 v1.0.11, appVersion 1.0.11 WHEN patch THEN 1.0.12" \
  0 "1.0.12" patch 1.0.11 $'v1.0.11\nv1.0.10\n'
scenario "GIVEN 지난 릴리스 v1.0.11 WHEN minor THEN 1.1.0" \
  0 "1.1.0" minor 1.0.11 $'v1.0.11\n'
scenario "GIVEN 지난 릴리스 v1.0.11 WHEN major THEN 2.0.0" \
  0 "2.0.0" major 1.0.11 $'v1.0.11\n'
scenario "GIVEN appVersion이 지난 릴리스보다 높음 WHEN patch THEN appVersion에서 올림" \
  0 "1.2.1" patch 1.2.0 $'v1.0.11\n'
scenario "GIVEN 지난 릴리스가 appVersion보다 높음 WHEN patch THEN 릴리스에서 올림" \
  0 "1.0.13" patch 1.0.9 $'v1.0.12\n'
scenario "GIVEN 태그가 만든 순서(버전 순 아님) WHEN patch THEN 가장 높은 버전에서 올림" \
  0 "1.0.11" patch 0.0.1 $'v1.0.9\nv1.0.10\nv1.0.2\n'
scenario "GIVEN 타임스탬프 사전 릴리스 태그가 섞임 WHEN patch THEN 그 태그는 무시" \
  0 "1.0.12" patch 1.0.11 $'v20260902-062440\nv1.0.11\nnightly\n'
scenario "GIVEN 릴리스가 하나도 없음 WHEN patch THEN appVersion에서 올림" \
  0 "1.0.12" patch 1.0.11 ""
scenario "GIVEN 앞에 0이 있는 숫자 WHEN patch THEN 10진수로 읽음" \
  0 "1.0.10" patch 1.0.09 ""
scenario "GIVEN 올릴 단위가 잘못됨 WHEN 실행 THEN 실패" \
  1 "" huge 1.0.11 $'v1.0.11\n'
scenario "GIVEN appVersion이 X.Y.Z가 아님 WHEN 실행 THEN 실패" \
  1 "" patch 1.0 $'v1.0.11\n'

echo "$count개 중 실패 $failures개"
[ "$failures" -eq 0 ]

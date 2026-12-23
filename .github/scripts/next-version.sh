#!/usr/bin/env bash
# 다음 릴리스 버전을 정한다. release.yml 이 쓰고, next-version_test.sh 가 시험한다.
# 사용: printf '%s\n' <정식 릴리스 태그들> | next-version.sh <patch|minor|major> <appVersion>
# - 표준 입력의 태그 중 X.Y.Z(앞에 v 허용) 형식만 본다. 타임스탬프 사전 릴리스(v20260902-062440)나
#   nightly 같은 태그는 무시한다. 태그 순서는 상관없다(버전 순으로 골라 쓴다).
# - 가장 높은 릴리스 버전과 appVersion 중 높은 쪽에서 고른 단위만큼 올려 X.Y.Z 를 출력한다.
set -euo pipefail

bump="${1:-}"
app="${2:-}"

case "$bump" in
  patch|minor|major) ;;
  *) echo "올릴 단위는 patch, minor, major 중 하나여야 합니다: '$bump'" >&2; exit 1 ;;
esac
if [[ ! "$app" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
  echo "appVersion 이 X.Y.Z 형식이 아닙니다: '$app'" >&2
  exit 1
fi

released="$(grep -E '^[vV]?[0-9]+\.[0-9]+\.[0-9]+$' | sed -E 's/^[vV]//' || true)"
base="$(printf '%s\n%s\n' "$released" "$app" | sed '/^$/d' | sort -V | tail -n 1)"

IFS=. read -r major minor patch <<< "$base"
major=$((10#$major)); minor=$((10#$minor)); patch=$((10#$patch))
case "$bump" in
  patch) patch=$((patch + 1)) ;;
  minor) minor=$((minor + 1)); patch=0 ;;
  major) major=$((major + 1)); minor=0; patch=0 ;;
esac
echo "$major.$minor.$patch"

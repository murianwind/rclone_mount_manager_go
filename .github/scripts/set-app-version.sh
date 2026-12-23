#!/usr/bin/env bash
# cmd/gui/main.go 의 appVersion 을 읽거나 바꾼다. release.yml 이 쓰고, set-app-version_test.sh 가 시험한다.
# 사용: set-app-version.sh <파일>            → 현재 appVersion 출력
#       set-app-version.sh <파일> <X.Y.Z>    → appVersion 을 그 값으로 바꿈(그 줄만, 줄 끝 CR/LF 는 그대로)
# Windows 러너는 파일을 CRLF 로 체크아웃할 수 있어서, 줄 끝의 CR 을 허용하고 그대로 남긴다.
set -euo pipefail

file="${1:-}"
version="${2:-}"
pattern='^const appVersion = "([^"]*)"(\r?)$'

if [ ! -f "$file" ]; then
  echo "파일이 없습니다: '$file'" >&2
  exit 1
fi
current="$(sed -n -E "s/${pattern}/\\1/p" "$file")"
if [ -z "$current" ]; then
  echo "'$file' 에 appVersion 줄이 없습니다." >&2
  exit 1
fi
if [ -z "$version" ]; then
  echo "$current"
  exit 0
fi
if [[ ! "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
  echo "버전이 X.Y.Z 형식이 아닙니다: '$version'" >&2
  exit 1
fi
sed -i -E "s/${pattern}/const appVersion = \"${version}\"\\2/" "$file"
if [ "$(sed -n -E "s/${pattern}/\\1/p" "$file")" != "$version" ]; then
  echo "'$file' 의 appVersion 을 $version 으로 바꾸지 못했습니다." >&2
  exit 1
fi

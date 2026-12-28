//go:build windows

package engine

import "golang.org/x/sys/windows"

// errExeInUse는 실행 중인 exe를 바꾸려 할 때 Windows에서 나는 오류다.
var errExeInUse error = windows.ERROR_SHARING_VIOLATION

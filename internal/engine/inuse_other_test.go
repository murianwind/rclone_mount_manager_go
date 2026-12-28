//go:build !windows

package engine

import "syscall"

// errExeInUse는 실행 중인 exe를 바꾸려 할 때 이 플랫폼에서 나는 오류다.
var errExeInUse error = syscall.ETXTBSY

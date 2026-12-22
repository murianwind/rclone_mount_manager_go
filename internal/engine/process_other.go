//go:build !windows

package engine

import (
	"errors"
	"io/fs"
	"os/exec"
	"syscall"
	"time"
)

// ConfigureBackgroundProcess is a no-op on non-Windows platforms — hiding
// a console window and Windows process groups are Windows-only concerns.
func ConfigureBackgroundProcess(cmd *exec.Cmd) {}

// ErrGracefulStopUnsupported is returned by SignalGracefulStop where no
// CTRL_BREAK-equivalent mechanism exists; callers should fall back to
// Process.Kill().
var ErrGracefulStopUnsupported = errors.New("graceful stop signal not supported on this platform")

func SignalGracefulStop(pid int) error {
	return ErrGracefulStopUnsupported
}

// isFileInUse reports whether err means the file could not be replaced
// because something still holds it. Off Windows this is only reached in
// tests.
func isFileInUse(err error) bool {
	return errors.Is(err, syscall.ETXTBSY) || errors.Is(err, syscall.EBUSY) || errors.Is(err, fs.ErrPermission)
}

// TieProcessToApp is a no-op off Windows; see process_windows.go.
func TieProcessToApp(pid int) error { return nil }

// AcquireSingleInstance is a no-op off Windows; see process_windows.go.
func AcquireSingleInstance(name string, wait time.Duration) error { return nil }

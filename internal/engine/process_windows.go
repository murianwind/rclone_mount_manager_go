//go:build windows

package engine

import (
	"errors"
	"os/exec"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	kernel32          = windows.NewLazySystemDLL("kernel32.dll")
	procAttachConsole = kernel32.NewProc("AttachConsole")
	procFreeConsole   = kernel32.NewProc("FreeConsole")

	// consoleAttachMu serializes the AttachConsole → signal → FreeConsole
	// critical section below. AttachConsole/FreeConsole are process-wide
	// Windows state (there's only one "current console" per process, not
	// per goroutine) — without this, stopping several mounts at once
	// (unmountAllAndWait spawns one goroutine per mount) let two calls
	// race: one goroutine's AttachConsole(pidA) could be stolen by
	// another's concurrent AttachConsole(pidB), so a graceful stop that
	// should have succeeded failed with "The handle is invalid." and fell
	// back to a hard Kill().
	consoleAttachMu sync.Mutex
)

// ConfigureBackgroundProcess hides the console window while giving the child
// its own console and process group. GenerateConsoleCtrlEvent can only deliver
// CTRL_BREAK to a process group that shares the caller's console; a -H=windowsgui
// parent has no console of its own, so the child needs a private hidden one.
// Must be called before cmd.Start().
func ConfigureBackgroundProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: windows.CREATE_NEW_PROCESS_GROUP | windows.CREATE_NEW_CONSOLE,
	}
}

// attachConsole attaches the current process to the console owned by pid.
// x/sys/windows v0.30.0 does not expose AttachConsole/FreeConsole as package
// functions, so call the stable kernel32 exports directly.
func attachConsole(pid uint32) error {
	r1, _, e1 := procAttachConsole.Call(uintptr(pid))
	if r1 == 0 {
		return e1
	}
	return nil
}

func freeConsole() {
	_, _, _ = procFreeConsole.Call()
}

// SignalGracefulStop asks a rclone process to shut down cleanly by sending
// CTRL_BREAK_EVENT. A GUI parent normally has no console, so the first direct
// attempt is expected to fail. In that case temporarily attach to the child's
// hidden console, send the signal, then detach again. The attach/detach
// dance is serialized (see consoleAttachMu) since it's process-wide state —
// stopping several mounts concurrently must not let one steal another's
// console attachment mid-signal.
func SignalGracefulStop(pid int) error {
	if err := windows.GenerateConsoleCtrlEvent(windows.CTRL_BREAK_EVENT, uint32(pid)); err == nil {
		return nil
	}

	consoleAttachMu.Lock()
	defer consoleAttachMu.Unlock()

	if attachErr := attachConsole(uint32(pid)); attachErr != nil {
		return attachErr
	}
	defer freeConsole()

	return windows.GenerateConsoleCtrlEvent(windows.CTRL_BREAK_EVENT, uint32(pid))
}

// isFileInUse reports whether err means Windows refused to replace a file
// because a running process still has it open (a mounted rclone.exe).
func isFileInUse(err error) bool {
	return errors.Is(err, windows.ERROR_ACCESS_DENIED) ||
		errors.Is(err, windows.ERROR_SHARING_VIOLATION) ||
		errors.Is(err, windows.ERROR_LOCK_VIOLATION)
}

var (
	appJobOnce sync.Once
	appJob     windows.Handle
	appJobErr  error
)

// appJobObject returns a job object, created once per app process, whose
// processes Windows kills as soon as the app's last handle to it closes —
// which happens however the app ends, a crash included.
func appJobObject() (windows.Handle, error) {
	appJobOnce.Do(func() {
		job, err := windows.CreateJobObject(nil, nil)
		if err != nil {
			appJobErr = err
			return
		}
		info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
		info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
		if _, err := windows.SetInformationJobObject(job,
			windows.JobObjectExtendedLimitInformation,
			uintptr(unsafe.Pointer(&info)),
			uint32(unsafe.Sizeof(info))); err != nil {
			_ = windows.CloseHandle(job)
			appJobErr = err
			return
		}
		appJob = job
	})
	return appJob, appJobErr
}

// TieProcessToApp puts a process this app just started into the app's job
// object, so it can never outlive the app: if the app crashes or is
// killed, Windows ends the rclone.exe it started (and only those), and its
// WinFsp drive goes away with it. This replaces killing every rclone.exe
// on the machine at startup, which also stopped rclone jobs the user runs
// on their own.
func TieProcessToApp(pid int) error {
	job, err := appJobObject()
	if err != nil {
		return err
	}
	h, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(pid))
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	return windows.AssignProcessToJobObject(job, h)
}

// AcquireSingleInstance claims the machine-wide (per user session) "app is
// running" marker named name. If another instance holds it, it retries
// until wait runs out — a self-update starts the new exe a moment before
// the old one quits — and then returns ErrAlreadyRunning. Access denied
// counts as held too: it is what an instance running with other rights
// (e.g. as administrator) makes the marker look like. Any other error is
// returned as is, so the caller can tell it from a running copy. The marker is
// a named event held open for the life of the process, so it is released
// however the process ends and, unlike a mutex, is not tied to one OS
// thread.
func AcquireSingleInstance(name string, wait time.Duration) error {
	namePtr, err := windows.UTF16PtrFromString(`Local\` + name)
	if err != nil {
		return err
	}
	deadline := time.Now().Add(wait)
	for {
		h, err := windows.CreateEvent(nil, 1, 0, namePtr)
		if err == nil {
			singleInstanceHandle = h // keep open until the process exits
			return nil
		}
		if h != 0 {
			_ = windows.CloseHandle(h)
		}
		if !errors.Is(err, windows.ERROR_ALREADY_EXISTS) && !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			return err
		}
		if time.Now().After(deadline) {
			return ErrAlreadyRunning
		}
		time.Sleep(250 * time.Millisecond)
	}
}

// singleInstanceHandle keeps AcquireSingleInstance's event open.
var singleInstanceHandle windows.Handle

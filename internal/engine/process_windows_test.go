//go:build windows

package engine

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// ── 키워드 ──

const helperEnv = "RCLONEMANAGER_TEST_HELPER"

// TestMain은 이 테스트 실행 파일을 도우미 프로세스로도 쓴다: "sleeper"는
// rclone처럼 오래 떠 있고, "signaller"는 콘솔이 없는 GUI 앱처럼 sleeper를
// 띄운 뒤 정상 종료 신호를 보낸다.
func TestMain(m *testing.M) {
	switch os.Getenv(helperEnv) {
	case "sleeper":
		fmt.Println("ready")
		time.Sleep(time.Minute)
		os.Exit(0)
	case "signaller":
		os.Exit(runSignaller())
	}
	os.Exit(m.Run())
}

// startSleeper는 app이 rclone을 띄우는 방식 그대로 sleeper를 띄우고, 준비될
// 때까지 기다린다. 반환한 채널은 프로세스가 끝나면 닫힌다.
func startSleeper() (*exec.Cmd, <-chan struct{}, error) {
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), helperEnv+"=sleeper")
	ConfigureBackgroundProcess(cmd)
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, nil, err
	}
	if _, err := bufio.NewReader(out).ReadString('\n'); err != nil {
		_ = cmd.Process.Kill()
		return nil, nil, err
	}
	done := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(done)
	}()
	return cmd, done, nil
}

func runSignaller() int {
	cmd, done, err := startSleeper()
	if err != nil {
		fmt.Println("sleeper 시작 실패:", err)
		return 1
	}
	defer func() { _ = cmd.Process.Kill() }()
	if err := SignalGracefulStop(cmd.Process.Pid); err != nil {
		fmt.Println("신호 실패:", err)
		return 1
	}
	select {
	case <-done:
		return 0
	case <-time.After(10 * time.Second):
		fmt.Println("신호를 보냈지만 프로세스가 끝나지 않음")
		return 1
	}
}

func isInJob(t *testing.T, pid int, job windows.Handle) bool {
	t.Helper()
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	thenNoError(t, err)
	defer windows.CloseHandle(h)
	var result int32
	r1, _, e1 := kernel32.NewProc("IsProcessInJob").Call(uintptr(h), uintptr(job), uintptr(unsafe.Pointer(&result)))
	if r1 == 0 {
		t.Fatal(e1)
	}
	return result != 0
}

func TestSignalGracefulStop_Windows(t *testing.T) {
	Scenario(t, "GIVEN 콘솔이 없는 앱이 띄운 프로세스 WHEN 정상 종료 신호를 보냄 THEN 강제 종료 없이 끝난다", func(t *testing.T) {
		cmd := exec.Command(os.Args[0])
		cmd.Env = append(os.Environ(), helperEnv+"=signaller")
		cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.DETACHED_PROCESS}

		out, err := cmd.CombinedOutput()

		if err != nil {
			t.Fatalf("signaller 실패: %v\n%s", err, out)
		}
	})
}

func TestTieProcessToApp_Windows(t *testing.T) {
	Scenario(t, "GIVEN 앱이 띄운 프로세스 WHEN 앱과 묶음 THEN 앱의 작업 개체에 들어간다", func(t *testing.T) {
		cmd, done, err := startSleeper()
		thenNoError(t, err)
		t.Cleanup(func() {
			_ = cmd.Process.Kill()
			<-done
		})

		thenNoError(t, TieProcessToApp(cmd.Process.Pid))

		job, err := appJobObject()
		thenNoError(t, err)
		if !isInJob(t, cmd.Process.Pid, job) {
			t.Errorf("프로세스가 앱의 작업 개체에 없음")
		}
	})
}

func TestAcquireSingleInstance_Windows(t *testing.T) {
	Scenario(t, "GIVEN 실행 중 표시를 이미 잡음 WHEN 다시 잡으려 함 THEN ErrAlreadyRunning이고, 표시를 놓으면 다시 잡힌다", func(t *testing.T) {
		name := fmt.Sprintf("rclonemanager-test-%d", os.Getpid())
		thenNoError(t, AcquireSingleInstance(name, 0))
		first := singleInstanceHandle
		t.Cleanup(func() { singleInstanceHandle = 0 })

		if err := AcquireSingleInstance(name, 300*time.Millisecond); !errors.Is(err, ErrAlreadyRunning) {
			t.Fatalf("ErrAlreadyRunning을 기대했는데 %v", err)
		}

		thenNoError(t, windows.CloseHandle(first))
		thenNoError(t, AcquireSingleInstance(name, 0))
		thenNoError(t, windows.CloseHandle(singleInstanceHandle))
	})
}

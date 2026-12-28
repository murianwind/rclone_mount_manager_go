//go:build windows

package engine

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// ── 키워드 ──

const helperEnv = "RCLONEMANAGER_TEST_HELPER"

// TestMain은 이 테스트 실행 파일을 도우미 프로세스로도 쓴다: "sleeper"는
// rclone처럼 오래 떠 있고, "signaller"는 콘솔이 없는 GUI 앱처럼 sleeper를
// 띄운 뒤 정상 종료 신호를 보낸다. "owner"는 sleeper를 자기 작업 개체에 묶고
// 있다가 표준 입력이 닫히면 sleeper를 그대로 둔 채 끝난다(앱 비정상 종료).
func TestMain(m *testing.M) {
	switch os.Getenv(helperEnv) {
	case "sleeper":
		fmt.Println("ready")
		time.Sleep(time.Minute)
		os.Exit(0)
	case "signaller":
		os.Exit(runSignaller())
	case "owner":
		os.Exit(runOwner())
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

func runOwner() int {
	cmd, _, err := startSleeper()
	if err != nil {
		fmt.Println("sleeper 시작 실패:", err)
		return 1
	}
	if err := TieProcessToApp(cmd.Process.Pid); err != nil {
		_ = cmd.Process.Kill()
		fmt.Println("묶기 실패:", err)
		return 1
	}
	fmt.Println(cmd.Process.Pid)
	_, _ = io.Copy(io.Discard, os.Stdin)
	return 0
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
	Scenario(t, "GIVEN 앱과 묶은 프로세스 WHEN 앱이 그 프로세스를 끝내지 않고 종료됨 THEN Windows가 그 프로세스도 끝낸다", func(t *testing.T) {
		owner := exec.Command(os.Args[0])
		owner.Env = append(os.Environ(), helperEnv+"=owner")
		stdin, err := owner.StdinPipe()
		thenNoError(t, err)
		stdout, err := owner.StdoutPipe()
		thenNoError(t, err)
		thenNoError(t, owner.Start())
		t.Cleanup(func() { _ = owner.Process.Kill() })

		line, err := bufio.NewReader(stdout).ReadString('\n')
		thenNoError(t, err)
		pid, err := strconv.Atoi(strings.TrimSpace(line))
		if err != nil {
			t.Fatalf("owner 실패: %s", line)
		}
		child, err := windows.OpenProcess(windows.SYNCHRONIZE|windows.PROCESS_TERMINATE, false, uint32(pid))
		thenNoError(t, err)
		t.Cleanup(func() {
			_ = windows.TerminateProcess(child, 1)
			_ = windows.CloseHandle(child)
		})

		thenNoError(t, stdin.Close())
		thenNoError(t, owner.Wait())

		event, err := windows.WaitForSingleObject(child, 10_000)
		thenNoError(t, err)
		if event != windows.WAIT_OBJECT_0 {
			t.Errorf("앱이 끝났는데 묶은 프로세스가 남아 있음")
		}
	})
}

func TestIsFileInUse_Windows(t *testing.T) {
	for _, code := range []windows.Errno{windows.ERROR_ACCESS_DENIED, windows.ERROR_SHARING_VIOLATION, windows.ERROR_LOCK_VIOLATION} {
		Scenario(t, fmt.Sprintf("GIVEN Windows 오류 %d를 감싼 이름 바꾸기 오류 WHEN 판정 THEN 사용 중이다", code), func(t *testing.T) {
			if !isFileInUse(&os.LinkError{Op: "rename", Old: "a", New: "b", Err: code}) {
				t.Errorf("사용 중으로 봐야 함: %v", code)
			}
		})
	}

	Scenario(t, "GIVEN 디스크가 가득 찬 오류 WHEN 판정 THEN 사용 중이 아니다 (부정 케이스)", func(t *testing.T) {
		if isFileInUse(&os.LinkError{Op: "rename", Old: "a", New: "b", Err: windows.ERROR_DISK_FULL}) {
			t.Errorf("사용 중이 아니어야 함")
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

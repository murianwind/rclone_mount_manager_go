package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Murianwind/rclone-manager-go/internal/engine"
)

// fakeRcloneUpdate는 runRcloneUpdate가 부르는 단계를 순서대로 기록한다.
type fakeRcloneUpdate struct {
	calls      []string
	fetchErr   error
	installErr error
	status     string
	mounts     []engine.Mount
}

func (f *fakeRcloneUpdate) steps() rcloneUpdateSteps {
	return rcloneUpdateSteps{
		fetch: func() ([]byte, error) { f.calls = append(f.calls, "fetch"); return []byte("exe"), f.fetchErr },
		hold: func() func() {
			f.calls = append(f.calls, "hold")
			released := false // 실제 release처럼 두 번 불러도 한 번만 푼다
			return func() {
				if !released {
					released = true
					f.calls = append(f.calls, "release")
				}
			}
		},
		active:  func() []engine.Mount { f.calls = append(f.calls, "active"); return f.mounts },
		unmount: func() { f.calls = append(f.calls, "unmount") },
		install: func([]byte) (string, error) { f.calls = append(f.calls, "install"); return f.status, f.installErr },
		remount: func(m engine.Mount) { f.calls = append(f.calls, "remount:"+m.ID) },
	}
}

func TestRunRcloneUpdate(t *testing.T) {
	mounts := []engine.Mount{{ID: "a"}, {ID: "b"}}

	Scenario(t, "GIVEN 마운트 2개 WHEN 업데이트 성공 THEN 다운로드·검증 → 마운트 막기 → 지금 켜진 목록 수집 → 해제 → 설치 → 막기 풀기 → 다시 마운트 순서다", func(t *testing.T) {
		f := &fakeRcloneUpdate{mounts: mounts, status: engine.DownloadStatusInstalled}
		if _, err := runRcloneUpdate(f.steps()); err != nil {
			t.Fatal(err)
		}
		thenCalls(t, f.calls, "fetch", "hold", "active", "unmount", "install", "release", "remount:a", "remount:b")
	})

	Scenario(t, "GIVEN 다운로드나 체크섬 검증이 실패함 WHEN 업데이트 THEN 마운트를 해제하지 않고 오류를 돌려준다 (#17 회귀 테스트)", func(t *testing.T) {
		f := &fakeRcloneUpdate{mounts: mounts, fetchErr: errors.New("checksum mismatch")}
		if _, err := runRcloneUpdate(f.steps()); err == nil {
			t.Fatal("오류가 나야 함")
		}
		thenCalls(t, f.calls, "fetch")
	})

	Scenario(t, "GIVEN rclone.exe가 잠겨 수동 교체로 빠짐 WHEN 업데이트 THEN 해제했던 마운트를 다시 연결한다 (#17 회귀 테스트)", func(t *testing.T) {
		f := &fakeRcloneUpdate{mounts: mounts, status: engine.DownloadStatusManual}
		status, err := runRcloneUpdate(f.steps())
		if err != nil || status != engine.DownloadStatusManual {
			t.Fatalf("status=%q err=%v", status, err)
		}
		thenCalls(t, f.calls, "fetch", "hold", "active", "unmount", "install", "release", "remount:a", "remount:b")
	})

	Scenario(t, "GIVEN 설치가 오류로 실패함 WHEN 업데이트 THEN 오류를 돌려주고 해제했던 마운트를 다시 연결한다 (#17 회귀 테스트)", func(t *testing.T) {
		f := &fakeRcloneUpdate{mounts: mounts, installErr: errors.New("disk full")}
		if _, err := runRcloneUpdate(f.steps()); err == nil {
			t.Fatal("오류가 나야 함")
		}
		thenCalls(t, f.calls, "fetch", "hold", "active", "unmount", "install", "release", "remount:a", "remount:b")
	})

	Scenario(t, "GIVEN 켜진 마운트가 없음 WHEN 업데이트 THEN 해제·재마운트 없이 설치만 한다 (#25: 목록은 확인창 때가 아니라 해제 직전에 수집)", func(t *testing.T) {
		f := &fakeRcloneUpdate{status: engine.DownloadStatusInstalled}
		if _, err := runRcloneUpdate(f.steps()); err != nil {
			t.Fatal(err)
		}
		thenCalls(t, f.calls, "fetch", "hold", "active", "install", "release")
	})
}

func TestRcloneInstallDir(t *testing.T) {
	appDir := t.TempDir()

	Scenario(t, "GIVEN 설정된 rclone 경로의 폴더가 있음 WHEN 설치 위치 결정 THEN 그 폴더에 설치한다", func(t *testing.T) {
		dir := t.TempDir()
		if got := rcloneInstallDir(appDir, filepath.Join(dir, "rclone.exe")); got != dir {
			t.Errorf("got %q, want %q", got, dir)
		}
	})

	Scenario(t, "GIVEN 설정된 rclone 경로의 폴더가 사라짐 WHEN 설치 위치 결정 THEN 앱 폴더에 설치한다 (#31 회귀 테스트)", func(t *testing.T) {
		gone := filepath.Join(t.TempDir(), "moved", "rclone.exe")
		if got := rcloneInstallDir(appDir, gone); got != appDir {
			t.Errorf("got %q, want %q", got, appDir)
		}
	})

	Scenario(t, "GIVEN 경로 자리에 폴더가 아닌 파일이 있음 WHEN 설치 위치 결정 THEN 앱 폴더에 설치한다 (경계 케이스)", func(t *testing.T) {
		file := filepath.Join(t.TempDir(), "notadir")
		_ = os.WriteFile(file, nil, 0o644)
		if got := rcloneInstallDir(appDir, filepath.Join(file, "rclone.exe")); got != appDir {
			t.Errorf("got %q, want %q", got, appDir)
		}
	})

	Scenario(t, "GIVEN 경로가 비어 있음 WHEN 설치 위치 결정 THEN 앱 폴더다", func(t *testing.T) {
		if got := rcloneInstallDir(appDir, "  "); got != appDir {
			t.Errorf("got %q", got)
		}
	})
}

func TestMountsHeld(t *testing.T) {
	newRM := func(t *testing.T) (*rcloneManager, string) {
		dir := t.TempDir()
		exe := filepath.Join(dir, "rclone.exe")
		_ = os.WriteFile(exe, nil, 0o755)
		logPath := filepath.Join(dir, "x.log")
		rm := &rcloneManager{log: engine.RotatingLog{Path: logPath, MaxLines: 20}, active: map[string]*runningMount{}}
		rm.cfg.RclonePath = exe
		return rm, logPath
	}
	m := engine.Mount{ID: "a", Remote: "gds"}

	Scenario(t, "GIVEN 종료·업데이트가 마운트를 막음 WHEN 일정·자동 마운트·재시도가 마운트를 시도 THEN rclone을 띄우지 않고 기록만 남긴다 (#20 회귀 테스트)", func(t *testing.T) {
		rm, logPath := newRM(t)
		rm.holdMounts()

		rm.mountWithOrigin(m, true)

		if rm.isRunning("a") {
			t.Fatal("막힌 동안 마운트가 시작됨")
		}
		if data, _ := os.ReadFile(logPath); !strings.Contains(string(data), "종료·업데이트 중이라 시작하지 않음") {
			t.Errorf("로그에 이유가 없음: %s", data)
		}
	})

	Scenario(t, "GIVEN 막기를 풂 WHEN 다시 확인 THEN 더는 막히지 않는다 (release는 여러 번 불러도 한 번만 푼다)", func(t *testing.T) {
		rm, _ := newRM(t)
		other := rm.holdMounts()
		release := rm.holdMounts()
		release()
		release()
		rm.activeMu.Lock()
		holds := rm.mountHolds
		rm.activeMu.Unlock()
		if holds != 1 {
			t.Fatalf("남은 막기 수 = %d, 기대값 1", holds)
		}
		other()
	})
}

func TestUpdateHoldReleasedOnPanic(t *testing.T) {
	Scenario(t, "GIVEN rclone 설치 단계에서 panic WHEN runRcloneUpdate THEN 마운트 막기가 풀린다", func(t *testing.T) {
		f := &fakeRcloneUpdate{mounts: []engine.Mount{{ID: "a"}}}
		steps := f.steps()
		steps.install = func([]byte) (string, error) { panic("boom") }

		func() {
			defer func() { _ = recover() }()
			_, _ = runRcloneUpdate(steps)
		}()

		if f.calls[len(f.calls)-1] != "release" {
			t.Fatalf("panic 뒤에 막기가 풀리지 않음: %v", f.calls)
		}
	})

	Scenario(t, "GIVEN 앱 업데이트의 새 exe 실행 단계에서 panic WHEN applyDownloadedUpdate THEN 마운트 막기가 풀린다", func(t *testing.T) {
		f := &fakeUpdateSteps{mounts: []engine.Mount{{ID: "a"}}}
		steps := f.steps()
		steps.launch = func() error { panic("boom") }

		func() {
			defer func() { _ = recover() }()
			_ = applyDownloadedUpdate(steps)
		}()

		if f.calls[len(f.calls)-1] != "release" {
			t.Fatalf("panic 뒤에 막기가 풀리지 않음: %v", f.calls)
		}
	})
}

func TestSingleInstanceDecision(t *testing.T) {
	Scenario(t, "GIVEN 다른 RcloneManager가 실행 중 WHEN 시작 THEN 종료한다", func(t *testing.T) {
		if exit, _ := singleInstanceDecision(engine.ErrAlreadyRunning); !exit {
			t.Fatal("중복 실행인데 계속 시작함")
		}
	})

	Scenario(t, "GIVEN 중복 실행 확인 자체가 다른 오류로 실패 WHEN 시작 THEN 경고만 남기고 그대로 시작한다 (부정 케이스)", func(t *testing.T) {
		exit, msg := singleInstanceDecision(errors.New("invalid name"))
		if exit || !strings.Contains(msg, "invalid name") {
			t.Fatalf("exit=%v msg=%q", exit, msg)
		}
	})
}

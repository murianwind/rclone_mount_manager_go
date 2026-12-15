package engine

import (
	"archive/zip"
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// ── 키워드 ──

// buildFakeAppZip은 앱 자체 업데이트 자산과 같은 구조("RcloneManager.exe"를
// 담은 zip)를 만든다.
func buildFakeAppZip(t *testing.T, exeContent []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create("RcloneManager.exe")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(exeContent); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func givenOldExeAt(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
}

func withFakeLaunch(t *testing.T) *string {
	t.Helper()
	var launched string
	orig := launchFn
	launchFn = func(exePath string) error { launched = exePath; return nil }
	t.Cleanup(func() { launchFn = orig })
	return &launched
}

func TestDownloadAppUpdate(t *testing.T) {
	// 회귀 테스트: client == nil로 호출하면 client.Get()이 nil 포인터
	// 역참조로 panic → 복구되지 않은 고루틴 패닉 → 앱 전체가 조용히
	// 죽는 실제 버그가 있었다("다운로드 시작" 로그 이후 아무 것도 안
	// 남던 원인). 이 부정 케이스가 다시 발생하지 않는지 고정해둔다.
	Scenario(t, "GIVEN client가 nil로 전달됨(과거 실제 크래시 버그) WHEN 업데이트 다운로드 THEN panic 없이 기본 클라이언트로 정상 동작한다 (부정 케이스/회귀 테스트)", func(t *testing.T) {
		zipData := buildFakeAppZip(t, []byte("new-exe-bytes"))
		srv := serveRelease(t, map[string][]byte{
			"RcloneManager.zip": zipData,
			SHA256SumsAssetName: []byte(sha256Line("RcloneManager.zip", zipData)),
		})
		asset, sums := appRelease(srv)

		if _, err := DownloadAppUpdate(nil, t.TempDir(), asset, sums); err != nil {
			t.Fatalf("예상치 못한 오류: %v", err)
		}
	})

	Scenario(t, "GIVEN RcloneManager.exe가 든 정상 업데이트 zip WHEN 다운로드 THEN RcloneManager_new.exe로 추출된다", func(t *testing.T) {
		zipData := buildFakeAppZip(t, []byte("new-exe-bytes"))
		srv := serveRelease(t, map[string][]byte{
			"RcloneManager.zip": zipData,
			SHA256SumsAssetName: []byte(sha256Line("RcloneManager.zip", zipData)),
		})
		asset, sums := appRelease(srv)

		destDir := t.TempDir()
		path, err := DownloadAppUpdate(srv.Client(), destDir, asset, sums)
		thenNoError(t, err)
		if path != filepath.Join(destDir, "RcloneManager_new.exe") {
			t.Errorf("예상치 못한 경로: %q", path)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("추출된 exe 파일이 있어야 함: %v", err)
		}
		if string(data) != "new-exe-bytes" {
			t.Errorf("예상치 못한 내용: %q", data)
		}
	})
}

func TestDownloadAppUpdatePicksExactName(t *testing.T) {
	Scenario(t, "GIVEN 업데이트 zip에 이름 끝만 같은 xRcloneManager.exe가 진짜 파일보다 앞에 있음 WHEN 다운로드 THEN 이름이 정확히 같은 RcloneManager.exe만 추출한다 (부정 케이스)", func(t *testing.T) {
		zipData := buildZip(t,
			zipEntry{"xRcloneManager.exe", "decoy"},
			zipEntry{"RcloneManager.exe", "real"},
		)
		srv := serveRelease(t, map[string][]byte{
			"RcloneManager.zip": zipData,
			SHA256SumsAssetName: []byte(sha256Line("RcloneManager.zip", zipData)),
		})
		asset, sums := appRelease(srv)

		path, err := DownloadAppUpdate(srv.Client(), t.TempDir(), asset, sums)
		thenNoError(t, err)
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("추출된 exe 파일이 있어야 함: %v", err)
		}
		if string(data) != "real" {
			t.Errorf("추출 내용 = %q, 기대값 %q", data, "real")
		}
	})
}

func TestCleanupPreviousExe(t *testing.T) {
	Scenario(t, "GIVEN 이전 업데이트가 남긴 .old 백업 파일이 있음 WHEN 정리 실행 THEN 그 파일을 삭제한다", func(t *testing.T) {
		dir := t.TempDir()
		currentExe := filepath.Join(dir, "RcloneManager.exe")
		oldFile := currentExe + ".old"
		givenOldExeAt(t, oldFile, "leftover")

		CleanupPreviousExe(currentExe)

		if _, err := os.Stat(oldFile); err == nil {
			t.Errorf(".old 파일이 삭제됐어야 함")
		}
	})

	// 부정 케이스: 정리할 .old 파일이 애초에 없는(정상적인 최초 실행) 상황.
	Scenario(t, "GIVEN .old 파일이 애초에 없음 WHEN 정리 실행 THEN panic 없이 조용히 넘어간다 (부정 케이스)", func(t *testing.T) {
		dir := t.TempDir()
		currentExe := filepath.Join(dir, "RcloneManager.exe")
		CleanupPreviousExe(currentExe) // 존재하지 않아도 오류 없이 그냥 지나가야 함
	})

	// 부정 케이스: .old 자리가 절대 지워지지 않는 상태로 계속 유지되는
	// 상황(실제로는 다른 프로세스가 계속 잠그고 있는 경우에 대응) —
	// 무한 재시도로 멈춰버리면 안 되고, 정해진 횟수만 시도하다 포기해야
	// 한다. 이 테스트 환경에서는 진짜 파일 잠금을 재현할 수 없어서,
	// os.Remove가 항상 실패하는 상황(내용이 있는 디렉터리)으로 대신한다.
	Scenario(t, "GIVEN .old 자리가 계속 삭제 불가능한 상태임 WHEN 정리 실행 THEN 무한정 재시도하지 않고 정해진 횟수 안에 포기한다 (부정 케이스)", func(t *testing.T) {
		dir := t.TempDir()
		currentExe := filepath.Join(dir, "RcloneManager.exe")
		oldPath := currentExe + ".old"
		if err := os.Mkdir(oldPath, 0o755); err != nil {
			t.Fatal(err)
		}
		// 빈 디렉터리면 Remove가 성공해버리니, 내용물을 하나 넣어 항상
		// 실패하게 만든다.
		if err := os.WriteFile(filepath.Join(oldPath, "x"), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}

		start := time.Now()
		CleanupPreviousExe(currentExe)
		elapsed := time.Since(start)

		if elapsed > 5*time.Second {
			t.Errorf("재시도가 너무 오래 걸림(%v) — 정해진 횟수 안에 포기해야 함", elapsed)
		}
		if _, err := os.Stat(oldPath); err != nil {
			t.Errorf(".old 자리가 실제로 안 지워진 상황을 재현하려던 건데 이미 없어짐: %v", err)
		}
	})
}

// givenUpdateFiles는 실행 중인 구버전 exe와 내려받은 신버전 exe를 만들고
// 두 경로를 돌려준다.
func givenUpdateFiles(t *testing.T) (currentExe, newExe string) {
	t.Helper()
	dir := t.TempDir()
	currentExe = filepath.Join(dir, "RcloneManager.exe")
	newExe = filepath.Join(dir, "RcloneManager_new.exe")
	givenOldExeAt(t, currentExe, "old-version")
	givenOldExeAt(t, newExe, "new-version")
	return currentExe, newExe
}

func thenFileHas(t *testing.T, path, want string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%s 가 있어야 함: %v", filepath.Base(path), err)
	}
	if string(data) != want {
		t.Errorf("%s 내용 = %q, 기대값 %q", filepath.Base(path), data, want)
	}
}

func TestSwapInUpdate(t *testing.T) {
	Scenario(t, "GIVEN 실행 중인 구버전 exe와 다운로드된 신버전 exe WHEN 교체 THEN 구버전은 .old로 보존되고 신버전이 그 자리를 대체하며 아직 실행하지 않는다", func(t *testing.T) {
		currentExe, newExe := givenUpdateFiles(t)
		launched := withFakeLaunch(t)

		thenNoError(t, SwapInUpdate(currentExe, newExe))

		thenFileHas(t, currentExe, "new-version")
		thenFileHas(t, currentExe+".old", "old-version")
		if *launched != "" {
			t.Errorf("교체 단계에서는 실행하지 않아야 하는데 %q 를 실행함", *launched)
		}
	})

	// 부정 케이스: 신버전 파일이 없어서(다운로드 실패 등) 교체 자체가
	// 안 되는 상황 — 이때 기존 exe를 잃어버리면 안 되고 롤백돼야 한다.
	Scenario(t, "GIVEN 신버전 exe 파일이 존재하지 않음 WHEN 교체 시도 THEN 오류를 반환하고 기존 exe를 원래 자리로 롤백한다 (부정 케이스)", func(t *testing.T) {
		dir := t.TempDir()
		currentExe := filepath.Join(dir, "RcloneManager.exe")
		givenOldExeAt(t, currentExe, "old-version")

		if err := SwapInUpdate(currentExe, filepath.Join(dir, "does-not-exist.exe")); err == nil {
			t.Fatalf("신버전 exe가 없으면 오류가 나야 함")
		}
		thenFileHas(t, currentExe, "old-version")
	})
}

func TestLaunchUpdated(t *testing.T) {
	Scenario(t, "GIVEN 교체가 끝난 상태 WHEN 새 exe 실행 성공 THEN 교체된 그대로 두고 새 exe를 실행한다", func(t *testing.T) {
		currentExe, newExe := givenUpdateFiles(t)
		launched := withFakeLaunch(t)
		thenNoError(t, SwapInUpdate(currentExe, newExe))

		thenNoError(t, LaunchUpdated(currentExe, newExe))

		if *launched != currentExe {
			t.Errorf("%q 가 실행됐어야 하는데 %q", currentExe, *launched)
		}
		thenFileHas(t, currentExe, "new-version")
	})

	// 부정 케이스(이슈 #4): 새 exe 실행에 실패하면 교체를 되돌려, 사용자가
	// 실행되지 않는 exe만 갖게 되는 일이 없어야 한다.
	Scenario(t, "GIVEN 교체가 끝난 상태 WHEN 새 exe 실행 실패 THEN 오류를 반환하고 구버전 exe를 원래 자리로, 신버전은 내려받은 자리로 되돌린다 (부정 케이스)", func(t *testing.T) {
		currentExe, newExe := givenUpdateFiles(t)
		thenNoError(t, SwapInUpdate(currentExe, newExe))
		orig := launchFn
		launchFn = func(string) error { return errors.New("launch failed") }
		t.Cleanup(func() { launchFn = orig })

		err := LaunchUpdated(currentExe, newExe)
		if err == nil || !strings.Contains(err.Error(), "launch failed") {
			t.Fatalf("실행 실패 오류를 돌려줘야 함, got %v", err)
		}

		thenFileHas(t, currentExe, "old-version")
		thenFileHas(t, newExe, "new-version")
		if _, err := os.Stat(currentExe + ".old"); !os.IsNotExist(err) {
			t.Errorf("되돌린 뒤에는 .old가 남지 않아야 함: %v", err)
		}
	})

	Scenario(t, "GIVEN 실행에 실패했고 신버전을 돌려놓을 자리가 디렉터리로 막혀 있음 WHEN 새 exe 실행 실패 THEN 두 오류를 함께 돌려주고 신버전과 .old 백업을 그대로 둔다 (부정 케이스)", func(t *testing.T) {
		currentExe, newExe := givenUpdateFiles(t)
		thenNoError(t, SwapInUpdate(currentExe, newExe))
		// 내려받은 자리에 비어 있지 않은 디렉터리를 만들어 첫 rename을 실패시킨다.
		if err := os.MkdirAll(filepath.Join(newExe, "blocker"), 0o755); err != nil {
			t.Fatal(err)
		}
		orig := launchFn
		launchFn = func(string) error { return errors.New("launch failed") }
		t.Cleanup(func() { launchFn = orig })

		err := LaunchUpdated(currentExe, newExe)
		if err == nil || !strings.Contains(err.Error(), "launch failed") || !strings.Contains(err.Error(), "roll back") {
			t.Fatalf("실행 오류와 되돌리기 오류가 모두 담겨야 함, got %v", err)
		}
		thenFileHas(t, currentExe, "new-version")
		thenFileHas(t, currentExe+".old", "old-version")
	})

	Scenario(t, "GIVEN 실행에 실패했고 .old 백업마저 사라짐 WHEN 새 exe 실행 실패 THEN 실행 오류와 되돌리기 오류를 함께 돌려준다 (부정 케이스)", func(t *testing.T) {
		currentExe, newExe := givenUpdateFiles(t)
		thenNoError(t, SwapInUpdate(currentExe, newExe))
		if err := os.Remove(currentExe + ".old"); err != nil {
			t.Fatal(err)
		}
		orig := launchFn
		launchFn = func(string) error { return errors.New("launch failed") }
		t.Cleanup(func() { launchFn = orig })

		err := LaunchUpdated(currentExe, newExe)
		if err == nil || !strings.Contains(err.Error(), "launch failed") || !strings.Contains(err.Error(), "roll back") {
			t.Fatalf("실행 오류와 되돌리기 오류가 모두 담겨야 함, got %v", err)
		}
		// 되돌릴 구버전이 없으면 신버전이라도 제자리에 남아 있어야 한다.
		thenFileHas(t, currentExe, "new-version")
	})
}

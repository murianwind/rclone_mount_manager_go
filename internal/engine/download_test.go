package engine

import (
	"archive/zip"
	"bytes"
	"errors"
	"hash/crc32"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// buildFakeRcloneZip은 실제 wiserain 릴리스 자산과 같은 구조
// ("rclone-v<버전>-windows-amd64/rclone.exe")의 zip을 만든다.
func buildFakeRcloneZip(t *testing.T, exeContent []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create("rclone-v1.65.0-windows-amd64/rclone.exe")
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

// givenVerifiedRcloneRelease는 zip과 그 해시가 맞게 적힌 SHA256SUMS를
// 함께 내주는 rclone 릴리스 서버를 띄우고, 다운로드 주소를 그쪽으로
// 바꾼다. 해시 검증 자체는 checksum_test.go에서 따로 다룬다.
func givenVerifiedRcloneRelease(t *testing.T, zipData []byte) *httptest.Server {
	t.Helper()
	zipName := "rclone-v1.65.0-windows-amd64.zip"
	srv := serveRelease(t, map[string][]byte{
		zipName:             zipData,
		SHA256SumsAssetName: []byte(sha256Line(zipName, zipData)),
	})
	givenRcloneReleaseAt(t, srv)
	return srv
}

// whenFetchedAndInstalled는 GUI와 같은 두 단계(내려받기·검증, 설치)를 이어서 한다.
func whenFetchedAndInstalled(client *http.Client, destDir, version string) (string, error) {
	exeData, err := FetchRclone(client, version)
	if err != nil {
		return "", err
	}
	return InstallRcloneExe(destDir, exeData)
}

func TestFetchThenInstallRclone(t *testing.T) {
	Scenario(t, "GIVEN 정상적인 rclone.exe가 든 zip WHEN 다운로드 THEN rclone.exe로 바로 설치된다", func(t *testing.T) {
		zipData := buildFakeRcloneZip(t, []byte("fake_exe"))
		srv := givenVerifiedRcloneRelease(t, zipData)

		destDir := t.TempDir()
		status, err := whenFetchedAndInstalled(srv.Client(), destDir, "1.65.0")
		thenNoError(t, err)
		if status != DownloadStatusInstalled {
			t.Errorf("상태 = %q, 기대값 %q", status, DownloadStatusInstalled)
		}

		data, err := os.ReadFile(filepath.Join(destDir, "rclone.exe"))
		if err != nil {
			t.Fatalf("rclone.exe가 기록됐어야 함: %v", err)
		}
		if string(data) != "fake_exe" {
			t.Errorf("rclone.exe 내용 = %q, 기대값 %q", data, "fake_exe")
		}
	})

	// 부정 케이스: 실행 중인 마운트 때문에 rclone.exe가 잠겨있어 바로
	// 교체할 수 없는 상황 — Python 버전의 PermissionError 폴백에 대응.
	Scenario(t, "GIVEN 대상 rclone.exe 자리가 잠겨있어 직접 쓸 수 없음 WHEN 다운로드 THEN rclone_new.exe로 대신 저장하고 수동 교체 상태를 반환한다 (부정 케이스)", func(t *testing.T) {
		zipData := buildFakeRcloneZip(t, []byte("fake_exe_v2"))
		srv := givenVerifiedRcloneRelease(t, zipData)

		destDir := t.TempDir()
		givenRcloneExeInUse(t, destDir)

		status, err := whenFetchedAndInstalled(srv.Client(), destDir, "1.65.0")
		thenNoError(t, err)
		if status != DownloadStatusManual {
			t.Errorf("상태 = %q, 기대값 %q", status, DownloadStatusManual)
		}

		data, err := os.ReadFile(filepath.Join(destDir, "rclone_new.exe"))
		if err != nil {
			t.Fatalf("rclone_new.exe 폴백 파일이 기록됐어야 함: %v", err)
		}
		if string(data) != "fake_exe_v2" {
			t.Errorf("rclone_new.exe 내용 = %q, 기대값 %q", data, "fake_exe_v2")
		}
	})

	// 부정 케이스: 다운로드한 zip 안에 정작 rclone.exe가 없는 손상/변조 상황.
	Scenario(t, "GIVEN 다운로드한 zip 안에 rclone.exe가 없음 WHEN 다운로드 THEN 오류를 반환한다 (부정 케이스)", func(t *testing.T) {
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		_, _ = zw.Create("readme.txt")
		zw.Close()

		srv := givenVerifiedRcloneRelease(t, buf.Bytes())

		if _, err := whenFetchedAndInstalled(srv.Client(), t.TempDir(), "1.65.0"); err == nil {
			t.Errorf("zip에 rclone.exe가 없으면 오류가 나야 함")
		}
	})
}

// givenRcloneExeInUse는 destDir/rclone.exe를 바꾸려는 rename이 Windows의
// "실행 중인 파일" 거부처럼 실패하게 만든다(다른 이름으로의 rename은 그대로 된다).
func givenRcloneExeInUse(t *testing.T, destDir string) {
	t.Helper()
	locked := filepath.Join(destDir, "rclone.exe")
	orig := renameFile
	renameFile = func(from, to string) error {
		if to == locked {
			return &os.LinkError{Op: "rename", Old: from, New: to, Err: errExeInUse}
		}
		return orig(from, to)
	}
	t.Cleanup(func() { renameFile = orig })
}

func thenOnlyFiles(t *testing.T, dir string, want ...string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range entries {
		got = append(got, e.Name())
	}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("폴더 내용 = %v, 기대값 %v", got, want)
	}
}

func TestInstallRcloneExe(t *testing.T) {
	Scenario(t, "GIVEN 기존 rclone.exe WHEN 새 exe 설치 THEN 내용이 바뀌고 임시 파일이 남지 않는다", func(t *testing.T) {
		dir := t.TempDir()
		target := filepath.Join(dir, "rclone.exe")
		_ = os.WriteFile(target, []byte("old"), 0o755)

		status, err := InstallRcloneExe(dir, []byte("new"))

		thenNoError(t, err)
		if status != DownloadStatusInstalled {
			t.Errorf("상태 = %q", status)
		}
		if data, _ := os.ReadFile(target); string(data) != "new" {
			t.Errorf("rclone.exe 내용 = %q", data)
		}
		thenOnlyFiles(t, dir, "rclone.exe")
	})

	Scenario(t, "GIVEN 교체가 잠김이 아닌 이유로 실패함 WHEN 설치 THEN 그 오류를 돌려주고 기존 rclone.exe는 그대로이며 rclone_new.exe도 만들지 않는다 (#23 회귀 테스트)", func(t *testing.T) {
		dir := t.TempDir()
		target := filepath.Join(dir, "rclone.exe")
		_ = os.WriteFile(target, []byte("old"), 0o755)
		diskFull := errors.New("disk full")
		orig := renameFile
		renameFile = func(from, to string) error { return diskFull }
		t.Cleanup(func() { renameFile = orig })

		status, err := InstallRcloneExe(dir, []byte("new"))

		if !errors.Is(err, diskFull) || status != "" {
			t.Fatalf("오류를 그대로 돌려줘야 함: status=%q err=%v", status, err)
		}
		if data, _ := os.ReadFile(target); string(data) != "old" {
			t.Errorf("기존 rclone.exe가 바뀜: %q", data)
		}
		thenOnlyFiles(t, dir, "rclone.exe")
	})

	Scenario(t, "GIVEN 설치 폴더가 없음 WHEN 설치 THEN 수동 교체가 아니라 오류를 돌려준다 (부정 케이스)", func(t *testing.T) {
		status, err := InstallRcloneExe(filepath.Join(t.TempDir(), "gone"), []byte("new"))
		if err == nil || status == DownloadStatusManual {
			t.Fatalf("없는 폴더는 오류여야 함: status=%q err=%v", status, err)
		}
	})

	Scenario(t, "GIVEN rclone.exe가 실행 중이라 교체가 거부됨 WHEN 설치 THEN 기존 rclone.exe는 그대로 두고 rclone_new.exe로 저장한다", func(t *testing.T) {
		dir := t.TempDir()
		target := filepath.Join(dir, "rclone.exe")
		_ = os.WriteFile(target, []byte("old"), 0o755)
		givenRcloneExeInUse(t, dir)

		status, err := InstallRcloneExe(dir, []byte("new"))

		thenNoError(t, err)
		if status != DownloadStatusManual {
			t.Errorf("상태 = %q", status)
		}
		if data, _ := os.ReadFile(target); string(data) != "old" {
			t.Errorf("기존 rclone.exe가 바뀜: %q", data)
		}
		thenOnlyFiles(t, dir, "rclone.exe", "rclone_new.exe")
	})
}

// zipEntry는 테스트용 zip에 넣을 항목 하나다. 이름이 "/"로 끝나면
// 디렉터리 항목으로 만든다.
type zipEntry struct {
	name    string
	content string
}

func buildZip(t *testing.T, entries ...zipEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range entries {
		w, err := zw.Create(e.name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(e.content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestExtractFileFromZip(t *testing.T) {
	Scenario(t, "GIVEN 이름이 rclone.exe로 끝나는 다른 파일이 진짜 rclone.exe보다 앞에 있음 WHEN 추출 THEN 파일 이름이 정확히 같은 항목을 고른다 (부정 케이스)", func(t *testing.T) {
		data := buildZip(t,
			zipEntry{"rclone-v1.65.0-windows-amd64/xrclone.exe", "decoy"},
			zipEntry{"rclone-v1.65.0-windows-amd64/rclone.exe", "real"},
		)

		got, err := extractFileFromZip(data, "rclone.exe")
		thenNoError(t, err)
		if string(got) != "real" {
			t.Errorf("추출 내용 = %q, 기대값 %q", got, "real")
		}
	})

	Scenario(t, "GIVEN 이름이 rclone.exe로 끝나기만 하는 파일만 있음 WHEN 추출 THEN 오류를 반환한다 (부정 케이스)", func(t *testing.T) {
		data := buildZip(t, zipEntry{"dir/xrclone.exe", "decoy"})

		if _, err := extractFileFromZip(data, "rclone.exe"); err == nil {
			t.Errorf("이름이 정확히 같은 파일이 없으면 오류가 나야 함")
		}
	})

	Scenario(t, "GIVEN rclone.exe라는 이름의 디렉터리 항목이 파일보다 앞에 있음 WHEN 추출 THEN 디렉터리는 건너뛰고 일반 파일을 고른다 (부정 케이스)", func(t *testing.T) {
		data := buildZip(t,
			zipEntry{"rclone.exe/", ""},
			zipEntry{"bin/rclone.exe", "real"},
		)

		got, err := extractFileFromZip(data, "rclone.exe")
		thenNoError(t, err)
		if string(got) != "real" {
			t.Errorf("추출 내용 = %q, 기대값 %q", got, "real")
		}
	})

	Scenario(t, "GIVEN Windows 구분자(\\)로 경로를 적은 zip WHEN 추출 THEN 마지막 이름으로 비교해 고른다", func(t *testing.T) {
		data := buildZip(t, zipEntry{`rclone-v1.65.0-windows-amd64\rclone.exe`, "real"})

		got, err := extractFileFromZip(data, "rclone.exe")
		thenNoError(t, err)
		if string(got) != "real" {
			t.Errorf("추출 내용 = %q, 기대값 %q", got, "real")
		}
	})
}

func TestExtractFileFromZipSkipsSymlink(t *testing.T) {
	Scenario(t, "GIVEN zip에 rclone.exe라는 이름의 심볼릭 링크 항목만 있음 WHEN 추출 THEN 일반 파일이 아니라 건너뛰고 오류를 반환한다 (부정 케이스)", func(t *testing.T) {
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		hdr := &zip.FileHeader{Name: "bin/rclone.exe", Method: zip.Store}
		hdr.SetMode(os.ModeSymlink | 0o777)
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte("/etc/passwd")); err != nil {
			t.Fatal(err)
		}
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}

		if _, err := extractFileFromZip(buf.Bytes(), "rclone.exe"); err == nil {
			t.Errorf("심볼릭 링크 항목만 있으면 오류가 나야 함")
		}
	})
}

// withSizeLimit은 다운로드·압축 해제 상한을 테스트용 작은 값으로 잠시
// 바꾼다 (실제 200MB를 만들지 않고 경계를 확인하기 위한 대역).
func withSizeLimit(t *testing.T, limit int64) {
	t.Helper()
	origDownload, origExtract := maxDownloadBytes, maxExtractedBytes
	maxDownloadBytes, maxExtractedBytes = limit, limit
	t.Cleanup(func() { maxDownloadBytes, maxExtractedBytes = origDownload, origExtract })
}

func serveBytes(t *testing.T, body []byte) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(body)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestDownloadSizeLimit(t *testing.T) {
	Scenario(t, "GIVEN 응답 크기가 상한과 정확히 같음 WHEN 내려받기 THEN 그대로 받는다 (경계값)", func(t *testing.T) {
		withSizeLimit(t, 16)
		srv := serveBytes(t, bytes.Repeat([]byte("a"), 16))

		got, err := httpGetBytes(srv.Client(), srv.URL)
		thenNoError(t, err)
		if len(got) != 16 {
			t.Errorf("받은 크기 = %d, 기대값 16", len(got))
		}
	})

	Scenario(t, "GIVEN 응답 크기가 상한보다 1바이트 큼 WHEN 내려받기 THEN 오류를 반환한다 (경계값/부정 케이스)", func(t *testing.T) {
		withSizeLimit(t, 16)
		srv := serveBytes(t, bytes.Repeat([]byte("a"), 17))

		if _, err := httpGetBytes(srv.Client(), srv.URL); err == nil {
			t.Errorf("상한을 넘는 응답은 오류가 나야 함")
		}
	})

	Scenario(t, "GIVEN Content-Length가 상한보다 큼 WHEN 내려받기 THEN 본문을 읽기 전에 오류를 반환한다 (부정 케이스)", func(t *testing.T) {
		withSizeLimit(t, 16)
		release := make(chan struct{})
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Length", "1000")
			w.Write([]byte("a"))
			w.(http.Flusher).Flush()
			<-release // 본문을 읽으려 하면 여기서 막혀 클라이언트 시간 제한에 걸린다
		}))
		t.Cleanup(srv.Close)
		t.Cleanup(func() { close(release) })
		client := srv.Client()
		client.Timeout = 2 * time.Second

		_, err := httpGetBytes(client, srv.URL)
		if err == nil || !strings.Contains(err.Error(), "too large") {
			t.Errorf("본문을 읽기 전에 크기 오류가 나야 함, 받은 오류: %v", err)
		}
	})

	Scenario(t, "GIVEN 크기를 미리 알리지 않는(chunked) 응답이 상한보다 큼 WHEN 내려받기 THEN 읽는 도중 오류를 반환한다 (부정 케이스)", func(t *testing.T) {
		withSizeLimit(t, 16)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.(http.Flusher).Flush() // 헤더를 먼저 보내 Content-Length 없이 chunked로 보낸다
			w.Write(bytes.Repeat([]byte("a"), 17))
		}))
		t.Cleanup(srv.Close)

		if _, err := httpGetBytes(srv.Client(), srv.URL); err == nil {
			t.Errorf("크기를 미리 알리지 않아도 상한을 넘으면 오류가 나야 함")
		}
	})

	Scenario(t, "GIVEN 압축을 풀면 상한과 정확히 같은 파일 WHEN 추출 THEN 그대로 꺼낸다 (경계값)", func(t *testing.T) {
		withSizeLimit(t, 1024)
		data := buildZip(t, zipEntry{"rclone.exe", strings.Repeat("a", 1024)})

		got, err := extractFileFromZip(data, "rclone.exe")
		thenNoError(t, err)
		if len(got) != 1024 {
			t.Errorf("추출 크기 = %d, 기대값 1024", len(got))
		}
	})

	Scenario(t, "GIVEN zip 헤더의 해제 크기는 작게 적혀 있지만 실제 데이터는 상한보다 큼 WHEN 추출 THEN 오류를 반환한다 (부정 케이스)", func(t *testing.T) {
		withSizeLimit(t, 1024)
		content := []byte(strings.Repeat("a", 4096))
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		w, err := zw.CreateRaw(&zip.FileHeader{
			Name:               "rclone.exe",
			Method:             zip.Store,
			CRC32:              crc32.ChecksumIEEE(content),
			CompressedSize64:   uint64(len(content)),
			UncompressedSize64: 10, // 실제보다 작게 속인 헤더
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(content); err != nil {
			t.Fatal(err)
		}
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}

		if _, err := extractFileFromZip(buf.Bytes(), "rclone.exe"); err == nil {
			t.Errorf("헤더가 속여도 실제 데이터가 상한을 넘으면 오류가 나야 함")
		}
	})

	Scenario(t, "GIVEN 압축을 풀면 상한보다 큰 파일(압축 폭탄) WHEN 추출 THEN 오류를 반환한다 (경계값/부정 케이스)", func(t *testing.T) {
		withSizeLimit(t, 1024)
		data := buildZip(t, zipEntry{"rclone.exe", strings.Repeat("a", 1025)})

		if _, err := extractFileFromZip(data, "rclone.exe"); err == nil {
			t.Errorf("풀린 크기가 상한을 넘으면 오류가 나야 함")
		}
	})
}

func TestDefaultSizeLimits(t *testing.T) {
	Scenario(t, "GIVEN 기본 설정 WHEN 상한 값을 확인 THEN 다운로드는 100MB, 압축 해제는 200MB다", func(t *testing.T) {
		if maxDownloadBytes != 100<<20 {
			t.Errorf("다운로드 상한 = %d, 기대값 %d", maxDownloadBytes, int64(100<<20))
		}
		if maxExtractedBytes != 200<<20 {
			t.Errorf("압축 해제 상한 = %d, 기대값 %d", maxExtractedBytes, int64(200<<20))
		}
	})
}

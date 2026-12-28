package engine

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// sha256Line은 sha256sum 출력과 같은 "<해시>  <이름>" 한 줄을 만든다.
func sha256Line(name string, data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]) + "  " + name + "\n"
}

// serveRelease는 릴리스 자산처럼 "/<이름>" 경로로 파일을 내주는
// 테스트 서버를 띄운다. 없는 이름은 404를 돌려준다.
func serveRelease(t *testing.T, files map[string][]byte) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, ok := files[strings.TrimPrefix(r.URL.Path, "/")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Write(data)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// givenRcloneReleaseAt은 rclone 릴리스 주소를 테스트 서버로 바꾼다.
func givenRcloneReleaseAt(t *testing.T, srv *httptest.Server) {
	t.Helper()
	orig := rcloneReleaseURLFn
	rcloneReleaseURLFn = func(version, asset string) string { return srv.URL + "/" + asset }
	t.Cleanup(func() { rcloneReleaseURLFn = orig })
}

// appRelease는 serveRelease 서버의 자산 두 개(업데이트 zip, SHA256SUMS)를
// ReleaseAsset으로 돌려준다.
func appRelease(srv *httptest.Server) (asset, sums ReleaseAsset) {
	return ReleaseAsset{Name: "RcloneManager.zip", DownloadURL: srv.URL + "/RcloneManager.zip"},
		ReleaseAsset{Name: SHA256SumsAssetName, DownloadURL: srv.URL + "/" + SHA256SumsAssetName}
}

func thenNoFiles(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		names := make([]string, len(entries))
		for i, e := range entries {
			names[i] = e.Name()
		}
		t.Errorf("검증에 실패하면 아무 파일도 쓰지 않아야 함, 남은 파일: %v", names)
	}
}

func TestParseSHA256Sums(t *testing.T) {
	hashA := strings.Repeat("a", 64)
	hashB := strings.Repeat("b", 64)

	Scenario(t, "GIVEN sha256sum 형식(텍스트 모드 공백 둘, 바이너리 모드 *)의 줄들 WHEN 읽기 THEN 파일 이름별 해시를 돌려준다", func(t *testing.T) {
		got, err := parseSHA256Sums([]byte(hashA + "  one.zip\n" + hashB + " *two.zip\n"))
		thenNoError(t, err)
		if got["one.zip"] != hashA || got["two.zip"] != hashB || len(got) != 2 {
			t.Errorf("읽은 결과 = %v", got)
		}
	})

	Scenario(t, "GIVEN 대문자 해시, 빈 줄, CRLF 줄바꿈 WHEN 읽기 THEN 해시를 소문자로 맞추고 빈 줄은 건너뛴다", func(t *testing.T) {
		got, err := parseSHA256Sums([]byte("\r\n" + strings.ToUpper(hashA) + "  one.zip\r\n\r\n"))
		thenNoError(t, err)
		if got["one.zip"] != hashA || len(got) != 1 {
			t.Errorf("읽은 결과 = %v", got)
		}
	})

	Scenario(t, "GIVEN 해시 길이가 틀리거나 16진수가 아닌 줄 WHEN 읽기 THEN 오류를 돌려준다 (부정 케이스)", func(t *testing.T) {
		for _, line := range []string{
			"abc  one.zip",
			strings.Repeat("g", 64) + "  one.zip",
			hashA,
			hashA + "one.zip",
		} {
			if _, err := parseSHA256Sums([]byte(line + "\n")); err == nil {
				t.Errorf("잘못된 줄 %q 은 오류가 나야 함", line)
			}
		}
	})

	Scenario(t, "GIVEN 텍스트 모드 줄과 바이너리 모드 줄이 섞여 있음 WHEN 읽기 THEN 둘 다 읽는다", func(t *testing.T) {
		got, err := parseSHA256Sums([]byte(hashA + " *one.zip\n" + hashB + "  two.zip\n" + hashA + " *three.zip\n"))
		thenNoError(t, err)
		if len(got) != 3 || got["one.zip"] != hashA || got["two.zip"] != hashB || got["three.zip"] != hashA {
			t.Errorf("읽은 결과 = %v", got)
		}
	})

	Scenario(t, "GIVEN 파일 이름에 공백이 들어 있음 WHEN 읽기 THEN 공백을 포함한 이름 그대로 읽는다 (경계값)", func(t *testing.T) {
		got, err := parseSHA256Sums([]byte(hashA + "  my file v2.zip\n"))
		thenNoError(t, err)
		if got["my file v2.zip"] != hashA || len(got) != 1 {
			t.Errorf("읽은 결과 = %v", got)
		}
	})

	Scenario(t, "GIVEN 같은 파일 이름이 서로 다른 해시로 두 번 나옴 WHEN 읽기 THEN 오류를 돌려준다 (부정 케이스)", func(t *testing.T) {
		if _, err := parseSHA256Sums([]byte(hashA + "  one.zip\n" + hashB + "  one.zip\n")); err == nil {
			t.Errorf("이름이 겹치면 오류가 나야 함")
		}
	})
}

func TestDownloadRcloneVerifiesChecksum(t *testing.T) {
	zipName := "rclone-v1.65.0-windows-amd64.zip"
	zipData := buildFakeRcloneZip(t, []byte("fake_exe"))

	Scenario(t, "GIVEN SHA256SUMS의 해시가 zip과 같음 WHEN 다운로드 THEN rclone.exe로 설치된다", func(t *testing.T) {
		srv := serveRelease(t, map[string][]byte{
			zipName:             zipData,
			SHA256SumsAssetName: []byte(sha256Line("other.zip", []byte("x")) + sha256Line(zipName, zipData)),
		})
		givenRcloneReleaseAt(t, srv)

		destDir := t.TempDir()
		status, err := whenFetchedAndInstalled(srv.Client(), destDir, "1.65.0")
		thenNoError(t, err)
		if status != DownloadStatusInstalled {
			t.Errorf("상태 = %q, 기대값 %q", status, DownloadStatusInstalled)
		}
		if data, _ := os.ReadFile(filepath.Join(destDir, "rclone.exe")); string(data) != "fake_exe" {
			t.Errorf("rclone.exe 내용 = %q", data)
		}
	})

	Scenario(t, "GIVEN SHA256SUMS의 해시가 zip과 다름(변조) WHEN 다운로드 THEN 오류를 돌려주고 아무 파일도 쓰지 않는다 (부정 케이스)", func(t *testing.T) {
		srv := serveRelease(t, map[string][]byte{
			zipName:             zipData,
			SHA256SumsAssetName: []byte(sha256Line(zipName, []byte("something else"))),
		})
		givenRcloneReleaseAt(t, srv)

		destDir := t.TempDir()
		_, err := whenFetchedAndInstalled(srv.Client(), destDir, "1.65.0")
		if err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
			t.Errorf("해시가 다르면 checksum mismatch 오류가 나야 함, got %v", err)
		}
		thenNoFiles(t, destDir)
	})

	Scenario(t, "GIVEN 릴리스에 SHA256SUMS가 없음 WHEN 다운로드 THEN 오류를 돌려주고 아무 파일도 쓰지 않는다 (부정 케이스)", func(t *testing.T) {
		srv := serveRelease(t, map[string][]byte{zipName: zipData})
		givenRcloneReleaseAt(t, srv)

		destDir := t.TempDir()
		if _, err := whenFetchedAndInstalled(srv.Client(), destDir, "1.65.0"); err == nil {
			t.Errorf("SHA256SUMS가 없으면 오류가 나야 함")
		}
		thenNoFiles(t, destDir)
	})

	Scenario(t, "GIVEN SHA256SUMS에 이 zip 이름이 없음 WHEN 다운로드 THEN 오류를 돌려주고 아무 파일도 쓰지 않는다 (부정 케이스)", func(t *testing.T) {
		srv := serveRelease(t, map[string][]byte{
			zipName:             zipData,
			SHA256SumsAssetName: []byte(sha256Line("rclone-v1.65.0-linux-amd64.zip", zipData)),
		})
		givenRcloneReleaseAt(t, srv)

		destDir := t.TempDir()
		_, err := whenFetchedAndInstalled(srv.Client(), destDir, "1.65.0")
		if err == nil || !strings.Contains(err.Error(), "no checksum") {
			t.Errorf("이름이 없으면 no checksum 오류가 나야 함, got %v", err)
		}
		thenNoFiles(t, destDir)
	})
}

func TestDownloadAppUpdateVerifiesChecksum(t *testing.T) {
	zipData := buildFakeAppZip(t, []byte("new-exe-bytes"))

	Scenario(t, "GIVEN SHA256SUMS의 해시가 업데이트 zip과 같음 WHEN 업데이트 다운로드 THEN RcloneManager_new.exe로 추출된다", func(t *testing.T) {
		srv := serveRelease(t, map[string][]byte{
			"RcloneManager.zip": zipData,
			SHA256SumsAssetName: []byte(sha256Line("RcloneManager.zip", zipData)),
		})
		asset, sums := appRelease(srv)

		path, err := DownloadAppUpdate(srv.Client(), t.TempDir(), asset, sums)
		thenNoError(t, err)
		if data, _ := os.ReadFile(path); string(data) != "new-exe-bytes" {
			t.Errorf("추출 내용 = %q", data)
		}
	})

	Scenario(t, "GIVEN SHA256SUMS의 해시가 업데이트 zip과 다름(변조) WHEN 업데이트 다운로드 THEN 오류를 돌려주고 아무 파일도 쓰지 않는다 (부정 케이스)", func(t *testing.T) {
		srv := serveRelease(t, map[string][]byte{
			"RcloneManager.zip": zipData,
			SHA256SumsAssetName: []byte(sha256Line("RcloneManager.zip", []byte("tampered"))),
		})
		asset, sums := appRelease(srv)

		destDir := t.TempDir()
		_, err := DownloadAppUpdate(srv.Client(), destDir, asset, sums)
		if err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
			t.Errorf("해시가 다르면 checksum mismatch 오류가 나야 함, got %v", err)
		}
		thenNoFiles(t, destDir)
	})

	Scenario(t, "GIVEN SHA256SUMS 주소가 비어 있음(릴리스에 체크섬 파일 없음) WHEN 업데이트 다운로드 THEN 아무것도 받지 않고 오류를 돌려준다 (부정 케이스)", func(t *testing.T) {
		requests := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests++
			w.Write(zipData)
		}))
		t.Cleanup(srv.Close)

		destDir := t.TempDir()
		asset := ReleaseAsset{Name: "RcloneManager.zip", DownloadURL: srv.URL + "/RcloneManager.zip"}
		if _, err := DownloadAppUpdate(srv.Client(), destDir, asset, ReleaseAsset{}); err == nil {
			t.Errorf("SHA256SUMS가 없으면 오류가 나야 함")
		}
		if requests != 0 {
			t.Errorf("체크섬 파일이 없으면 업데이트 zip을 받지 않아야 함, 요청 %d번", requests)
		}
		thenNoFiles(t, destDir)
	})

	Scenario(t, "GIVEN SHA256SUMS 다운로드가 404 WHEN 업데이트 다운로드 THEN 오류를 돌려주고 아무 파일도 쓰지 않는다 (부정 케이스)", func(t *testing.T) {
		srv := serveRelease(t, map[string][]byte{"RcloneManager.zip": zipData})
		asset, sums := appRelease(srv)

		destDir := t.TempDir()
		if _, err := DownloadAppUpdate(srv.Client(), destDir, asset, sums); err == nil {
			t.Errorf("SHA256SUMS를 못 받으면 오류가 나야 함")
		}
		thenNoFiles(t, destDir)
	})
}

func withSHA256SumsLimit(t *testing.T, limit int64) {
	t.Helper()
	orig := maxSHA256SumsBytes
	maxSHA256SumsBytes = limit
	t.Cleanup(func() { maxSHA256SumsBytes = orig })
}

func TestSHA256SumsSizeLimit(t *testing.T) {
	zipData := buildFakeAppZip(t, []byte("new-exe-bytes"))
	sumsData := []byte(sha256Line("RcloneManager.zip", zipData))

	Scenario(t, "GIVEN SHA256SUMS 크기가 상한과 정확히 같음 WHEN 업데이트 다운로드 THEN 그대로 검증해 설치한다 (경계값)", func(t *testing.T) {
		withSHA256SumsLimit(t, int64(len(sumsData)))
		srv := serveRelease(t, map[string][]byte{"RcloneManager.zip": zipData, SHA256SumsAssetName: sumsData})
		asset, sums := appRelease(srv)

		_, err := DownloadAppUpdate(srv.Client(), t.TempDir(), asset, sums)
		thenNoError(t, err)
	})

	Scenario(t, "GIVEN SHA256SUMS가 상한보다 1바이트 큼 WHEN 업데이트 다운로드 THEN 오류를 돌려주고 아무 파일도 쓰지 않는다 (경계값/부정 케이스)", func(t *testing.T) {
		withSHA256SumsLimit(t, int64(len(sumsData))-1)
		srv := serveRelease(t, map[string][]byte{"RcloneManager.zip": zipData, SHA256SumsAssetName: sumsData})
		asset, sums := appRelease(srv)

		destDir := t.TempDir()
		if _, err := DownloadAppUpdate(srv.Client(), destDir, asset, sums); err == nil {
			t.Errorf("SHA256SUMS가 상한을 넘으면 오류가 나야 함")
		}
		thenNoFiles(t, destDir)
	})

	Scenario(t, "GIVEN 기본 설정 WHEN SHA256SUMS 상한 확인 THEN 1MB다", func(t *testing.T) {
		if maxSHA256SumsBytes != 1<<20 {
			t.Errorf("SHA256SUMS 상한 = %d, 기대값 %d", maxSHA256SumsBytes, int64(1<<20))
		}
	})
}

func TestDownloadAppUpdateTruncatedZip(t *testing.T) {
	Scenario(t, "GIVEN SHA256SUMS는 정상인데 zip 응답이 Content-Length보다 짧게 끊김 WHEN 업데이트 다운로드 THEN 오류를 돌려주고 아무 파일도 쓰지 않는다 (부정 케이스)", func(t *testing.T) {
		zipData := buildFakeAppZip(t, []byte("new-exe-bytes"))
		sumsData := []byte(sha256Line("RcloneManager.zip", zipData))
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, SHA256SumsAssetName) {
				w.Write(sumsData)
				return
			}
			w.Header().Set("Content-Length", strconv.Itoa(len(zipData)))
			w.Write(zipData[:len(zipData)/2]) // 절반만 보내고 연결을 닫는다
		}))
		t.Cleanup(srv.Close)
		asset, sums := appRelease(srv)

		destDir := t.TempDir()
		if _, err := DownloadAppUpdate(srv.Client(), destDir, asset, sums); err == nil {
			t.Errorf("zip 응답이 끊기면 오류가 나야 함")
		}
		thenNoFiles(t, destDir)
	})
}

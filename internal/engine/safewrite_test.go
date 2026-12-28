package engine

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

// ── 키워드 ──

// givenRenameHook는 engine의 파일 이름 바꾸기를 hook으로 대신한다.
func givenRenameHook(t *testing.T, hook func(from, to string) error) {
	t.Helper()
	orig := renameFile
	renameFile = hook
	t.Cleanup(func() { renameFile = orig })
}

func thenContent(t *testing.T, path, want string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil || string(data) != want {
		t.Errorf("%s 내용 = %q (%v), 기대값 %q", filepath.Base(path), data, err, want)
	}
}

// givenVerifiedAppRelease는 exe를 담은 업데이트 zip과 맞는 SHA256SUMS를 내준다.
func givenVerifiedAppRelease(t *testing.T, exe []byte) (ReleaseAsset, ReleaseAsset, *http.Client) {
	t.Helper()
	zipData := buildFakeAppZip(t, exe)
	srv := serveRelease(t, map[string][]byte{
		"RcloneManager.zip": zipData,
		SHA256SumsAssetName: []byte(sha256Line("RcloneManager.zip", zipData)),
	})
	asset, sums := appRelease(srv)
	return asset, sums, srv.Client()
}

func TestLoadCannotPreserveCorruptedConfig(t *testing.T) {
	Scenario(t, "GIVEN 손상된 mounts.json, 백업 없음, 이름 바꾸기 실패 WHEN 불러옴 THEN 오류를 돌려줘 원본을 먼저 보존하게 하고 원본은 그대로다 (#50 회귀 테스트)", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "mounts.json")
		givenExistingFile(t, path, "{broken")
		locked := errors.New("locked")
		givenRenameHook(t, func(string, string) error { return locked })

		cfg, err := givenStoreAt(dir).Load()

		if !errors.Is(err, locked) {
			t.Errorf("이름 바꾸기 실패가 오류로 전달돼야 함: %v", err)
		}
		if len(cfg.Mounts) != 0 {
			t.Errorf("기본 설정이어야 함: %+v", cfg)
		}
		thenContent(t, path, "{broken")
	})
}

func TestDownloadAppUpdateWritesThroughTempFile(t *testing.T) {
	Scenario(t, "GIVEN 앱 업데이트 WHEN 새 exe를 씀 THEN 같은 폴더의 임시 파일에 다 쓴 뒤 이름을 바꿔 RcloneManager_new.exe가 된다 (#51 회귀 테스트)", func(t *testing.T) {
		asset, sums, client := givenVerifiedAppRelease(t, []byte("new app"))
		destDir := t.TempDir()
		var tempContent string
		givenRenameHook(t, func(from, to string) error {
			if filepath.Dir(from) != destDir || to != filepath.Join(destDir, "RcloneManager_new.exe") {
				t.Errorf("이름 바꾸기 %q → %q", from, to)
			}
			data, _ := os.ReadFile(from)
			tempContent = string(data)
			return os.Rename(from, to)
		})

		got, err := DownloadAppUpdate(client, destDir, asset, sums)

		thenNoError(t, err)
		if tempContent != "new app" {
			t.Errorf("이름을 바꾸기 전 임시 파일 내용 = %q", tempContent)
		}
		thenContent(t, got, "new app")
		thenOnlyFiles(t, destDir, "RcloneManager_new.exe")
	})

	Scenario(t, "GIVEN 이전에 받아 둔 RcloneManager_new.exe WHEN 새 exe로 바꾸기가 실패 THEN 오류이고 이전 파일은 그대로이며 임시 파일이 남지 않는다 (부정 케이스)", func(t *testing.T) {
		asset, sums, client := givenVerifiedAppRelease(t, []byte("new app"))
		destDir := t.TempDir()
		previous := filepath.Join(destDir, "RcloneManager_new.exe")
		givenExistingFile(t, previous, "old download")
		diskError := errors.New("disk error")
		givenRenameHook(t, func(string, string) error { return diskError })

		_, err := DownloadAppUpdate(client, destDir, asset, sums)

		if !errors.Is(err, diskError) {
			t.Errorf("오류를 돌려줘야 함: %v", err)
		}
		thenContent(t, previous, "old download")
		thenOnlyFiles(t, destDir, "RcloneManager_new.exe")
	})
}

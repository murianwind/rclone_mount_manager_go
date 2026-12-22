package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

// ── 키워드 ──

// givenStoreAt는 dir을 대상 디렉토리로 하는 Store를 만든다.
func givenStoreAt(dir string) Store { return Store{Dir: dir} }

// givenExistingFile은 테스트 시작 전 미리 파일을 하나 만들어둔다
// (손상된 mounts.json, 백업 파일 등 사전 상태를 준비할 때 사용).
func givenExistingFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// givenStoreWithLog는 남긴 로그를 모아 두는 Store를 만든다.
func givenStoreWithLog(dir string) (Store, *[]string) {
	var logs []string
	return Store{Dir: dir, Log: func(level, msg string) { logs = append(logs, level+" "+msg) }}, &logs
}

// thenLogged는 level로 시작하고 want를 담은 로그 줄이 있는지 확인한다.
func thenLogged(t *testing.T, logs []string, level, want string) {
	t.Helper()
	for _, l := range logs {
		if strings.HasPrefix(l, level+" ") && strings.Contains(l, want) {
			return
		}
	}
	t.Errorf("%s 로그에 %q 가 있어야 함, 남은 로그: %q", level, want, logs)
}

// thenNoLogContaining은 want를 담은 로그 줄이 하나도 없는지 확인한다.
func thenNoLogContaining(t *testing.T, logs []string, want string) {
	t.Helper()
	for _, l := range logs {
		if strings.Contains(l, want) {
			t.Errorf("로그에 %q 가 있으면 안 됨: %q", want, l)
		}
	}
}

// givenUnreadableConfig는 mounts.json 자리에 디렉터리를 만들어 읽을 수 없는
// 설정 파일을 흉내 낸다(권한·잠금과 달리 OS와 실행 계정에 상관없이 재현됨).
func givenUnreadableConfig(t *testing.T, dir string) string {
	t.Helper()
	path := filepath.Join(dir, "mounts.json")
	if err := os.Mkdir(path, 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func thenErrorContains(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("오류에 %q 가 담겨야 함, 실제: %v", want, err)
	}
}

// thenStillDirectory는 읽지 못한 원본이 옮겨지거나 덮어써지지 않고 그 자리에
// 그대로 있는지 확인한다.
func thenStillDirectory(t *testing.T, path string) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil || !info.IsDir() {
		t.Errorf("%s 는 그대로 남아 있어야 함 (stat: %v)", path, err)
	}
}

func thenNoCorruptedCopy(t *testing.T, dir string) {
	t.Helper()
	matches, _ := filepath.Glob(filepath.Join(dir, "mounts.json.corrupted-*"))
	if len(matches) != 0 {
		t.Errorf("손상 파일로 옮기면 안 됨: %v", matches)
	}
}

// whenSavedConcurrently는 같은 dir을 가리키는 Store 값을 n개 만들어 동시에
// 저장하고, 각 저장의 오류를 돌려준다. 저장 i는 remote 이름이 "m<i>"인
// 마운트 하나를 담는다.
func whenSavedConcurrently(dir string, n int) []error {
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			errs[i] = givenStoreAt(dir).Save(Config{Mounts: []Mount{{Remote: fmt.Sprintf("m%d", i)}}})
		}(i)
	}
	wg.Wait()
	return errs
}

// thenNoTempFiles는 저장이 끝난 뒤 dir에 임시 파일(*.tmp)이 남지 않았는지
// 확인한다.
func thenNoTempFiles(t *testing.T, dir string) {
	t.Helper()
	matches, _ := filepath.Glob(filepath.Join(dir, "*.tmp*"))
	if len(matches) != 0 {
		t.Errorf("임시 파일이 남으면 안 됨: %v", matches)
	}
}

// givenTempFileAged는 수정 시각이 age만큼 지난 임시 파일을 만든다.
func givenTempFileAged(t *testing.T, path string, age time.Duration) {
	t.Helper()
	givenExistingFile(t, path, "{")
	when := time.Now().Add(-age)
	if err := os.Chtimes(path, when, when); err != nil {
		t.Fatal(err)
	}
}

func whenLoaded(s Store) (Config, error) { return s.Load() }

func whenSaved(s Store, cfg Config) error { return s.Save(cfg) }

func thenNoError(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("예상치 못한 오류: %v", err)
	}
}

func thenMountCount(t *testing.T, cfg Config, want int) {
	t.Helper()
	if len(cfg.Mounts) != want {
		t.Errorf("마운트 개수 = %d, 기대값 %d (%+v)", len(cfg.Mounts), want, cfg.Mounts)
	}
}

func TestLoad(t *testing.T) {
	Scenario(t, "GIVEN mounts.json 파일이 아예 없음 WHEN 로드 THEN 빈 기본값을 반환한다", func(t *testing.T) {
		s := givenStoreAt(t.TempDir())
		cfg, err := whenLoaded(s)
		thenNoError(t, err)
		thenMountCount(t, cfg, 0)
	})

	Scenario(t, "GIVEN mounts.json이 손상됐고 백업도 없음 WHEN 로드 THEN 기본값을 반환하고 손상 파일은 삭제하지 않고 보존한다 (부정 케이스)", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "mounts.json")
		givenExistingFile(t, path, "{bad")

		cfg, err := whenLoaded(givenStoreAt(dir))
		thenNoError(t, err)
		thenMountCount(t, cfg, 0)

		// 원본 mounts.json은 사라져야 하지만(rename), 조용히 삭제되면 안 된다.
		if _, err := os.Stat(path); err == nil {
			t.Errorf("손상된 mounts.json이 다른 이름으로 옮겨졌어야 하는데 그대로 남아있음")
		}
		matches, _ := filepath.Glob(filepath.Join(dir, "mounts.json.corrupted-*"))
		if len(matches) != 1 {
			t.Errorf("보존된 손상 파일이 정확히 1개여야 하는데 %v", matches)
		}
	})

	Scenario(t, "GIVEN mounts.json은 손상됐지만 mounts.json.bak은 정상 WHEN 로드 THEN 백업에서 자동 복구한다", func(t *testing.T) {
		dir := t.TempDir()
		givenExistingFile(t, filepath.Join(dir, "mounts.json"), "{bad")
		givenExistingFile(t, filepath.Join(dir, "mounts.json.bak"), `{"mounts":[{"remote":"backup-ok"}]}`)

		cfg, err := whenLoaded(givenStoreAt(dir))
		thenNoError(t, err)
		thenMountCount(t, cfg, 1)
		if cfg.Mounts[0].Remote != "backup-ok" {
			t.Errorf("백업에서 복구된 리모트 = %q, 기대값 %q", cfg.Mounts[0].Remote, "backup-ok")
		}
	})

	// 부정 케이스: 원본도 백업도 둘 다 손상된, 복구 불가능한 최악의 상황.
	Scenario(t, "GIVEN mounts.json과 백업 둘 다 손상됨 WHEN 로드 THEN 원본을 보존한 채 기본값을 반환한다 (복구 불가 시나리오)", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "mounts.json")
		givenExistingFile(t, path, "{bad")
		givenExistingFile(t, filepath.Join(dir, "mounts.json.bak"), "{also bad")

		cfg, err := whenLoaded(givenStoreAt(dir))
		thenNoError(t, err)
		thenMountCount(t, cfg, 0)
		if _, err := os.Stat(path); err == nil {
			t.Errorf("손상된 원본이 그대로 남아있으면 안 됨 (다른 이름으로 옮겨졌어야 함)")
		}
	})

	// 이슈 #5: 파싱만 실패했을 때 로그에 <nil> 대신 실제 오류가 남아야 한다.
	Scenario(t, "GIVEN mounts.json의 JSON이 깨짐 WHEN 로드 THEN 파싱 실패 로그에 실제 JSON 오류가 담긴다 (부정 케이스)", func(t *testing.T) {
		dir := t.TempDir()
		givenExistingFile(t, filepath.Join(dir, "mounts.json"), "{bad")
		s, logs := givenStoreWithLog(dir)

		_, err := whenLoaded(s)
		thenNoError(t, err)

		wantErr := json.Unmarshal([]byte("{bad"), &Config{})
		thenLogged(t, *logs, "ERROR", "mounts.json 파싱 실패: "+wantErr.Error())
		thenNoLogContaining(t, *logs, "<nil>")
	})

	Scenario(t, "GIVEN mounts.json과 백업 둘 다 JSON이 깨짐 WHEN 로드 THEN 백업 쪽 실제 JSON 오류도 로그에 담긴다 (부정 케이스)", func(t *testing.T) {
		dir := t.TempDir()
		givenExistingFile(t, filepath.Join(dir, "mounts.json"), "{bad")
		givenExistingFile(t, filepath.Join(dir, "mounts.json.bak"), "{also bad")
		s, logs := givenStoreWithLog(dir)

		_, err := whenLoaded(s)
		thenNoError(t, err)
		wantErr := json.Unmarshal([]byte("{also bad"), &Config{})
		thenLogged(t, *logs, "ERROR", "mounts.json.bak 사용 불가: "+wantErr.Error())
	})

	Scenario(t, "GIVEN mounts.json은 깨졌고 백업은 정상 WHEN 로드 THEN 백업 내용으로 복구하고 원본의 실제 JSON 오류를 로그에 남긴다", func(t *testing.T) {
		dir := t.TempDir()
		givenExistingFile(t, filepath.Join(dir, "mounts.json"), "{bad")
		givenExistingFile(t, filepath.Join(dir, "mounts.json.bak"), `{"mounts":[{"remote":"backup-ok"}]}`)
		s, logs := givenStoreWithLog(dir)

		cfg, err := whenLoaded(s)
		thenNoError(t, err)
		thenMountCount(t, cfg, 1)
		wantErr := json.Unmarshal([]byte("{bad"), &Config{})
		thenLogged(t, *logs, "ERROR", "mounts.json 파싱 실패: "+wantErr.Error())
		thenLogged(t, *logs, "INFO", "mounts.json.bak 으로 자동 복구 완료")
		thenNoLogContaining(t, *logs, "<nil>")
	})

	Scenario(t, "GIVEN mounts.json은 깨졌고 백업 파일이 없음 WHEN 로드 THEN 백업 관련 로그는 남기지 않는다", func(t *testing.T) {
		dir := t.TempDir()
		givenExistingFile(t, filepath.Join(dir, "mounts.json"), "{bad")
		s, logs := givenStoreWithLog(dir)

		_, err := whenLoaded(s)
		thenNoError(t, err)
		thenNoLogContaining(t, *logs, "mounts.json.bak")
	})

	Scenario(t, "GIVEN mounts.json을 읽을 수 없음(디렉터리)이고 백업 없음 WHEN 로드 THEN 원본을 그대로 두고 기본값과 실제 읽기 오류를 돌려준다 (부정 케이스)", func(t *testing.T) {
		dir := t.TempDir()
		path := givenUnreadableConfig(t, dir)
		s, logs := givenStoreWithLog(dir)

		cfg, err := whenLoaded(s)
		thenErrorContains(t, err, path)
		thenMountCount(t, cfg, 0)
		thenStillDirectory(t, path)
		thenNoCorruptedCopy(t, dir)
		thenNoLogContaining(t, *logs, "<nil>")
	})

	Scenario(t, "GIVEN mounts.json을 읽을 수 없고 백업은 정상 WHEN 로드 THEN 백업 내용으로 시작하되 원본을 덮어쓰지 않고 오류를 돌려준다", func(t *testing.T) {
		dir := t.TempDir()
		path := givenUnreadableConfig(t, dir)
		givenExistingFile(t, filepath.Join(dir, "mounts.json.bak"), `{"mounts":[{"remote":"backup-ok"}]}`)
		s, logs := givenStoreWithLog(dir)

		cfg, err := whenLoaded(s)
		thenErrorContains(t, err, path)
		thenMountCount(t, cfg, 1)
		thenStillDirectory(t, path)
		thenNoCorruptedCopy(t, dir)
		thenLogged(t, *logs, "INFO", "mounts.json.bak 설정으로 시작함")
	})

	Scenario(t, "GIVEN mounts.json을 읽을 수 없고 백업도 깨짐 WHEN 로드 THEN 원본을 그대로 두고 기본값과 오류를 돌려주며 백업 오류를 로그에 남긴다 (부정 케이스)", func(t *testing.T) {
		dir := t.TempDir()
		path := givenUnreadableConfig(t, dir)
		givenExistingFile(t, filepath.Join(dir, "mounts.json.bak"), "{also bad")
		s, logs := givenStoreWithLog(dir)

		cfg, err := whenLoaded(s)
		thenErrorContains(t, err, path)
		thenMountCount(t, cfg, 0)
		thenStillDirectory(t, path)
		thenNoCorruptedCopy(t, dir)
		wantErr := json.Unmarshal([]byte("{also bad"), &Config{})
		thenLogged(t, *logs, "ERROR", "mounts.json.bak 사용 불가: "+wantErr.Error())
	})

	Scenario(t, "GIVEN 정상적인 mounts.json (mounts 키 존재) WHEN 로드 THEN 있는 그대로 파싱된다", func(t *testing.T) {
		dir := t.TempDir()
		givenExistingFile(t, filepath.Join(dir, "mounts.json"), `{"mounts":[{"remote":"x"}],"remotes":[]}`)

		cfg, err := whenLoaded(givenStoreAt(dir))
		thenNoError(t, err)
		thenMountCount(t, cfg, 1)
	})
}

func TestSave(t *testing.T) {
	Scenario(t, "GIVEN 기존 파일이 없음 WHEN 저장 THEN 원자적으로(임시파일 없이) mounts.json이 생성된다", func(t *testing.T) {
		dir := t.TempDir()
		err := whenSaved(givenStoreAt(dir), Config{Mounts: []Mount{}})
		thenNoError(t, err)

		path := filepath.Join(dir, "mounts.json")
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("mounts.json이 생성됐어야 함: %v", err)
		}
		thenNoTempFiles(t, dir)
	})

	Scenario(t, "GIVEN 기존에 유효한 mounts.json이 있음 WHEN 새 설정을 저장 THEN 기존 내용이 .bak으로 백업되고 새 내용으로 교체된다", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "mounts.json")
		givenExistingFile(t, path, `{"mounts":[{"remote":"old"}]}`)

		err := whenSaved(givenStoreAt(dir), Config{Mounts: []Mount{{Remote: "new"}}})
		thenNoError(t, err)

		backup, err := os.ReadFile(filepath.Join(dir, "mounts.json.bak"))
		if err != nil {
			t.Fatalf("백업 파일이 있어야 함: %v", err)
		}
		var backupCfg Config
		if err := json.Unmarshal(backup, &backupCfg); err != nil {
			t.Fatalf("백업 파일이 유효한 JSON이 아님: %v", err)
		}
		if len(backupCfg.Mounts) != 1 || backupCfg.Mounts[0].Remote != "old" {
			t.Errorf("백업에는 옛 설정(old)이 들어있어야 하는데 %+v", backupCfg)
		}

		current, _ := os.ReadFile(path)
		var currentCfg Config
		_ = json.Unmarshal(current, &currentCfg)
		if len(currentCfg.Mounts) != 1 || currentCfg.Mounts[0].Remote != "new" {
			t.Errorf("mounts.json에는 새 설정(new)이 들어있어야 하는데 %+v", currentCfg)
		}
	})
	Scenario(t, "GIVEN 같은 디렉터리를 가리키는 Store 값 여러 개 WHEN 동시에 저장 THEN 모두 성공하고 mounts.json은 그중 하나의 온전한 내용이며 임시 파일이 남지 않는다", func(t *testing.T) {
		dir := t.TempDir()
		givenExistingFile(t, filepath.Join(dir, "mounts.json"), `{"mounts":[]}`)

		errs := whenSavedConcurrently(dir, 20)
		for i, err := range errs {
			if err != nil {
				t.Errorf("저장 %d 실패: %v", i, err)
			}
		}
		cfg, err := readConfigFile(filepath.Join(dir, "mounts.json"))
		thenNoError(t, err)
		thenMountCount(t, cfg, 1)
		if !regexp.MustCompile(`^m(1[0-9]|[0-9])$`).MatchString(cfg.Mounts[0].Remote) {
			t.Errorf("결과는 저장 20개 중 하나의 내용이어야 함, 실제 remote=%q", cfg.Mounts[0].Remote)
		}
		if _, err := readConfigFile(filepath.Join(dir, "mounts.json.bak")); err != nil {
			t.Errorf("백업도 온전한 JSON이어야 함: %v", err)
		}
		thenNoTempFiles(t, dir)
	})

	Scenario(t, "GIVEN mounts.json 자리에 비어 있지 않은 디렉터리 WHEN 저장 THEN 오류를 돌려주고 임시 파일을 남기지 않는다 (부정 케이스)", func(t *testing.T) {
		dir := t.TempDir()
		blocked := filepath.Join(dir, "mounts.json")
		if err := os.MkdirAll(filepath.Join(blocked, "inner"), 0o755); err != nil {
			t.Fatal(err)
		}

		err := whenSaved(givenStoreAt(dir), Config{Mounts: []Mount{}})
		if err == nil {
			t.Fatal("디렉터리 위로는 저장할 수 없으니 오류여야 함")
		}
		thenNoTempFiles(t, dir)
	})
	Scenario(t, "GIVEN mounts.json.bak 자리에 비어 있지 않은 디렉터리 WHEN 저장 THEN 본 파일은 저장되고 백업 실패는 WARN 로그만 남기며 오류는 없다", func(t *testing.T) {
		dir := t.TempDir()
		givenExistingFile(t, filepath.Join(dir, "mounts.json"), `{"mounts":[{"remote":"old"}]}`)
		if err := os.MkdirAll(filepath.Join(dir, "mounts.json.bak", "inner"), 0o755); err != nil {
			t.Fatal(err)
		}
		s, logs := givenStoreWithLog(dir)

		err := whenSaved(s, Config{Mounts: []Mount{{Remote: "new"}}})
		thenNoError(t, err)
		cfg, err := readConfigFile(filepath.Join(dir, "mounts.json"))
		thenNoError(t, err)
		if len(cfg.Mounts) != 1 || cfg.Mounts[0].Remote != "new" {
			t.Errorf("본 파일에는 새 설정이 있어야 함: %+v", cfg)
		}
		thenLogged(t, *logs, "WARN", "mounts.json.bak 백업 실패")
		thenNoTempFiles(t, dir)
	})

	Scenario(t, "GIVEN 오래된 임시 파일과 방금 만든 임시 파일이 남아 있음 WHEN 저장 THEN 오래된 것만 지우고 방금 것은 남긴다", func(t *testing.T) {
		dir := t.TempDir()
		stale := []string{"mounts.json.111.tmp", "mounts.json.bak.222.tmp", "mounts.json.tmp"}
		for _, name := range stale {
			givenTempFileAged(t, filepath.Join(dir, name), 2*time.Hour)
		}
		fresh := filepath.Join(dir, "mounts.json.333.tmp")
		givenTempFileAged(t, fresh, 0)

		err := whenSaved(givenStoreAt(dir), Config{Mounts: []Mount{}})
		thenNoError(t, err)
		for _, name := range stale {
			if _, err := os.Stat(filepath.Join(dir, name)); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("오래된 임시 파일 %s 는 지워져야 함 (stat: %v)", name, err)
			}
		}
		if _, err := os.Stat(fresh); err != nil {
			t.Errorf("다른 저장이 쓰는 중일 수 있는 방금 만든 임시 파일은 남아야 함: %v", err)
		}
	})
}

func TestIsLeftoverTempName(t *testing.T) {
	cases := []struct {
		name string
		want bool
	}{
		{"mounts.json.123.tmp", true},
		{"mounts.json.bak.456.tmp", true},
		{"mounts.json.tmp", true},     // older versions' fixed name
		{"mounts.json.bak.tmp", true}, // any mounts.json.*.tmp counts
		{"mounts.json", false},
		{"mounts.json.bak", false},
		{"mounts.json.corrupted-20261215_120000", false},
		{"mounts.json.tmp.txt", false},
		{"other.json.tmp", false},
	}
	for _, c := range cases {
		Scenario(t, fmt.Sprintf("GIVEN 파일 이름 %q WHEN 남은 임시 파일인지 판단 THEN %v", c.name, c.want), func(t *testing.T) {
			if got := isLeftoverTempName(c.name); got != c.want {
				t.Errorf("isLeftoverTempName(%q) = %v, 기대값 %v", c.name, got, c.want)
			}
		})
	}
}

func TestPreserveUnreadable(t *testing.T) {
	now := time.Date(2026, 12, 23, 6, 0, 0, 0, time.Local)

	Scenario(t, "GIVEN mounts.json을 읽을 수 있게 됨 WHEN 원본 보존 THEN 같은 내용의 복사본을 따로 남긴다 (#21)", func(t *testing.T) {
		dir := t.TempDir()
		_ = os.WriteFile(filepath.Join(dir, "mounts.json"), []byte(`{"mounts":[{"id":"orig"}]}`), 0o644)

		kept, err := Store{Dir: dir}.PreserveUnreadable(now)

		if err != nil || kept != filepath.Join(dir, "mounts.json.unreadable-20261223_060000") {
			t.Fatalf("kept=%q err=%v", kept, err)
		}
		if data, _ := os.ReadFile(kept); string(data) != `{"mounts":[{"id":"orig"}]}` {
			t.Errorf("복사본 내용 = %q", data)
		}
	})

	Scenario(t, "GIVEN mounts.json을 여전히 읽을 수 없음 WHEN 원본 보존 THEN 오류를 돌려준다 (부정 케이스)", func(t *testing.T) {
		dir := t.TempDir()
		_ = os.Mkdir(filepath.Join(dir, "mounts.json"), 0o755) // 읽기 실패를 재현

		if _, err := (Store{Dir: dir}).PreserveUnreadable(now); err == nil {
			t.Fatal("읽을 수 없는데 오류가 없음")
		}
	})

	Scenario(t, "GIVEN mounts.json이 없어짐 WHEN 원본 보존 THEN 남길 것이 없어 빈 경로와 nil이다 (경계 케이스)", func(t *testing.T) {
		kept, err := Store{Dir: t.TempDir()}.PreserveUnreadable(now)
		if kept != "" || err != nil {
			t.Fatalf("kept=%q err=%v", kept, err)
		}
	})
}

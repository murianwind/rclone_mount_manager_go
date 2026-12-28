package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Remote mirrors a parsed rclone.conf remote entry.
type Remote struct {
	Name string `json:"name"`
	Type string `json:"type"`
}

// Config mirrors the structure stored in mounts.json.
type Config struct {
	Remotes        []Remote `json:"remotes"`
	Mounts         []Mount  `json:"mounts"`
	RclonePath     string   `json:"rclone_path"`
	AutoMount      bool     `json:"auto_mount"`
	StartMinimized bool     `json:"start_minimized"`
	WindowWidth    float32  `json:"window_width"`
	WindowHeight   float32  `json:"window_height"`
}

// DefaultConfig mirrors the Python fallback default returned by load_config().
func DefaultConfig() Config {
	return Config{
		Remotes:        []Remote{},
		Mounts:         []Mount{},
		RclonePath:     "",
		AutoMount:      false,
		StartMinimized: false,
	}
}

// Store handles reading/writing mounts.json in a given directory, including
// the backup/corruption-recovery behavior of load_config/save_config.
type Store struct {
	// Dir is the directory containing mounts.json / mounts.json.bak.
	Dir string
	// Log receives diagnostic messages (level: "INFO"|"WARN"|"ERROR").
	// Optional — a nil Log is treated as a no-op, matching write_log's
	// "never let logging failures break the caller" behavior.
	Log func(level, message string)
}

func (s Store) configPath() string { return filepath.Join(s.Dir, "mounts.json") }
func (s Store) backupPath() string { return filepath.Join(s.Dir, "mounts.json.bak") }

func (s Store) log(level, msg string) {
	if s.Log != nil {
		s.Log(level, msg)
	}
}

// Load reads mounts.json, recovering from mounts.json.bak if the primary
// file is corrupt, and preserving (never deleting) a corrupted file that
// can't be recovered. Mirrors load_config().
//
// Recovery order:
//  1. mounts.json parses cleanly -> return it
//  2. parse fails -> try mounts.json.bak; on success, re-save it as the
//     new mounts.json and return it
//  3. backup missing/also corrupt -> rename the corrupted original to
//     mounts.json.corrupted-<timestamp> (kept for manual recovery) and
//     return DefaultConfig(). If the rename fails, the original stays where
//     it is and an error is returned, so it isn't saved over unpreserved
//
// A file that exists but can't be read (permissions, a lock, a directory in
// its place) may still hold a good config, so it is left exactly where it
// is: Load starts from mounts.json.bak (or DefaultConfig) without saving
// over it, and returns an error so the caller can tell the user.
func (s Store) Load() (Config, error) {
	path := s.configPath()
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return DefaultConfig(), nil
	}
	if err != nil {
		return s.loadWithoutPrimary(), fmt.Errorf("cannot read mounts.json, left it as is: %w", err)
	}

	cfg, err := parseConfig(data)
	if err == nil {
		return cfg, nil
	}
	s.log("ERROR", fmt.Sprintf("[설정] mounts.json 파싱 실패: %v", err))

	// 1차 복구: mounts.json.bak
	if bcfg, ok := s.readBackup(); ok {
		s.log("INFO", "[설정] mounts.json.bak 으로 자동 복구 완료")
		_ = s.Save(bcfg) // best-effort; failure here shouldn't block recovery
		return bcfg, nil
	}

	// 2차: 손상된 원본을 보존 (삭제하지 않고 타임스탬프 붙여 이름 변경)
	stamp := time.Now().Format("20060102_150405")
	corrupted := filepath.Join(s.Dir, fmt.Sprintf("mounts.json.corrupted-%s", stamp))
	if rerr := renameFile(path, corrupted); rerr != nil {
		// 원본이 그 자리에 남아 있으므로 오류를 돌려줘, 호출자가 저장하기 전에
		// 따로 보존하게 한다(PreserveUnreadable).
		s.log("ERROR", fmt.Sprintf("[설정] 손상 파일 보존 실패: %v", rerr))
		return DefaultConfig(), fmt.Errorf("mounts.json is corrupted and could not be set aside: %w", rerr)
	}
	s.log("WARN", fmt.Sprintf("[설정] 손상된 파일 보존: %s", corrupted))

	return DefaultConfig(), nil
}

// PreserveUnreadable copies mounts.json, as it is on disk now, to
// mounts.json.unreadable-<timestamp> so a later Save can't overwrite the
// only copy of a config that Load couldn't read (Save replaces mounts.json
// and, one save later, mounts.json.bak too). It returns the copy's path, or
// "" when mounts.json no longer exists and there is nothing to keep. An
// error means the file still can't be read, so nothing should be saved
// over it yet.
func (s Store) PreserveUnreadable(now time.Time) (string, error) {
	data, err := os.ReadFile(s.configPath())
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	dst := filepath.Join(s.Dir, "mounts.json.unreadable-"+now.Format("20060102_150405"))
	if err := writeFileAtomic(dst, data); err != nil {
		return "", err
	}
	return dst, nil
}

// loadWithoutPrimary picks the config to start from when mounts.json exists
// but can't be read. It never writes, so the unreadable file stays intact.
func (s Store) loadWithoutPrimary() Config {
	if bcfg, ok := s.readBackup(); ok {
		s.log("INFO", "[설정] mounts.json 을 읽을 수 없어 mounts.json.bak 설정으로 시작함 (원본은 그대로 둠)")
		return bcfg
	}
	return DefaultConfig()
}

// readBackup reads mounts.json.bak, logging why it couldn't be used (a read
// or JSON error) unless it simply doesn't exist.
func (s Store) readBackup() (Config, bool) {
	cfg, err := readConfigFile(s.backupPath())
	switch {
	case err == nil:
		return cfg, true
	case !errors.Is(err, fs.ErrNotExist): // a missing backup isn't worth logging
		s.log("ERROR", fmt.Sprintf("[설정] mounts.json.bak 사용 불가: %v", err))
	}
	return Config{}, false
}

// readConfigFile reads and parses one config file. The returned error is
// the read or JSON error itself, so the caller can log the real cause.
func readConfigFile(path string) (Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Config{}, err
	}
	return parseConfig(data)
}

// parseConfig decodes mounts.json content, normalising a missing mounts
// list to an empty one.
func parseConfig(data []byte) (Config, error) {
	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return Config{}, err
	}
	if cfg.Mounts == nil {
		cfg.Mounts = []Mount{}
	}
	return cfg, nil
}

// saveMu serialises Save across every Store value in the process. Store is
// a plain value type that gets copied around, so the lock can't live in it.
// It does not guard against a second running copy of the app: two processes
// can still interleave their backup and config writes, but each file is
// replaced atomically, so the last writer wins and nothing is left half
// written.
var saveMu sync.Mutex

// staleTempAge is how old a leftover temp file must be before Save deletes
// it. A newer one may belong to a save still running in another process.
const staleTempAge = time.Hour

// Save writes cfg to mounts.json atomically, backing up the previous valid
// file to mounts.json.bak first. Both files are written through
// writeFileAtomic, so a crash or power loss leaves either the old or the new
// content, never a partial file. Mirrors save_config().
func (s Store) Save(cfg Config) error {
	saveMu.Lock()
	defer saveMu.Unlock()

	path := s.configPath()
	s.removeStaleTempFiles()

	// 기존 파일이 유효한 JSON이면 백업 (손상된 파일로 백업을 덮어쓰지 않음)
	if existing, err := os.ReadFile(path); err == nil && json.Valid(existing) {
		if berr := writeFileAtomic(s.backupPath(), existing); berr != nil {
			s.log("WARN", fmt.Sprintf("[설정] mounts.json.bak 백업 실패: %v", berr))
		}
	}

	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(path, data)
}

// removeStaleTempFiles deletes temp files that a crashed save left behind
// (writeFileAtomic's "<name>.*.tmp" and the fixed mounts.json.tmp older
// versions used), as long as they are older than staleTempAge.
func (s Store) removeStaleTempFiles() {
	entries, err := os.ReadDir(s.Dir)
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-staleTempAge)
	for _, e := range entries {
		if e.IsDir() || !isLeftoverTempName(e.Name()) {
			continue
		}
		if info, err := e.Info(); err == nil && info.ModTime().Before(cutoff) {
			_ = os.Remove(filepath.Join(s.Dir, e.Name()))
		}
	}
}

// isLeftoverTempName reports whether name is a temp file Save may have left:
// "mounts.json.<random>.tmp", "mounts.json.bak.<random>.tmp" (both from
// writeFileAtomic) or the fixed "mounts.json.tmp" of older versions. Names
// are compared directly rather than with filepath.Glob, so brackets or other
// pattern characters in the folder path can't change what matches.
func isLeftoverTempName(name string) bool {
	return strings.HasPrefix(name, "mounts.json.") && strings.HasSuffix(name, ".tmp")
}

// writeFileAtomic writes data to a uniquely named temp file next to path,
// flushes it to disk, then renames it over path. The temp file is removed
// if any step fails.
func writeFileAtomic(path string, data []byte) (err error) {
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer func() {
		if err != nil {
			_ = os.Remove(tmp)
		}
	}()

	if _, err = f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err = f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	if err = os.Chmod(tmp, 0o644); err != nil { // CreateTemp makes 0600; keep the old mode
		return err
	}
	return os.Rename(tmp, path)
}

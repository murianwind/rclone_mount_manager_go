package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/widget"

	"github.com/Murianwind/rclone-manager-go/internal/engine"
)

// checkRcloneUpdate looks up the latest rclone (wiserain fork) release and
// compares it against the locally installed copy, offering to
// install/update as appropriate. manual=true (the version label was
// clicked) also reports "already up to date" / lookup errors; manual=false
// (a routine background check) stays quiet unless there's something to
// offer — same split as checkForUpdate for the app itself.
func (rm *rcloneManager) checkRcloneUpdate(manual bool) {
	end, ok := beginCheck(&rm.rcloneCheckBusy, &rm.rcloneInstalling, manual)
	if !ok {
		return
	}
	go rm.guard("rclone-update-check", func() {
		defer end()
		latest, err := engine.FetchLatestReleaseTag(nil, engine.RcloneReleaseAPI)
		if err != nil {
			rm.logf("ERROR", "[버전] rclone 릴리스 조회 실패: %v", err)
			if manual {
				fyne.Do(func() { dialog.ShowError(err, rm.win) })
			}
			return
		}

		exe, ok := rm.rcloneExePath()
		if !ok {
			if manual {
				fyne.Do(func() {
					dialog.ShowConfirm("rclone 설치",
						fmt.Sprintf("rclone v%s를 설치할까요?", latest),
						func(yes bool) {
							if yes {
								rm.installOrUpdateRclone(latest)
							}
						}, rm.win)
				})
			}
			return
		}

		local, ok := localRcloneVersionRaw(exe)
		if !ok {
			if manual {
				fyne.Do(func() {
					dialog.ShowInformation("rclone", "로컬 rclone 버전을 확인할 수 없습니다.", rm.win)
				})
			}
			return
		}

		if engine.CompareVersions(local, latest) >= 0 {
			if manual {
				fyne.Do(func() { dialog.ShowInformation("rclone", "이미 최신 버전입니다.", rm.win) })
			}
			return
		}

		active := rm.activeMountsSnapshot()
		fyne.Do(func() {
			rm.rcloneUpdateAvailable = true
			rm.updateTrayTooltip()
			msg := fmt.Sprintf("rclone v%s → v%s로 업데이트할까요?", local, latest)
			if len(active) > 0 {
				msg += "\n\n현재 마운트 중인 드라이브가 있습니다 — 업데이트 전 모두 해제하고, 완료 후 자동으로 다시 마운트합니다."
			}
			if !shouldOffer(manual, &rm.rcloneInstalling) {
				return
			}
			rm.showOffer(rcloneUpdateOfferKey, func() dialog.Dialog {
				return dialog.NewConfirm("rclone 업데이트", msg, func(yes bool) {
					if yes {
						rm.installOrUpdateRclone(latest)
					}
				}, rm.win)
			})
		})
	})
}

// localRcloneVersionRaw runs `rclone version` and returns the raw parsed
// version string (for comparison), separate from
// formatRcloneVersionLabel's display-formatted text.
func localRcloneVersionRaw(exe string) (string, bool) {
	cmd := exec.Command(exe, "version")
	engine.ConfigureBackgroundProcess(cmd)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", false
	}
	return engine.ParseLocalRcloneVersion(string(out))
}

// activeMountsSnapshot returns the Mount configs currently running, so
// they can be unmounted before an rclone update and remounted after.
func (rm *rcloneManager) activeMountsSnapshot() []engine.Mount {
	rm.activeMu.Lock()
	runningIDs := make(map[string]bool, len(rm.active))
	for id := range rm.active {
		runningIDs[id] = true
	}
	rm.activeMu.Unlock()

	var active []engine.Mount
	for _, m := range rm.cfgSnapshot().Mounts {
		if runningIDs[m.ID] {
			active = append(active, m)
		}
	}
	return active
}

// rcloneInstallDir is where installOrUpdateRclone puts rclone.exe: the
// folder of the configured rclone path if that folder still exists, else
// the app folder (the same fallback rcloneExePath uses when the configured
// file is gone — otherwise an install would keep aiming at a folder that
// was moved or deleted).
func rcloneInstallDir(appDir, configuredPath string) string {
	p := strings.TrimSpace(configuredPath)
	if p == "" {
		return appDir
	}
	dir := filepath.Dir(p)
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return appDir
	}
	return dir
}

// rcloneUpdateSteps are the actions runRcloneUpdate takes, as functions so
// the order and every failure path can be tested without a network, real
// files or rclone processes.
type rcloneUpdateSteps struct {
	fetch   func() ([]byte, error)       // download + verify (engine.FetchRclone)
	hold    func() (release func())      // stop new mounts from starting (holdMounts)
	active  func() []engine.Mount        // mounts running right now
	unmount func()                       // stop every running mount and wait
	install func([]byte) (string, error) // put rclone.exe in place (engine.InstallRcloneExe)
	remount func(engine.Mount)           // start one mount again
}

// runRcloneUpdate downloads and verifies first, so a network error or a
// checksum mismatch leaves every mount as it was. Only then does it hold
// new mounts, collect what is running *now* (not when the confirmation
// opened), stop those, install, release the hold and start them again —
// on success, on a manual-swap fallback and on an install error alike,
// since the old rclone.exe is still usable in the last two cases.
func runRcloneUpdate(s rcloneUpdateSteps) (status string, err error) {
	exeData, err := s.fetch()
	if err != nil {
		return "", err
	}
	release := s.hold()
	// If unmount or install panics (rm.guard recovers it), the hold must
	// not stay behind, or every mount would be refused until a restart.
	// release is safe to call twice.
	defer release()
	active := s.active()
	if len(active) > 0 {
		s.unmount()
	}
	status, err = s.install(exeData)
	release()
	for _, m := range active {
		s.remount(m)
	}
	return status, err
}

// installOrUpdateRclone downloads version, installs it, updates the
// configured rclone path and remounts what was running. See
// runRcloneUpdate for the order. Mirrors the Python version's
// _do_rc_down().
func (rm *rcloneManager) installOrUpdateRclone(version string) {
	rm.logf("INFO", "[rclone] v%s 설치/업데이트 시작", version)
	destDir := rcloneInstallDir(rm.appDir, rm.cfgSnapshot().RclonePath)
	newPath := filepath.Join(destDir, "rclone.exe")

	rm.rcloneInstalling.Store(true)
	go rm.guard("rclone-install", func() {
		defer rm.rcloneInstalling.Store(false)
		var progress *dialog.CustomDialog
		showProgress := func(text string) {
			fyne.Do(func() {
				if progress != nil {
					progress.Hide()
				}
				rm.revealWindow()
				progress = dialog.NewCustomWithoutButtons("rclone 업데이트 중", widget.NewLabel(text), rm.win)
				progress.Show()
			})
		}

		showProgress(fmt.Sprintf("rclone v%s 다운로드 중...", version))
		fyne.Do(func() { rm.rcVersionText.SetText("다운로드 중...") })

		status, err := runRcloneUpdate(rcloneUpdateSteps{
			fetch: func() ([]byte, error) { return engine.FetchRclone(nil, version) },
			hold: func() func() {
				rm.updatingRclone.Store(true)
				release := rm.holdMounts()
				return func() { release(); rm.updatingRclone.Store(false) }
			},
			active: rm.activeMountsSnapshot,
			unmount: func() {
				showProgress("마운트 해제 중...")
				rm.unmountAllAndWait()
			},
			install: func(exeData []byte) (string, error) {
				status, err := engine.InstallRcloneExe(destDir, exeData)
				if err == nil && status == engine.DownloadStatusInstalled {
					// Before the remount, so it starts the new rclone.exe.
					rm.withCfg(func(cfg *engine.Config) { cfg.RclonePath = newPath })
				}
				return status, err
			},
			remount: func(m engine.Mount) { rm.mount(m) },
		})

		switch {
		case err != nil:
			rm.logf("ERROR", "[rclone] 다운로드·설치 실패: %v", err)
			fyne.Do(func() {
				progress.Hide()
				rm.revealWindow()
				dialog.ShowError(err, rm.win)
				rm.refreshVersionLabel()
			})

		case status == engine.DownloadStatusInstalled:
			rm.logf("INFO", "[rclone] v%s 설치 완료: %s", version, newPath)
			fyne.Do(func() {
				progress.Hide()
				rm.rcPathEntry.SetText(newPath)
				rm.persist()
				rm.refreshVersionLabel()
				rm.rcloneUpdateAvailable = false
				rm.updateTrayTooltip()
				dialog.ShowInformation("완료", "rclone 설치/업데이트 완료!", rm.win)
			})

		case status == engine.DownloadStatusManual:
			rm.logf("WARN", "[rclone] 실행 중 파일 잠김 — rclone_new.exe로 저장, 수동 교체 필요")
			fyne.Do(func() {
				progress.Hide()
				rm.refreshVersionLabel()
				rm.revealWindow()
				dialog.ShowInformation("수동 교체 필요",
					fmt.Sprintf("rclone.exe가 사용 중이라 자동 교체하지 못했습니다.\n%s 폴더의 rclone_new.exe를 rclone.exe로 직접 바꿔주세요.", destDir),
					rm.win)
			})
		}
	})
}

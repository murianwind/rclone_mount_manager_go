package main

import (
	"fmt"
	"os"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/widget"

	"github.com/Murianwind/rclone-manager-go/internal/engine"
)

const updateAssetName = "RcloneManager.zip"

// checkForUpdate looks up the latest GitHub release and, if it's newer
// than appVersion, offers to install it. When manual is false (the
// silent startup check), nothing is shown unless an update is found —
// mirrors the Python version's quiet periodic check.
func (rm *rcloneManager) checkForUpdate(manual bool) {
	end, ok := beginCheck(&rm.appCheckBusy, &rm.appUpdating, manual)
	if !ok {
		return
	}
	go rm.guard("app-update-check", func() {
		defer end()
		rm.logf("INFO", "[업데이트] 확인 시작 (현재 v%s)", appVersion)
		rel, err := engine.FetchLatestRelease(nil, engine.AppReleaseAPI)
		if err != nil {
			rm.logf("ERROR", "[업데이트] 릴리스 조회 실패: %v (repo가 private면 인증 없이 실패합니다 — public인지 확인해 주세요)", err)
			if manual {
				fyne.Do(func() { dialog.ShowError(err, rm.win) })
			}
			return
		}
		rm.logf("INFO", "[업데이트] 최신 릴리스 v%s 확인됨 (asset %d개)", rel.Version, len(rel.Assets))

		if engine.CompareVersions(appVersion, rel.Version) >= 0 {
			rm.logf("INFO", "[업데이트] 이미 최신 버전")
			if manual {
				fyne.Do(func() { dialog.ShowInformation("업데이트 확인", "이미 최신 버전입니다.", rm.win) })
			}
			return
		}

		asset, sums, missing := pickUpdateAssets(rel.Assets)
		if missing != "" {
			rm.logf("ERROR", "[업데이트] v%s 릴리스에 %s 자산이 없어 업데이트하지 않음", rel.Version, missing)
			if manual {
				fyne.Do(func() {
					dialog.ShowInformation("업데이트 확인", missingAssetMessage(rel.Version, missing), rm.win)
				})
			}
			return // without both files there's nothing safe to offer
		}
		rm.logf("INFO", "[업데이트] v%s 다운로드 가능, 확인창 표시", rel.Version)

		fyne.Do(func() {
			rm.appUpdateAvailable = true
			rm.updateTrayTooltip()
			if !shouldOffer(manual, &rm.appUpdating) {
				return
			}
			rm.showOffer(appUpdateOfferKey, func() dialog.Dialog {
				return rm.newUpdateConfirmDialog(rel.Version, rel.Body, func() {
					rm.performUpdate(asset, sums)
				})
			})
		})
	})
}

// newUpdateConfirmDialog builds a dialog with the release notes in a scrollable area
// (dialog.ShowConfirm's plain message can't scroll, so a long release
// body would either overflow the screen or have to be truncated — this
// lets it be read in full instead).
func (rm *rcloneManager) newUpdateConfirmDialog(version, body string, onConfirm func()) dialog.Dialog {
	label := widget.NewLabel(formatUpdateConfirmMessage(version, body))
	label.Wrapping = fyne.TextWrapWord
	scroll := container.NewVScroll(label)
	scroll.SetMinSize(fyne.NewSize(420, 300))

	var d dialog.Dialog
	yesBtn := widget.NewButton("업데이트", func() {
		d.Hide()
		onConfirm()
	})
	yesBtn.Importance = widget.HighImportance
	noBtn := widget.NewButton("취소", func() {
		d.Hide()
		rm.logf("INFO", "[업데이트] 사용자가 업데이트를 취소함")
	})

	content := container.NewBorder(nil, container.NewHBox(noBtn, yesBtn), nil, nil, scroll)
	d = dialog.NewCustomWithoutButtons("업데이트 가능", content, rm.win)
	d.Resize(fyne.NewSize(460, 380))
	return d
}

// formatUpdateConfirmMessage builds the update-confirm dialog's message,
// including the release's own notes when there are any — shown in full,
// since the dialog itself scrolls. Pulled out as a pure function for
// testing — see update_test.go.
func formatUpdateConfirmMessage(version, body string) string {
	msg := fmt.Sprintf("새 버전 v%s가 있습니다.", version)

	body = strings.TrimSpace(body)
	if body != "" {
		msg += "\n\n" + body
	}

	return msg + "\n\n지금 업데이트할까요? (적용 후 앱이 자동으로 재시작됩니다)"
}

// findAsset returns the release asset named name, and whether it was
// found. Pulled out as a pure function for testing.
func findAsset(assets []engine.ReleaseAsset, name string) (engine.ReleaseAsset, bool) {
	for _, a := range assets {
		if a.Name == name {
			return a, true
		}
	}
	return engine.ReleaseAsset{}, false
}

// pickUpdateAssets returns the update zip and the release's SHA256SUMS
// file, which DownloadAppUpdate needs to verify the zip. missing names
// the first of the two the release lacks, or is "" when both are there.
func pickUpdateAssets(assets []engine.ReleaseAsset) (zip, sums engine.ReleaseAsset, missing string) {
	zip, ok := findAsset(assets, updateAssetName)
	if !ok {
		return zip, sums, updateAssetName
	}
	sums, ok = findAsset(assets, engine.SHA256SumsAssetName)
	if !ok {
		return zip, sums, engine.SHA256SumsAssetName
	}
	return zip, sums, ""
}

// missingAssetMessage is what a manual update check tells the user when
// the newer release lacks one of the files pickUpdateAssets needs.
func missingAssetMessage(version, missing string) string {
	if missing == engine.SHA256SumsAssetName {
		return fmt.Sprintf("v%s가 있지만 내려받은 파일이 손상되거나 바뀌지 않았는지 확인할 체크섬 파일(%s)이 없어 업데이트하지 않습니다.", version, missing)
	}
	return fmt.Sprintf("v%s가 있지만 다운로드 파일(%s)을 찾지 못했습니다.", version, missing)
}

// performUpdate downloads the release zip, checks it against the
// release's SHA256SUMS, swaps it into place, and
// relaunches — then quits this (now-outdated) process. The steps after
// the download run through applyDownloadedUpdate.
func (rm *rcloneManager) performUpdate(asset, sums engine.ReleaseAsset) {
	rm.logf("INFO", "[업데이트] 다운로드 시작: %s", asset.DownloadURL)
	progress := dialog.NewCustomWithoutButtons("업데이트 중",
		widget.NewLabel("새 버전을 다운로드하고 있습니다..."), rm.win)
	progress.Show()

	rm.appUpdating.Store(true)
	go rm.guard("app-update", func() {
		// Cleared only on failure: on success this process is about to quit.
		applied := false
		defer func() {
			if !applied {
				rm.appUpdating.Store(false)
			}
		}()
		newExe, err := engine.DownloadAppUpdate(nil, rm.appDir, asset, sums)
		if err != nil {
			rm.logf("ERROR", "[업데이트] 다운로드/검증/추출 실패: %v", err)
			fyne.Do(func() { progress.Hide(); rm.revealWindow(); dialog.ShowError(err, rm.win) })
			return
		}
		rm.logf("INFO", "[업데이트] 다운로드 완료: %s", newExe)

		currentExe, err := os.Executable()
		if err != nil {
			rm.logf("ERROR", "[업데이트] 현재 실행 파일 경로 확인 실패: %v", err)
			fyne.Do(func() { progress.Hide(); rm.revealWindow(); dialog.ShowError(err, rm.win) })
			return
		}

		err = applyDownloadedUpdate(updateSteps{
			swap:   func() error { return engine.SwapInUpdate(currentExe, newExe) },
			hold:   rm.holdMounts,
			active: rm.activeMountsSnapshot,
			unmount: func() {
				rm.logf("INFO", "[업데이트] 재시작 전 마운트 해제")
				fyne.Do(func() {
					progress.Hide()
					progress = dialog.NewCustomWithoutButtons("업데이트 중",
						widget.NewLabel("마운트 해제 중..."), rm.win)
					progress.Show()
				})
				rm.unmountAllAndWait()
			},
			launch: func() error { return engine.LaunchUpdated(currentExe, newExe) },
			remount: func(m engine.Mount) {
				rm.logf("INFO", "[업데이트] 새 버전 실행 실패로 마운트 다시 연결: %s", m.ID)
				rm.mount(m)
			},
		})
		if err != nil {
			rm.logf("ERROR", "[업데이트] 교체/재시작 실패: %v", err)
			fyne.Do(func() { progress.Hide(); rm.revealWindow(); dialog.ShowError(err, rm.win) })
			return
		}
		applied = true
		rm.logf("INFO", "[업데이트] 적용 완료, 재시작함")
		fyne.Do(func() {
			progress.Hide()
			fyne.CurrentApp().Quit() // the new version is already launching
		})
	})
}

// updateSteps are the actions applyDownloadedUpdate runs, as functions so
// the order and the failure handling can be tested without real files,
// processes or mounts.
type updateSteps struct {
	swap    func() error            // put the new exe in place (engine.SwapInUpdate)
	hold    func() (release func()) // stop new mounts from starting (holdMounts)
	active  func() []engine.Mount   // mounts running right now
	unmount func()                  // stop every running mount and wait
	launch  func() error            // start the new exe; undoes the swap on failure (engine.LaunchUpdated)
	remount func(engine.Mount)      // start one mount again
}

// applyDownloadedUpdate swaps in a downloaded update and starts it. The
// swap comes first, so a failed swap leaves the mounts untouched. Mounts
// are stopped only right before the launch, since the new process mounts
// them itself; if the launch fails, the swap has already been undone and
// the mounts that were running are started again. New mounts are held from
// the moment the mounts are collected, so none starts with the old exe
// between the unmount and the restart.
func applyDownloadedUpdate(s updateSteps) error {
	if err := s.swap(); err != nil {
		return err
	}
	release := s.hold()
	// On success the hold stays (the app is about to quit); only a panic
	// in a later step, which rm.guard recovers, must not leave it behind.
	defer func() {
		if r := recover(); r != nil {
			release()
			panic(r)
		}
	}()
	active := s.active()
	if len(active) > 0 {
		s.unmount()
	}
	if err := s.launch(); err != nil {
		// Remount even if the rollback inside launch failed: this process
		// is still the one running, so it owns the mounts either way. In
		// that case the update stays at the exe's path and runs on the next
		// start; err (from LaunchUpdated) says so, and the caller shows it.
		release()
		for _, m := range active {
			s.remount(m)
		}
		return err
	}
	return nil
}

package main

import (
	"fmt"
	"strconv"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/widget"

	"github.com/Murianwind/rclone-manager-go/internal/engine"
)

// defaultNewSchedule is what a freshly added schedule entry starts as —
// weekday business hours, the most common case, so most users only need
// to adjust rather than fill in from a blank slate.
func defaultNewSchedule() engine.Schedule {
	return engine.Schedule{StartHour: 9, StartMinute: 0, EndHour: 18, EndMinute: 0, Days: []int{1, 2, 3, 4, 5}}
}

var weekdayShortLabels = [7]string{"일", "월", "화", "수", "목", "금", "토"}

// showScheduleDialog lets the user add/remove/edit this mount's schedule
// entries. Each entry gets its own day-toggle row + start/end time
// pickers; "저장" validates every entry (see engine.ValidateSchedule and
// engine.SchedulesOverlap) before actually closing — an invalid entry
// shows what's wrong and leaves the dialog open instead of discarding
// everything the user just entered.
func (rm *rcloneManager) showScheduleDialog(m engine.Mount) {
	drafts := draftsFromSchedules(m.Schedules) // 작업용 복사본 (Days까지 새로 복사)

	rowsBox := container.NewVBox()
	var refreshRows func()

	addRow := func(dr scheduleDraft) {
		idx := len(drafts)
		drafts = append(drafts, dr)

		var dayButtons [7]*widget.Button
		refreshDayStyles := func() {
			sel := make(map[int]bool, 7)
			for _, d := range drafts[idx].days {
				sel[d] = true
			}
			for d, b := range dayButtons {
				if sel[d] {
					b.Importance = widget.HighImportance
				} else {
					b.Importance = widget.MediumImportance
				}
				b.Refresh()
			}
		}

		dayRow := container.NewHBox()
		for d := 0; d < 7; d++ {
			d := d
			b := widget.NewButton(weekdayShortLabels[d], func() {
				drafts[idx].days = toggledDays(drafts[idx].days, d)
				refreshDayStyles()
			})
			dayButtons[d] = b
			dayRow.Add(b)
		}
		allBtn := widget.NewButton("매일", func() {
			drafts[idx].days = []int{0, 1, 2, 3, 4, 5, 6}
			refreshDayStyles()
		})
		dayRow.Add(allBtn)
		refreshDayStyles()

		// 입력한 글자를 그대로 보관했다가 저장할 때 숫자로 바꾼다 —
		// 숫자가 아닌 값이 조용히 0(자정)으로 저장되지 않도록.
		timeEntry := func(text string, set func(string)) *widget.Entry {
			e := widget.NewEntry()
			e.SetText(text)
			e.OnChanged = set
			return e
		}
		startHour := timeEntry(drafts[idx].startHour, func(v string) { drafts[idx].startHour = v })
		startMinute := timeEntry(drafts[idx].startMinute, func(v string) { drafts[idx].startMinute = v })
		endHour := timeEntry(drafts[idx].endHour, func(v string) { drafts[idx].endHour = v })
		endMinute := timeEntry(drafts[idx].endMinute, func(v string) { drafts[idx].endMinute = v })

		removeBtn := widget.NewButton("삭제", func() {
			drafts = append(drafts[:idx], drafts[idx+1:]...)
			refreshRows()
		})

		timeRow := container.NewHBox(
			widget.NewLabel("시작"), startHour, widget.NewLabel(":"), startMinute,
			widget.NewLabel("~ 종료"), endHour, widget.NewLabel(":"), endMinute,
			removeBtn,
		)
		rowsBox.Add(container.NewVBox(dayRow, timeRow, widget.NewSeparator()))
	}

	refreshRows = func() {
		rowsBox.Objects = nil
		saved := drafts
		drafts = nil
		for _, dr := range saved {
			addRow(dr)
		}
		rowsBox.Refresh()
	}

	if len(drafts) == 0 {
		addRow(draftFromSchedule(defaultNewSchedule()))
	} else {
		refreshRows()
	}

	addEntryBtn := widget.NewButton("+ 일정 추가", func() {
		addRow(draftFromSchedule(defaultNewSchedule()))
	})

	hint := widget.NewLabel("시·분은 24시간제 숫자로 입력해 주세요 (예: 오후 6시는 18로, 자정까지는 종료 24:00)")
	hint.TextStyle = fyne.TextStyle{Italic: true}

	scroll := container.NewVScroll(rowsBox)
	scroll.SetMinSize(fyne.NewSize(480, 260))
	content := container.NewBorder(hint, addEntryBtn, nil, nil, scroll)

	var d dialog.Dialog
	saveBtn := widget.NewButton("저장", func() {
		schedules, msg := schedulesFromDrafts(drafts)
		if msg == "" {
			msg = validateScheduleList(schedules)
		}
		if msg != "" {
			dialog.ShowInformation("일정 확인", msg, rm.win)
			return
		}
		m.Schedules = schedules
		rm.saveMount(m)
		d.Hide()
	})
	saveBtn.Importance = widget.HighImportance
	cancelBtn := widget.NewButton("취소", func() { d.Hide() })

	fullContent := container.NewBorder(nil, container.NewHBox(cancelBtn, saveBtn), nil, nil, content)
	d = dialog.NewCustomWithoutButtons(fmt.Sprintf("일정 — %s:%s", m.Remote, m.RemotePath), fullContent, rm.win)
	d.Resize(fyne.NewSize(520, 420))
	d.Show()
}

// scheduleDraft is one schedule row as the dialog edits it: the days, and
// the four time boxes exactly as typed. Keeping the text (instead of
// parsing on every keystroke and dropping errors) lets 저장 say which box
// holds something that isn't a number.
type scheduleDraft struct {
	days                                       []int
	startHour, startMinute, endHour, endMinute string
}

func draftFromSchedule(s engine.Schedule) scheduleDraft {
	return scheduleDraft{
		days:        append([]int(nil), s.Days...),
		startHour:   fmt.Sprintf("%02d", s.StartHour),
		startMinute: fmt.Sprintf("%02d", s.StartMinute),
		endHour:     fmt.Sprintf("%02d", s.EndHour),
		endMinute:   fmt.Sprintf("%02d", s.EndMinute),
	}
}

// draftsFromSchedules makes one draft per schedule, copying each Days
// slice so the dialog never writes into the live config.
func draftsFromSchedules(schedules []engine.Schedule) []scheduleDraft {
	out := make([]scheduleDraft, len(schedules))
	for i, s := range schedules {
		out[i] = draftFromSchedule(s)
	}
	return out
}

// schedule parses the draft. msg names the first box that isn't a whole
// number (empty included), or is "" when all four parse.
func (dr scheduleDraft) schedule() (engine.Schedule, string) {
	s := engine.Schedule{Days: append([]int(nil), dr.days...)}
	fields := []struct {
		label string
		text  string
		dst   *int
	}{
		{"시작 시", dr.startHour, &s.StartHour},
		{"시작 분", dr.startMinute, &s.StartMinute},
		{"종료 시", dr.endHour, &s.EndHour},
		{"종료 분", dr.endMinute, &s.EndMinute},
	}
	for _, f := range fields {
		n, err := strconv.Atoi(strings.TrimSpace(f.text))
		if err != nil {
			return engine.Schedule{}, f.label + "에 숫자를 입력해 주세요."
		}
		*f.dst = n
	}
	return s, ""
}

// schedulesFromDrafts parses every draft, stopping at the first one that
// doesn't parse and saying which entry and box it is.
func schedulesFromDrafts(drafts []scheduleDraft) ([]engine.Schedule, string) {
	out := make([]engine.Schedule, 0, len(drafts))
	for i, dr := range drafts {
		s, msg := dr.schedule()
		if msg != "" {
			return nil, fmt.Sprintf("%d번째 항목: %s", i+1, msg)
		}
		out = append(out, s)
	}
	return out, ""
}

// toggledDays returns a new slice with day d removed if present, else
// added — never writing into days itself.
func toggledDays(days []int, d int) []int {
	out := make([]int, 0, len(days)+1)
	found := false
	for _, x := range days {
		if x == d {
			found = true
			continue
		}
		out = append(out, x)
	}
	if !found {
		out = append(out, d)
	}
	return out
}

// validateScheduleList checks every entry individually (engine.ValidateSchedule)
// and every pair against each other (engine.SchedulesOverlap). Returns ""
// if the whole list is fine, else a message naming the first problem found.
func validateScheduleList(schedules []engine.Schedule) string {
	for i, s := range schedules {
		if msg := engine.ValidateSchedule(s); msg != "" {
			return fmt.Sprintf("%d번째 항목: %s", i+1, msg)
		}
	}
	for i := 0; i < len(schedules); i++ {
		for j := i + 1; j < len(schedules); j++ {
			if engine.SchedulesOverlap(schedules[i], schedules[j]) {
				return fmt.Sprintf("%d번째와 %d번째 항목의 요일·시간대가 겹칩니다.", i+1, j+1)
			}
		}
	}
	return ""
}

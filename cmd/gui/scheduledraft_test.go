package main

import (
	"reflect"
	"testing"

	"github.com/Murianwind/rclone-manager-go/internal/engine"
)

func TestScheduleDraftDoesNotTouchOriginal(t *testing.T) {
	Scenario(t, "GIVEN 월~금 일정 WHEN 일정 창 작업 복사본에서 월요일을 끔 THEN 원본 Days는 그대로다 (#18 회귀 테스트)", func(t *testing.T) {
		orig := []engine.Schedule{{StartHour: 9, EndHour: 18, Days: []int{1, 2, 3, 4, 5}}}

		draft := draftsFromSchedules(orig)
		draft[0].days = toggledDays(draft[0].days, 1)

		if want := []int{1, 2, 3, 4, 5}; !reflect.DeepEqual(orig[0].Days, want) {
			t.Fatalf("취소해도 원본이 바뀜: %v", orig[0].Days)
		}
		if want := []int{2, 3, 4, 5}; !reflect.DeepEqual(draft[0].days, want) {
			t.Fatalf("복사본에서 월요일만 빠져야 함: %v", draft[0].days)
		}
	})

	Scenario(t, "GIVEN 꺼진 요일 WHEN 켬 THEN 그 요일이 추가된다", func(t *testing.T) {
		if got := toggledDays([]int{2}, 4); !reflect.DeepEqual(got, []int{2, 4}) {
			t.Fatalf("got %v", got)
		}
	})

	Scenario(t, "GIVEN 일정이 없음 WHEN 복사 THEN 길이 0인 목록을 돌려준다 (경계 케이스)", func(t *testing.T) {
		if got := draftsFromSchedules(nil); len(got) != 0 {
			t.Fatalf("got %v", got)
		}
	})
}

func TestScheduleDraftParsing(t *testing.T) {
	Scenario(t, "GIVEN 시작 시에 '9시'를 입력 WHEN 저장 THEN 0(자정)으로 저장하지 않고 어느 칸이 잘못됐는지 알린다 (#27 회귀 테스트)", func(t *testing.T) {
		dr := draftFromSchedule(engine.Schedule{StartHour: 9, EndHour: 18, Days: []int{1}})
		dr.startHour = "9시"

		_, msg := schedulesFromDrafts([]scheduleDraft{dr})

		if msg != "1번째 항목: 시작 시에 숫자를 입력해 주세요." {
			t.Fatalf("msg = %q", msg)
		}
	})

	Scenario(t, "GIVEN 종료 분 칸을 비움 WHEN 저장 THEN 종료 분이 잘못됐다고 알린다 (#27 회귀 테스트)", func(t *testing.T) {
		dr := draftFromSchedule(engine.Schedule{StartHour: 9, EndHour: 18, Days: []int{1}})
		dr.endMinute = " "

		if _, msg := dr.schedule(); msg != "종료 분에 숫자를 입력해 주세요." {
			t.Fatalf("msg = %q", msg)
		}
	})

	Scenario(t, "GIVEN 앞뒤 공백이 있는 숫자 WHEN 저장 THEN 숫자로 읽는다", func(t *testing.T) {
		dr := scheduleDraft{days: []int{2}, startHour: " 22", startMinute: "0", endHour: "24 ", endMinute: "00"}

		got, msg := dr.schedule()

		want := engine.Schedule{StartHour: 22, EndHour: 24, Days: []int{2}}
		if msg != "" || !reflect.DeepEqual(got, want) {
			t.Fatalf("got %+v msg=%q", got, msg)
		}
	})
}

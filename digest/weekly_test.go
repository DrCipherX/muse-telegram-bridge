package digest

import (
	"strings"
	"testing"

	"musebridge/lang"
	"musebridge/projects"
)

// The old /weekly and /catchup panels are gone (merged into the
// Week panel, v0.6.18); these tests cover the merged sections
// through pastWeekLines / catchupShortLines directly.
func TestPastWeekLines(t *testing.T) {
	lines := pastWeekLines(
		[]string{
			"## 2026-12-01 09:00",
			"## Muse",
			"سلام",
			"## 2026-11-30 20:00",
			"## Muse",
			"روز قبل",
		},
		[]TaskView{
			{ID: 1, Text: "باز", Status: "open", ProjectID: 1},
			{ID: 2, Text: "تمام", Status: "done", ProjectID: 1},
		},
		[]ReminderView{{ID: 1, Text: "یادآوری", At: dayStart}},
		[]projects.Project{{ID: 1, Name: "پروژهٔ یک"}},
		25, now, lang.FA)
	text := strings.Join(lines, "\n")
	if !strings.Contains(text, "۷ روز گذشته") || !strings.Contains(text, "💬 پیام‌ها: <b>2</b>") {
		t.Fatalf("past week: %.200q", text)
	}
	if !strings.Contains(text, "پروژهٔ یک") {
		t.Errorf("past week missing project: %.200q", text)
	}
	if !strings.Contains(text, "🎯 تمرکز این هفته: <b>25 دقیقه</b>") {
		t.Errorf("past week focus missing: %.200q", text)
	}
	if !strings.Contains(text, "شلوغ‌ترین روز") {
		t.Errorf("past week busiest missing: %.200q", text)
	}
	// No transcript at all → the empty line, not a missing section.
	empty := strings.Join(pastWeekLines(nil, nil, nil, nil, 0, now, lang.FA), "\n")
	if !strings.Contains(empty, "این هفته پیامی ثبت نشده") {
		t.Errorf("empty past week: %.200q", empty)
	}
}

func TestCatchupShortLines(t *testing.T) {
	text := strings.Join(catchupShortLines([]CatchupSession{
		{Title: "کار", Lines: []string{"سلام", "جواب"}},
		{Title: "خالی", Lines: nil},
	}, lang.FA), "\n")
	if !strings.Contains(text, "• <b>کار</b>: جواب") {
		t.Errorf("catchup short missing session: %.200q", text)
	}
	// An empty session is shown with "no messages yet".
	if !strings.Contains(text, "هنوز پیامی نیست") {
		t.Errorf("catchup short should mark empty sessions: %.200q", text)
	}
	// No sessions at all → still a section, not empty text.
	if got := strings.Join(catchupShortLines(nil, lang.FA), "\n"); !strings.Contains(got, "چت جانبی‌ای نیست") {
		t.Errorf("empty catchup short: %.200q", got)
	}
}

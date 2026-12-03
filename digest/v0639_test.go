package digest

import (
	"strings"
	"testing"

	"musebridge/projects"
)

// TestTodayPanelEnglish (v0.6.39): /today renders in English —
// Gregorian dates, English section titles and buttons — with the
// same task/reminder content and callback_data.
func TestTodayPanelEnglish(t *testing.T) {
	tasks := []TaskView{
		{ID: 1, Text: "call Ali", Status: "open", Priority: "high", Due: dayStart + 3600},
		{ID: 2, Text: "old report", Status: "open", Due: dayStart - 3600},
		{ID: 3, Text: "finished", Status: "done", DoneAt: dayStart + 100},
		{ID: 4, Text: "tomorrow job", Status: "open", Due: dayStart + 86400 + 3600},
	}
	p := TodayPanel(TodayInput{
		Lang:      "en",
		Tasks:     tasks,
		Reminders: []ReminderView{{ID: 1, Text: "drink water", At: dayStart + 23*3600 + 30*60}},
		Crons:     []CronJob{{ID: "c1", Title: "morning report", Kind: "daily", Time: "09:00"}},
		Reads:     2, Notes: 3, Now: now,
	})
	if !strings.Contains(p.Text, "<b>📅 My today</b> — <code>2026/12/01</code>") {
		t.Errorf("header = %q", p.Text)
	}
	if !strings.Contains(p.Text, "<b>📋 Open tasks: 3</b> — ⏰ 1 overdue") {
		t.Errorf("open line = %q", p.Text)
	}
	if !strings.Contains(p.Text, "🔴 📅 today — call Ali") {
		t.Errorf("task line = %q", p.Text)
	}
	if !strings.Contains(p.Text, "✔️ Done today: <b>1</b> tasks") {
		t.Errorf("done line = %q", p.Text)
	}
	if !strings.Contains(p.Text, "<b>⏰ Overdue (1) — clear these first:</b>") {
		t.Errorf("overdue head = %q", p.Text)
	}
	if !strings.Contains(p.Text, "🌅 Tomorrow's plan") {
		t.Errorf("tomorrow head = %q", p.Text)
	}
	if !strings.Contains(p.Text, "📖 Reading queue: <b>2</b> · 📝 Notes: <b>3</b>") {
		t.Errorf("reads/notes = %q", p.Text)
	}
	if strings.Contains(p.Text, "امروز من") || strings.Contains(p.Text, "تسک‌های باز") {
		t.Errorf("EN panel leaked Persian: %q", p.Text)
	}
}

// TestWeekPanelEnglish (v0.6.39): /week renders in English,
// including the merged 7-day-past report and side chats.
func TestWeekPanelEnglish(t *testing.T) {
	tasks := []TaskView{
		{ID: 1, Text: "today", Status: "open", Due: dayStart + 3600},
		{ID: 2, Text: "tomorrow", Status: "open", Due: dayStart + 86400 + 3600},
		{ID: 3, Text: "past", Status: "open", Due: dayStart - 3600},
		{ID: 4, Text: "done today", Status: "done", DoneAt: dayStart + 100},
	}
	w := WeekPanel(WeekInput{
		Lang:  "en",
		Tasks: tasks,
		TranscriptLines: []string{
			"## 2026-12-01 09:00",
			"## Muse",
			"hi",
			"## 2026-11-30 20:00",
			"## Muse",
			"yesterday",
		},
		Catchup: []CatchupSession{
			{Title: "work", Lines: []string{"hello", "answer"}},
			{Title: "empty", Lines: nil},
		},
		FocusMinutes: 25,
		Now:          now,
	})
	if !strings.Contains(w.Text, "<b>📅 Week view</b> — <code>2026/12/01</code> to <code>2026/12/07</code>") {
		t.Errorf("week header = %q", w.Text)
	}
	if !strings.Contains(w.Text, "<b>Today — <code>2026/12/01</code></b>") {
		t.Errorf("week today head = %q", w.Text)
	}
	if !strings.Contains(w.Text, "<b>📊 Past 7 days</b>") || !strings.Contains(w.Text, "💬 Messages: <b>2</b>") {
		t.Errorf("past week = %q", w.Text)
	}
	if !strings.Contains(w.Text, "🎯 Focus this week: <b>25 minutes</b>") {
		t.Errorf("past week focus = %q", w.Text)
	}
	if !strings.Contains(w.Text, "<b>💬 Side chats</b>") || !strings.Contains(w.Text, "• <b>work</b>: answer") {
		t.Errorf("catchup short = %q", w.Text)
	}
	if !strings.Contains(w.Text, "• <b>empty</b> — <i>No messages yet.</i>") {
		t.Errorf("catchup empty session = %q", w.Text)
	}
	if strings.Contains(w.Text, "نمای هفته") || strings.Contains(w.Text, "۷ روز گذشته") {
		t.Errorf("EN panel leaked Persian: %q", w.Text)
	}
}

// TestQueuePanelEnglish (v0.6.39): /queue renders in English.
func TestQueuePanelEnglish(t *testing.T) {
	tasks := []TaskView{
		{ID: 1, Text: "running", Status: "running", ProjectID: 1},
		{ID: 2, Text: "first queued", Status: "queued", ProjectID: 1, QPos: 1},
		{ID: 3, Text: "no project", Status: "queued", QPos: 1},
	}
	ps := []projects.Project{{ID: 1, Name: "website", Status: "active"}}
	p := QueuePanel(QueueInput{Lang: "en", QueueActive: true, Tasks: tasks, Projects: ps, Now: now})
	if !strings.Contains(p.Text, "Queue status: ▶️ active") {
		t.Errorf("queue status = %q", p.Text)
	}
	if !strings.Contains(p.Text, "🏃 Running: <b>#1</b> — running") {
		t.Errorf("queue running = %q", p.Text)
	}
	if !strings.Contains(p.Text, "📋 No project") {
		t.Errorf("queue lanes = %q", p.Text)
	}
	empty := QueuePanel(QueueInput{Lang: "en", QueueActive: false, Now: now})
	if !strings.Contains(empty.Text, "Queue is empty") || !strings.Contains(empty.Text, "Queue status: ⏸ paused") {
		t.Errorf("empty queue = %q", empty.Text)
	}
}

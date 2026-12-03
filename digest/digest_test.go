package digest

import (
	"strings"
	"testing"
	"time"

	"musebridge/projects"
	"musebridge/reminders"
)

// now is 2026-12-01 13:35 UTC == 17:05 Tehran; the Tehran day
// starts 2026-11-30 20:30 UTC.
var now = time.Date(2026, 12, 1, 13, 35, 0, 0, time.UTC).Unix()
var dayStart = int64(1796070600)

func TestCronTodayRun(t *testing.T) {
	daily := CronJob{ID: "a", Kind: "daily", Time: "09:00"}
	if got := CronTodayRun(daily, dayStart); got != dayStart+9*3600 {
		t.Errorf("daily run = %d", got)
	}
	// 2026-12-01 is a Tuesday.
	weeklyTue := CronJob{ID: "b", Kind: "weekly", Time: "08:30", Dow: "Tue Thu"}
	if got := CronTodayRun(weeklyTue, dayStart); got != dayStart+8*3600+30*60 {
		t.Errorf("weekly Tue run = %d", got)
	}
	weeklyFri := CronJob{ID: "c", Kind: "weekly", Time: "09:00", Dow: "Fri"}
	if got := CronTodayRun(weeklyFri, dayStart); got != 0 {
		t.Errorf("weekly Fri run = %d, want 0", got)
	}
	if got := CronTodayRun(CronJob{Kind: "interval", Time: "09:00"}, dayStart); got != 0 {
		t.Errorf("interval run = %d, want 0", got)
	}
	if got := CronTodayRun(CronJob{Kind: "daily"}, dayStart); got != 0 {
		t.Errorf("no-time run = %d, want 0", got)
	}
}

func TestTodayPanel(t *testing.T) {
	tasks := []TaskView{
		{ID: 1, Text: "تماس با علی", Status: "open", Priority: "high", Due: dayStart + 3600},
		{ID: 2, Text: "گزارش قدیمی", Status: "open", Due: dayStart - 3600},
		{ID: 3, Text: "تمام‌شده", Status: "done", DoneAt: dayStart + 100},
		{ID: 4, Text: "کار فردا", Status: "open", Due: dayStart + 86400 + 3600},
	}
	p := TodayPanel(TodayInput{
		Tasks:     tasks,
		Reminders: []ReminderView{{ID: 1, Text: "آب خوردن", At: dayStart + 23*3600 + 30*60}},
		Crons:     []CronJob{{ID: "c1", Title: "گزارش صبح", Kind: "daily", Time: "09:00"}},
		Reads:     2, Notes: 3, Now: now,
	})
	if !strings.Contains(p.Text, "📅 امروز من") {
		t.Errorf("header = %q", p.Text)
	}
	if !strings.Contains(p.Text, "<b>📋 تسک‌های باز: 3</b> — ⏰ 1 موعد گذشته") {
		t.Errorf("open line = %q", p.Text)
	}
	if !strings.Contains(p.Text, "🔴 📅 امروز — تماس با علی") {
		t.Errorf("task line = %q", p.Text)
	}
	if !strings.Contains(p.Text, "⏰ یادآوری‌های امروز: 1") || !strings.Contains(p.Text, "<code>23:30</code> — آب خوردن") {
		t.Errorf("reminders = %q", p.Text)
	}
	if !strings.Contains(p.Text, "⏱ کرون‌های امروز: 1") || !strings.Contains(p.Text, "<code>09:00</code> — گزارش صبح") {
		t.Errorf("crons = %q", p.Text)
	}
	if !strings.Contains(p.Text, "📖 صف مطالعه: <b>2</b> · 📝 یادداشت‌ها: <b>3</b>") {
		t.Errorf("reads/notes = %q", p.Text)
	}
	// Merged from /review: done-today count and tomorrow's plan.
	if !strings.Contains(p.Text, "✔️ امروز تموم شد: <b>1</b> تسک") {
		t.Errorf("done today = %q", p.Text)
	}
	if !strings.Contains(p.Text, "<b>🌅 برنامهٔ فردا</b>") || !strings.Contains(p.Text, "• 📋 <b>#4</b> — کار فردا") {
		t.Errorf("tomorrow plan = %q", p.Text)
	}
}

func TestWeekPanelMerged(t *testing.T) {
	tasks := []TaskView{
		{ID: 1, Text: "امروز", Status: "open", Due: dayStart + 3600},
		{ID: 2, Text: "فردا", Status: "open", Due: dayStart + 86400 + 3600},
		{ID: 3, Text: "گذشته", Status: "open", Due: dayStart - 3600},
		{ID: 4, Text: "تمام امروز", Status: "done", DoneAt: dayStart + 100},
	}
	w := WeekPanel(WeekInput{
		Tasks: tasks,
		TranscriptLines: []string{
			"## 2026-12-01 09:00",
			"## Muse",
			"سلام",
			"## 2026-11-30 20:00",
			"## Muse",
			"روز قبل",
		},
		Catchup: []CatchupSession{
			{Title: "کار", Lines: []string{"سلام", "جواب"}},
			{Title: "خالی", Lines: nil},
		},
		FocusMinutes: 25,
		Now:          now,
	})
	if !strings.Contains(w.Text, "📅 نمای هفته") {
		t.Errorf("week header = %q", w.Text)
	}
	if !strings.Contains(w.Text, "<b>امروز — <code>1405/09/10</code></b>") {
		t.Errorf("week today head = %q", w.Text)
	}
	if !strings.Contains(w.Text, "چیزی نیست 🙂") {
		t.Errorf("week empty day = %q", w.Text)
	}
	// Merged from /weekly: the 7-day-past report.
	if !strings.Contains(w.Text, "<b>📊 ۷ روز گذشته</b>") || !strings.Contains(w.Text, "💬 پیام‌ها: <b>2</b>") {
		t.Errorf("past week = %q", w.Text)
	}
	if !strings.Contains(w.Text, "🎯 تمرکز این هفته: <b>25 دقیقه</b>") {
		t.Errorf("past week focus = %q", w.Text)
	}
	if !strings.Contains(w.Text, "📋 تسک‌های باز: <b>3</b> · ✔️ انجام‌شده (کل): <b>1</b>") {
		t.Errorf("past week tasks = %q", w.Text)
	}
	// Merged from /catchup: one line per side chat.
	if !strings.Contains(w.Text, "<b>💬 چت‌های جانبی</b>") || !strings.Contains(w.Text, "• <b>کار</b>: جواب") {
		t.Errorf("catchup short = %q", w.Text)
	}
	if !strings.Contains(w.Text, "• <b>خالی</b> — <i>هنوز پیامی نیست.</i>") {
		t.Errorf("catchup empty session = %q", w.Text)
	}
	// No side chats at all → the empty line, not a missing section.
	w2 := WeekPanel(WeekInput{Tasks: tasks, Now: now})
	if !strings.Contains(w2.Text, "چت جانبی‌ای نیست") {
		t.Errorf("empty catchup = %q", w2.Text)
	}
}

func TestQueuePanel(t *testing.T) {
	tasks := []TaskView{
		{ID: 1, Text: "در حال اجرا", Status: "running", ProjectID: 1},
		{ID: 2, Text: "صف اول", Status: "queued", ProjectID: 1, QPos: 1},
		{ID: 3, Text: "بدون پروژه", Status: "queued", QPos: 1},
	}
	ps := []projects.Project{{ID: 1, Name: "وب‌سایت", Status: "active"}}
	p := QueuePanel(QueueInput{QueueActive: true, Tasks: tasks, Projects: ps, Now: now})
	if !strings.Contains(p.Text, "وضعیت صف: ▶️ فعاله") {
		t.Errorf("queue status = %q", p.Text)
	}
	if !strings.Contains(p.Text, "🗂 وب‌سایت — ▱▱▱▱▱▱▱▱▱▱ 0٪") {
		t.Errorf("queue project head = %q", p.Text)
	}
	if !strings.Contains(p.Text, "🏃 در حال اجرا: <b>#1</b> — در حال اجرا") {
		t.Errorf("queue running = %q", p.Text)
	}
	if !strings.Contains(p.Text, "<b>1.</b> #2 — صف اول") || !strings.Contains(p.Text, "📋 بدون پروژه") {
		t.Errorf("queue lanes = %q", p.Text)
	}
	empty := QueuePanel(QueueInput{QueueActive: false, Now: now})
	if !strings.Contains(empty.Text, "صف خالیه") || !strings.Contains(empty.Text, "⏸ متوقفه") {
		t.Errorf("empty queue = %q", empty.Text)
	}
}

func TestFocusStatsPanel(t *testing.T) {
	sessions := []FocusSession{
		{Started: dayStart + 3600, Minutes: 25, Done: true},
		{Started: dayStart - 86400 + 3600, Minutes: 50, Done: true},
		{Started: dayStart + 7200, Minutes: 30, Done: false}, // pending: ignored
	}
	p := FocusStatsPanel(sessions, now)
	if !strings.Contains(p.Text, "مجموع: <b>75 دقیقه</b> در 2 جلسه") {
		t.Errorf("focus total = %q", p.Text)
	}
	if !strings.Contains(p.Text, "طولانی‌ترین جلسه: <b>50 دقیقه</b>") {
		t.Errorf("focus longest = %q", p.Text)
	}
	empty := FocusStatsPanel(nil, now)
	if !strings.Contains(empty.Text, "جلسهٔ تمرکزی ثبت نشده") {
		t.Errorf("empty focus = %q", empty.Text)
	}
}

func TestSearch(t *testing.T) {
	in := SearchInput{
		Query:           "علی",
		TranscriptLines: []string{"سلام علی", "چطوری؟", "علی رفت"},
		ArchiveLines:    []string{"قدیم علی", "رفته بود"},
		Tasks:           []TaskView{{ID: 1, Text: "تماس با علی", Status: "open"}},
		Projects:        []projects.Project{{ID: 1, Name: "علی‌آباد"}},
		Notes:           []NoteView{{ID: 1, Text: "یادداشت علی"}},
		Reminders:       []ReminderView{{ID: 1, Text: "زنگ به علی"}},
		Habits:          []HabitView{{ID: 1, Name: "ورزش علی"}},
		Reads:           []NoteView{{ID: 1, Text: "کتاب علی"}},
	}
	out := Search(in)
	for _, want := range []string{
		"💬 سلام علی چطوری؟", "🗄 قدیم علی رفته بود", "📋 تسک #1: تماس با علی",
		"🗂 پروژه #1: علی‌آباد — 0٪ (0/0 تسک)",
		"📝 یادداشت #1: یادداشت علی", "⏰ یادآوری #1: زنگ به علی",
		"🔁 عادت #1: ورزش علی",
		"📖 مطالعه #1: کتاب علی",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("search missing %q in %q", want, out)
		}
	}
	if got := Search(SearchInput{Query: "xyz"}); !strings.Contains(got, "برای «xyz» چیزی پیدا نشد.") {
		t.Errorf("empty search = %q", got)
	}
}

func TestRemindersPanel(t *testing.T) {
	p := reminders.Panel(nil)
	if !strings.Contains(p.Text, "یادآوری‌ای نیست") {
		t.Errorf("empty reminders = %q", p.Text)
	}
	items := []reminders.Reminder{
		{ID: 2, Text: "هفتگی", At: dayStart + 2*86400, Every: 7 * 86400},
		{ID: 1, Text: "تکی", At: dayStart + 3600},
	}
	p = reminders.Panel(items)
	if !strings.Contains(p.Text, "⏰ یادآوری‌ها (2)") {
		t.Errorf("reminders header = %q", p.Text)
	}
	// Sorted by fire time: #1 first.
	idx1 := strings.Index(p.Text, "<b>#1</b>")
	idx2 := strings.Index(p.Text, "<b>#2</b>")
	if idx1 < 0 || idx2 < 0 || idx1 > idx2 {
		t.Errorf("reminders order = %q", p.Text)
	}
	if !strings.Contains(p.Text, "<b>#2</b> 🔁 هفتگی — هفتگی") {
		t.Errorf("reminders repeat = %q", p.Text)
	}
}

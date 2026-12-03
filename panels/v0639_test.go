package panels

import (
	"strings"
	"testing"
	"time"

	"musebridge/lang"
)

// TestTasksPanelEnglish (v0.6.39): the task list renders in
// English — headers, queue section, marks and buttons — while
// every callback_data string stays exactly the same.
func TestTasksPanelEnglish(t *testing.T) {
	now := tehranEpoch(2026, time.December, 1, 12, 0)
	tasks := []Task{
		{ID: 1, Text: "buy bread", Status: "open", Priority: "high", Due: now},
		{ID: 2, Text: "queued job", Status: "queued"},
		{ID: 3, Text: "done job", Status: "done"},
	}
	p := TasksPanel(tasks, nil, "", 0, true, now, lang.EN)
	if !strings.Contains(p.Text, "<b>📋 Open tasks (2)</b>") {
		t.Errorf("header = %q", p.Text)
	}
	if !strings.Contains(p.Text, "📋 Work queue: ▶️ On — 0 running · 1 queued") {
		t.Errorf("queue line = %q", p.Text)
	}
	if !strings.Contains(p.Text, "<b>#1</b> 🔴 📅 today — buy bread") {
		t.Errorf("task line = %q", p.Text)
	}
	if !strings.Contains(p.Text, "📋 queued") {
		t.Errorf("queued mark = %q", p.Text)
	}
	if !strings.Contains(p.Text, "<b>✔️ Recently done</b>") {
		t.Errorf("done section = %q", p.Text)
	}
	if strings.Contains(p.Text, "تسک‌های باز") || strings.Contains(p.Text, "موعد گذشته") {
		t.Errorf("EN panel leaked Persian: %q", p.Text)
	}
	// Buttons: translated text, unchanged callback_data.
	var got []string
	for _, row := range p.Keyboard.InlineKeyboard {
		for _, b := range row {
			got = append(got, b.Text+"|"+b.CallbackData)
		}
	}
	joined := strings.Join(got, "\n")
	for _, want := range []string{
		"▶️ Run #1|tk:run:1",
		"➕ Queue #1|tk:queue:1",
		"✅ Done #1|tk:done:1",
		"🗑 #1|tk:del:1",
		"⚙️ #1|tk:show:1",
		"➕ New task|tk:new",
		"📋 Work queue|qu:show",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing button %q in %q", want, joined)
		}
	}
}

// TestTasksPanelEmptyEnglish (v0.6.39): the empty list in English.
func TestTasksPanelEmptyEnglish(t *testing.T) {
	now := tehranEpoch(2026, time.December, 1, 12, 0)
	p := TasksPanel(nil, nil, "", 0, false, now, lang.EN)
	want := RLM + "<b>📋 Tasks</b>\nNo tasks yet. Create one with <code>/newtask</code>."
	if p.Text != want {
		t.Errorf("empty tasks text = %q, want %q", p.Text, want)
	}
}

// TestTaskDueLabelEnglish (v0.6.39): due labels in English use
// Gregorian dates, not Jalali.
func TestTaskDueLabelEnglish(t *testing.T) {
	now := tehranEpoch(2026, time.December, 1, 12, 0)
	if got := TaskDueLabelFor(Task{Due: now}, now, lang.EN); got != " 📅 today" {
		t.Errorf("today = %q", got)
	}
	if got := TaskDueLabelFor(Task{Due: now + 86400}, now, lang.EN); got != " 📅 tomorrow" {
		t.Errorf("tomorrow = %q", got)
	}
	if got := TaskDueLabelFor(Task{Due: now - 13*3600}, now, lang.EN); got != " 📅 ⏰ overdue" {
		t.Errorf("overdue = %q", got)
	}
	if got := TaskDueLabelFor(Task{Due: now + 3*86400}, now, lang.EN); got != " 📅 2026/12/04" {
		t.Errorf("dated = %q", got)
	}
}

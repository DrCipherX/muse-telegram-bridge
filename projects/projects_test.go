package projects

import (
	"strings"
	"testing"
	"time"
)

func int64ptr(v int64) *int64 { return &v }

func TestProgressAndBar(t *testing.T) {
	tasks := []TaskRef{
		{ID: 1, Status: "done", ProjectID: 1, SubDone: 2, SubTotal: 2},
		{ID: 2, Status: "open", ProjectID: 1, SubDone: 0, SubTotal: 1},
		{ID: 3, Status: "open", ProjectID: 1},
		{ID: 4, Status: "done", ProjectID: 2},
	}
	done, total, sd, st, pct := Progress(1, tasks)
	if done != 1 || total != 3 || sd != 2 || st != 3 || pct != 33 {
		t.Errorf("Progress(1) = %d/%d %d/%d %d%%", done, total, sd, st, pct)
	}
	// Banker's rounding: 1/8 = 12.5% -> 12 (even), like Python round().
	if _, _, _, _, pct := Progress(3, []TaskRef{
		{ID: 1, Status: "done", ProjectID: 3},
		{ID: 2, Status: "open", ProjectID: 3},
		{ID: 3, Status: "open", ProjectID: 3},
		{ID: 4, Status: "open", ProjectID: 3},
		{ID: 5, Status: "open", ProjectID: 3},
		{ID: 6, Status: "open", ProjectID: 3},
		{ID: 7, Status: "open", ProjectID: 3},
		{ID: 8, Status: "open", ProjectID: 3},
	}); pct != 12 {
		t.Errorf("Progress 1/8 pct = %d, want 12 (banker's)", pct)
	}
	if got := ProgressBar(0); got != "▱▱▱▱▱▱▱▱▱▱" {
		t.Errorf("ProgressBar(0) = %q", got)
	}
	if got := ProgressBar(100); got != "▰▰▰▰▰▰▰▰▰▰" {
		t.Errorf("ProgressBar(100) = %q", got)
	}
	if got := ProgressBar(33); got != "▰▰▰▱▱▱▱▱▱▱" {
		t.Errorf("ProgressBar(33) = %q", got)
	}
	// 12.5% of 10 = 1.25 -> 1; 15% -> 1.5 -> 2 (even).
	if got := ProgressBar(15); got != "▰▰▱▱▱▱▱▱▱▱" {
		t.Errorf("ProgressBar(15) = %q", got)
	}
}

func TestStoreCreate(t *testing.T) {
	dir := t.TempDir()
	st, err := Open(dir + "/projects.json")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 1, 13, 35, 0, 0, time.UTC).Unix()
	if id, msg := st.Create("", "", now); id != 0 || msg == "" {
		t.Errorf("Create('') = %d %q", id, msg)
	}
	id, msg := st.Create("وب‌سایت", "", now)
	if id != 1 || msg != "" {
		t.Fatalf("Create = %d %q", id, msg)
	}
	if id, msg := st.Create("وب‌سایت", "", now); id != 0 || msg == "" {
		t.Errorf("duplicate Create = %d %q", id, msg)
	}
	aid, err := st.ActiveID()
	if err != nil || aid != 1 {
		t.Errorf("ActiveID = %d %v (first project becomes active)", aid, err)
	}
	if ok, _ := st.SetStatus(1, StatusPaused); !ok {
		t.Error("SetStatus failed")
	}
	if p, _ := st.ByID(1); p == nil || p.Status != StatusPaused {
		t.Errorf("ByID(1) = %+v", p)
	}
	if p, _ := st.ByID(99); p != nil {
		t.Error("ByID(99) found something")
	}
}

func TestPanelAndDetail(t *testing.T) {
	now := time.Date(2026, 12, 1, 13, 35, 0, 0, time.UTC).Unix()
	empty := Panel(nil, 0, nil, nil, nil, now)
	if !strings.Contains(empty.Text, "هنوز پروژه‌ای نیست") {
		t.Errorf("empty panel = %q", empty.Text)
	}
	ps := []Project{
		{ID: 1, Name: "وب‌سایت", Status: StatusActive, Order: 1, QueueActive: true,
			Milestones: []Milestone{{ID: 1, Text: "لانچ", Done: true}},
			Notes:      []Note{{ID: 1, Text: "یادداشت اول"}}},
		{ID: 2, Name: "کتاب", Status: StatusArchived, Order: 2, QueueActive: true},
	}
	tasks := []TaskRef{
		{ID: 1, Status: "done", ProjectID: 1},
		{ID: 2, Status: "open", ProjectID: 1, Priority: "high", Text: "صفحه اصلی"},
		{ID: 3, Status: "queued", ProjectID: 1, QPos: 1, Text: "بلاگ"},
	}
	prog := ProgressMap{}
	for _, p := range ps {
		d, tot, sd, st, pct := Progress(p.ID, tasks)
		prog[p.ID] = [5]int{d, tot, sd, st, pct}
	}
	p := Panel(ps, 1, prog, map[int]int{}, map[int]int{1: 1}, now)
	if !strings.Contains(p.Text, "🗂 پروژه‌ها (1)") {
		t.Errorf("panel header = %q", p.Text)
	}
	if !strings.Contains(p.Text, "⭐ <b>#1</b> وب‌سایت — فعال") {
		t.Errorf("panel active line = %q", p.Text)
	}
	if !strings.Contains(p.Text, "📋 1 توی صف") {
		t.Errorf("panel queue count = %q", p.Text)
	}
	if !strings.Contains(p.Text, "بایگانی‌شده (1)") || !strings.Contains(p.Text, "<s>کتاب</s>") {
		t.Errorf("panel archived section = %q", p.Text)
	}
	d := DetailPanel(DetailInput{Project: ps[0], ActiveID: 1, Tasks: tasks, QueueOn: true, Now: now})
	if !strings.Contains(d.Text, "پروژهٔ «وب‌سایت»") || !strings.Contains(d.Text, "پروژهٔ فعال") {
		t.Errorf("detail header = %q", d.Text)
	}
	if !strings.Contains(d.Text, "پیشرفت: ▰▰▰▱▱▱▱▱▱▱ <b>33٪</b> (1 از 3 تسک)") {
		t.Errorf("detail progress = %q", d.Text)
	}
	if !strings.Contains(d.Text, "مایل‌استون‌ها (1/1)") || !strings.Contains(d.Text, "✅ لانچ") {
		t.Errorf("detail milestones = %q", d.Text)
	}
	if !strings.Contains(d.Text, "📋 صف پروژه:</b> ▶️ فعال · 1 توی صف") {
		t.Errorf("detail queue = %q", d.Text)
	}
	if !strings.Contains(d.Text, "تسک‌های باز (2)") || !strings.Contains(d.Text, "🔴") {
		t.Errorf("detail open tasks = %q", d.Text)
	}
}

// TestDetailHidesBudgetExpenseDue (v0.6.26): project budget,
// project expenses and the project due date are gone entirely
// (no field, command or button), so the detail panel must never
// mention them — there is nothing left to hide.
func TestDetailHidesBudgetExpenseDue(t *testing.T) {
	now := time.Date(2026, 12, 1, 13, 35, 0, 0, time.UTC).Unix()
	p := Project{ID: 1, Name: "وب‌سایت", Status: StatusActive}
	d := DetailPanel(DetailInput{Project: p, ActiveID: 1, Tasks: []TaskRef{{ID: 1, Status: "open", ProjectID: 1}}, QueueOn: true, Now: now})
	for _, bad := range []string{"موعد:", "💰", "بودجه", "هزینهٔ این ماه", "pj:due:", "pj:budget:"} {
		if strings.Contains(d.Text, bad) {
			t.Errorf("detail text leaks %q: %q", bad, d.Text)
		}
	}
	for _, row := range d.Keyboard.InlineKeyboard {
		for _, b := range row {
			if strings.HasPrefix(b.CallbackData, "pj:due:") || strings.HasPrefix(b.CallbackData, "pj:budget:") {
				t.Errorf("detail keyboard leaks %q", b.CallbackData)
			}
		}
	}
	// The list panel hides the due suffix too.
	prog := ProgressMap{1: [5]int{0, 1, 0, 0, 0}}
	lp := Panel([]Project{p}, 1, prog, nil, nil, now)
	if strings.Contains(lp.Text, "📅") {
		t.Errorf("list panel leaks due label: %q", lp.Text)
	}
}

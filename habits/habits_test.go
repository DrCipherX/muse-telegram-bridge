package habits

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestStreak(t *testing.T) {
	// 2026-12-01 13:35 UTC == 17:05 Tehran.
	now := time.Date(2026, 12, 1, 13, 35, 0, 0, time.UTC).Unix()
	day := int64(1796070600) // Tehran day start 2026-12-01
	cases := []struct {
		days []int64
		want int
	}{
		{nil, 0},
		{[]int64{day}, 1},
		{[]int64{day, day - 86400, day - 2*86400}, 3},
		// Today not done yet: streak counts back from yesterday.
		{[]int64{day - 86400, day - 2*86400}, 2},
		// Gap breaks the streak.
		{[]int64{day, day - 2*86400}, 1},
		// Old days only: no streak.
		{[]int64{day - 5*86400}, 0},
	}
	for i, c := range cases {
		if got := Streak(c.days, now); got != c.want {
			t.Errorf("case %d: Streak = %d, want %d", i, got, c.want)
		}
	}
}

func TestStoreToggleAndDelete(t *testing.T) {
	dir := t.TempDir()
	st, err := Open(filepath.Join(dir, "habits.json"))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 1, 13, 35, 0, 0, time.UTC).Unix()
	h, err := st.Add("ورزش", now)
	if err != nil || h.ID != 1 {
		t.Fatalf("Add = %+v, %v", h, err)
	}
	done, found, err := st.Toggle(1, now)
	if err != nil || !found || !done {
		t.Fatalf("Toggle = %v %v %v", done, found, err)
	}
	// Toggling again removes today.
	done, found, err = st.Toggle(1, now)
	if err != nil || !found || done {
		t.Fatalf("Toggle again = %v %v %v", done, found, err)
	}
	// Unknown habit: not found.
	if _, found, _ := st.Toggle(99, now); found {
		t.Error("Toggle(99) reported found")
	}
	if ok, _ := st.Delete(99); ok {
		t.Error("Delete(99) reported deleted")
	}
	if ok, err := st.Delete(1); err != nil || !ok {
		t.Fatalf("Delete(1) = %v %v", ok, err)
	}
	// Corrupt file is an error, never a silent reset.
	bad := filepath.Join(dir, "bad.json")
	os.WriteFile(bad, []byte("{nope"), 0o644)
	if _, err := Open(bad); err == nil {
		t.Error("Open(corrupt) succeeded")
	}
}

func TestPanel(t *testing.T) {
	now := time.Date(2026, 12, 1, 13, 35, 0, 0, time.UTC).Unix()
	day := int64(1796070600)
	empty := Panel(nil, now)
	if !strings.Contains(empty.Text, "عادتی نیست") || !strings.Contains(empty.Text, "/habit ورزش") {
		t.Errorf("empty panel text = %q", empty.Text)
	}
	p := Panel([]Habit{
		{ID: 2, Name: "مطالعه", DoneDays: []int64{day, day - 86400}},
		{ID: 1, Name: "ورزش", DoneDays: nil},
	}, now)
	if !strings.Contains(p.Text, "🔁 عادت‌ها (2)") {
		t.Errorf("panel header = %q", p.Text)
	}
	if !strings.Contains(p.Text, "✅ <b>#2</b> مطالعه 🔥 2 روز") {
		t.Errorf("panel done line = %q", p.Text)
	}
	if !strings.Contains(p.Text, "⬜ <b>#1</b> ورزش") {
		t.Errorf("panel open line = %q", p.Text)
	}
	// Buttons: toggle + delete per habit, new-habit row, footer.
	rows := p.Keyboard.InlineKeyboard
	if len(rows) < 3 || rows[0][0].CallbackData != "hb:done:1" || rows[0][1].CallbackData != "hb:del:1" {
		t.Errorf("panel buttons = %+v", rows)
	}
}

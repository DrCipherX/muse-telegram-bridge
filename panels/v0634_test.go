// v0.6.34 tests (msg 570038904 — back buttons, hierarchy, help):
// every panel's footer must point its ⬅️ برگشت at its immediate
// parent menu (never skip a level), and the 🏠 منوی اصلی button
// must appear exactly once — no missing back button, no duplicate
// home button.
package panels

import (
	"testing"
	"time"

	"musebridge/games"
	"musebridge/lang"
)

// footerBack returns the ⬅️ برگشت target of a panel's last row
// ("" when the footer is home-only) and how many 🏠 buttons the
// whole keyboard has.
func footerBack(p Panel) (back string, homes int) {
	kb := p.Keyboard.InlineKeyboard
	for _, row := range kb {
		for _, btn := range row {
			if btn.CallbackData == "menu" {
				homes++
			}
		}
	}
	if len(kb) == 0 {
		return "", homes
	}
	last := kb[len(kb)-1]
	if len(last) == 2 && last[0].Text == "⬅️ برگشت" {
		return last[0].CallbackData, homes
	}
	return "", homes
}

func TestV0634PanelFooters(t *testing.T) {
	now := tehranEpoch(2026, time.December, 3, 10, 0)
	cases := []struct {
		name string
		p    Panel
		want string
	}{
		{"tasks empty", TasksPanel(nil, nil, "", 0, false, now, lang.FA), "cat:work:tasks"},
		{"tasks", TasksPanel([]Task{{ID: 1, Text: "خرید نان", Status: "open"}}, nil, "", 0, false, now, lang.FA), "cat:work:tasks"},
		{"groups empty", GroupsPanel(nil), "cat:chats"},
		{"groups", GroupsPanel([]Group{{ID: 1, Title: "گروه تست", Seen: 1}}), "cat:chats"},
		{"group detail", GroupDetailPanel(Group{ID: 1, Title: "گروه تست"}), "grp:list"},
		{"library empty", LibraryPanel(nil), "fl:hub"},
		{"library", LibraryPanel([]LibraryEntry{{Path: "/tmp/x.txt", Size: 10, ModTime: now}}), "fl:hub"},
		{"games menu", GamesMenuPanel(""), ""},
		{"games stats", CGamesStatsPanel(&games.Store{Stats: map[string]games.Stats{}}), ""},
	}
	for _, c := range cases {
		back, homes := footerBack(c.p)
		if back != c.want {
			t.Errorf("%s: back = %q, want %q", c.name, back, c.want)
		}
		if homes != 1 {
			t.Errorf("%s: home buttons = %d, want exactly 1", c.name, homes)
		}
	}
	// Task detail backs to the task list, not the work hub.
	p, ok := TaskDetailPanel(Task{ID: 1, Text: "خرید نان", Status: "open"}, now)
	if !ok {
		t.Fatal("TaskDetailPanel returned false")
	}
	if back, homes := footerBack(p); back != "tk:list" || homes != 1 {
		t.Errorf("task detail: back = %q homes = %d, want tk:list / 1", back, homes)
	}
	// Library detail backs to the library list; its old explicit
	// "📚 برگشت به کتابخانه" row is gone (Foot provides it now),
	// so no callback may appear twice.
	p, ok = LibraryDetailPanel(LibraryEntry{Path: "/tmp/x.txt", Size: 10, ModTime: now}, 0, "/home/testuser")
	if !ok {
		t.Fatal("LibraryDetailPanel returned false")
	}
	if back, homes := footerBack(p); back != "app:library" || homes != 1 {
		t.Errorf("library detail: back = %q homes = %d, want app:library / 1", back, homes)
	}
	seen := map[string]int{}
	for _, row := range p.Keyboard.InlineKeyboard {
		for _, btn := range row {
			seen[btn.CallbackData]++
		}
	}
	for cb, n := range seen {
		if n > 1 {
			t.Errorf("library detail: callback %q appears %d times", cb, n)
		}
	}
	// Games stats used to render two 🏠 buttons (one in its own
	// row, one appended by Foot).
	if _, homes := footerBack(CGamesStatsPanel(&games.Store{Stats: map[string]games.Stats{}})); homes != 1 {
		t.Errorf("games stats: home buttons = %d, want exactly 1", homes)
	}
}

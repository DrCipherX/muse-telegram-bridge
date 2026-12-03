// v0.6.34 tests (msg 570038904 — back buttons, hierarchy, help):
// every bot-local panel's footer must point its ⬅️ برگشت at its
// immediate parent submenu (settings → تنظیمات، health/doctor →
// سلامت بریج، files → فایل و محتوا، crons → سلامت بریج / لیست
// کرون‌ها، shortcuts → تسک و پروژه، notes/reads → یادداشت و
// بایگانی), with exactly one 🏠 button and no duplicated action
// row. Help must cover the proactive cycle and inline search.
package bot

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"musebridge/digest"
	"musebridge/habits"
	"musebridge/panels"
	"musebridge/projects"
	"musebridge/reminders"
)

// panelFooter reads a panel's last-row back target ("" when the
// footer is home-only) and counts 🏠 buttons in the whole keyboard.
func panelFooter(p panels.Panel) (back string, homes int) {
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

func TestV0634BotPanelFooters(t *testing.T) {
	b := openTestBot(t)
	now := int64(1796133000)
	cases := []struct {
		name string
		p    panels.Panel
		want string
	}{
		{"settings", b.settingsPanel(), "cat:sys:settings"},
		{"health", b.healthPanel(now), "cat:sys:health"},
		{"doctor", b.doctorPanel(now), "cat:sys:health"},
		{"shortcuts empty", b.shortcutsPanel(), "cat:work:tasks"},
		{"files hub", b.filesHubPanel(), "cat:sys:files"},
		{"files empty", b.filesPanel(), "cat:sys:files"},
		{"browse", b.browsePanel(1), "fl:hub"},
		{"crons", b.cronsPanel(), "cat:sys:health"},
		{"cron archive empty", b.cronArchivePanel(), "cr:list"},
		{"notes empty", b.notesPanel(""), "cat:work:notes"},
		{"reads empty", b.readsPanel(), "cat:work:notes"},
		{"notes reads empty", b.notesReadsPanel(), "cat:work:notes"},
		{"history empty", b.historyPage(0), "cat:chats"},
		{"help", b.helpPage(0), ""},
	}
	for _, c := range cases {
		back, homes := panelFooter(c.p)
		if back != c.want {
			t.Errorf("%s: back = %q, want %q", c.name, back, c.want)
		}
		if homes != 1 {
			t.Errorf("%s: home buttons = %d, want exactly 1", c.name, homes)
		}
	}
	// Shortcuts with items, cron detail, and the digest/project/
	// habit/reminder panels (same footer rule, other packages).
	b.saveShortcuts(shortcutsDoc{Items: []shortcutItem{{Name: "صبح", Text: "/today"}}})
	if back, homes := panelFooter(b.shortcutsPanel()); back != "cat:work:tasks" || homes != 1 {
		t.Errorf("shortcuts: back = %q homes = %d, want cat:work:tasks / 1", back, homes)
	}
	detail := b.cronDetailPanel(&cronJob{ID: "t1", Title: "گزارش", Enabled: true, Sched: "daily 08:30", Body: "x"}, 0, now)
	if back, homes := panelFooter(detail); back != "cr:list" || homes != 1 {
		t.Errorf("cron detail: back = %q homes = %d, want cr:list / 1", back, homes)
	}
	for _, row := range detail.Keyboard.InlineKeyboard {
		for _, btn := range row {
			if btn.CallbackData == "cr:list" && btn.Text != "⬅️ برگشت" {
				t.Errorf("cron detail: duplicate list button %q (Foot back covers it)", btn.Text)
			}
		}
	}
	digestCases := []struct {
		name string
		p    panels.Panel
		want string
	}{
		{"today", digest.TodayPanel(digest.TodayInput{Now: now}), "cat:work:tasks"},
		{"week", digest.WeekPanel(digest.WeekInput{Now: now}), "cat:work:tasks"},
		{"queue", digest.QueuePanel(digest.QueueInput{Now: now}), "cat:work:tasks"},
		{"focus stats", digest.FocusStatsPanel(nil, now), "cat:work:daily"},
		{"projects empty", projects.Panel(nil, 0, nil, nil, nil, now), "cat:work:tasks"},
		{"project detail", projects.DetailPanel(projects.DetailInput{Project: projects.Project{ID: 1, Name: "وب‌سایت"}, Now: now}), "pj:list"},
		{"habits empty", habits.Panel(nil, now), "cat:work:daily"},
		{"habits", habits.Panel([]habits.Habit{{ID: 1, Name: "ورزش"}}, now), "cat:work:daily"},
		{"reminders empty", reminders.Panel(nil), "cat:work:daily"},
		{"reminders", reminders.Panel([]reminders.Reminder{{ID: 1, Text: "تماس", At: now + 60}}), "cat:work:daily"},
	}
	for _, c := range digestCases {
		back, homes := panelFooter(c.p)
		if back != c.want {
			t.Errorf("%s: back = %q, want %q", c.name, back, c.want)
		}
		if homes != 1 {
			t.Errorf("%s: home buttons = %d, want exactly 1", c.name, homes)
		}
	}
	// The project detail's old explicit "🗂 پروژه‌ها" row is gone
	// (Foot back covers it): no callback may appear twice.
	seen := map[string]int{}
	p := projects.DetailPanel(projects.DetailInput{Project: projects.Project{ID: 1, Name: "وب‌سایت"}, Now: now})
	for _, row := range p.Keyboard.InlineKeyboard {
		for _, btn := range row {
			seen[btn.CallbackData]++
		}
	}
	for cb, n := range seen {
		if n > 1 {
			t.Errorf("project detail: callback %q appears %d times", cb, n)
		}
	}
	// App menu: its old [⬅️ برگشت][🏠 منوی اصلی] row pointed both
	// buttons at "menu" — the duplicate is gone now.
	homes := 0
	for _, row := range appMenuKeyboard() {
		for _, btn := range row {
			if btn.CallbackData == "menu" {
				homes++
			}
		}
	}
	if homes != 1 {
		t.Errorf("app menu: menu buttons = %d, want exactly 1", homes)
	}
}

func TestV0634HelpCoversProactiveAndInline(t *testing.T) {
	for _, want := range []string{"پیشنهاد فعالانه", "/proactive", "اینلاین", "@your-bot",
		"دستورهای فوری", "/ping", "/time", "⬅️ برگشت"} {
		if !strings.Contains(HelpText, want) {
			t.Errorf("HelpText lacks %q", want)
		}
	}
	// Every help page must still fit one Telegram message.
	for i, pg := range HelpPages {
		if n := len([]rune(pg)); n > 4000 {
			t.Errorf("help page %d too long: %d runes", i, n)
		}
	}
}

// TestV0634HubsHaveGuideLine: every category hub used to show
// only its title; now each carries one guide line under it, and
// its footer still has exactly one home button.
func TestV0634HubsHaveGuideLine(t *testing.T) {
	b := openTestBot(t)
	cases := []struct{ action, guide string }{
		{"menu", "یک دسته رو بزن تا زیرمنوهاش باز بشه."},
		{"cat:work", "تسک و پروژه، روزمره، یادداشت و بایگانی"},
		{"cat:work:tasks", "تسک‌ها، پروژه‌ها، امروز و هفته و میان‌برها اینجاست."},
		{"cat:work:daily", "یادآوری، عادت و آمار تمرکز."},
		{"cat:work:notes", "یادداشت‌ها و بایگانی تسک‌های انجام‌شده."},
		{"cat:sys", "سلامت بریج، فایل و محتوا، تنظیمات."},
		{"cat:sys:health", "وضعیت زندهٔ بریج، کرون‌ها، صف پیام‌ها و بک‌آپ."},
		{"cat:sys:files", "فایل‌ها، جستجو و خروجی کامل."},
		{"cat:sys:settings", "اعلان‌ها و تنظیمات اپ."},
		{"cat:chats", "چت‌های جدا، گروه‌ها و سابقهٔ گفت‌وگو."},
		{"app:menu", "پنل‌های زندهٔ اپ Muse"},
	}
	for i, c := range cases {
		r := tap(t, b, int64(i+1), c.action)
		if r.Deferred {
			t.Fatalf("%s deferred", c.action)
		}
		if !strings.Contains(r.Text, c.guide) {
			t.Errorf("%s: no guide line %q in %q", c.action, c.guide, r.Text)
		}
		wantHomes := 1
		if c.action == "menu" {
			// The main menu IS home: no self-pointing 🏠 button.
			wantHomes = 0
		}
		if n := countHomes(r.Inline); n != wantHomes {
			t.Errorf("%s: home buttons = %d, want %d", c.action, n, wantHomes)
		}
	}
}

func countHomes(kb [][]panels.Button) int {
	n := 0
	for _, row := range kb {
		for _, btn := range row {
			if btn.CallbackData == "menu" {
				n++
			}
		}
	}
	return n
}

// TestV0634ReplyFooters: the plain-text replies that used to
// end with a single list button (or none) now carry the standard
// footer — ⬅️ back to the direct parent, exactly one 🏠.
func TestV0634ReplyFooters(t *testing.T) {
	b := openTestBot(t)
	now := int64(1796133000)
	// /shortcut reply backs to the shortcuts list.
	r := b.createShortcut(1, "صبح /today")
	if !hasButton(r.Inline, "sc:list") || !hasButton(r.Inline, "menu") || countHomes(r.Inline) != 1 {
		t.Errorf("createShortcut footer: %v", r.Inline)
	}
	// /habit reply backs to the habits list.
	r = b.cmdHabitAdd(1, "ورزش", now)
	if r.Deferred || !strings.Contains(r.Text, "ورزش") {
		t.Fatalf("/habit: deferred=%v text=%q", r.Deferred, r.Text)
	}
	if !hasButton(r.Inline, "habits") || countHomes(r.Inline) != 1 {
		t.Errorf("cmdHabitAdd footer: %v", r.Inline)
	}
	// Pending-answer habit creation (newhabit) has the same footer.
	if err := b.SetPending("newhabit"); err != nil {
		t.Fatal(err)
	}
	r = b.Dispatch(InboxRecord{UpdateID: 9, ChatID: 1, Text: "پیاده‌روی"})
	if r.Deferred || !strings.Contains(r.Text, "پیاده‌روی") {
		t.Fatalf("newhabit: deferred=%v text=%q", r.Deferred, r.Text)
	}
	if !hasButton(r.Inline, "habits") || countHomes(r.Inline) != 1 {
		t.Errorf("newhabit footer: %v", r.Inline)
	}
	// Quitting a live hangman board backs to the games menu.
	gid := "abcdef01"
	raw := `{"hangman":{"` + gid + `":{"word":"سیب","guessed":[],"wrong":[],"mid":1,"chat_id":1}},"hangman_active":{"1":"` + gid + `"}}`
	if err := os.WriteFile(filepath.Join(b.Dir, "games.json"), []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	r = b.quitGame(1, gid)
	if !hasButton(r.Inline, "gm:menu") || countHomes(r.Inline) != 1 {
		t.Errorf("quitGame footer: %v", r.Inline)
	}
}

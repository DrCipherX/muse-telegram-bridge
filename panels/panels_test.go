package panels

import (
	"strings"
	"testing"
	"time"

	"musebridge/lang"
)

// tehranEpoch builds an epoch for a Tehran wall time (for fixtures).
func tehranEpoch(y int, mo time.Month, d, h, mi int) int64 {
	loc := time.FixedZone("Tehran", TehranOffset)
	return time.Date(y, mo, d, h, mi, 0, 0, loc).Unix()
}

// ---------------------------------------------------------------- routing

func TestExactCallbacksAreSilent(t *testing.T) {
	for data := range ExactCallbacks {
		cb := ParseCallback(data)
		if !cb.Known || cb.Gate != GateSilent || cb.Kind != data {
			t.Errorf("ParseCallback(%q) = %+v, want Known silent Kind=%q", data, cb, data)
		}
		if cb.ID != "" || cb.Verb != "" {
			t.Errorf("ParseCallback(%q): ID/Verb should be empty, got %+v", data, cb)
		}
	}
}

func TestExactCallbackCount(t *testing.T) {
	// The old bot's _CB_EXACT has 76 entries, plus the Go alias
	// "qu:list" for qu:show and "sys:queue" (v0.6.5, the
	// 📬 صف پیام‌ها panel); the v0.6.18 merge removed the three
	// classic-game buttons (gm:tnew/gm:mnew/gm:dice) and added
	// the merged files hub (fl:hub); v0.6.22 added the
	// "digestpreview" action (the /digestpreview footer link in
	// the 23:00 evening digest). v0.6.24 removed the two xp
	// buttons and added the six submenu actions
	// (cat:work:tasks/daily/notes, cat:sys:health/files/settings).
	// v0.6.26 added two more: "sys:health" (the merged سلامت بریج
	// panel) and "nt:reads" (the «خواندنی» filter inside یادداشت‌ها).
	// v0.6.39 added "lang" (the /lang picker button).
	// A drift here means a button was added or dropped.
	if n := len(ExactCallbacks); n != 86 {
		t.Errorf("len(ExactCallbacks) = %d, want 86", n)
	}
}

func TestPrefixCallbacksAreSilent(t *testing.T) {
	cases := map[string]string{
		"tk:done:12": "tk:done", "tk:del:3": "tk:del", "tk:delok:3": "tk:delok",
		"tk:queue:3": "tk:queue", "tk:show:3": "tk:show", "tk:pin:3": "tk:pin",
		"tk:restore:3": "tk:restore", "tsub:4:1": "tsub", "sc:del:0": "sc:del",
		"pj:show:2": "pj:show", "pj:arch:2": "pj:arch", "pj:delok:2": "pj:delok",
		"hb:done:1": "hb:done", "nt:pin:1": "nt:pin",
		"rem:del:1": "rem:del", "nt:tag:مهم": "nt:tag", "rd:done:1": "rd:done",
		"fl:send:0": "fl:send", "hi:page:2": "hi:page", "help:pg:2": "help:pg", "ses:switch:abc": "ses:switch",
		"st:q:8-22": "st:q", "br:pg:1": "br:pg", "qu:up:5": "qu:up",
		"cr:show:0": "cr:show", "cr:rest:0": "cr:rest",
		"lib_file:3": "lib_file", "lib_send:3": "lib_send",
		"lib_del:3": "lib_del", "lib_delok:3": "lib_delok",
		"grp:show:-100": "grp:show", "grp:toggle:-100": "grp:toggle",
		"lang:en": "lang", "lang:fa": "lang",
	}
	for data, kind := range cases {
		cb := ParseCallback(data)
		if !cb.Known || cb.Gate != GateSilent || cb.Kind != kind {
			t.Errorf("ParseCallback(%q) = %+v, want Known silent Kind=%q", data, cb, kind)
		}
	}
	// v0.6.26 removed "pj:due:" and "pj:budget:" with the project
	// due date and budget (no handler, button or field left).
	// v0.6.39 added "lang:" (the lang:fa / lang:en switch).
	if n := len(PrefixCallbacks); n != 76 {
		t.Errorf("len(PrefixCallbacks) = %d, want 76", n)
	}
}

func TestParseCallbackIDsAndVerbs(t *testing.T) {
	cases := []struct {
		data           string
		kind, id, verb string
		idInt, verbInt int
	}{
		{"tk:pri:12:high", "tk:pri", "12", "high", 12, -1},
		{"tk:due:7:clear", "tk:due", "7", "clear", 7, -1},
		{"tk:rep:9:off", "tk:rep", "9", "off", 9, -1},
		{"tk:pri:12:tomorrow", "tk:pri", "12", "tomorrow", 12, -1},
		{"tsub:4:1", "tsub", "4", "1", 4, 1},
		{"pj:msdone:2:5", "pj:msdone", "2", "5", 2, 5},
		{"pj:ndel:2:9", "pj:ndel", "2", "9", 2, 9},
		{"pj:st:2:active", "pj:st", "2", "active", 2, -1},
		{"rem:snz:abc:15", "rem:snz", "abc", "15", -1, 15},
		{"rem:snz:abc:xx", "rem:snz", "abc", "xx", -1, 10}, // bad minutes -> 10
		{"rem:snz:abc", "rem:snz", "abc", "", -1, 10},      // missing -> 10
		{"nt:tag:مهم:کاری", "nt:tag", "مهم:کاری", "", -1, -1},
		{"tk:proj:all", "tk:proj", "all", "", -1, -1},
		{"tk:proj:پروژه:الف", "tk:proj", "پروژه:الف", "", -1, -1},
		{"grp:trig:-100:mention", "grp:trig", "-100", "mention", -100, -1},
		{"grp:aud:-100:admins", "grp:aud", "-100", "admins", -100, -1},
		{"lib_file:3", "lib_file", "3", "", 3, -1},
		{"fl:send:12", "fl:send", "12", "", -1, -1},
		{"ses:switch:g-100t5", "ses:switch", "g-100t5", "", -1, -1},
		{"tk:done:abc", "tk:done", "abc", "", -1, -1}, // cb_int -> -1
		{"tk:done:", "tk:done", "", "", -1, -1},
		{"hi:page:0", "hi:page", "0", "", 0, -1},
		{"help:pg:1", "help:pg", "1", "", 1, -1},
		{"grp:show:-1", "grp:show", "-1", "", -1, -1}, // literal -1 is a valid gid
	}
	for _, c := range cases {
		cb := ParseCallback(c.data)
		if cb.Kind != c.kind || cb.ID != c.id || cb.Verb != c.verb ||
			cb.IDInt != c.idInt || cb.VerbInt != c.verbInt {
			t.Errorf("ParseCallback(%q) = Kind=%q ID=%q Verb=%q IDInt=%d VerbInt=%d, want Kind=%q ID=%q Verb=%q IDInt=%d VerbInt=%d",
				c.data, cb.Kind, cb.ID, cb.Verb, cb.IDInt, cb.VerbInt,
				c.kind, c.id, c.verb, c.idInt, c.verbInt)
		}
	}
}

func TestDeferredCallbacks(t *testing.T) {
	cases := []struct {
		data           string
		kind, id, verb string
		idInt, verbInt int
	}{
		{"tk:run:7", "tk:run", "7", "", 7, -1},
		{"cancel:pending", "cancel", "pending", "", -1, -1},
		{"cancel:570038422", "cancel", "570038422", "", 570038422, -1},
		{"appfresh:goals", "appfresh", "goals", "", -1, -1},
		{"act:abcdef123456", "act", "abcdef123456", "", -1, -1},
		{"gm:hg:gid1:الف", "gm:hg", "gid1", "الف", -1, -1},
		{"gm:claude:chess", "gm:claude", "chess", "", -1, -1},
	}
	for _, c := range cases {
		cb := ParseCallback(c.data)
		if !cb.Known || cb.Gate != GateDeferred || cb.Kind != c.kind ||
			cb.ID != c.id || cb.Verb != c.verb ||
			cb.IDInt != c.idInt || cb.VerbInt != c.verbInt {
			t.Errorf("ParseCallback(%q) = %+v, want Deferred Kind=%q ID=%q Verb=%q IDInt=%d VerbInt=%d",
				c.data, cb, c.kind, c.id, c.verb, c.idInt, c.verbInt)
		}
	}
	// gm:quit: is deliberately outside the prefix table: the branch
	// answers itself, so it is deferred, not silent.
	cb := ParseCallback("gm:quit:gid9")
	if !cb.Known || cb.Gate != GateDeferred || cb.Kind != "gm:quit" || cb.ID != "gid9" {
		t.Errorf("ParseCallback(gm:quit:gid9) = %+v, want Deferred gm:quit gid9", cb)
	}
}

func TestUnknownCallbacksAreStale(t *testing.T) {
	// Worker action strings are NOT callback_data: as a tap they are
	// unknown and get the stale toast. Same for invented actions.
	for _, data := range []string{
		"", "foo", "goal:3", "goal_done:3", "feed:u1", "space:slug",
		"idea:abc", "opt:q1:2", "gorewrite:step3", "gorewrite:stop",
		"perm_approve:ap1", "tk:done", "gm:quit", "app:unknown",
	} {
		cb := ParseCallback(data)
		if cb.Known || cb.Gate != GateStale || cb.Kind != "unknown" {
			t.Errorf("ParseCallback(%q) = %+v, want unknown/stale", data, cb)
		}
	}
}

func TestAppPanelMaps(t *testing.T) {
	if AppPanelByCallback["app:goals"] != "goals" || AppPanelByCallback["app:dashboard"] != "dashboard" {
		t.Errorf("AppPanelByCallback = %v", AppPanelByCallback)
	}
	if len(AppPanelByCallback) != 11 {
		t.Errorf("len(AppPanelByCallback) = %d, want 11", len(AppPanelByCallback))
	}
	if AppPanelTitles["goals"] != "اهداف" || AppPanelTitles["dashboard"] != "داشبورد زنده" {
		t.Errorf("AppPanelTitles = %v", AppPanelTitles)
	}
	for _, k := range []string{"goals", "feed", "spaces", "ideas", "topics", "permissions"} {
		if !CacheablePanels[k] {
			t.Errorf("CacheablePanels missing %q", k)
		}
	}
	if CacheablePanels["dashboard"] || CacheablePanels["library"] {
		t.Error("dashboard/library must not be cacheable")
	}
	if PanelFooters["app"] != "app:menu" || PanelFooters["work"] != "cat:work" {
		t.Errorf("PanelFooters = %v", PanelFooters)
	}
}

// ---------------------------------------------------------------- worker actions

func TestParseWorkerAction(t *testing.T) {
	cases := []struct {
		action                string
		kind, id, verb, panel string
		pending, known        bool
	}{
		{"goal:12", "goal", "12", "", "goals", false, true},
		{"goal_done:12", "goal_done", "12", "", "goals", false, true},
		{"goal_reopen:12", "goal_reopen", "12", "", "goals", false, true},
		{"goal_rename:3", "goal_rename", "3", "", "goals", true, true},
		{"goal_entry:3", "goal_entry", "3", "", "goals", true, true},
		{"goal_del:3", "goal_del", "3", "", "goals", false, true},
		{"goal_delok:3", "goal_delok", "3", "", "goals", false, true},
		{"feed:u1", "feed", "u1", "", "feed", false, true},
		{"feed_del:u1", "feed_del", "u1", "", "feed", false, true},
		{"feed_delok:u1", "feed_delok", "u1", "", "feed", false, true},
		{"feed_move:u1", "feed_move", "u1", "", "feed", true, true},
		{"feed_prompt", "feed_prompt", "", "", "feed", false, true},
		{"feed_prompt_edit", "feed_prompt_edit", "", "", "feed", true, true},
		{"feed_regen", "feed_regen", "", "", "feed", false, true},
		{"feed_search", "feed_search", "", "", "feed", true, true},
		{"space:my-space", "space", "my-space", "", "spaces", false, true},
		{"space_share:s", "space_share", "s", "", "spaces", false, true},
		{"space_shareok:s", "space_shareok", "s", "", "spaces", false, true},
		{"space_del:s", "space_del", "s", "", "spaces", false, true},
		{"space_delok:s", "space_delok", "s", "", "spaces", false, true},
		{"idea:abc", "idea", "abc", "", "ideas", false, true},
		{"idea_run:abc", "idea_run", "abc", "", "ideas", false, true},
		{"idea_dismiss:abc", "idea_dismiss", "abc", "", "ideas", false, true},
		{"opt:q1:2", "opt", "q1", "2", "", false, true},
		{"opt:q1:0", "opt", "q1", "0", "", false, true},
		{"followup:570038688", "followup", "570038688", "", "", false, true},
		{"proactive_mute", "proactive_mute", "", "", "", false, true},
		{"perm_approve:ap1", "perm_approve", "ap1", "", "permissions", false, true},
		{"perm_deny:ap1", "perm_deny", "ap1", "", "permissions", false, true},
		{"device:d1", "device", "d1", "", "devices", false, true},
		{"sub_plans", "sub_plans", "", "", "subscription", false, true},
		{"persona", "persona", "", "", "settings", false, true},
		{"memory", "memory", "", "", "settings", false, true},
		{"notify", "notify", "", "", "settings", false, true},
		{"wallet", "wallet", "", "", "settings", false, true},
		{"feedgoal", "feedgoal", "", "", "settings", false, true},
		{"topic:123", "topic", "123", "", "topics", false, true},
		{"topic_rename", "topic_rename", "", "", "topics", true, true},
		{"topic_archive", "topic_archive", "", "", "topics", false, true},
		{"topic_del", "topic_del", "", "", "topics", false, true},
		{"topic_delok", "topic_delok", "", "", "topics", false, true},
		{"relay_main", "relay_main", "", "", "topics", false, true},
		{"newgoal", "newgoal", "", "", "", true, true},
		{"newspace", "newspace", "", "", "", true, true},
		{"newdoc", "newdoc", "", "", "", true, true},
		{"newtopic", "newtopic", "", "", "", true, true},
		{"gorewrite:step3", "unknown", "step3", "", "", false, false},
		{"gorewrite:stop", "unknown", "stop", "", "", false, false},
		{"bogus:1", "unknown", "1", "", "", false, false},
	}
	for _, c := range cases {
		a := ParseWorkerAction(c.action)
		if a.Kind != c.kind || a.ID != c.id || a.Verb != c.verb ||
			a.Panel != c.panel || a.Pending != c.pending || a.Known != c.known {
			t.Errorf("ParseWorkerAction(%q) = %+v, want Kind=%q ID=%q Verb=%q Panel=%q Pending=%v Known=%v",
				c.action, a, c.kind, c.id, c.verb, c.panel, c.pending, c.known)
		}
	}
	// Permission taps have the fixed relay reply.
	a := ParseWorkerAction("perm_approve:ap1")
	if a.Reply != PermDecisionReply {
		t.Errorf("perm_approve Reply = %q, want %q", a.Reply, PermDecisionReply)
	}
	// Stale library actions only ever say the legacy line.
	for _, s := range []string{"lib_file:3", "lib_send:0", "lib_del:2", "lib_delok:2", "lib_old:9"} {
		a := ParseWorkerAction(s)
		if !a.LegacyLibrary || a.Reply != LegacyLibraryReply {
			t.Errorf("ParseWorkerAction(%q) = %+v, want legacy library reply", s, a)
		}
	}
	// ...while the same string as bot callback_data is live.
	cb := ParseCallback("lib_file:3")
	if !cb.Known || cb.Gate != GateSilent {
		t.Errorf("ParseCallback(lib_file:3) = %+v, want known silent", cb)
	}
}

// ---------------------------------------------------------------- keyboards

func TestFoot(t *testing.T) {
	// Drops a pre-existing home-only row, appends back + home.
	kb := Foot(Keyboard{InlineKeyboard: [][]Button{
		{{Text: "x", CallbackData: "tk:list"}},
		{{Text: "🏠 منوی اصلی", CallbackData: "menu"}},
	}}, "cat:work")
	if len(kb.InlineKeyboard) != 2 {
		t.Fatalf("Foot rows = %d, want 2: %+v", len(kb.InlineKeyboard), kb)
	}
	foot := kb.InlineKeyboard[1]
	if len(foot) != 2 || foot[0].CallbackData != "cat:work" || foot[1].CallbackData != "menu" {
		t.Errorf("footer = %+v, want [cat:work menu]", foot)
	}
	// No back: only the home button.
	kb = Foot(Keyboard{}, "")
	if len(kb.InlineKeyboard) != 1 || len(kb.InlineKeyboard[0]) != 1 ||
		kb.InlineKeyboard[0][0].CallbackData != "menu" {
		t.Errorf("Foot(empty, '') = %+v", kb)
	}
}

func TestMenuKeyboards(t *testing.T) {
	if len(MenuKB.InlineKeyboard) != 3 {
		t.Errorf("MenuKB rows = %d, want 3", len(MenuKB.InlineKeyboard))
	}
	if len(AppMenuKB.InlineKeyboard) != 6 || len(CatWorkKB.InlineKeyboard) != 3 ||
		len(CatSysKB.InlineKeyboard) != 3 || len(CatChatsKB.InlineKeyboard) != 3 {
		t.Errorf("hub row counts: app=%d work=%d sys=%d chats=%d",
			len(AppMenuKB.InlineKeyboard), len(CatWorkKB.InlineKeyboard),
			len(CatSysKB.InlineKeyboard), len(CatChatsKB.InlineKeyboard))
	}
	if len(CatWorkTasksKB.InlineKeyboard) != 5 || len(CatWorkDailyKB.InlineKeyboard) != 3 ||
		len(CatWorkNotesKB.InlineKeyboard) != 3 || len(CatSysHealthKB.InlineKeyboard) != 4 ||
		len(CatSysFilesKB.InlineKeyboard) != 3 || len(CatSysSettingsKB.InlineKeyboard) != 3 {
		t.Errorf("submenu row counts: workTasks=%d workDaily=%d workNotes=%d sysHealth=%d sysFiles=%d sysSettings=%d",
			len(CatWorkTasksKB.InlineKeyboard), len(CatWorkDailyKB.InlineKeyboard),
			len(CatWorkNotesKB.InlineKeyboard), len(CatSysHealthKB.InlineKeyboard),
			len(CatSysFilesKB.InlineKeyboard), len(CatSysSettingsKB.InlineKeyboard))
	}
	// Every callback_data in the hubs must route known.
	for _, kb := range []Keyboard{MenuKB, AppMenuKB, SysMenuKB, CatWorkKB, CatSysKB, CatChatsKB,
		CatWorkTasksKB, CatWorkDailyKB, CatWorkNotesKB, CatSysHealthKB, CatSysFilesKB, CatSysSettingsKB} {
		for _, row := range kb.InlineKeyboard {
			for _, b := range row {
				if !ParseCallback(b.CallbackData).Known {
					t.Errorf("hub button %q routes unknown", b.CallbackData)
				}
			}
		}
	}
	if len(CancelKB(570038422).InlineKeyboard[0]) != 1 ||
		CancelKB(570038422).InlineKeyboard[0][0].CallbackData != "cancel:570038422" {
		t.Errorf("CancelKB = %+v", CancelKB(570038422))
	}
	if PendingKB.InlineKeyboard[0][0].CallbackData != "cancel:pending" {
		t.Errorf("PendingKB = %+v", PendingKB)
	}
}

// ---------------------------------------------------------------- builders

func TestJalali(t *testing.T) {
	cases := []struct {
		y    int
		mo   time.Month
		d    int
		want string
	}{
		{2024, time.March, 20, "1403/01/01"},
		{2025, time.March, 21, "1404/01/01"},
		{2026, time.March, 21, "1405/01/01"},
		{2026, time.November, 29, "1405/09/08"},
	}
	for _, c := range cases {
		if got := jalaliStr(tehranEpoch(c.y, c.mo, c.d, 12, 0), "%Y/%m/%d"); got != c.want {
			t.Errorf("jalali %d-%02d-%02d = %q, want %q", c.y, c.mo, c.d, got, c.want)
		}
	}
	if got := tehranStr(tehranEpoch(2026, time.December, 1, 16, 31), "%H:%M"); got != "16:31" {
		t.Errorf("tehranStr = %q, want 16:31", got)
	}
}

func TestTaskDueLabel(t *testing.T) {
	now := tehranEpoch(2026, time.December, 1, 12, 0)
	dayStart := tehranDayStart(now)
	cases := []struct {
		due  int64
		want string
	}{
		{0, ""},
		{dayStart - 3600, " 📅 ⏰ موعد گذشته"},
		{dayStart + 3600, " 📅 امروز"},
		{dayStart + 86400 + 3600, " 📅 فردا"},
		{dayStart + 5*86400, " 📅 " + jalaliStr(dayStart+5*86400, "%Y/%m/%d")},
	}
	for _, c := range cases {
		if got := TaskDueLabel(Task{Due: c.due}, now); got != c.want {
			t.Errorf("TaskDueLabel(due=%d) = %q, want %q", c.due, got, c.want)
		}
	}
}

func TestTasksPanelEmpty(t *testing.T) {
	p := TasksPanel(nil, nil, "", 0, false, tehranEpoch(2026, time.December, 1, 12, 0), lang.FA)
	want := RLM + "<b>📋 تسک‌ها</b>\nتسکی نیست. با <code>/newtask</code> بساز."
	if p.Text != want {
		t.Errorf("empty tasks text = %q, want %q", p.Text, want)
	}
	if len(p.Keyboard.InlineKeyboard) != 1 ||
		len(p.Keyboard.InlineKeyboard[0]) != 2 ||
		p.Keyboard.InlineKeyboard[0][0].CallbackData != "cat:work:tasks" ||
		p.Keyboard.InlineKeyboard[0][1].CallbackData != "menu" {
		t.Errorf("empty tasks footer = %+v", p.Keyboard)
	}
}

func TestTasksPanel(t *testing.T) {
	now := tehranEpoch(2026, time.December, 1, 12, 0)
	dayStart := tehranDayStart(now)
	tasks := []Task{
		{ID: 1, Text: "خرید نان", Status: "open", Priority: "high", Due: dayStart + 3600, Pinned: true},
		{ID: 2, Text: "تماس با علی", Status: "queued", QPos: 1},
		{ID: 3, Text: "گزارش", Status: "running", Project: "بریج", ProjectID: 7},
		{ID: 4, Text: "قدیمی", Status: "done"},
		{ID: 5, Text: "انجام‌شده ۲", Status: "done"},
	}
	p := TasksPanel(tasks, []string{"بریج"}, "", 7, true, now, lang.FA)
	if !strings.Contains(p.Text, "<b>📋 تسک‌های باز (3)</b>") {
		t.Errorf("header missing in %q", p.Text)
	}
	if !strings.Contains(p.Text, "<b>#1</b> 📌 🔴 📅 امروز — خرید نان") {
		t.Errorf("pinned high task line wrong in %q", p.Text)
	}
	if !strings.Contains(p.Text, "<b>#2</b> 📋 توی صف") {
		t.Errorf("queued mark missing in %q", p.Text)
	}
	// Queue section (v0.6.26 merge): the work queue is the top
	// section of the task list now.
	if !strings.Contains(p.Text, "📋 صف کار: ▶️ فعال — 1 در حال اجرا · 1 در صف") {
		t.Errorf("queue header missing in %q", p.Text)
	}
	if !strings.Contains(p.Text, "🏃 #3 — گزارش") || !strings.Contains(p.Text, "1. #2 — تماس با علی") {
		t.Errorf("queue items missing in %q", p.Text)
	}
	if !strings.Contains(p.Text, "<b>#3</b> 🏃 در حال اجرا") {
		t.Errorf("running mark missing in %q", p.Text)
	}
	if !strings.Contains(p.Text, "<b>✔️ انجام‌شده‌های اخیر</b>") ||
		!strings.Contains(p.Text, "<s>#4 — قدیمی</s>") {
		t.Errorf("done tail missing in %q", p.Text)
	}
	if !buttonHas(p, "🗂 همه ✅") || !buttonHas(p, "🗂 بریج") {
		t.Errorf("project filter row missing in %+v", p.Keyboard)
	}
	// Active project's task sorts first among its rank peers, and
	// every emitted callback routes known.
	for _, row := range p.Keyboard.InlineKeyboard {
		for _, b := range row {
			if !ParseCallback(b.CallbackData).Known {
				t.Errorf("tasks button %q routes unknown", b.CallbackData)
			}
		}
	}
}

func TestTasksPanelCap(t *testing.T) {
	now := tehranEpoch(2026, time.December, 1, 12, 0)
	var tasks []Task
	for i := 1; i <= 21; i++ {
		tasks = append(tasks, Task{ID: i, Text: "x", Status: "open"})
	}
	p := TasksPanel(tasks, nil, "", 0, false, now, lang.FA)
	if !strings.Contains(p.Text, "(۲۰ تای اول نشون داده می‌شه؛ 1 تای دیگه هم هست)") {
		t.Errorf("cap note missing in %q", p.Text)
	}
	if strings.Contains(p.Text, "#21</b>") {
		t.Errorf("task 21 leaked past the cap in %q", p.Text)
	}
}

func TestTaskDetailPanel(t *testing.T) {
	now := tehranEpoch(2026, time.December, 1, 12, 0)
	p, ok := TaskDetailPanel(Task{
		ID: 5, Text: "خرید <نان>", Status: "open", Priority: "high",
		Due: tehranDayStart(now) + 3600, Project: "بریج", ProjectID: 7,
		Repeat: "daily", Pinned: true,
		Subs: []Subtask{{Text: "آرد", Done: true}, {Text: "خمیر", Done: false}},
	}, now)
	if !ok {
		t.Fatal("TaskDetailPanel returned not-ok")
	}
	for _, want := range []string{
		"<b>📋 تسک #5</b>",
		"خرید &lt;نان&gt;",
		"وضعیت: <b>open</b> · اولویت: <b>بالا</b> · موعد: 📅 امروز",
		"🗂 پروژه: <b>بریج</b> · 🔁 تکرار: <b>روزانه</b> · 📌 پین شده",
		"☑️ زیروظیفه‌ها: <b>1/2</b>",
		"✅ آرد",
		"⬜ خمیر",
	} {
		if !strings.Contains(p.Text, want) {
			t.Errorf("detail text missing %q in:\n%s", want, p.Text)
		}
	}
	// Buttons: priority row, due row, run/done, repeat row, pin,
	// project row, subtask rows — all must route known.
	for _, row := range p.Keyboard.InlineKeyboard {
		for _, b := range row {
			if !ParseCallback(b.CallbackData).Known {
				t.Errorf("detail button %q routes unknown", b.CallbackData)
			}
		}
	}
	found := false
	for _, row := range p.Keyboard.InlineKeyboard {
		for _, b := range row {
			if b.CallbackData == "pj:show:7" {
				found = true
			}
		}
	}
	if !found {
		t.Error("project row pj:show:7 missing")
	}
}

func TestDashboardText(t *testing.T) {
	in := DashboardInput{
		BridgeActive: true, BridgeStatus: "active", RelayLabel: "چت اصلی",
		FreeMem: "512 از 7823", OpenTasks: 3, Notes: 2, Reminders: 1,
		EnabledCrons: 4,
		DashCache:    &DashCache{GoalsActive: "2", FeedLatest: "خبر تازه", SpacesCount: "1"},
		LastBackup:   "هنوز گرفته نشده",
	}
	text := DashboardText(in)
	for _, want := range []string{
		"<b>📊 داشبورد</b>",
		"پل تلگرام: 🟢 <code>active</code>",
		"📍 الان توی: <b>چت اصلی</b>",
		"🧠 حافظه آزاد: <code>512 از 7823 MB</code>",
		"📋 تسک‌های باز: <b>3</b> · 📝 یادداشت‌ها: <b>2</b> · ⏰ یادآوری‌ها: <b>1</b> · ⏱ کرون‌های فعال: <b>4</b>",
		"🎯 اهداف فعال: <b>2</b>",
		"📰 تازه‌ترین فید: خبر تازه",
		"🧩 Spaces: <b>1</b>",
		"🗄 آخرین بک‌آپ بریج: هنوز گرفته نشده",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("dashboard missing %q in:\n%s", want, text)
		}
	}
	// No cache: the three cache lines are omitted entirely.
	in.DashCache = nil
	if strings.Contains(DashboardText(in), "اهداف فعال") {
		t.Error("dashboard without cache must omit the cache lines")
	}
	// Inactive bridge shows 🔴.
	in.BridgeActive = false
	in.BridgeStatus = "inactive"
	if !strings.Contains(DashboardText(in), "پل تلگرام: 🔴 <code>inactive</code>") {
		t.Error("inactive bridge dot wrong")
	}
}

func TestGroupsPanel(t *testing.T) {
	p := GroupsPanel(nil)
	if !strings.Contains(p.Text, "هنوز گروهی ثبت نشده") {
		t.Errorf("empty groups text = %q", p.Text)
	}
	g1 := NewGroup(-100)
	g1.Title = "گروه تست"
	g1.Seen = tehranEpoch(2026, time.December, 1, 10, 0)
	g2 := NewGroup(-200)
	g2.Title = "قدیمی‌تر"
	g2.Enabled = false
	g2.Seen = tehranEpoch(2026, time.November, 30, 10, 0)
	p = GroupsPanel([]Group{g2, g1}) // newest activity first
	if !strings.HasPrefix(strings.Split(p.Text, "\n")[2], "• <b>گروه تست</b>") {
		t.Errorf("groups not sorted by seen desc in:\n%s", p.Text)
	}
	if !strings.Contains(p.Text, "• <b>گروه تست</b> — منشن یا ریپلای · فقط سایفر · ✅ فعال") {
		t.Errorf("group line wrong in:\n%s", p.Text)
	}
	if !strings.Contains(p.Text, "• <b>قدیمی‌تر</b> — منشن یا ریپلای · فقط سایفر · ⏸ خاموش") {
		t.Errorf("disabled group line wrong in:\n%s", p.Text)
	}
	for _, row := range p.Keyboard.InlineKeyboard {
		for _, b := range row {
			if !ParseCallback(b.CallbackData).Known {
				t.Errorf("groups button %q routes unknown", b.CallbackData)
			}
		}
	}
}

func TestGroupDetailPanel(t *testing.T) {
	g := NewGroup(-100)
	g.Title = "گروه تست"
	g.Seen = tehranEpoch(2026, time.December, 1, 10, 30)
	p := GroupDetailPanel(g)
	for _, want := range []string{
		"<b>👥 گروه تست</b>",
		"وضعیت: <b>✅ فعال</b>",
		"تریگر: <b>منشن یا ریپلای</b>",
		"مخاطب: <b>فقط سایفر</b>",
		"آخرین فعالیت: 2026/12/01 10:30",
		"⏸ خاموش کن",
		"🗑 حذف از لیست",
	} {
		if !strings.Contains(p.Text, want) && !buttonHas(p, want) {
			t.Errorf("group detail missing %q in:\n%s", want, p.Text)
		}
	}
	// Trigger buttons carry the ✅ mark on the current value.
	if !buttonHas(p, "✅ منشن یا ریپلای") || !buttonHas(p, "فقط منشن") {
		t.Errorf("trigger buttons wrong: %+v", p.Keyboard)
	}
	for _, row := range p.Keyboard.InlineKeyboard {
		for _, b := range row {
			if !ParseCallback(b.CallbackData).Known {
				t.Errorf("group detail button %q routes unknown", b.CallbackData)
			}
		}
	}
}

// buttonHas reports whether any button has the given text.
func buttonHas(p Panel, text string) bool {
	for _, row := range p.Keyboard.InlineKeyboard {
		for _, b := range row {
			if b.Text == text {
				return true
			}
		}
	}
	return false
}

func TestLibraryPanel(t *testing.T) {
	p := LibraryPanel(nil)
	if !strings.Contains(p.Text, "هنوز فایلی توی کتابخانه نیست") {
		t.Errorf("empty library text = %q", p.Text)
	}
	entries := []LibraryEntry{
		{Path: "/home/testuser/workspace/your_files/a.pdf", Size: 2048, ModTime: tehranEpoch(2026, time.December, 1, 9, 0)},
		{Path: "/home/testuser/workspace/your_files/b.docx", Size: 500, ModTime: tehranEpoch(2026, time.November, 30, 9, 0)},
	}
	p = LibraryPanel(entries)
	if !strings.Contains(p.Text, "<b>📚 کتابخانه (2)</b>") ||
		!strings.Contains(p.Text, "• a.pdf — <code>2 KB</code>") ||
		!strings.Contains(p.Text, "• b.docx — <code>500 B</code>") {
		t.Errorf("library text wrong:\n%s", p.Text)
	}
	d, ok := LibraryDetailPanel(entries[0], 0, "/home/testuser")
	if !ok {
		t.Fatal("LibraryDetailPanel returned not-ok")
	}
	for _, want := range []string{
		"<b>📄 a.pdf</b>",
		"حجم: <code>2 KB</code>",
		"آخرین تغییر: <code>2026/12/01 09:00</code>",
		"مسیر: <code>~/workspace/your_files/a.pdf</code>",
	} {
		if !strings.Contains(d.Text, want) {
			t.Errorf("library detail missing %q in:\n%s", want, d.Text)
		}
	}
	if _, ok := LibraryDetailPanel(LibraryEntry{}, 9, ""); ok {
		t.Error("empty library entry must return not-ok")
	}
	for _, row := range p.Keyboard.InlineKeyboard {
		for _, b := range row {
			if !ParseCallback(b.CallbackData).Known {
				t.Errorf("library button %q routes unknown", b.CallbackData)
			}
		}
	}
}

func TestCachePanelRender(t *testing.T) {
	// Non-cacheable kind / empty text: no render.
	if _, ok := CachePanelRender("dashboard", "x", nil, 0); ok {
		t.Error("dashboard must not render from cache")
	}
	if _, ok := CachePanelRender("goals", "", nil, 0); ok {
		t.Error("empty cache text must not render")
	}
	// Markdown-lite conversion.
	p, ok := CachePanelRender("goals", "**هدف اول**\n`note`", [][]Button{
		{{Text: "باز کن", CallbackData: "act:abc123"}},
	}, tehranEpoch(2026, time.December, 1, 16, 30))
	if !ok {
		t.Fatal("cache render failed")
	}
	if !strings.Contains(p.Text, "<b>هدف اول</b>") || !strings.Contains(p.Text, "<code>note</code>") {
		t.Errorf("md-lite not converted in %q", p.Text)
	}
	if !strings.Contains(p.Text, "از حافظه (<code>16:30</code>)") {
		t.Errorf("cache note missing in %q", p.Text)
	}
	// Refresh row + footer.
	last := p.Keyboard.InlineKeyboard
	refresh := last[len(last)-2]
	if len(refresh) != 1 || refresh[0].CallbackData != "appfresh:goals" {
		t.Errorf("refresh row = %+v", refresh)
	}
	foot := last[len(last)-1]
	if foot[len(foot)-1].CallbackData != "menu" {
		t.Errorf("footer = %+v", foot)
	}
	// Plain text is RLM-escaped, not converted.
	p, _ = CachePanelRender("feed", "خبر <تازه>", nil, 0)
	if !strings.HasPrefix(p.Text, RLM+"خبر &lt;تازه&gt;") {
		t.Errorf("plain cache text = %q", p.Text)
	}
	// Raw HTML passes through untouched.
	p, _ = CachePanelRender("ideas", "<b>ایده</b>", nil, 0)
	if !strings.HasPrefix(p.Text, "<b>ایده</b>") {
		t.Errorf("html cache text = %q", p.Text)
	}
}

func TestPanelPendingPrompt(t *testing.T) {
	cases := map[string]string{
		"newgoal":          "🎯 هدفت چیه؟ بنویس و بفرست 👇",
		"newspace":         "🧩 Space برای چی بسازی؟ چی توش باشد؟ بنویس و بفرست 👇",
		"feed_search":      "🔍 چی رو توی فید بگردم؟ بنویس و بفرست 👇",
		"goal_rename:5":    "✏️ اسم جدید هدف رو بنویس و بفرست 👇",
		"goal_entry:5":     "📝 متن پیشرفت هدف رو بنویس و بفرست 👇",
		"feed_move:u1":     "↕️ شماره ردیف جدید پست رو بنویس و بفرست 👇",
		"feed_prompt_edit": "⚙️ متن جدید پرامپت فید رو بنویس و بفرست 👇",
		"bogus":            "✍️ پاسخ رو بنویس و بفرست 👇",
	}
	for kind, want := range cases {
		got := PanelPendingPrompt(kind)
		if !strings.HasPrefix(got, RLM+"<b>✍️ پاسخ پنل</b>\n"+want) {
			t.Errorf("PanelPendingPrompt(%q) = %q, want prompt %q", kind, got, want)
		}
	}
}

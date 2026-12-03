package panels

import (
	"fmt"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"musebridge/lang"
)

// Panel builders: pure functions from data to the exact text+buttons
// the user sees. Data comes from the caller (state files, tool
// results); nothing here reads disk, calls Telegram, or keeps state.

// ---------------------------------------------------------------- dashboard

// DashCache is the worker-maintained dashboard cache (state.dash_cache).
type DashCache struct {
	GoalsActive string
	FeedLatest  string
	SpacesCount string
}

// DashboardInput is everything DashboardText needs.
type DashboardInput struct {
	Lang         string // "fa" (default) or "en"; set by the engine from state.json
	BridgeActive bool   // systemctl is-active == "active"
	BridgeStatus string // e.g. "active"
	RelayLabel   string // "چت اصلی" or the side-chat title
	FreeMem      string // e.g. "512 از 7823" (the " MB" suffix is added here)
	OpenTasks    int
	Notes        int
	Reminders    int
	EnabledCrons int
	// DashCache is nil when there is no cache (an empty cache is
	// also omitted, as in the old bot).
	DashCache  *DashCache
	LastBackup string // e.g. "هنوز گرفته نشده" or a relative age
}

// DashboardText renders the 📊 داشبورد panel in in.Lang
// (Persian when empty — pre-i18n behaviour).
func DashboardText(in DashboardInput) string {
	l := in.Lang
	if l != "en" {
		l = "fa"
	}
	tr := func(key string) string { return lang.T(lang.Lang(l), key) }
	dot := "🔴"
	if in.BridgeActive {
		dot = "🟢"
	}
	lines := []string{
		RLM + "<b>" + tr("dash.title") + "</b>",
		fmt.Sprintf("%s: %s %s", tr("dash.bridge"), dot, code(in.BridgeStatus)),
		fmt.Sprintf("%s: <b>%s</b>", tr("dash.relay"), esc(in.RelayLabel)),
		fmt.Sprintf("%s: %s", tr("dash.freemem"), code(in.FreeMem+" MB")),
		fmt.Sprintf("%s: <b>%d</b> · %s: <b>%d</b> · "+
			"%s: <b>%d</b> · %s: <b>%d</b>",
			tr("dash.open_tasks"), in.OpenTasks, tr("dash.notes"), in.Notes, tr("dash.reminders"), in.Reminders, tr("dash.crons"), in.EnabledCrons),
	}
	if in.DashCache != nil {
		c := in.DashCache
		latest := c.FeedLatest
		if latest == "" {
			latest = "—"
		}
		lines = append(lines,
			fmt.Sprintf("%s: <b>%s</b>", tr("dash.goals_active"), esc(c.GoalsActive)),
			fmt.Sprintf("%s: %s", tr("dash.feed_latest"), esc(latest)),
			fmt.Sprintf("🧩 Spaces: <b>%s</b>", esc(c.SpacesCount)),
		)
	}
	lines = append(lines, fmt.Sprintf("%s: %s", tr("dash.last_backup"), in.LastBackup))
	return strings.Join(lines, "\n")
}

// ---------------------------------------------------------------- tasks

// PriorityLabels are the Persian priority names.
var PriorityLabels = map[string]string{
	"high": "بالا", "normal": "معمولی", "low": "کم",
}

// PriorityLabelsFor returns the priority names in language l.
func PriorityLabelsFor(l lang.Lang) map[string]string {
	return map[string]string{
		"high":   lang.T(l, "tasks.priority_high"),
		"normal": lang.T(l, "tasks.priority_normal"),
		"low":    lang.T(l, "tasks.priority_low"),
	}
}

// priorityEmoji and priorityRank mirror the old bot's tables.
var priorityEmoji = map[string]string{"high": "🔴", "normal": "", "low": "🔵"}
var priorityRank = map[string]int{"high": 0, "normal": 1, "low": 2}

// RepeatLabels are the Persian repeat names.
var RepeatLabels = map[string]string{
	"daily": "روزانه", "weekly": "هفتگی", "monthly": "ماهانه",
}

// RepeatLabelsFor returns the repeat names in language l.
func RepeatLabelsFor(l lang.Lang) map[string]string {
	return map[string]string{
		"daily":   lang.T(l, "tasks.repeat_daily"),
		"weekly":  lang.T(l, "tasks.repeat_weekly"),
		"monthly": lang.T(l, "tasks.repeat_monthly"),
	}
}

// Subtask is one checklist item of a task.
type Subtask struct {
	Text string
	Done bool
}

// Task is a task record as the panels need it.
type Task struct {
	ID        int
	Text      string
	Status    string // open, queued, running, done
	Priority  string // high, normal, low; "" means normal
	Due       int64  // unix epoch, 0 = no due date
	Pinned    bool
	Project   string // project label (legacy name or real project name)
	ProjectID int    // real project id, 0 = none
	Repeat    string // daily, weekly, monthly; "" = none
	QPos      int    // queue position within its project
	Subs      []Subtask
}

// taskPriority returns the effective priority ("normal" by default).
func taskPriority(t Task) string {
	if _, ok := PriorityLabels[t.Priority]; ok {
		return t.Priority
	}
	return "normal"
}

// TaskDueLabel renders the due-date suffix for a task list/detail
// line (" 📅 امروز", " 📅 فردا", " 📅 ⏰ موعد گذشته", " 📅 1405/09/08",
// or "" when there is no due date).
// TaskDueLabel is TaskDueLabelFor in Persian (pre-i18n behaviour).
func TaskDueLabel(t Task, now int64) string { return TaskDueLabelFor(t, now, lang.FA) }

// gregorianStr renders an epoch as a Gregorian date in Tehran,
// the English counterpart of jalaliStr.
func gregorianStr(epoch int64, format string) string {
	t := timeUnix(epoch + TehranOffset)
	rep := strings.NewReplacer(
		"%Y", strconv.Itoa(t.Year()),
		"%m", fmt.Sprintf("%02d", int(t.Month())),
		"%d", fmt.Sprintf("%02d", t.Day()),
	)
	return rep.Replace(format)
}

// TaskDueLabelFor is the task due label in language l: English
// uses Gregorian dates instead of Jalali.
func TaskDueLabelFor(t Task, now int64, l lang.Lang) string {
	if t.Due == 0 {
		return ""
	}
	start := tehranDayStart(now)
	if t.Due < start {
		return lang.T(l, "tasks.overdue")
	}
	switch day := (t.Due - start) / 86400; day {
	case 0:
		return lang.T(l, "tasks.due_today")
	case 1:
		return lang.T(l, "tasks.due_tomorrow")
	default:
		if l == lang.EN {
			return " 📅 " + gregorianStr(t.Due, "%Y/%m/%d")
		}
		return " 📅 " + jalaliStr(t.Due, "%Y/%m/%d")
	}
}

// taskSortKey orders open tasks the way users see them: pinned first,
// then the active project's tasks, then by status (running, queued,
// open), then — for open tasks — priority, due date, id; for queued /
// running tasks, queue position, id.
func taskSortKey(t Task, activeProjectID int) (pin, act, rank, pri, ord, id int64) {
	pin = 1
	if t.Pinned {
		pin = 0
	}
	act = 1
	if activeProjectID != 0 && t.ProjectID == activeProjectID {
		act = 0
	}
	switch t.Status {
	case "running":
		rank = 0
	case "queued":
		rank = 1
	default: // open
		rank = 2
	}
	if t.Status == "open" {
		pri = int64(priorityRank[taskPriority(t)])
		ord = t.Due
		if ord == 0 {
			ord = 1e18
		}
	} else {
		ord = int64(t.QPos)
	}
	return pin, act, rank, pri, ord, int64(t.ID)
}

// TasksPanel renders the 📋 تسک‌ها list. projects is the sorted set
// of project names for the filter row (real projects plus any legacy
// label still on a task); project selects the current filter ("" =
// all); activeProjectID is the active project for sort order.
// queueActive is the master queue switch: the work queue is the
// top section of this list now (v0.6.26 merge — the separate
// «📋 صف کار» submenu button is gone; /queue and qu:show still
// open the full queue panel with its controls).
func TasksPanel(tasks []Task, projects []string, project string, activeProjectID int, queueActive bool, now int64, l lang.Lang) Panel {
	// tr renders a table string in language l, formatting it
	// when arguments are given.
	tr := func(key string, args ...any) string {
		if len(args) == 0 {
			return lang.T(l, key)
		}
		return fmt.Sprintf(lang.T(l, key), args...)
	}
	var open, done []Task
	for _, t := range tasks {
		switch t.Status {
		case "open", "queued", "running":
			if project == "" || t.Project == project {
				open = append(open, t)
			}
		case "done":
			done = append(done, t)
		}
	}
	sort.SliceStable(open, func(i, j int) bool {
		pi, ai, ri, pri, oi, idi := taskSortKey(open[i], activeProjectID)
		pj, aj, rj, prj, oj, idj := taskSortKey(open[j], activeProjectID)
		switch {
		case pi != pj:
			return pi < pj
		case ai != aj:
			return ai < aj
		case ri != rj:
			return ri < rj
		case pri != prj:
			return pri < prj
		case oi != oj:
			return oi < oj
		default:
			return idi < idj
		}
	})
	if len(open) == 0 && len(done) == 0 {
		return Panel{
			Text:     RLM + "<b>" + tr("tasks.title") + "</b>\n" + tr("tasks.empty_hint"),
			Keyboard: Foot(BackMainKB, "cat:work:tasks"),
		}
	}
	header := "<b>" + tr("tasks.open", len(open)) + "</b>"
	if project != "" {
		header = "<b>" + tr("tasks.open_project", esc(project), len(open)) + "</b>"
	}
	lines := []string{RLM + header}
	// Queue section (v0.6.26 merge): running + queued tasks, in
	// queue order, at the top of the list.
	var running, queued []Task
	for _, t := range open {
		switch t.Status {
		case "running":
			running = append(running, t)
		case "queued":
			queued = append(queued, t)
		}
	}
	qstate := tr("tasks.queue_off")
	if queueActive {
		qstate = tr("tasks.queue_on")
	}
	if len(running) == 0 && len(queued) == 0 {
		lines = append(lines, tr("tasks.queue_empty", qstate))
	} else {
		lines = append(lines, tr("tasks.queue", qstate, len(running), len(queued)))
		for _, t := range running {
			lines = append(lines, fmt.Sprintf("🏃 #%d — %s", t.ID, esc(t.Text)))
		}
		for i, t := range queued[:min(len(queued), 5)] {
			lines = append(lines, fmt.Sprintf("%d. #%d — %s", i+1, t.ID, esc(t.Text)))
		}
		if len(queued) > 5 {
			lines = append(lines, tr("tasks.queue_more", len(queued)-5))
		}
	}
	kb := [][]Button{}
	if len(open) > 20 {
		lines = append(lines, tr("tasks.shown_note", len(open)-20))
	}
	for _, t := range open[:min(len(open), 20)] {
		mark := ""
		switch t.Status {
		case "queued":
			mark = tr("tasks.queued_mark")
		case "running":
			mark = tr("tasks.running_mark")
		}
		pinMark := ""
		if t.Pinned {
			pinMark = "📌 "
		}
		projMark := ""
		if t.Project != "" {
			projMark = " 🗂 " + esc(t.Project)
		}
		repMark := ""
		if label, ok := RepeatLabelsFor(l)[t.Repeat]; ok {
			repMark = " 🔁 " + label
		}
		lines = append(lines, fmt.Sprintf("<b>#%d</b>%s %s%s%s%s%s — %s",
			t.ID, mark, pinMark, priorityEmoji[taskPriority(t)],
			TaskDueLabelFor(t, now, l), projMark, repMark, esc(t.Text)))
		mid := Button{Text: tr("tasks.queue_add", t.ID),
			CallbackData: fmt.Sprintf("tk:queue:%d", t.ID)}
		if t.Status != "open" {
			mid = Button{Text: tr("tasks.queue_show", t.ID), CallbackData: "qu:show"}
		}
		kb = append(kb, []Button{
			{Text: tr("tasks.run", t.ID), CallbackData: fmt.Sprintf("tk:run:%d", t.ID)},
			mid,
			{Text: tr("tasks.done_btn", t.ID), CallbackData: fmt.Sprintf("tk:done:%d", t.ID)},
			{Text: tr("tasks.del_btn", t.ID), CallbackData: fmt.Sprintf("tk:del:%d", t.ID)},
			{Text: tr("tasks.settings_btn", t.ID), CallbackData: fmt.Sprintf("tk:show:%d", t.ID)},
		})
	}
	if len(done) > 0 {
		lines = append(lines, "\n<b>"+tr("tasks.done_recent")+"</b>")
		tail := done
		if len(tail) > 5 {
			tail = tail[len(tail)-5:]
		}
		for _, t := range tail {
			lines = append(lines, fmt.Sprintf("<s>#%d — %s</s>", t.ID, esc(t.Text)))
		}
	}
	// Project filter row: every real project plus legacy labels,
	// at most 5 projects, 3 buttons per row.
	names := append([]string(nil), projects...)
	sort.Strings(names)
	if len(names) > 0 {
		row := []Button{{Text: tr("tasks.all_projects") + checkMark(project == ""), CallbackData: "tk:proj:all"}}
		for _, p := range names[:min(len(names), 5)] {
			row = append(row, Button{Text: "🗂 " + p + checkMark(project == p),
				CallbackData: "tk:proj:" + p})
			if len(row) == 3 {
				kb = append(kb, row)
				row = nil
			}
		}
		if len(row) > 0 {
			kb = append(kb, row)
		}
	}
	kb = append(kb, []Button{
		{Text: tr("tasks.new_task"), CallbackData: "tk:new"},
		{Text: tr("queue.title"), CallbackData: "qu:show"},
	})
	return Panel{Text: strings.Join(lines, "\n"), Keyboard: Foot(Keyboard{InlineKeyboard: kb}, "cat:work:tasks")}
}

// checkMark returns " ✅" when on, else "".
func checkMark(on bool) string {
	if on {
		return " ✅"
	}
	return ""
}

// TaskDetailPanel renders the detail panel for one task. It returns
// false when the task does not exist (the old bot re-rendered the
// list with "این تسک دیگه نیست" instead).
func TaskDetailPanel(t Task, now int64) (Panel, bool) {
	pri := taskPriority(t)
	due := TaskDueLabel(t, now)
	if due == "" {
		due = " —"
	}
	lines := []string{
		RLM + fmt.Sprintf("<b>📋 تسک #%d</b>", t.ID),
		esc(t.Text),
		fmt.Sprintf("وضعیت: <b>%s</b> · اولویت: <b>%s</b> · موعد:%s",
			esc(t.Status), esc(PriorityLabels[pri]), esc(due)),
	}
	var extra []string
	if t.Project != "" {
		extra = append(extra, fmt.Sprintf("🗂 پروژه: <b>%s</b>", esc(t.Project)))
	}
	if label, ok := RepeatLabels[t.Repeat]; ok {
		extra = append(extra, fmt.Sprintf("🔁 تکرار: <b>%s</b>", esc(label)))
	}
	if t.Pinned {
		extra = append(extra, "📌 پین شده")
	}
	if len(extra) > 0 {
		lines = append(lines, strings.Join(extra, " · "))
	}
	if len(t.Subs) > 0 {
		doneN := 0
		for _, s := range t.Subs {
			if s.Done {
				doneN++
			}
		}
		lines = append(lines, fmt.Sprintf("☑️ زیروظیفه‌ها: <b>%d/%d</b>", doneN, len(t.Subs)))
		for _, s := range t.Subs {
			mark := "⬜"
			if s.Done {
				mark = "✅"
			}
			lines = append(lines, fmt.Sprintf("%s %s", mark, esc(runes(s.Text, 80))))
		}
	} else {
		lines = append(lines, fmt.Sprintf("زیروظیفه نداره — با %s اضافه کن.", code(fmt.Sprintf("/sub #%d متن", t.ID))))
	}
	kb := [][]Button{
		{
			{Text: "🔴 بالا" + checkMark(pri == "high"), CallbackData: fmt.Sprintf("tk:pri:%d:high", t.ID)},
			{Text: "🟡 معمولی" + checkMark(pri == "normal"), CallbackData: fmt.Sprintf("tk:pri:%d:normal", t.ID)},
			{Text: "🔵 کم" + checkMark(pri == "low"), CallbackData: fmt.Sprintf("tk:pri:%d:low", t.ID)},
		},
		{
			{Text: "📅 امروز", CallbackData: fmt.Sprintf("tk:due:%d:today", t.ID)},
			{Text: "📅 فردا", CallbackData: fmt.Sprintf("tk:due:%d:tomorrow", t.ID)},
			{Text: "📅 پس‌فردا", CallbackData: fmt.Sprintf("tk:due:%d:after", t.ID)},
			{Text: "🗑 حذف موعد", CallbackData: fmt.Sprintf("tk:due:%d:clear", t.ID)},
		},
		{
			{Text: "▶️ اجرا", CallbackData: fmt.Sprintf("tk:run:%d", t.ID)},
			{Text: "✅ اتمام", CallbackData: fmt.Sprintf("tk:done:%d", t.ID)},
		},
		{
			{Text: "🔁 روزانه" + checkMark(t.Repeat == "daily"), CallbackData: fmt.Sprintf("tk:rep:%d:daily", t.ID)},
			{Text: "🔁 هفتگی" + checkMark(t.Repeat == "weekly"), CallbackData: fmt.Sprintf("tk:rep:%d:weekly", t.ID)},
			{Text: "🔁 ماهانه" + checkMark(t.Repeat == "monthly"), CallbackData: fmt.Sprintf("tk:rep:%d:monthly", t.ID)},
			{Text: "🔁 خاموش" + checkMark(t.Repeat == ""), CallbackData: fmt.Sprintf("tk:rep:%d:off", t.ID)},
		},
		{
			{Text: "📌 پین" + checkMark(t.Pinned), CallbackData: fmt.Sprintf("tk:pin:%d", t.ID)},
		},
	}
	if t.ProjectID != 0 {
		kb = append(kb, []Button{{Text: fmt.Sprintf("🗂 پروژه: %s", runes(t.Project, 25)),
			CallbackData: fmt.Sprintf("pj:show:%d", t.ProjectID)}})
	}
	for i, s := range t.Subs[:min(len(t.Subs), 5)] {
		mark := "⬜"
		if s.Done {
			mark = "✅"
		}
		kb = append(kb, []Button{{Text: fmt.Sprintf("%s %s", mark, runes(s.Text, 30)),
			CallbackData: fmt.Sprintf("tsub:%d:%d", t.ID, i)}})
	}
	return Panel{Text: strings.Join(lines, "\n"), Keyboard: Foot(Keyboard{InlineKeyboard: kb}, "tk:list")}, true
}

// runes truncates s to at most n Unicode characters.
func runes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// ---------------------------------------------------------------- groups

// GroupTriggers and GroupAudiences are the Persian labels for group
// trigger and audience settings.
var GroupTriggers = map[string]string{
	"mention_or_reply": "منشن یا ریپلای",
	"mention":          "فقط منشن",
	"reply":            "فقط ریپلای",
	"command":          "فقط دستور",
	"all":              "همهٔ پیام‌ها",
}

// GroupTriggerOrder is the button order for triggers.
var GroupTriggerOrder = []string{
	"mention_or_reply", "mention", "reply", "command", "all",
}

// GroupAudiences are the Persian labels for group audiences.
var GroupAudiences = map[string]string{
	"owner":      "فقط سایفر",
	"all":        "همه",
	"admins":     "فقط ادمین‌ها",
	"mentioners": "فقط منشن/ریپلای‌کننده‌ها",
}

// GroupAudienceOrder is the button order for audiences.
var GroupAudienceOrder = []string{"owner", "all", "admins", "mentioners"}

// Group is one registered Telegram group. Empty Trigger/Audience
// mean the defaults (mention_or_reply / owner); use NewGroup for a
// fresh group so Enabled defaults to true.
type Group struct {
	ID       int64
	Title    string
	Trigger  string // "" = "mention_or_reply"
	Audience string // "" = "owner"
	Enabled  bool
	Seen     int64 // unix epoch of last activity, 0 = never
}

// NewGroup returns a group with the pre-v7.7 defaults (owner only,
// mention or reply, enabled).
func NewGroup(id int64) Group {
	return Group{ID: id, Trigger: "mention_or_reply", Audience: "owner", Enabled: true}
}

// groupTrigger resolves the trigger with its default.
func groupTrigger(g Group) string {
	if g.Trigger == "" {
		return "mention_or_reply"
	}
	return g.Trigger
}

// groupAudience resolves the audience with its default.
func groupAudience(g Group) string {
	if g.Audience == "" {
		return "owner"
	}
	return g.Audience
}

// groupTitle renders the title, falling back to the numeric id.
func groupTitle(g Group) string {
	if g.Title != "" {
		return g.Title
	}
	return fmt.Sprintf("%d", g.ID)
}

// groupState renders "✅ فعال" / "⏸ خاموش".
func groupState(g Group) string {
	if g.Enabled {
		return "✅ فعال"
	}
	return "⏸ خاموش"
}

// GroupsPanel renders the 👥 گروه‌ها list, newest activity first.
func GroupsPanel(groups []Group) Panel {
	if len(groups) == 0 {
		return Panel{
			Text: RLM + "<b>👥 گروه‌ها</b>\n\n" +
				"هنوز گروهی ثبت نشده. ربات رو به گروه اضافه کن و " +
				"اونجا یه پیام بده (منشن یا ریپلای) تا اینجا لیست بشه.",
			Keyboard: Foot(Keyboard{}, "cat:chats"),
		}
	}
	sorted := append([]Group(nil), groups...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Seen > sorted[j].Seen })
	lines := []string{RLM + "<b>👥 گروه‌ها</b>\n"}
	kb := [][]Button{}
	for _, g := range sorted {
		trig := GroupTriggers[groupTrigger(g)]
		if trig == "" {
			trig = "؟"
		}
		aud := GroupAudiences[groupAudience(g)]
		if aud == "" {
			aud = "؟"
		}
		lines = append(lines, fmt.Sprintf("• <b>%s</b> — %s · %s · %s",
			esc(groupTitle(g)), trig, aud, groupState(g)))
		kb = append(kb, []Button{{Text: "⚙️ " + groupTitle(g),
			CallbackData: fmt.Sprintf("grp:show:%d", g.ID)}})
	}
	lines = append(lines, "\nروی هر گروه بزن تا تریگر و مخاطبش رو عوض کنی.")
	return Panel{Text: strings.Join(lines, "\n"), Keyboard: Foot(Keyboard{InlineKeyboard: kb}, "cat:chats")}
}

// GroupDetailPanel renders one group's settings panel.
func GroupDetailPanel(g Group) Panel {
	title := groupTitle(g)
	state := "⏸ خاموش"
	if g.Enabled {
		state = "✅ فعال"
	}
	trig := GroupTriggers[groupTrigger(g)]
	if trig == "" {
		trig = "?"
	}
	aud := GroupAudiences[groupAudience(g)]
	if aud == "" {
		aud = "?"
	}
	lines := []string{
		RLM + fmt.Sprintf("<b>👥 %s</b>\n", esc(title)),
		fmt.Sprintf("وضعیت: <b>%s</b>", state),
		fmt.Sprintf("تریگر: <b>%s</b>", esc(trig)),
		fmt.Sprintf("مخاطب: <b>%s</b>", esc(aud)),
		"",
		"«همهٔ پیام‌ها» فقط وقتی کار می‌کند که Privacy Mode ربات " +
			"در BotFather خاموش باشد؛ وگرنه تلگرام فقط دستور، منشن و " +
			"ریپلای را به ربات می‌رساند.",
		"جواب‌ها در گروه برای همهٔ اعضا دیده می‌شود.",
	}
	if g.Seen != 0 {
		lines = append(lines, fmt.Sprintf("آخرین فعالیت: %s",
			tehranStr(g.Seen, "%Y/%m/%d %H:%M")))
	}
	kb := [][]Button{}
	row := []Button{}
	for _, key := range GroupTriggerOrder {
		row = append(row, Button{
			Text:         triggerButtonText(g, key),
			CallbackData: fmt.Sprintf("grp:trig:%d:%s", g.ID, key),
		})
		if len(row) == 2 {
			kb = append(kb, row)
			row = nil
		}
	}
	if len(row) > 0 {
		kb = append(kb, row)
	}
	row = nil
	for _, key := range GroupAudienceOrder {
		row = append(row, Button{
			Text:         audienceButtonText(g, key),
			CallbackData: fmt.Sprintf("grp:aud:%d:%s", g.ID, key),
		})
		if len(row) == 2 {
			kb = append(kb, row)
			row = nil
		}
	}
	if len(row) > 0 {
		kb = append(kb, row)
	}
	toggle := "▶️ روشن کن"
	if g.Enabled {
		toggle = "⏸ خاموش کن"
	}
	kb = append(kb, []Button{{Text: toggle, CallbackData: fmt.Sprintf("grp:toggle:%d", g.ID)}})
	kb = append(kb, []Button{{Text: "🗑 حذف از لیست", CallbackData: fmt.Sprintf("grp:del:%d", g.ID)}})
	return Panel{Text: strings.Join(lines, "\n"), Keyboard: Foot(Keyboard{InlineKeyboard: kb}, "grp:list")}
}

func triggerButtonText(g Group, key string) string {
	mark := ""
	if groupTrigger(g) == key {
		mark = "✅ "
	}
	return mark + GroupTriggers[key]
}

func audienceButtonText(g Group, key string) string {
	mark := ""
	if groupAudience(g) == key {
		mark = "✅ "
	}
	return mark + GroupAudiences[key]
}

// ---------------------------------------------------------------- library

// LibraryEntry is one file in the library. Size < 0 means the size
// could not be read ("؟"); ModTime <= 0 means unknown ("؟").
type LibraryEntry struct {
	Path    string
	Size    int64
	ModTime int64
}

// libraryName is the file's base name.
func libraryName(e LibraryEntry) string { return filepath.Base(e.Path) }

// librarySize renders the size or "؟".
func librarySize(e LibraryEntry) string {
	if e.Size < 0 {
		return "؟"
	}
	return humanSize(e.Size)
}

// LibraryPanel renders the 📚 کتابخانه list (first 20 entries).
func LibraryPanel(entries []LibraryEntry) Panel {
	if len(entries) == 0 {
		return Panel{
			Text: RLM + "<b>📚 کتابخانه</b>\nهنوز فایلی توی کتابخانه نیست؛ " +
				"سندها و خروجی‌هایی که Muse می‌سازه اینجا میان.",
			Keyboard: Foot(BackMainKB, "fl:hub"),
		}
	}
	lines := []string{RLM + fmt.Sprintf("<b>📚 کتابخانه (%d)</b>", len(entries))}
	kb := [][]Button{}
	for i, e := range entries[:min(len(entries), 20)] {
		name := libraryName(e)
		lines = append(lines, fmt.Sprintf("• %s — %s", esc(name), code(librarySize(e))))
		kb = append(kb, []Button{{Text: "📄 " + runes(name, 30),
			CallbackData: fmt.Sprintf("lib_file:%d", i)}})
	}
	if len(entries) > 20 {
		lines = append(lines, fmt.Sprintf("<i>(۲۰ تای اول؛ %d تای دیگه هم هست)</i>", len(entries)-20))
	}
	return Panel{Text: strings.Join(lines, "\n"), Keyboard: Foot(Keyboard{InlineKeyboard: kb}, "fl:hub")}
}

// LibraryDetailPanel renders one library file. It returns false when
// the entry is not a real file (empty path).
func LibraryDetailPanel(e LibraryEntry, n int, home string) (Panel, bool) {
	if e.Path == "" {
		return Panel{}, false
	}
	name := libraryName(e)
	mtime := "؟"
	if e.ModTime > 0 {
		mtime = tehranStr(e.ModTime, "%Y/%m/%d %H:%M")
	}
	loc := e.Path
	if home != "" {
		loc = strings.ReplaceAll(loc, home, "~")
	}
	text := RLM + fmt.Sprintf("<b>📄 %s</b>\n", esc(name)) +
		fmt.Sprintf("حجم: %s\n", code(librarySize(e))) +
		fmt.Sprintf("آخرین تغییر: %s\n", code(mtime)) +
		fmt.Sprintf("مسیر: %s", code(esc(loc)))
	kb := Keyboard{InlineKeyboard: [][]Button{
		{{Text: "📤 ارسال فایل", CallbackData: fmt.Sprintf("lib_send:%d", n)},
			{Text: "🗑 حذف", CallbackData: fmt.Sprintf("lib_del:%d", n)}},
	}}
	return Panel{Text: text, Keyboard: Foot(kb, "app:library")}, true
}

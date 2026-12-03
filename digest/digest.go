// Package digest renders the cross-domain daily panels of the Muse
// Bridge — /today, /week, /review, /queue, /focusstats and the
// unified /search — in clean Go.
//
// Design: pure functions over small view structs. Nothing here
// reads disk, calls Telegram, or knows the Python bridge's file
// shapes; the shadow router translates the live files into views.
// Only user-facing behaviour is preserved: the same Persian text,
// the same ordering, the same buttons.
package digest

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"musebridge/lang"
	"musebridge/panels"
	"musebridge/projects"
	"musebridge/reminders"
	"musebridge/shared"
)

// TaskView is the slice of a task the daily panels need.
type TaskView struct {
	ID        int
	Text      string
	Status    string // open, queued, running, done
	Priority  string // high, normal, low
	Due       int64
	ProjectID int
	Project   string // project name (legacy label or real name)
	DoneAt    int64
	SubDone   int
	SubTotal  int
	QPos      int
	Pinned    bool
}

// ReminderView is the slice of a reminder the daily panels need.
type ReminderView struct {
	ID    int
	Text  string
	At    int64
	Every int64
}

// CronJob is one scheduled job as /today lists it.
type CronJob struct {
	ID    string
	Title string
	Kind  string // daily, weekly, interval…
	Time  string // "HH:MM"
	Dow   string // e.g. "Mon Wed Fri" for weekly jobs
}

// FocusSession is one focus-timer session (see reminders.FocusSession).
type FocusSession = reminders.FocusSession

// NoteView is one note or read-list entry for search.
type NoteView struct {
	ID   int
	Text string
	Done bool
}

// HabitView is one habit for search.
type HabitView struct {
	ID   int
	Name string
}

// ---------------------------------------------------------------- helpers

func priorityRank(p string) int {
	switch p {
	case "high":
		return 0
	case "low":
		return 2
	default:
		return 1
	}
}

func priorityEmoji(p string) string {
	switch p {
	case "high":
		return "🔴"
	case "low":
		return "🔵"
	default:
		return ""
	}
}

// langOf normalises an input Lang field ("fa" default, "en").
func langOf(s string) lang.Lang {
	if lang.Lang(s) == lang.EN {
		return lang.EN
	}
	return lang.FA
}

// trFunc builds the table lookup for language l.
func trFunc(l lang.Lang) func(key string, args ...any) string {
	return func(key string, args ...any) string {
		if len(args) == 0 {
			return lang.T(l, key)
		}
		return fmt.Sprintf(lang.T(l, key), args...)
	}
}

// dateStr renders an epoch as a date: Jalali in Persian,
// Gregorian in English (both Tehran wall time).
func dateStr(l lang.Lang, epoch int64) string {
	if l == lang.EN {
		return shared.TehranStr(epoch, "%Y/%m/%d")
	}
	return shared.JalaliStr(epoch, "%Y/%m/%d")
}

// weekdayName renders the Tehran weekday name in language l.
func weekdayName(l lang.Lang, dayStart int64) string {
	if l == lang.EN {
		tehran := time.FixedZone("TEH", 3*3600+1800)
		return time.Unix(dayStart, 0).In(tehran).Weekday().String()
	}
	return shared.WeekdayName(dayStart)
}

// dueLabel renders the task due suffix (same rules as the panels
// package's TaskDueLabel, but over a TaskView).
func dueLabel(due, now int64) string { return dueLabelFor(due, now, lang.FA) }

// dueLabelFor is dueLabel in language l.
func dueLabelFor(due, now int64, l lang.Lang) string {
	if due == 0 {
		return ""
	}
	start := shared.TehranDayStart(now)
	if due < start {
		return lang.T(l, "tasks.overdue")
	}
	switch day := (due - start) / 86400; day {
	case 0:
		return lang.T(l, "tasks.due_today")
	case 1:
		return lang.T(l, "tasks.due_tomorrow")
	default:
		return " 📅 " + dateStr(l, due)
	}
}

func openTasks(tasks []TaskView) []TaskView {
	var out []TaskView
	for _, t := range tasks {
		if t.Status == "open" || t.Status == "queued" || t.Status == "running" {
			out = append(out, t)
		}
	}
	return out
}

// sortForToday orders open tasks the way /today and /review do:
// priority, then due (none last), then id.
func sortForToday(ts []TaskView) {
	sort.SliceStable(ts, func(i, j int) bool {
		ri, rj := priorityRank(ts[i].Priority), priorityRank(ts[j].Priority)
		if ri != rj {
			return ri < rj
		}
		di, dj := ts[i].Due, ts[j].Due
		if di == 0 {
			di = 1e18
		}
		if dj == 0 {
			dj = 1e18
		}
		if di != dj {
			return di < dj
		}
		return ts[i].ID < ts[j].ID
	})
}

func toTaskRefs(ts []TaskView) []projects.TaskRef {
	out := make([]projects.TaskRef, 0, len(ts))
	for _, t := range ts {
		out = append(out, projects.TaskRef{
			ID: t.ID, Text: t.Text, Status: t.Status, Priority: t.Priority,
			Due: t.Due, ProjectID: t.ProjectID, DoneAt: t.DoneAt,
			SubDone: t.SubDone, SubTotal: t.SubTotal, QPos: t.QPos, Pinned: t.Pinned,
		})
	}
	return out
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// CronTodayRun returns today's scheduled run epoch for a
// daily/weekly job (Tehran), even if that time already passed —
// /today lists what is scheduled today, not only what is ahead.
// It returns 0 when the job has no run today.
func CronTodayRun(job CronJob, dayStart int64) int64 {
	if job.Kind != "daily" && job.Kind != "weekly" {
		return 0
	}
	if job.Time == "" {
		return 0
	}
	parts := strings.SplitN(job.Time, ":", 2)
	if len(parts) != 2 {
		return 0
	}
	var hh, mm int
	if _, err := fmt.Sscanf(parts[0], "%d", &hh); err != nil {
		return 0
	}
	if _, err := fmt.Sscanf(parts[1], "%d", &mm); err != nil {
		return 0
	}
	run := dayStart + int64(hh*3600+mm*60)
	if job.Kind == "daily" {
		return run
	}
	// Weekly: the job runs today only when today is in its dow set.
	wd := (int(shared.TehranTime(dayStart).Weekday()) + 6) % 7 // Monday == 0
	dows := map[string]int{"Mon": 0, "Tue": 1, "Wed": 2, "Thu": 3, "Fri": 4, "Sat": 5, "Sun": 6}
	for _, tok := range asciiLetterRuns(job.Dow, 3) {
		if d, ok := dows[tok]; ok && d == wd {
			return run
		}
	}
	return 0
}

// asciiLetterRuns returns the maximal runs of ASCII letters of
// exactly length n in s, each capitalised (Mon, Tue, …).
func asciiLetterRuns(s string, n int) []string {
	var out []string
	var cur []rune
	flush := func() {
		if len(cur) == n {
			tok := string(cur)
			out = append(out, strings.ToUpper(tok[:1])+strings.ToLower(tok[1:]))
		}
		cur = cur[:0]
	}
	for _, r := range s {
		if ('a' <= r && r <= 'z') || ('A' <= r && r <= 'Z') {
			cur = append(cur, r)
		} else {
			flush()
		}
	}
	flush()
	return out
}

// ---------------------------------------------------------------- /today

// TodayInput is everything TodayPanel needs.
type TodayInput struct {
	Lang      string // "fa" (default) or "en"
	Tasks     []TaskView
	Reminders []ReminderView
	Projects  []projects.Project
	ActiveID  int
	Crons     []CronJob
	Reads     int // unread reads
	Notes     int // note count
	Now       int64
}

// TodayPanel renders the 📅 امروز من panel.
func TodayPanel(in TodayInput) panels.Panel {
	l := langOf(in.Lang)
	tr := trFunc(l)
	now := in.Now
	start := shared.TehranDayStart(now)
	end := start + 86400
	title := fmt.Sprintf("%s<b>%s</b> — %s (%s)",
		shared.RLM, tr("today.title"), shared.Code(shared.TehranStr(now, "%Y/%m/%d")),
		shared.Code(shared.JalaliStr(now, "%Y/%m/%d")))
	if l == lang.EN {
		title = fmt.Sprintf("%s<b>%s</b> — %s",
			shared.RLM, tr("today.title"), shared.Code(shared.TehranStr(now, "%Y/%m/%d")))
	}
	lines := []string{title}
	tasks := openTasks(in.Tasks)
	sortForToday(tasks)
	var overdue []TaskView
	for _, t := range tasks {
		if t.Due != 0 && t.Due < start && t.Status == "open" {
			overdue = append(overdue, t)
		}
	}
	head := "\n<b>" + tr("today.open_tasks", len(tasks)) + "</b>"
	if len(overdue) > 0 {
		head += " — " + tr("today.overdue_n", len(overdue))
	}
	lines = append(lines, head)
	for _, t := range tasks[:min(len(tasks), 8)] {
		lines = append(lines, fmt.Sprintf("• <b>#%d</b> %s%s — %s",
			t.ID, priorityEmoji(t.Priority), dueLabelFor(t.Due, now, l),
			shared.Esc(shared.Truncate(t.Text, 80))))
	}
	if len(tasks) > 8 {
		lines = append(lines, tr("today.more_tasks", len(tasks)-8))
	}
	// Merged from /review: how many tasks closed today.
	doneToday := 0
	for _, t := range in.Tasks {
		if t.Status == "done" && t.DoneAt >= start && t.DoneAt < end {
			doneToday++
		}
	}
	lines = append(lines, tr("today.done_today", doneToday))
	if len(overdue) > 0 {
		lines = append(lines, "\n<b>"+tr("today.overdue_head", len(overdue))+"</b>")
		for _, t := range overdue[:min(len(overdue), 5)] {
			lines = append(lines, fmt.Sprintf("• <b>#%d</b> — %s (%s )",
				t.ID, shared.Esc(shared.Truncate(t.Text, 70)),
				shared.Code(dateStr(l, t.Due))))
		}
	}
	lines = append(lines, projects.TodayLines(in.Projects, in.ActiveID, toTaskRefs(in.Tasks), now)...)
	var rems []ReminderView
	for _, r := range in.Reminders {
		if start <= r.At && r.At < end {
			rems = append(rems, r)
		}
	}
	sort.SliceStable(rems, func(i, j int) bool { return rems[i].At < rems[j].At })
	lines = append(lines, "\n<b>"+tr("today.reminders", len(rems))+"</b>")
	for _, r := range rems[:min(len(rems), 8)] {
		lines = append(lines, fmt.Sprintf("• %s — %s",
			shared.Code(shared.TehranStr(r.At, "%H:%M")),
			shared.Esc(shared.Truncate(r.Text, 80))))
	}
	type jobRun struct {
		run int64
		job CronJob
	}
	var todayJobs []jobRun
	for _, j := range in.Crons {
		if run := CronTodayRun(j, start); run != 0 {
			todayJobs = append(todayJobs, jobRun{run, j})
		}
	}
	sort.SliceStable(todayJobs, func(i, j int) bool { return todayJobs[i].run < todayJobs[j].run })
	lines = append(lines, "\n<b>"+tr("today.crons", len(todayJobs))+"</b>")
	for _, jr := range todayJobs[:min(len(todayJobs), 8)] {
		title := jr.job.Title
		if title == "" {
			title = jr.job.ID
		}
		lines = append(lines, fmt.Sprintf("• %s — %s",
			shared.Code(shared.TehranStr(jr.run, "%H:%M")),
			shared.Esc(shared.Truncate(title, 60))))
	}
	// Merged from /review: tomorrow's plan (tasks + reminders).
	tmrStart, tmrEnd := end, end+86400
	var tmrTasks []TaskView
	for _, t := range tasks {
		if t.Due != 0 && tmrStart <= t.Due && t.Due < tmrEnd {
			tmrTasks = append(tmrTasks, t)
		}
	}
	var tmrRems []ReminderView
	for _, r := range in.Reminders {
		if tmrStart <= r.At && r.At < tmrEnd {
			tmrRems = append(tmrRems, r)
		}
	}
	sort.SliceStable(tmrRems, func(i, j int) bool { return tmrRems[i].At < tmrRems[j].At })
	lines = append(lines, "\n<b>"+tr("today.tomorrow")+"</b>")
	if len(tmrTasks) == 0 && len(tmrRems) == 0 {
		lines = append(lines, tr("today.tomorrow_empty"))
	}
	for _, t := range tmrTasks {
		lines = append(lines, fmt.Sprintf("• 📋 <b>#%d</b> — %s",
			t.ID, shared.Esc(shared.Truncate(t.Text, 70))))
	}
	for _, r := range tmrRems {
		lines = append(lines, fmt.Sprintf("• ⏰ %s — %s",
			shared.Code(shared.TehranStr(r.At, "%H:%M")),
			shared.Esc(shared.Truncate(r.Text, 70))))
	}
	lines = append(lines, "\n"+tr("today.reads_notes", in.Reads, in.Notes))
	kb := [][]panels.Button{
		{
			{Text: tr("common.refresh"), CallbackData: "today"},
			{Text: tr("work.tasklist"), CallbackData: "tk:list"},
		},
		{
			{Text: tr("work.reminders"), CallbackData: "rem:list"},
			{Text: tr("today.crons_btn"), CallbackData: "cr:list"},
		},
	}
	return panels.Panel{
		Text:     strings.Join(lines, "\n"),
		Keyboard: panels.Foot(panels.Keyboard{InlineKeyboard: kb}, "cat:work:tasks"),
	}
}

// ---------------------------------------------------------------- /week

// WeekInput is everything WeekPanel needs.
type WeekInput struct {
	Lang      string // "fa" (default) or "en"
	Tasks     []TaskView
	Reminders []ReminderView
	Projects  []projects.Project
	// Merged from /weekly (7-day-past report) and /catchup.
	TranscriptLines []string
	Catchup         []CatchupSession
	FocusMinutes    int
	Now             int64
}

// WeekPanel renders the 📅 نمای هفته panel.
func WeekPanel(in WeekInput) panels.Panel {
	l := langOf(in.Lang)
	tr := trFunc(l)
	now := in.Now
	start := shared.TehranDayStart(now)
	lines := []string{shared.RLM + tr("week.title_range",
		shared.Code(dateStr(l, start)), shared.Code(dateStr(l, start+6*86400)))}
	tasks := openTasks(in.Tasks)
	for d := 0; d < 7; d++ {
		ds, de := start+int64(d)*86400, start+int64(d+1)*86400
		var dayTasks []TaskView
		for _, t := range tasks {
			if t.Due != 0 && ds <= t.Due && t.Due < de {
				dayTasks = append(dayTasks, t)
			}
		}
		sort.SliceStable(dayTasks, func(i, j int) bool { return dayTasks[i].Due < dayTasks[j].Due })
		var dayRems []ReminderView
		for _, r := range in.Reminders {
			if ds <= r.At && r.At < de {
				dayRems = append(dayRems, r)
			}
		}
		sort.SliceStable(dayRems, func(i, j int) bool { return dayRems[i].At < dayRems[j].At })
		head := ""
		switch d {
		case 0:
			head = tr("week.today")
		case 1:
			head = tr("week.tomorrow")
		default:
			head = weekdayName(l, ds)
		}
		lines = append(lines, fmt.Sprintf("\n<b>%s — %s</b>", head, shared.Code(dateStr(l, ds))))
		if len(dayTasks) == 0 && len(dayRems) == 0 {
			lines = append(lines, tr("week.empty_day"))
		}
		for _, t := range dayTasks {
			lines = append(lines, fmt.Sprintf("• 📋 <b>#%d</b> %s%s — %s",
				t.ID, priorityEmoji(t.Priority), dueLabelFor(t.Due, now, l),
				shared.Esc(shared.Truncate(t.Text, 70))))
		}
		for _, r := range dayRems {
			lines = append(lines, fmt.Sprintf("• ⏰ %s — %s",
				shared.Code(shared.TehranStr(r.At, "%H:%M")),
				shared.Esc(shared.Truncate(r.Text, 70))))
		}
	}
	// Merged from /weekly (7-day-past report) and /catchup.
	lines = append(lines, pastWeekLines(in.TranscriptLines, in.Tasks, in.Reminders, in.Projects, in.FocusMinutes, now, l)...)
	lines = append(lines, catchupShortLines(in.Catchup, l)...)
	kb := [][]panels.Button{
		{
			{Text: tr("work.today"), CallbackData: "today"},
			{Text: tr("common.refresh"), CallbackData: "week"},
		},
	}
	return panels.Panel{
		Text:     strings.Join(lines, "\n"),
		Keyboard: panels.Foot(panels.Keyboard{InlineKeyboard: kb}, "cat:work:tasks"),
	}
}

// ---------------------------------------------------------------- merged-in
// sections (the old /weekly, /review and /catchup content, now
// folded into the Today and Week panels; the old commands are
// aliases to those panels)

// pastWeekLines renders the 7-day-past report (the old /weekly
// content): message counts per day from transcript headers,
// open/done tasks, pending reminders, focus minutes and
// per-project progress.
func pastWeekLines(transcript []string, tasks []TaskView, rems []ReminderView, projs []projects.Project, focusMinutes int, now int64, l lang.Lang) []string {
	tr := trFunc(l)
	weekStart := shared.TehranDayStart(now) - 6*86400
	tehran := time.FixedZone("TEH", 3*3600+1800)
	perDay := map[int64]int{}
	userN, museN := 0, 0
	var lastDay int64 = -1
	for _, ln := range transcript {
		if strings.HasPrefix(ln, "## Muse") {
			if lastDay >= weekStart && lastDay <= now {
				perDay[lastDay]++
				museN++
			}
			continue
		}
		if len(ln) < 18 || !strings.HasPrefix(ln, "## ") {
			continue
		}
		// Header: "## YYYY-MM-DD HH:MM — …" (Tehran wall time).
		var y, mo, d, h, mi int
		if _, err := fmt.Sscanf(ln[3:], "%d-%d-%d %d:%d", &y, &mo, &d, &h, &mi); err != nil {
			continue
		}
		day := shared.TehranDayStart(time.Date(y, time.Month(mo), d, h, mi, 0, 0, tehran).Unix())
		lastDay = day
		if day < weekStart || day > now {
			continue
		}
		perDay[day]++
		if strings.Contains(ln, "CIPHER") {
			userN++
		} else if strings.Contains(ln, "Muse") {
			museN++
		}
	}
	lines := []string{"\n" + tr("week.past_head",
		shared.Code(dateStr(l, weekStart)), shared.Code(dateStr(l, now))),
		tr("week.messages", userN+museN, userN, museN)}
	if len(perDay) > 0 {
		days := make([]int64, 0, len(perDay))
		for d := range perDay {
			days = append(days, d)
		}
		sort.Slice(days, func(i, j int) bool { return days[i] < days[j] })
		busiest := days[0]
		for _, d := range days {
			bar := strings.Repeat("▰", min(perDay[d], 10))
			lines = append(lines, tr("week.messages_day",
				shared.Code(dateStr(l, d)), perDay[d], bar))
			if perDay[d] > perDay[busiest] {
				busiest = d
			}
		}
		lines = append(lines, tr("week.busiest",
			shared.Code(dateStr(l, busiest)), perDay[busiest]))
	} else {
		lines = append(lines, tr("week.no_messages"))
	}
	openN, doneN := 0, 0
	for _, t := range tasks {
		if t.Status == "done" {
			doneN++
		} else {
			openN++
		}
	}
	lines = append(lines, tr("week.totals", openN, doneN, len(rems)))
	if focusMinutes > 0 {
		lines = append(lines, tr("week.focus", focusMinutes))
	}
	refs := make([]projects.TaskRef, 0, len(tasks))
	for _, t := range tasks {
		refs = append(refs, projects.TaskRef{ID: t.ID, Text: t.Text, Status: t.Status,
			ProjectID: t.ProjectID, DoneAt: t.DoneAt})
	}
	for _, p := range projs {
		if p.Status == projects.StatusArchived {
			continue
		}
		done, total, _, _, pct := projects.Progress(p.ID, refs)
		lines = append(lines, fmt.Sprintf("🗂 «%s» — %s %d٪ (%d/%d)",
			shared.Esc(p.Name), projects.ProgressBar(pct), pct, done, total))
	}
	return lines
}

// catchupShortLines renders the compact side-chat section (the
// old /catchup content, one line per chat) for the merged Week
// panel.
func catchupShortLines(sessions []CatchupSession, l lang.Lang) []string {
	tr := trFunc(l)
	lines := []string{"\n<b>" + tr("week.chats") + "</b>"}
	if len(sessions) == 0 {
		return append(lines, tr("week.no_chats"))
	}
	for _, s := range sessions[:min(len(sessions), 5)] {
		if len(s.Lines) == 0 {
			lines = append(lines, fmt.Sprintf("• <b>%s</b> — <i>%s</i>", shared.Esc(s.Title), tr("week.chat_empty")))
			continue
		}
		lines = append(lines, fmt.Sprintf("• <b>%s</b>: %s",
			shared.Esc(s.Title), shared.Esc(shared.Truncate(s.Lines[len(s.Lines)-1], 120))))
	}
	if len(sessions) > 5 {
		lines = append(lines, tr("week.more_chats", len(sessions)-5))
	}
	return lines
}

// ---------------------------------------------------------------- /queue

// QueueInput is everything QueuePanel needs.
type QueueInput struct {
	Lang        string // "fa" (default) or "en"
	QueueActive bool
	Tasks       []TaskView
	Projects    []projects.Project
	Now         int64
}

// QueuePanel renders the 📋 صف کار panel: one section per project
// (plus unassigned), each with its running task and its queue.
func QueuePanel(in QueueInput) panels.Panel {
	l := langOf(in.Lang)
	tr := trFunc(l)
	lines := []string{fmt.Sprintf("%s<b>%s</b>", shared.RLM, tr("queue.title"))}
	if in.QueueActive {
		lines = append(lines, tr("queue.active"))
	} else {
		lines = append(lines, tr("queue.paused"))
	}
	var running, queued []TaskView
	for _, t := range in.Tasks {
		switch t.Status {
		case "running":
			running = append(running, t)
		case "queued":
			queued = append(queued, t)
		}
	}
	sort.Slice(running, func(i, j int) bool { return running[i].ID < running[j].ID })
	sort.SliceStable(queued, func(i, j int) bool {
		if queued[i].QPos != queued[j].QPos {
			return queued[i].QPos < queued[j].QPos
		}
		return queued[i].ID < queued[j].ID
	})
	if len(running) == 0 && len(queued) == 0 {
		lines = append(lines, tr("queue.empty_hint"))
	}
	// Project ids in first-appearance order across running+queued.
	var pids []int
	seen := map[int]bool{}
	for _, t := range append(append([]TaskView{}, running...), queued...) {
		if !seen[t.ProjectID] {
			seen[t.ProjectID] = true
			pids = append(pids, t.ProjectID)
		}
	}
	refs := toTaskRefs(in.Tasks)
	for _, pid := range pids {
		var pr, pq []TaskView
		for _, t := range running {
			if t.ProjectID == pid {
				pr = append(pr, t)
			}
		}
		for _, t := range queued {
			if t.ProjectID == pid {
				pq = append(pq, t)
			}
		}
		head := ""
		if pid != 0 {
			_, _, _, _, pct := projects.Progress(pid, refs)
			head = fmt.Sprintf("🗂 %s — %s %d٪", shared.Esc(projects.DisplayName(in.Projects, pid)), projects.ProgressBar(pct), pct)
		} else {
			head = tr("queue.no_project")
		}
		lines = append(lines, fmt.Sprintf("\n<b>%s</b>", head))
		for _, t := range pr {
			lines = append(lines, tr("queue.running", t.ID, shared.Esc(shared.Truncate(t.Text, 70))))
		}
		for i, t := range pq {
			lines = append(lines, fmt.Sprintf("<b>%d.</b> #%d — %s",
				i+1, t.ID, shared.Esc(shared.Truncate(t.Text, 70))))
		}
	}
	if len(queued) > 8 {
		lines = append(lines, tr("queue.more", len(queued)-8))
	}
	kb := [][]panels.Button{}
	for _, t := range queued[:min(len(queued), 8)] {
		kb = append(kb, []panels.Button{
			{Text: tr("queue.up", t.ID), CallbackData: fmt.Sprintf("qu:up:%d", t.ID)},
			{Text: tr("queue.remove", t.ID), CallbackData: fmt.Sprintf("qu:rm:%d", t.ID)},
		})
	}
	pauseBtn := panels.Button{Text: tr("queue.pause"), CallbackData: "qu:pause"}
	if !in.QueueActive {
		pauseBtn = panels.Button{Text: tr("queue.start"), CallbackData: "qu:start"}
	}
	kb = append(kb, []panels.Button{
		{Text: tr("queue.add"), CallbackData: "qu:add"},
		pauseBtn,
	})
	kb = append(kb, []panels.Button{
		{Text: tr("queue.clear"), CallbackData: "qu:clear"},
		{Text: tr("work.tasklist"), CallbackData: "tk:list"},
	})
	kb = append(kb, []panels.Button{{Text: tr("common.home"), CallbackData: "menu"}})
	return panels.Panel{
		Text:     strings.Join(lines, "\n"),
		Keyboard: panels.Foot(panels.Keyboard{InlineKeyboard: kb}, "cat:work:tasks"),
	}
}

// ---------------------------------------------------------------- /focusstats

// FocusStatsPanel renders the 🎯 آمار تمرکز — ۷ روز گذشته panel.
func FocusStatsPanel(sessions []FocusSession, now int64) panels.Panel {
	weekStart := shared.TehranDayStart(now) - 6*86400
	var done []FocusSession
	total := 0
	for _, s := range sessions {
		if s.Done && s.Started >= weekStart {
			done = append(done, s)
			total += s.Minutes
		}
	}
	lines := []string{
		fmt.Sprintf("%s<b>🎯 آمار تمرکز — ۷ روز گذشته</b>", shared.RLM),
		fmt.Sprintf("\nمجموع: <b>%d دقیقه</b> در %d جلسه", total, len(done)),
	}
	if len(done) > 0 {
		perDay := map[int64]int{}
		for _, s := range done {
			d := shared.TehranDayStart(s.Started)
			perDay[d] += s.Minutes
		}
		days := make([]int64, 0, len(perDay))
		for d := range perDay {
			days = append(days, d)
		}
		sort.Slice(days, func(i, j int) bool { return days[i] < days[j] })
		for _, d := range days {
			bar := strings.Repeat("▰", min(perDay[d]/10, 12))
			lines = append(lines, fmt.Sprintf("• %s — %d دقیقه %s",
				shared.Code(shared.JalaliStr(d, "%Y/%m/%d")), perDay[d], bar))
		}
		longest := 0
		for _, s := range done {
			if s.Minutes > longest {
				longest = s.Minutes
			}
		}
		lines = append(lines, fmt.Sprintf("طولانی‌ترین جلسه: <b>%d دقیقه</b>", longest))
	} else {
		lines = append(lines, "<i>این هفته جلسهٔ تمرکزی ثبت نشده — با "+shared.Code("/focus 25")+" شروع کن.</i>")
	}
	kb := [][]panels.Button{
		{
			{Text: "📅 امروز من", CallbackData: "today"},
			{Text: "📅 نمای هفته", CallbackData: "week"},
		},
	}
	return panels.Panel{
		Text:     strings.Join(lines, "\n"),
		Keyboard: panels.Foot(panels.Keyboard{InlineKeyboard: kb}, "cat:work:daily"),
	}
}

// ---------------------------------------------------------------- /search

// SearchInput is everything Search renders.
type SearchInput struct {
	Query           string
	TranscriptLines []string
	// ArchiveLines are the rotated transcript lines
	// (transcript-archive*.md): older history the live transcript
	// no longer holds. They are searched after the live lines
	// and rendered with a 🗄 marker (v0.6.15).
	ArchiveLines []string
	Tasks        []TaskView
	Projects     []projects.Project
	Notes        []NoteView
	Reminders    []ReminderView
	Habits       []HabitView
	Reads        []NoteView
}

// Search renders the unified 🔎 search results, in the Python
// bridge's order: transcript lines, tasks, projects, notes,
// reminders, habits, reads.
func Search(in SearchInput) string {
	q := strings.ToLower(in.Query)
	var hits []string
	// Transcript context lines (at most 8 hits from this section,
	// live lines first, then the rotated archive).
	for i, ln := range in.TranscriptLines {
		if strings.Contains(strings.ToLower(ln), q) {
			from := i - 1
			if from < 0 {
				from = 0
			}
			to := i + 2
			if to > len(in.TranscriptLines) {
				to = len(in.TranscriptLines)
			}
			ctx := strings.TrimSpace(strings.Join(in.TranscriptLines[from:to], " "))
			hits = append(hits, "💬 "+shared.Truncate(ctx, 220))
		}
		if len(hits) >= 8 {
			break
		}
	}
	for i, ln := range in.ArchiveLines {
		if len(hits) >= 8 {
			break
		}
		if strings.Contains(strings.ToLower(ln), q) {
			from := i - 1
			if from < 0 {
				from = 0
			}
			to := i + 2
			if to > len(in.ArchiveLines) {
				to = len(in.ArchiveLines)
			}
			ctx := strings.TrimSpace(strings.Join(in.ArchiveLines[from:to], " "))
			hits = append(hits, "🗄 "+shared.Truncate(ctx, 220))
		}
	}
	refs := toTaskRefs(in.Tasks)
	for _, t := range in.Tasks {
		if strings.Contains(strings.ToLower(t.Text), q) {
			mark := "📋"
			if t.Status == "done" {
				mark = "✔️"
			}
			hits = append(hits, fmt.Sprintf("%s تسک #%d: %s", mark, t.ID, shared.Truncate(t.Text, 120)))
		}
	}
	for _, p := range in.Projects {
		if strings.Contains(strings.ToLower(p.Name), q) || strings.Contains(strings.ToLower(p.Desc), q) {
			done, total, _, _, pct := projects.Progress(p.ID, refs)
			hits = append(hits, fmt.Sprintf("🗂 پروژه #%d: %s — %d٪ (%d/%d تسک)", p.ID, p.Name, pct, done, total))
		}
	}
	for _, n := range in.Notes {
		if strings.Contains(strings.ToLower(n.Text), q) {
			hits = append(hits, fmt.Sprintf("📝 یادداشت #%d: %s", n.ID, shared.Truncate(n.Text, 120)))
		}
	}
	for _, r := range in.Reminders {
		if strings.Contains(strings.ToLower(r.Text), q) {
			hits = append(hits, fmt.Sprintf("⏰ یادآوری #%d: %s", r.ID, shared.Truncate(r.Text, 120)))
		}
	}
	for _, h := range in.Habits {
		if strings.Contains(strings.ToLower(h.Name), q) {
			hits = append(hits, fmt.Sprintf("🔁 عادت #%d: %s", h.ID, shared.Truncate(h.Name, 120)))
		}
	}
	for _, r := range in.Reads {
		if strings.Contains(strings.ToLower(r.Text), q) {
			hits = append(hits, fmt.Sprintf("📖 مطالعه #%d: %s", r.ID, shared.Truncate(r.Text, 120)))
		}
	}
	if len(hits) == 0 {
		return fmt.Sprintf("برای «%s» چیزی پیدا نشد.", shared.Esc(in.Query))
	}
	escaped := make([]string, len(hits))
	for i, h := range hits {
		escaped[i] = shared.Esc(h)
	}
	return fmt.Sprintf("%s<b>🔎 نتایج جستجو برای «%s»</b>\n\n%s",
		shared.RLM, shared.Esc(in.Query), strings.Join(escaped, "\n\n"))
}

// CatchupSession is one side chat for the catch-up panel: its
// title and the tail of its transcript.
type CatchupSession struct {
	Title string
	Lines []string
}

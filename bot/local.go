// Local panels and actions the engine answers instantly: the
// settings/doctor panels, sessions, groups, history, shortcuts,
// the queue controls' data helpers, the native-game boards and
// the pending-prompt helper. Anything here reads only the bridge
// directory's own files (same discipline as the rest of the
// engine: stores are re-opened per call, nothing is cached).
package bot

import (
	"fmt"
	mrand "math/rand"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"musebridge/digest"
	"musebridge/games"
	"musebridge/health"
	"musebridge/lang"
	"musebridge/panels"
	"musebridge/projects"
	"musebridge/shared"
	"musebridge/tasks"
)

// pendingPrompt sets a pending-input kind and asks the question
// (Python's set_pending + PENDING_KB: one ❌ لغو button).
func (b *Bot) pendingPrompt(chatID int64, kind, title, hint string) Reply {
	_ = b.SetPending(kind)
	text := shared.RLM + title
	if hint != "" {
		text += "\n" + hint
	}
	return Reply{ChatID: chatID, Text: text, ParseMode: "html",
		Inline: [][]panels.Button{{{Text: "❌ لغو", CallbackData: "cancel:pending"}}}}
}

// ---------------------------------------------------------------- settings

// settings is the settings.json shape (Python's load_settings
// defaults: quiet off 23:00–07:00, alerts on).
type settings struct {
	QuietEnabled bool   `json:"quiet_enabled"`
	QuietStart   string `json:"quiet_start"`
	QuietEnd     string `json:"quiet_end"`
	Alerts       bool   `json:"alerts_enabled"`
}

func (b *Bot) loadSettings() settings {
	s := settings{QuietStart: "23:00", QuietEnd: "07:00", Alerts: true}
	shared.LoadJSON(filepath.Join(b.Dir, "settings.json"), &s)
	if s.QuietStart == "" {
		s.QuietStart = "23:00"
	}
	if s.QuietEnd == "" {
		s.QuietEnd = "07:00"
	}
	return s
}

func (b *Bot) saveSettings(s settings) {
	_ = shared.SaveJSON(filepath.Join(b.Dir, "settings.json"), s)
}

// quietPresets mirrors Python's QUIET_PRESETS (key, label).
var quietPresets = [][2]string{
	{"off", "خاموش"}, {"23-07", "۲۳ تا ۷"}, {"22-06", "۲۲ تا ۶"}, {"00-06", "۰ تا ۶"},
}

// settingsPanel renders the 🔔 تنظیمات اعلان‌ها panel.
func (b *Bot) settingsPanel() panels.Panel {
	s := b.loadSettings()
	cur := "off"
	if s.QuietEnabled {
		cur = fmt.Sprintf("%s-%s", s.QuietStart[:2], s.QuietEnd[:2])
	}
	alerts := "✅ روشن"
	if !s.Alerts {
		alerts = "🔕 خاموش"
	}
	quiet := "ساعت سکوت: خاموش"
	if s.QuietEnabled {
		quiet = "ساعت سکوت: " + shared.Code(s.QuietStart+" تا "+s.QuietEnd) + " (تهران)"
	}
	lines := []string{
		shared.RLM + "<b>🔔 تنظیمات اعلان‌ها</b>",
		"هشدارهای سیستمی: " + alerts,
		quiet,
		"<i>توی ساعت سکوت هشدارها نگه داشته می‌شن و بعداً فرستاده می‌شن؛ جواب‌ها و یادآوری‌ها هیچ‌وقت عقب نمی‌افتن.</i>",
	}
	kb := [][]panels.Button{}
	alertBtn := "🔕 خاموش‌کردن هشدارها"
	if !s.Alerts {
		alertBtn = "🔔 روشن‌کردن هشدارها"
	}
	kb = append(kb, []panels.Button{{Text: alertBtn, CallbackData: "st:alerts"}})
	var row []panels.Button
	for _, pr := range quietPresets {
		mark := ""
		if pr[0] == cur {
			mark = "✅ "
		}
		row = append(row, panels.Button{Text: mark + "سکوت " + pr[1], CallbackData: "st:q:" + pr[0]})
		if len(row) == 2 {
			kb = append(kb, row)
			row = nil
		}
	}
	if len(row) > 0 {
		kb = append(kb, row)
	}
	kb = append(kb, []panels.Button{{Text: "⚙️ تنظیمات اپ", CallbackData: "app:settings"}})
	return panels.Panel{Text: strings.Join(lines, "\n"), Keyboard: panels.Foot(panels.Keyboard{InlineKeyboard: kb}, "cat:sys:settings")}
}

// toggleAlerts flips the alerts switch and re-renders settings.
func (b *Bot) toggleAlerts() panels.Panel {
	s := b.loadSettings()
	s.Alerts = !s.Alerts
	b.saveSettings(s)
	return b.settingsPanel()
}

// setQuiet applies one quiet preset ("off" or "HH-HH") and
// re-renders settings.
func (b *Bot) setQuiet(key string) panels.Panel {
	s := b.loadSettings()
	switch key {
	case "off":
		s.QuietEnabled = false
	default:
		parts := strings.SplitN(key, "-", 2)
		if len(parts) == 2 {
			if h1, err1 := strconv.Atoi(parts[0]); err1 == nil && h1 >= 0 && h1 <= 23 {
				if h2, err2 := strconv.Atoi(parts[1]); err2 == nil && h2 >= 0 && h2 <= 23 {
					s.QuietEnabled = true
					s.QuietStart = fmt.Sprintf("%02d:00", h1)
					s.QuietEnd = fmt.Sprintf("%02d:00", h2)
				}
			}
		}
	}
	b.saveSettings(s)
	return b.settingsPanel()
}

// ---------------------------------------------------------------- doctor

// fileAge is the age in seconds of a file's mtime (-1 when missing).
func fileAge(path string, now int64) int64 {
	info, err := os.Stat(path)
	if err != nil {
		return -1
	}
	age := now - info.ModTime().Unix()
	if age < 0 {
		age = 0
	}
	return age
}

// ageStr renders an age in Persian ("۵ دقیقه پیش"), like
// Python's _age_str.
func ageStr(age int64) string {
	if age < 0 {
		return "نامشخص"
	}
	switch {
	case age < 60:
		return fmt.Sprintf("%d ثانیه پیش", age)
	case age < 3600:
		return fmt.Sprintf("%d دقیقه پیش", age/60)
	default:
		return fmt.Sprintf("%d ساعت پیش", age/3600)
	}
}

// freeMemMB reads MemAvailable in MB (-1 when unreadable).
// Single probe site is health.FreeMemMB; this stays as the local
// name the doctor panel already uses.
func freeMemMB() int64 { return health.FreeMemMB() }

// doctorPanel renders the 🩺 عیب‌یابی panel: the full one-shot
// health check (Python's doctor_text) — service, heartbeat,
// Telegram polling, stuck inbox/outbox files, work queue,
// RAM/disk, last backup, and a live API ping — plus a problems
// list. Read-only: it never deletes, restarts, or dispatches
// anything. (v0.6.13: the Go panel used to show only a summary.)
func (b *Bot) doctorPanel(now int64) panels.Panel {
	freeMem, active, diskFree := systemInfo()
	lines := []string{shared.RLM + "<b>🩺 عیب‌یابی</b>"}
	var problems []string
	status := "❌ غیرفعال"
	if active {
		status = "✅ فعال"
	} else {
		problems = append(problems, "سرویس بریج فعال نیست")
	}
	lines = append(lines, "بریج تلگرام (Go): "+status)
	lines = append(lines, fmt.Sprintf("رم آزاد: %s MB · دیسک آزاد: %s", shared.Esc(freeMem), shared.Esc(diskFree)))
	if avail := freeMemMB(); avail >= 0 && avail < 300 {
		problems = append(problems, fmt.Sprintf("حافظه آزاد کم است (%d MB)", avail))
	}
	hb := "نامشخص"
	if age := fileAge(filepath.Join(b.Dir, "heartbeat.txt"), now); age >= 0 {
		if age <= 120 {
			hb = fmt.Sprintf("✅ تازه (%s)", ageStr(age))
		} else {
			hb = fmt.Sprintf("⚠️ %s", ageStr(age))
			problems = append(problems, "ضربان قلب بریج تازه نیست (بیشتر از ۲ دقیقه)")
		}
	} else {
		problems = append(problems, "ضربان قلب بریج تازه نیست (بیشتر از ۲ دقیقه)")
	}
	lines = append(lines, "ضربان (heartbeat): "+hb)
	// Last Telegram receive: poll_ok.txt is touched on every
	// getUpdates batch (Python: <300s fresh).
	if age := fileAge(filepath.Join(b.Dir, "poll_ok.txt"), now); age >= 0 {
		if age <= 300 {
			lines = append(lines, "آخرین دریافت از تلگرام: ✅ "+ageStr(age))
		} else {
			lines = append(lines, "آخرین دریافت از تلگرام: ⚠️ "+ageStr(age))
			problems = append(problems, "بیشتر از ۵ دقیقه است که از تلگرام چیزی نرسیده")
		}
	} else {
		lines = append(lines, "آخرین دریافت از تلگرام: نامشخص")
		problems = append(problems, "بیشتر از ۵ دقیقه است که از تلگرام چیزی نرسیده")
	}
	if _, err := os.Stat(filepath.Join(b.Dir, "token.txt")); err == nil {
		lines = append(lines, "توکن: ✅ هست")
	} else {
		lines = append(lines, "توکن: ❌ نیست")
		problems = append(problems, "توکن تلگرام نیست")
	}
	// Stuck inbox/outbox (Python's thresholds: pending >600s,
	// claimed >900s, outbox >10).
	pending, claimed := 0, 0
	var oldestPending, oldestClaim int64 = -1, -1
	if ents, err := os.ReadDir(filepath.Join(b.Dir, "inbox")); err == nil {
		for _, e := range ents {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
				continue
			}
			age := fileAge(filepath.Join(b.Dir, "inbox", e.Name()), now)
			switch {
			case strings.HasPrefix(e.Name(), "claimed-msg-"):
				claimed++
				if oldestClaim < 0 || age > oldestClaim {
					oldestClaim = age
				}
			case strings.HasPrefix(e.Name(), "msg-"):
				pending++
				if oldestPending < 0 || age > oldestPending {
					oldestPending = age
				}
			}
		}
	}
	if pending > 0 && oldestPending > 600 {
		problems = append(problems, fmt.Sprintf("%d پیام خوانده‌نشده مانده (قدیمی‌ترین: %s)", pending, ageStr(oldestPending)))
	}
	if claimed > 0 && oldestClaim > 900 {
		problems = append(problems, fmt.Sprintf("%d پیام در حال بررسی گیر کرده (قدیمی‌ترین: %s)", claimed, ageStr(oldestClaim)))
	}
	stuckMark := "✅"
	if (pending > 0 && oldestPending > 600) || (claimed > 0 && oldestClaim > 900) {
		stuckMark = "⚠️"
	}
	lines = append(lines, fmt.Sprintf("%s صندوق ورودی: %d پیام تازه، %d در حال بررسی", stuckMark, pending, claimed))
	if oldestPending >= 0 {
		lines = append(lines, "   قدیمی‌ترین پیام تازه: "+ageStr(oldestPending))
	}
	outN := 0
	if ents, err := os.ReadDir(filepath.Join(b.Dir, "outbox")); err == nil {
		for _, e := range ents {
			if !e.IsDir() {
				outN++
			}
		}
	}
	if outN > 10 {
		problems = append(problems, fmt.Sprintf("%d جواب در صف ارسال مانده", outN))
	}
	lines = append(lines, fmt.Sprintf("%s صندوق خروجی: %d جواب در انتظار ارسال", map[bool]string{true: "✅", false: "⚠️"}[outN <= 10], outN))
	queued, running := 0, 0
	for _, t := range b.Tasks.All() {
		switch t.Status {
		case tasks.StatusQueued:
			queued++
		case tasks.StatusRunning:
			running++
		}
	}
	lines = append(lines, fmt.Sprintf("📋 صف کار: فعال: %s، %d در صف، %d در حال اجرا",
		map[bool]string{true: "بله", false: "نه"}[b.state.QueueActive()], queued, running))
	lines = append(lines, "🗄 "+lang.T(b.Lang(), "dash.last_backup")+": "+lastBackupLabel(b.Dir, b.Lang()))
	if failed := health.FailedCount(b.Dir); failed > 0 {
		lines = append(lines, fmt.Sprintf("📤 صف ناموفق: %d فایل (تلاش مجدد خودکار)", failed))
	} else {
		lines = append(lines, "📤 صف ناموفق: خالی ✅")
	}
	if hst := health.LoadState(b.Dir); hst.LastBackupTest > 0 {
		mark := "✅"
		if !hst.LastBackupTestOK {
			mark = "❌"
			problems = append(problems, "آخرین تست بازیابی بک‌آپ ناموفق بود")
		}
		lines = append(lines, fmt.Sprintf("🧪 آخرین تست بازیابی: %s %s", mark, ageStr(now-hst.LastBackupTest)))
	} else {
		lines = append(lines, "🧪 آخرین تست بازیابی: هنوز انجام نشده")
	}
	// Live API ping (the runner wires b.Ping; nil in shadow/tests).
	if b.Ping != nil {
		if ms, err := b.Ping(); err == nil {
			lines = append(lines, fmt.Sprintf("✅ پینگ API تلگرام: %d ms", ms.Milliseconds()))
		} else {
			lines = append(lines, "🔴 پینگ API تلگرام: خطا")
			problems = append(problems, "API تلگرام جواب نمی‌دهد")
		}
	} else {
		lines = append(lines, "پینگ API تلگرام: نامشخص")
	}
	if len(problems) > 0 {
		lines = append(lines, fmt.Sprintf("\n⚠️ <b>مشکل پیدا شد (%d):</b>", len(problems)))
		for _, p := range problems {
			lines = append(lines, "• "+shared.Esc(p))
		}
		lines = append(lines, "برای جزئیات، پیام رو برای Muse فوروارد کن.")
	} else {
		lines = append(lines, "\n✅ <b>همه‌چیز سالم است — هیچ پیام گیرکرده‌ای نیست.</b>")
	}
	kb := [][]panels.Button{
		{{Text: "🔄 تازه‌سازی", CallbackData: "sys:doctor"}},
		{{Text: "⬅️ برگشت", CallbackData: "cat:sys:health"}, {Text: "🏠 منوی اصلی", CallbackData: "menu"}},
	}
	return panels.Panel{Text: strings.Join(lines, "\n"), Keyboard: panels.Keyboard{InlineKeyboard: kb}}
}

// healthPanel renders the merged 🩺 سلامت بریج panel (v0.6.26):
// dashboard + system status + the doctor check, in one place.
// The three commands /status, /health and /doctor still render
// their own panels; this is the single button in the سلامت بریج
// submenu now.
func (b *Bot) healthPanel(now int64) panels.Panel {
	text := panels.DashboardText(b.dashboardInput()) + "\n\n" +
		b.systemStatusText() + "\n\n" + b.doctorPanel(now).Text
	kb := [][]panels.Button{
		{{Text: "🔄 تازه‌سازی", CallbackData: "sys:health"}},
		{{Text: "⬅️ برگشت", CallbackData: "cat:sys:health"}, {Text: "🏠 منوی اصلی", CallbackData: "menu"}},
	}
	return panels.Panel{Text: text, Keyboard: panels.Keyboard{InlineKeyboard: kb}}
}

// ---------------------------------------------------------------- sessions

type sessionEntry struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Created int64  `json:"created"`
}

type sessionsFile struct {
	Current  string         `json:"current"`
	Sessions []sessionEntry `json:"sessions"`
}

func (b *Bot) loadSessions() sessionsFile {
	var d sessionsFile
	shared.LoadJSON(filepath.Join(b.Dir, "sessions.json"), &d)
	if d.Current == "" {
		d.Current = "main"
	}
	if d.Sessions == nil {
		d.Sessions = []sessionEntry{{ID: "main", Title: "چت اصلی"}}
	}
	return d
}

func (b *Bot) saveSessions(d sessionsFile) {
	_ = shared.SaveJSON(filepath.Join(b.Dir, "sessions.json"), d)
}

func (b *Bot) sessionTitle(id string) string {
	for _, s := range b.loadSessions().Sessions {
		if s.ID == id {
			if s.Title != "" {
				return s.Title
			}
			return s.ID
		}
	}
	if id == "main" {
		return "چت اصلی"
	}
	return id
}

// sessionsPanel renders the 🗂 چت‌ها panel (Python's
// sessions_text_kb).
func (b *Bot) sessionsPanel() panels.Panel {
	d := b.loadSessions()
	lines := []string{
		shared.RLM + "<b>🗂 چت‌ها</b>",
		fmt.Sprintf("چت فعال: <b>%s</b>", shared.Esc(b.sessionTitle(d.Current))),
		"هر چت سابقه و زمینه جدا داره؛ تسک‌ها و یادآوری‌ها بین همه چت‌ها مشترکن.",
	}
	kb := [][]panels.Button{}
	for _, s := range d.Sessions {
		mark := ""
		if s.ID == d.Current {
			mark = "✅ "
		}
		title := s.Title
		if title == "" {
			title = s.ID
		}
		lines = append(lines, mark+shared.Esc(title))
		var row []panels.Button
		if s.ID != d.Current {
			row = append(row, panels.Button{Text: "🔀 رفتن", CallbackData: "ses:switch:" + s.ID})
		}
		row = append(row, panels.Button{Text: "✏️ نام", CallbackData: "ses:ren:" + s.ID})
		if s.ID != "main" {
			row = append(row, panels.Button{Text: "🗑 حذف", CallbackData: "ses:delask:" + s.ID})
		}
		kb = append(kb, row)
	}
	kb = append(kb, []panels.Button{{Text: "➕ چت جدید", CallbackData: "ses:new"}})
	kb = append(kb, []panels.Button{{Text: "⬅️ برگشت", CallbackData: "cat:chats"}, {Text: "🏠 منوی اصلی", CallbackData: "menu"}})
	return panels.Panel{Text: strings.Join(lines, "\n"), Keyboard: panels.Keyboard{InlineKeyboard: kb}}
}

// catchupSessions builds the side-chat summaries for /catchup.
func (b *Bot) catchupSessions() []digest.CatchupSession {
	d := b.loadSessions()
	var out []digest.CatchupSession
	for _, s := range d.Sessions {
		if s.ID == "main" {
			continue
		}
		title := s.Title
		if title == "" {
			title = s.ID
		}
		raw, err := os.ReadFile(filepath.Join(b.Dir, "transcript-"+s.ID+".md"))
		var tail []string
		if err == nil {
			for _, ln := range strings.Split(string(raw), "\n") {
				if strings.TrimSpace(ln) == "" {
					continue
				}
				tail = append(tail, ln)
			}
			if len(tail) > 3 {
				tail = tail[len(tail)-3:]
			}
		}
		out = append(out, digest.CatchupSession{Title: title, Lines: tail})
	}
	return out
}

// focusMinutesWeek sums done focus minutes in the last 7 days.
func (b *Bot) focusMinutesWeek(now int64) int {
	sessions, err := b.Focus.Load()
	if err != nil {
		return 0
	}
	weekStart := shared.TehranDayStart(now) - 6*86400
	total := 0
	for _, s := range sessions {
		if s.Done && s.Started >= weekStart {
			total += s.Minutes
		}
	}
	return total
}

// ---------------------------------------------------------------- groups

type groupEntry struct {
	Enabled  *bool  `json:"enabled,omitempty"`
	Trigger  string `json:"trigger,omitempty"`
	Audience string `json:"audience,omitempty"`
	Title    string `json:"title,omitempty"`
	Seen     int64  `json:"seen,omitempty"`
}

type groupsDoc struct {
	Groups map[string]groupEntry `json:"groups"`
}

func (b *Bot) loadGroups() groupsDoc {
	var d groupsDoc
	shared.LoadJSON(filepath.Join(b.Dir, "groups.json"), &d)
	if d.Groups == nil {
		d.Groups = map[string]groupEntry{}
	}
	return d
}

func (b *Bot) saveGroups(d groupsDoc) {
	_ = shared.SaveJSON(filepath.Join(b.Dir, "groups.json"), d)
}

func (b *Bot) groupsPanel() panels.Panel {
	d := b.loadGroups()
	gs := make([]panels.Group, 0, len(d.Groups))
	for key, g := range d.Groups {
		id, _ := strconv.ParseInt(key, 10, 64)
		enabled := true
		if g.Enabled != nil {
			enabled = *g.Enabled
		}
		gs = append(gs, panels.Group{
			ID: id, Title: g.Title, Trigger: g.Trigger,
			Audience: g.Audience, Enabled: enabled, Seen: g.Seen,
		})
	}
	return panels.GroupsPanel(gs)
}

func (b *Bot) groupDetail(id int64) (panels.Panel, bool) {
	d := b.loadGroups()
	g, ok := d.Groups[strconv.FormatInt(id, 10)]
	if !ok {
		return panels.Panel{}, false
	}
	enabled := true
	if g.Enabled != nil {
		enabled = *g.Enabled
	}
	return panels.GroupDetailPanel(panels.Group{
		ID: id, Title: g.Title, Trigger: g.Trigger,
		Audience: g.Audience, Enabled: enabled, Seen: g.Seen,
	}), true
}

// ---------------------------------------------------------------- history

// historyPage renders one page of the main transcript, newest
// first (Python's history_page: 1100 chars per page, page 0 is
// the newest slice).
func (b *Bot) historyPage(page int) panels.Panel {
	raw, _ := os.ReadFile(filepath.Join(b.Dir, "transcript.md"))
	content := string(raw)
	if strings.TrimSpace(content) == "" {
		return panels.Panel{Text: shared.RLM + "<b>🗂 سابقه گفت‌وگو</b>\nهنوز سابقه‌ای ثبت نشده.",
			Keyboard: panels.Foot(panels.Keyboard{}, "cat:chats")}
	}
	const size = 1100
	pages := (len(content) + size - 1) / size
	if pages < 1 {
		pages = 1
	}
	if page < 0 {
		page = 0
	}
	if page > pages-1 {
		page = pages - 1
	}
	end := len(content) - page*size
	start := end - size
	if start < 0 {
		start = 0
	}
	var nav []panels.Button
	if page > 0 {
		nav = append(nav, panels.Button{Text: "⬅️ تازه‌تر", CallbackData: fmt.Sprintf("hi:page:%d", page-1)})
	}
	if page < pages-1 {
		nav = append(nav, panels.Button{Text: "قدیمی‌تر ➡️", CallbackData: fmt.Sprintf("hi:page:%d", page+1)})
	}
	kb := [][]panels.Button{}
	if len(nav) > 0 {
		kb = append(kb, nav)
	}
	kb = append(kb, []panels.Button{{Text: "📄 فایل کامل سابقه", CallbackData: "hi:file"}})
	text := fmt.Sprintf("%s<b>🗂 سابقه گفت‌وگو</b> (صفحه %d از %d):\n\n<pre>%s</pre>",
		shared.RLM, page+1, pages, shared.Esc(content[start:end]))
	return panels.Panel{Text: text, Keyboard: panels.Foot(panels.Keyboard{InlineKeyboard: kb}, "cat:chats")}
}

// helpPage renders one page of /help with prev/next buttons that
// edit the message in place (help:pg:N). Page 0 starts with the
// guide title; later pages are the following sections.
func (b *Bot) helpPage(page int) panels.Panel {
	pages := HelpPagesFor(b.Lang())
	if page < 0 {
		page = 0
	}
	if page > len(pages)-1 {
		page = len(pages) - 1
	}
	var nav []panels.Button
	if page > 0 {
		nav = append(nav, panels.Button{Text: lang.T(b.Lang(), "common.prev"), CallbackData: fmt.Sprintf("help:pg:%d", page-1)})
	}
	if page < len(pages)-1 {
		nav = append(nav, panels.Button{Text: lang.T(b.Lang(), "common.next"), CallbackData: fmt.Sprintf("help:pg:%d", page+1)})
	}
	kb := [][]panels.Button{}
	if len(nav) > 0 {
		kb = append(kb, nav)
	}
	text := fmt.Sprintf("%s\n\n(صفحه %d از %d)", pages[page], page+1, len(pages))
	return panels.Panel{Text: text, Keyboard: panels.Foot(panels.Keyboard{InlineKeyboard: kb}, "")}
}

// ---------------------------------------------------------------- shortcuts

type shortcutItem struct {
	Name string `json:"name"`
	Text string `json:"text"`
}

type shortcutsDoc struct {
	Items []shortcutItem `json:"items"`
}

func (b *Bot) loadShortcuts() shortcutsDoc {
	var d shortcutsDoc
	shared.LoadJSON(filepath.Join(b.Dir, "shortcuts.json"), &d)
	return d
}

func (b *Bot) saveShortcuts(d shortcutsDoc) {
	_ = shared.SaveJSON(filepath.Join(b.Dir, "shortcuts.json"), d)
}

// shortcutsPanel renders the ⚡ میان‌برها panel with delete
// buttons (Python's shortcuts_text_kb).
func (b *Bot) shortcutsPanel() panels.Panel {
	d := b.loadShortcuts()
	if len(d.Items) == 0 {
		return panels.Panel{Text: shared.RLM + "⚡ هنوز میان‌بری نداری. ساخت: " + shared.Code("/shortcut نام متن"),
			Keyboard: panels.Foot(panels.Keyboard{InlineKeyboard: [][]panels.Button{{{Text: "➕ میان‌بر جدید", CallbackData: "sc:new"}}}}, "cat:work:tasks")}
	}
	lines := []string{shared.RLM + "<b>⚡ میان‌برها</b>"}
	kb := [][]panels.Button{}
	for i, it := range d.Items {
		lines = append(lines, fmt.Sprintf("• <b>%s</b> — %s", shared.Esc(it.Name), shared.Esc(it.Text)))
		kb = append(kb, []panels.Button{{Text: "🗑 " + it.Name, CallbackData: fmt.Sprintf("sc:del:%d", i)}})
	}
	kb = append(kb, []panels.Button{{Text: "➕ میان‌بر جدید", CallbackData: "sc:new"}})
	return panels.Panel{Text: strings.Join(lines, "\n"), Keyboard: panels.Foot(panels.Keyboard{InlineKeyboard: kb}, "cat:work:tasks")}
}

// createShortcut adds (or updates) a shortcut from "name text"
// (Python's add_shortcut: same name updates the text).
func (b *Bot) createShortcut(chatID int64, text string) Reply {
	name, body, _ := strings.Cut(strings.TrimSpace(text), " ")
	name = strings.TrimSpace(name)
	body = strings.TrimSpace(body)
	if name == "" || body == "" {
		return textReply(chatID, shared.RLM+"فرمت میان‌بر: "+shared.Code("نام متن")+"\nمثال: "+shared.Code("صبح /today"))
	}
	d := b.loadShortcuts()
	updated := false
	for i := range d.Items {
		if d.Items[i].Name == name {
			d.Items[i].Text = body
			updated = true
			break
		}
	}
	if !updated {
		d.Items = append(d.Items, shortcutItem{Name: name, Text: body})
	}
	b.saveShortcuts(d)
	verb := "ساخته شد"
	if updated {
		verb = "به‌روز شد"
	}
	return Reply{ChatID: chatID, Text: fmt.Sprintf("%s⚡ <b>میان‌بر «%s» %s.</b>\nاز این به بعد فقط بنویس %s",
		shared.RLM, shared.Esc(name), verb, shared.Code(name)),
		ParseMode: "html", Inline: panels.Foot(panels.Keyboard{}, "sc:list").InlineKeyboard}
}

// ---------------------------------------------------------------- queue

// queuePanel renders the 📋 صف کار panel (shared by qu:show and
// the queue controls).
func (b *Bot) queuePanel(now int64) panels.Panel {
	return digest.QueuePanel(digest.QueueInput{
		Lang:        string(b.Lang()),
		QueueActive: b.state.QueueActive(), Tasks: b.taskViews(),
		Projects: b.projectList(), Now: now,
	})
}

// queueKickReply renders the queue panel with QueueKick set, so
// the runner starts the next queued task of every idle lane
// right after the reply (qu:start, tk:queue, newqueue).
func (b *Bot) queueKickReply(chatID int64, now int64) Reply {
	r := htmlReply(chatID, b.queuePanel(now))
	r.QueueKick = true
	return r
}

// setQueueActive flips the master queue switch.
func (b *Bot) setQueueActive(on bool) error {
	_ = b.state.set("queue_active", on)
	return b.SaveState()
}

// ---------------------------------------------------------------- native games

func (b *Bot) gamesPath() string { return filepath.Join(b.Dir, "games.json") }

// nativeButtons converts games' inline buttons to panel buttons.
func nativeButtons(kb [][]games.InlineButton) [][]panels.Button {
	out := make([][]panels.Button, len(kb))
	for i, row := range kb {
		out[i] = make([]panels.Button, len(row))
		for j, btn := range row {
			out[i][j] = panels.Button{Text: btn.Text, CallbackData: btn.CallbackData}
		}
	}
	return out
}

// hangmanNew starts a hangman game on the tapped message.
func (b *Bot) hangmanNew(chatID, msgID int64) Reply {
	boards, _ := games.LoadBoards(b.gamesPath())
	gid := games.NewGID()
	word := games.HangmanWords[mrand.New(mrand.NewSource(time.Now().UnixNano())).Intn(len(games.HangmanWords))]
	// A chat has one active hangman game: starting a new one
	// drops the old board (Python's hangman_active rule).
	if old := boards.HangmanActive[strconv.FormatInt(chatID, 10)]; old != "" {
		delete(boards.Hangman, old)
	}
	boards.Hangman[gid] = games.HangmanBoard{Word: word, Guessed: []string{}, Wrong: []string{}, Mid: msgID, ChatID: chatID}
	boards.HangmanActive[strconv.FormatInt(chatID, 10)] = gid
	_ = boards.Save(b.gamesPath())
	text, kb := games.HangmanRender(gid, games.HangmanState{Word: word}, nil)
	return Reply{ChatID: chatID, Text: text, ParseMode: "html", Inline: nativeButtons(kb)}
}

// hangmanGuess applies a hangman letter tap.
func (b *Bot) hangmanGuess(chatID int64, gid, letter string) Reply {
	boards, _ := games.LoadBoards(b.gamesPath())
	res, state, over := boards.HangmanGuess(gid, chatID, letter)
	if res != "ok" {
		return Reply{ChatID: chatID}
	}
	_ = boards.Save(b.gamesPath())
	text, kb := games.HangmanRender(gid, state, over)
	return Reply{ChatID: chatID, Text: text, ParseMode: "html", Inline: nativeButtons(kb)}
}

// quitGame drops any native board with this gid (❌ پایان بازی).
func (b *Bot) quitGame(chatID int64, gid string) Reply {
	boards, _ := games.LoadBoards(b.gamesPath())
	if !boards.Quit(gid) {
		return Reply{ChatID: chatID}
	}
	_ = boards.Save(b.gamesPath())
	return Reply{ChatID: chatID, Text: shared.RLM + "❌ بازی تموم شد.", ParseMode: "html",
		Inline: panels.Foot(panels.Keyboard{}, "gm:menu").InlineKeyboard}
}

// projectDetail renders one project's detail panel.
func (b *Bot) projectDetail(chatID int64, pid, now int64) Reply {
	return b.cmdProject(chatID, strconv.FormatInt(pid, 10), now)
}

// projectsPanel renders the projects list panel.
func (b *Bot) projectsPanel(chatID int64, now int64) Reply {
	return htmlReply(chatID, projects.Panel(b.projectList(), b.activeProjectID(),
		b.progressMap(), b.runningByProject(), b.queuedByProject(), now))
}

// ---------------------------------------------------------------- notes

// noteItem is one notes.json entry (Python's load_notes shape).
type noteItem struct {
	ID      int      `json:"id"`
	Text    string   `json:"text"`
	Created int64    `json:"created"`
	Tags    []string `json:"tags,omitempty"`
	Pinned  bool     `json:"pinned,omitempty"`
}

type notesDoc struct {
	NextID int        `json:"next_id"`
	Items  []noteItem `json:"items"`
}

func (b *Bot) loadNotes() notesDoc {
	var d notesDoc
	shared.LoadJSON(filepath.Join(b.Dir, "notes.json"), &d)
	if d.Items == nil {
		d.Items = []noteItem{}
	}
	return d
}

func (b *Bot) saveNotes(d notesDoc) {
	next := d.NextID
	for _, n := range d.Items {
		if n.ID >= next {
			next = n.ID + 1
		}
	}
	d.NextID = next
	_ = shared.SaveJSON(filepath.Join(b.Dir, "notes.json"), d)
}

// extractTags pulls #hashtags from a note (Python's _TAG_RE:
// # + 1..20 non-space, non-# chars, punctuation stripped,
// at most 5, in order).
func extractTags(text string) []string {
	tags := []string{}
	for _, f := range strings.Fields(text) {
		if !strings.HasPrefix(f, "#") || len(f) < 2 {
			continue
		}
		t := strings.Trim(f[1:], ".,;:!?،؟")
		if t == "" || len([]rune(t)) > 20 {
			continue
		}
		dup := false
		for _, e := range tags {
			if e == t {
				dup = true
				break
			}
		}
		if !dup {
			tags = append(tags, t)
		}
		if len(tags) >= 5 {
			break
		}
	}
	return tags
}

// addNote stores a note and returns its id (Python's add_note).
func (b *Bot) addNote(text string) int {
	d := b.loadNotes()
	nid := 1
	for _, n := range d.Items {
		if n.ID >= nid {
			nid = n.ID + 1
		}
	}
	d.Items = append(d.Items, noteItem{ID: nid, Text: text,
		Created: b.nowUnix(), Tags: extractTags(text)})
	b.saveNotes(d)
	return nid
}

// countNotes returns the number of stored notes (weekly panel).
func (b *Bot) countNotes() int { return len(b.loadNotes().Items) }

// notesPanel renders the 📝 یادداشت‌ها panel (Python's
// notes_text_kb), optionally filtered to one tag. Pinned notes
// sort first, then newest id first; 15 shown.
func (b *Bot) notesPanel(tag string) panels.Panel {
	d := b.loadNotes()
	items := make([]noteItem, 0, len(d.Items))
	for _, n := range d.Items {
		items = append(items, n)
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].Pinned != items[j].Pinned {
			return items[i].Pinned
		}
		return items[i].ID > items[j].ID
	})
	allTags := []string{}
	for _, n := range d.Items {
		for _, t := range n.Tags {
			found := false
			for _, e := range allTags {
				if e == t {
					found = true
					break
				}
			}
			if !found {
				allTags = append(allTags, t)
			}
		}
	}
	sort.Strings(allTags)
	if tag != "" {
		kept := items[:0]
		for _, n := range items {
			for _, t := range n.Tags {
				if t == tag {
					kept = append(kept, n)
					break
				}
			}
		}
		items = kept
	}
	if len(items) == 0 {
		if tag != "" {
			return panels.Panel{Text: fmt.Sprintf("%s<b>📝 یادداشت‌ها — #%s</b>\nیادداشتی با این برچسب نیست.", shared.RLM, shared.Esc(tag)),
				Keyboard: panels.Foot(panels.Keyboard{InlineKeyboard: [][]panels.Button{{{Text: "✕ همهٔ یادداشت‌ها", CallbackData: "nt:list"}}}}, "cat:work:notes")}
		}
		return panels.Panel{Text: shared.RLM + "<b>📝 یادداشت‌ها</b>\nیادداشتی نیست. با " + shared.Code("/note") + " <i>متن</i> بساز.",
			Keyboard: panels.Foot(panels.Keyboard{InlineKeyboard: [][]panels.Button{{{Text: "📖 خواندنی", CallbackData: "nt:reads"}}}}, "cat:work:notes")}
	}
	lines := []string{fmt.Sprintf("%s<b>📝 یادداشت‌ها%s (%d)</b>", shared.RLM,
		func() string {
			if tag != "" {
				return " — #" + shared.Esc(tag)
			}
			return ""
		}(), len(items))}
	kb := [][]panels.Button{}
	if len(allTags) > 0 {
		var row []panels.Button
		for _, t := range allTags[:min(len(allTags), 9)] {
			row = append(row, panels.Button{Text: "🏷 #" + t, CallbackData: "nt:tag:" + t})
			if len(row) == 3 {
				kb = append(kb, row)
				row = nil
			}
		}
		if len(row) > 0 {
			kb = append(kb, row)
		}
		if tag != "" {
			kb = append(kb, []panels.Button{{Text: "✕ همهٔ یادداشت‌ها", CallbackData: "nt:list"}})
		}
	}
	// The «خواندنی» filter (v0.6.26 merge): the read-later list
	// lives inside 📝 یادداشت‌ها now, behind this button.
	kb = append(kb, []panels.Button{{Text: "📖 خواندنی", CallbackData: "nt:reads"}})
	for _, n := range items[:min(len(items), 15)] {
		when := shared.TehranStr(n.Created, "%m/%d %H:%M")
		tagLine := ""
		if len(n.Tags) > 0 {
			tagLine = "  🏷 " + "#" + strings.Join(n.Tags, " #")
		}
		pinMark := ""
		if n.Pinned {
			pinMark = "📌 "
		}
		lines = append(lines, fmt.Sprintf("%s<b>#%d</b> — %s%s\n   🕐 %s",
			pinMark, n.ID, shared.Esc(shared.Truncate(n.Text, 200)), tagLine, shared.Code(when)))
		pinText := fmt.Sprintf("📌 #%d", n.ID)
		if n.Pinned {
			pinText += " ✅"
		}
		kb = append(kb, []panels.Button{
			{Text: pinText, CallbackData: fmt.Sprintf("nt:pin:%d", n.ID)},
			{Text: fmt.Sprintf("🗑 حذف #%d", n.ID), CallbackData: fmt.Sprintf("nt:del:%d", n.ID)},
		})
	}
	kb = append(kb, []panels.Button{{Text: "➕ یادداشت جدید", CallbackData: "nt:new"}})
	return panels.Panel{Text: strings.Join(lines, "\n"), Keyboard: panels.Foot(panels.Keyboard{InlineKeyboard: kb}, "cat:work:notes")}
}

// ---------------------------------------------------------------- read-later queue

// readItem is one reads.json entry (Python's load_reads shape).
type readItem struct {
	ID      int    `json:"id"`
	Text    string `json:"text"`
	Created int64  `json:"created"`
	Done    bool   `json:"done,omitempty"`
}

type readsDoc struct {
	NextID int        `json:"next_id"`
	Items  []readItem `json:"items"`
}

func (b *Bot) loadReads() readsDoc {
	var d readsDoc
	shared.LoadJSON(filepath.Join(b.Dir, "reads.json"), &d)
	if d.Items == nil {
		d.Items = []readItem{}
	}
	return d
}

func (b *Bot) saveReads(d readsDoc) {
	next := d.NextID
	for _, r := range d.Items {
		if r.ID >= next {
			next = r.ID + 1
		}
	}
	d.NextID = next
	_ = shared.SaveJSON(filepath.Join(b.Dir, "reads.json"), d)
}

// addRead stores a read-later item and returns its id.
func (b *Bot) addRead(text string) int {
	d := b.loadReads()
	rid := 1
	for _, r := range d.Items {
		if r.ID >= rid {
			rid = r.ID + 1
		}
	}
	d.Items = append(d.Items, readItem{ID: rid, Text: text, Created: b.nowUnix()})
	b.saveReads(d)
	return rid
}

// countUnreadReads returns the pending read-later count (weekly panel).
func (b *Bot) countUnreadReads() int {
	n := 0
	for _, r := range b.loadReads().Items {
		if !r.Done {
			n++
		}
	}
	return n
}

// readsPanel renders the 📖 صف مطالعه panel (Python's
// reads_text_kb): only undone items, oldest first, 15 shown.
func (b *Bot) readsPanel() panels.Panel {
	d := b.loadReads()
	items := []readItem{}
	for _, r := range d.Items {
		if !r.Done {
			items = append(items, r)
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].ID < items[j].ID })
	if len(items) == 0 {
		return panels.Panel{Text: shared.RLM + "<b>📖 صف مطالعه</b>\nچیزی توی صف نیست. با " + shared.Code("/read") + " لینک یا متن بفرست تا اینجا ذخیره بشه؛ بعد با " + shared.Code("/reads") + " ببین و خلاصه‌ش رو از Muse بخواه.",
			Keyboard: panels.Foot(panels.BackMainKB, "cat:work:notes")}
	}
	lines := []string{fmt.Sprintf("%s<b>📖 صف مطالعه (%d)</b>", shared.RLM, len(items))}
	kb := [][]panels.Button{}
	for _, r := range items[:min(len(items), 15)] {
		when := shared.JalaliStr(r.Created, "%Y/%m/%d")
		lines = append(lines, fmt.Sprintf("<b>#%d</b> — %s\n   🕐 %s (شمسی)",
			r.ID, shared.Esc(shared.Truncate(r.Text, 200)), shared.Code(when)))
		kb = append(kb, []panels.Button{
			{Text: fmt.Sprintf("✅ خوندم #%d", r.ID), CallbackData: fmt.Sprintf("rd:done:%d", r.ID)},
			{Text: "🗑", CallbackData: fmt.Sprintf("rd:del:%d", r.ID)},
		})
	}
	kb = append(kb, []panels.Button{{Text: "🏠 منوی اصلی", CallbackData: "menu"}})
	return panels.Panel{Text: strings.Join(lines, "\n"), Keyboard: panels.Foot(panels.Keyboard{InlineKeyboard: kb}, "cat:work:notes")}
}

// notesReadsPanel renders the read-later list inside 📝 یادداشت‌ها
// (v0.6.26 merge): the «📖 صف مطالعه» submenu button is gone;
// the list lives here behind the «خواندنی» filter. The /reads
// command and rd:list still open the standalone panel.
func (b *Bot) notesReadsPanel() panels.Panel {
	d := b.loadReads()
	items := []readItem{}
	for _, r := range d.Items {
		if !r.Done {
			items = append(items, r)
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].ID < items[j].ID })
	if len(items) == 0 {
		return panels.Panel{Text: shared.RLM + "<b>📝 یادداشت‌ها — 📖 خواندنی</b>\nچیزی توی صف مطالعه نیست. با " + shared.Code("/read") + " لینک یا متن بفرست تا اینجا ذخیره بشه.",
			Keyboard: panels.Foot(panels.Keyboard{InlineKeyboard: [][]panels.Button{{{Text: "✕ همهٔ یادداشت‌ها", CallbackData: "nt:list"}}}}, "cat:work:notes")}
	}
	lines := []string{fmt.Sprintf("%s<b>📝 یادداشت‌ها — 📖 خواندنی (%d)</b>", shared.RLM, len(items))}
	kb := [][]panels.Button{}
	for _, r := range items[:min(len(items), 15)] {
		when := shared.JalaliStr(r.Created, "%Y/%m/%d")
		lines = append(lines, fmt.Sprintf("<b>#%d</b> — %s\n   🕐 %s (شمسی)",
			r.ID, shared.Esc(shared.Truncate(r.Text, 200)), shared.Code(when)))
		kb = append(kb, []panels.Button{
			{Text: fmt.Sprintf("✅ خوندم #%d", r.ID), CallbackData: fmt.Sprintf("rd:done:%d", r.ID)},
			{Text: "🗑", CallbackData: fmt.Sprintf("rd:del:%d", r.ID)},
		})
	}
	kb = append(kb, []panels.Button{{Text: "✕ همهٔ یادداشت‌ها", CallbackData: "nt:list"}})
	return panels.Panel{Text: strings.Join(lines, "\n"), Keyboard: panels.Foot(panels.Keyboard{InlineKeyboard: kb}, "cat:work:notes")}
}

// ---------------------------------------------------------------- received files

// filesSorted lists the files/ dir, newest first (Python's
// _files_sorted: mtime descending).
func (b *Bot) filesSorted() []string {
	ents, err := os.ReadDir(filepath.Join(b.Dir, "files"))
	if err != nil {
		return nil
	}
	type ent struct {
		name string
		mt   time.Time
	}
	xs := []ent{}
	for _, e := range ents {
		if e.IsDir() {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		xs = append(xs, ent{e.Name(), info.ModTime()})
	}
	sort.Slice(xs, func(i, j int) bool { return xs[i].mt.After(xs[j].mt) })
	out := make([]string, len(xs))
	for i, x := range xs {
		out[i] = x.name
	}
	return out
}

// fileByIndex resolves an fl: index to a file name (None when stale).
func (b *Bot) fileByIndex(idx int) string {
	names := b.filesSorted()
	if idx < 0 || idx >= len(names) {
		return ""
	}
	return names[idx]
}

// filesHubPanel renders the merged 📁 فایل‌ها hub (v0.6.18):
// the three old file routes — received files (fl:list), the
// server browser (br:show) and the library (app:library) —
// behind one entry. The three panels themselves are unchanged
// and stay reachable from here (and from /files, /browse and
// /library as deep links).
func (b *Bot) filesHubPanel() panels.Panel {
	names := b.filesSorted()
	libs := b.libraryEntries()
	lines := []string{
		shared.RLM + "<b>📁 فایل‌ها</b>",
		fmt.Sprintf("📥 فایل‌های دریافتی: <b>%d</b>", len(names)),
		fmt.Sprintf("📚 کتابخانه: <b>%d</b> فایل", len(libs)),
		"🗂 مرور فایل‌های سرور: همهٔ ~/workspace",
	}
	kb := [][]panels.Button{
		{{Text: fmt.Sprintf("📥 فایل‌های دریافتی (%d)", len(names)), CallbackData: "fl:list"}},
		{{Text: "🗂 مرور فایل‌های سرور", CallbackData: "br:show"}},
		{{Text: fmt.Sprintf("📚 کتابخانه (%d)", len(libs)), CallbackData: "app:library"}},
	}
	return panels.Panel{
		Text:     strings.Join(lines, "\n"),
		Keyboard: panels.Foot(panels.Keyboard{InlineKeyboard: kb}, "cat:sys:files"),
	}
}

// filesPanel renders the 📁 فایل‌های دریافتی panel (Python's
// files_text_kb): 12 shown, index-based callbacks (a raw
// filename in callback_data breaks on long/multibyte names).
func (b *Bot) filesPanel() panels.Panel {
	names := b.filesSorted()
	if len(names) == 0 {
		return panels.Panel{Text: shared.RLM + "<b>📁 فایل‌ها</b>\nهنوز فایلی نفرستادی. عکس، فایل یا ویس بفرست تا اینجا ذخیره بشه و دوباره قابل دانلود باشه.",
			Keyboard: panels.Foot(panels.BackMainKB, "cat:sys:files")}
	}
	lines := []string{fmt.Sprintf("%s<b>📁 فایل‌های دریافتی (%d)</b>", shared.RLM, len(names))}
	kb := [][]panels.Button{}
	for i, name := range names[:min(len(names), 12)] {
		size := "؟"
		if info, err := os.Stat(filepath.Join(b.Dir, "files", name)); err == nil {
			size = humanSizeLocal(info.Size())
		}
		lines = append(lines, fmt.Sprintf("• %s — %s", shared.Esc(name), shared.Code(size)))
		kb = append(kb, []panels.Button{
			{Text: "📥 " + shared.Truncate(name, 28), CallbackData: fmt.Sprintf("fl:send:%d", i)},
			{Text: "🗑", CallbackData: fmt.Sprintf("fl:del:%d", i)},
		})
	}
	kb = append(kb, []panels.Button{{Text: "🏠 منوی اصلی", CallbackData: "menu"}})
	return panels.Panel{Text: strings.Join(lines, "\n"), Keyboard: panels.Foot(panels.Keyboard{InlineKeyboard: kb}, "cat:sys:files")}
}

// humanSizeLocal renders a byte count like Python's _human_size.
func humanSizeLocal(n int64) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	if n < 1024*1024 {
		return fmt.Sprintf("%d KB", n/1024)
	}
	return fmt.Sprintf("%.1f MB", float64(n)/1048576)
}

// ---------------------------------------------------------------- server file browser

// browseRoot is the sandbox root the browser never leaves
// (Python's BROWSE_ROOT = ~/workspace); tests override it.
func (b *Bot) browseRoot() string {
	if b.browseRootOverride != "" {
		return b.browseRootOverride
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "workspace"
	}
	return filepath.Join(home, "workspace")
}

// browseState is one chat's browser position (browse.json).
type browseState struct {
	Path string `json:"path"`
	Page int    `json:"page"`
}

func (b *Bot) loadBrowseState(chatID int64) browseState {
	var all map[string]browseState
	shared.LoadJSON(filepath.Join(b.Dir, "browse.json"), &all)
	if st, ok := all[strconv.FormatInt(chatID, 10)]; ok {
		return st
	}
	return browseState{}
}

func (b *Bot) saveBrowseState(chatID int64, st browseState) {
	var all map[string]browseState
	shared.LoadJSON(filepath.Join(b.Dir, "browse.json"), &all)
	if all == nil {
		all = map[string]browseState{}
	}
	all[strconv.FormatInt(chatID, 10)] = st
	_ = shared.SaveJSON(filepath.Join(b.Dir, "browse.json"), all)
}

// browseResolve maps a relative path under the root to an
// absolute one, or "" when it escapes (via .. or a symlink).
func (b *Bot) browseResolve(rel string) string {
	root := b.browseRoot()
	p := filepath.Clean(filepath.Join(root, rel))
	if p != root && !strings.HasPrefix(p, root+string(os.PathSeparator)) {
		return ""
	}
	return p
}

// browseEntries lists one directory: dirs first, then files,
// each sorted case-insensitively (Python's browse_entries).
func (b *Bot) browseEntries(rel string) (string, [][2]any) {
	ap := b.browseResolve(rel)
	if ap == "" {
		return "", nil
	}
	ents, err := os.ReadDir(ap)
	if err != nil {
		return "", nil
	}
	names := []string{}
	for _, e := range ents {
		names = append(names, e.Name())
	}
	sort.Slice(names, func(i, j int) bool {
		return strings.ToLower(names[i]) < strings.ToLower(names[j])
	})
	out := [][2]any{}
	for _, n := range names {
		info, err := os.Stat(filepath.Join(ap, n))
		if err != nil {
			continue
		}
		out = append(out, [2]any{n, info.IsDir()})
	}
	// Dirs first, stable within each group.
	sort.SliceStable(out, func(i, j int) bool {
		di, _ := out[i][1].(bool)
		dj, _ := out[j][1].(bool)
		return di && !dj
	})
	return ap, out
}

// browseEntry resolves an absolute entry index in the chat's
// current browse directory to (absolute path, name, isDir) —
// the same order browsePanel renders (dirs first, then files).
func (b *Bot) browseEntry(chatID int64, idx int) (string, string, bool, bool) {
	st := b.loadBrowseState(chatID)
	ap, entries := b.browseEntries(st.Path)
	if idx < 0 || idx >= len(entries) {
		return "", "", false, false
	}
	name, _ := entries[idx][0].(string)
	isDir, _ := entries[idx][1].(bool)
	return filepath.Join(ap, name), name, isDir, true
}

// browsePanel renders the 🗂 مرور فایل‌های سرور panel (Python's
// browse_text_kb): 10 entries per page, absolute indices in the
// callbacks (page-relative indices go stale on re-render).
func (b *Bot) browsePanel(chatID int64) panels.Panel {
	st := b.loadBrowseState(chatID)
	rel := st.Path
	ap, entries := b.browseEntries(rel)
	if ap == "" {
		rel, st = "", browseState{}
		b.saveBrowseState(chatID, st)
		ap, entries = b.browseEntries("")
	}
	const pageSize = 10
	pages := (len(entries) + pageSize - 1) / pageSize
	if pages < 1 {
		pages = 1
	}
	page := st.Page
	if page < 0 {
		page = 0
	}
	if page > pages-1 {
		page = pages - 1
	}
	shown := "workspace"
	if rel != "" {
		shown += "/" + rel
	}
	lines := []string{shared.RLM + "<b>🗂 مرور فایل‌های سرور</b>",
		"📂 " + shared.Code(shown),
		fmt.Sprintf("<i>%d مورد — صفحه %d از %d</i>", len(entries), page+1, pages)}
	kb := [][]panels.Button{}
	for i := page * pageSize; i < len(entries) && i < (page+1)*pageSize; i++ {
		name, _ := entries[i][0].(string)
		isdir, _ := entries[i][1].(bool)
		if isdir {
			lines = append(lines, "📁 "+shared.Esc(name))
			kb = append(kb, []panels.Button{{Text: "📁 " + shared.Truncate(name, 30), CallbackData: fmt.Sprintf("br:d:%d", i)}})
		} else {
			sz := int64(0)
			if info, err := os.Stat(filepath.Join(ap, name)); err == nil {
				sz = info.Size()
			}
			lines = append(lines, fmt.Sprintf("📄 %s — %s", shared.Esc(name), shared.Code(humanSizeLocal(sz))))
			kb = append(kb, []panels.Button{{Text: "📄 " + shared.Truncate(name, 30), CallbackData: fmt.Sprintf("br:f:%d", i)}})
		}
	}
	var nav []panels.Button
	if page > 0 {
		nav = append(nav, panels.Button{Text: "⬅️ قبلی", CallbackData: fmt.Sprintf("br:pg:%d", page-1)})
	}
	if page < pages-1 {
		nav = append(nav, panels.Button{Text: "بعدی ➡️", CallbackData: fmt.Sprintf("br:pg:%d", page+1)})
	}
	if len(nav) > 0 {
		kb = append(kb, nav)
	}
	if rel != "" {
		kb = append(kb, []panels.Button{{Text: "⬆️ پوشه بالا", CallbackData: "br:up"}})
	}
	kb = append(kb, []panels.Button{{Text: "🏠 منوی اصلی", CallbackData: "menu"}})
	return panels.Panel{Text: strings.Join(lines, "\n"), Keyboard: panels.Foot(panels.Keyboard{InlineKeyboard: kb}, "fl:hub")}
}

// ---------------------------------------------------------------- library (bot-local, v7.1)

// libraryRootsOverride, when set (tests), replaces the default
// discovery (~/workspace/your_files + ~/workspace/goals/*/files).
func (b *Bot) libraryEntries() []panels.LibraryEntry {
	roots := b.libraryRootsOverride
	if len(roots) == 0 {
		home, _ := os.UserHomeDir()
		if yf := filepath.Join(home, "workspace", "your_files"); dirExists(yf) {
			roots = append(roots, yf)
		}
		if gd := filepath.Join(home, "workspace", "goals"); dirExists(gd) {
			if gs, err := os.ReadDir(gd); err == nil {
				for _, g := range gs {
					if !g.IsDir() {
						continue
					}
					fd := filepath.Join(gd, g.Name(), "files")
					if dirExists(fd) {
						roots = append(roots, fd)
					}
				}
			}
		}
	}
	ents := []panels.LibraryEntry{}
	for _, root := range roots {
		names, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		sorted := []string{}
		for _, e := range names {
			if !e.IsDir() {
				sorted = append(sorted, e.Name())
			}
		}
		sort.Strings(sorted)
		for _, n := range sorted {
			p := filepath.Join(root, n)
			e := panels.LibraryEntry{Path: p, Size: -1}
			if info, err := os.Stat(p); err == nil {
				e.Size = info.Size()
				e.ModTime = info.ModTime().Unix()
			}
			ents = append(ents, e)
		}
	}
	return ents
}

func dirExists(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}

// libraryPanel renders the 📚 کتابخانه list.
func (b *Bot) libraryPanel() panels.Panel {
	return panels.LibraryPanel(b.libraryEntries())
}

// libraryDetail renders one library file, or false when the index
// is stale (Python's library_detail_text_kb returns None).
func (b *Bot) libraryDetail(n int) (panels.Panel, bool) {
	ents := b.libraryEntries()
	if n < 0 || n >= len(ents) {
		return panels.Panel{}, false
	}
	home, _ := os.UserHomeDir()
	return panels.LibraryDetailPanel(ents[n], n, home)
}

// libraryDelete moves one library file to the bridge trash/
// (Python's lib_delok) and returns the trash path, or "" when the
// index is stale or the move fails.
func (b *Bot) libraryDelete(n int) string {
	ents := b.libraryEntries()
	if n < 0 || n >= len(ents) {
		return ""
	}
	p := ents[n].Path
	if p == "" {
		return ""
	}
	trashDir := filepath.Join(b.Dir, "trash")
	if err := os.MkdirAll(trashDir, 0o755); err != nil {
		return ""
	}
	dest := filepath.Join(trashDir, fmt.Sprintf("%d-%s", b.nowUnix(), filepath.Base(p)))
	if err := os.Rename(p, dest); err != nil {
		return ""
	}
	return dest
}

// ---------------------------------------------------------------- export

// buildExport writes the full export (Python's build_export:
// tasks, reminders, shortcuts, notes, all transcripts) to
// files/export-<stamp>.txt and returns its path.
func (b *Bot) buildExport() (string, error) {
	stamp := time.Unix(b.nowUnix(), 0).UTC().Add(3*time.Hour + 30*time.Minute).Format("20060102-1504")
	path := filepath.Join(b.Dir, "files", "export-"+stamp+".txt")
	var sb strings.Builder
	sb.WriteString("=== Muse export — " + stamp + " (Asia/Tehran) ===\n")
	sb.WriteString("--- tasks ---\n")
	for _, t := range b.Tasks.All() {
		sb.WriteString(fmt.Sprintf("[%s] #%d: %s\n", t.Status, t.ID, t.Text))
	}
	sb.WriteString("\n--- reminders ---\n")
	if items, err := b.Reminders.Load(); err == nil {
		for _, r := range items {
			sb.WriteString(fmt.Sprintf("#%d @ %s: %s\n", r.ID, shared.TehranStr(r.At, "%H:%M"), r.Text))
		}
	}
	sb.WriteString("\n--- shortcuts ---\n")
	for _, s := range b.loadShortcuts().Items {
		sb.WriteString(fmt.Sprintf("%s -> %s\n", s.Name, s.Text))
	}
	sb.WriteString("\n--- notes ---\n")
	for _, n := range b.loadNotes().Items {
		sb.WriteString(fmt.Sprintf("#%d @ %s: %s\n", n.ID, shared.TehranStr(n.Created, "%H:%M"), n.Text))
	}
	sb.WriteString("\n--- transcripts ---\n")
	tpaths := []string{filepath.Join(b.Dir, "transcript.md")}
	if ents, err := os.ReadDir(b.Dir); err == nil {
		var sides []string
		for _, e := range ents {
			if strings.HasPrefix(e.Name(), "transcript-") && strings.HasSuffix(e.Name(), ".md") {
				sides = append(sides, filepath.Join(b.Dir, e.Name()))
			}
		}
		sort.Strings(sides)
		tpaths = append(tpaths, sides...)
	}
	titles := map[string]string{}
	for _, s := range b.loadSessions().Sessions {
		titles[s.ID] = s.Title
	}
	for _, tp := range tpaths {
		sid := "main"
		if base := filepath.Base(tp); base != "transcript.md" {
			sid = strings.TrimSuffix(strings.TrimPrefix(base, "transcript-"), ".md")
		}
		title := titles[sid]
		if title == "" {
			title = sid
		}
		sb.WriteString(fmt.Sprintf("\n### chat: %s\n", title))
		if raw, err := os.ReadFile(tp); err == nil {
			sb.Write(raw)
		} else {
			sb.WriteString("(no transcript)\n")
		}
	}
	if err := os.MkdirAll(filepath.Join(b.Dir, "files"), 0o755); err != nil {
		return "", err
	}
	if err := os.WriteFile(path, []byte(sb.String()), 0o644); err != nil {
		return "", err
	}
	// Prune old full-history exports (Python v7.9.1): one export
	// is ~1.2 MB and every call wrote a new one — keep the 2
	// newest; the newest always holds the full history.
	pruneExports(filepath.Join(b.Dir, "files"))
	return path, nil
}

// pruneExports deletes all but the 2 newest export-*.txt files.
func pruneExports(filesDir string) {
	ents, err := os.ReadDir(filesDir)
	if err != nil {
		return
	}
	type arch struct {
		name string
		mod  time.Time
	}
	var all []arch
	for _, e := range ents {
		if e.IsDir() || !strings.HasPrefix(e.Name(), "export-") ||
			!strings.HasSuffix(e.Name(), ".txt") {
			continue
		}
		if info, err := e.Info(); err == nil {
			all = append(all, arch{e.Name(), info.ModTime()})
		}
	}
	if len(all) <= 2 {
		return
	}
	sort.Slice(all, func(i, j int) bool { return all[i].mod.Before(all[j].mod) })
	for _, a := range all[:len(all)-2] {
		_ = os.Remove(filepath.Join(filesDir, a.name))
	}
}

// ---------------------------------------------------------------- sessions (create)

// createSession adds a side chat and makes it current (Python's
// create_session: id "s<unix>-<4 hex>", title capped at 60).
func (b *Bot) createSession(title string) string {
	title = strings.TrimSpace(title)
	if title == "" {
		title = "چت جدید"
	}
	title = shared.Truncate(title, 60)
	var rnd [2]byte
	_, _ = mrand.Read(rnd[:])
	sid := fmt.Sprintf("s%d-%x", b.nowUnix(), rnd)
	d := b.loadSessions()
	d.Sessions = append(d.Sessions, sessionEntry{ID: sid, Title: title, Created: b.nowUnix()})
	d.Current = sid
	b.saveSessions(d)
	return sid
}

// Package panels implements the Telegram inline-panel layer of the Muse
// Bridge in clean Go: callback routing and text+button panel builders.
//
// Design note (step 3 onward, per سایفر's standing directive, msg
// 570038570): this is NOT a line-by-line port of the Python bridge.
// Only user-facing behavior is preserved — the same callback_data
// strings, the same Persian panel text, the same button layouts —
// while the internals are idiomatic Go. "Parity" here means observable
// behavior: what the user sees and taps, not Python's internal logic.
//
// Two layers, and they must not be confused:
//
//  1. Bot-layer callback_data (handle_callback in the old bot): strings
//     like "tk:done:12", "app:goals", "act:<key>", "cancel:570038422".
//     ParseCallback classifies them and tells the caller how the tap
//     must be answered (silently up front, by the branch itself, or
//     with the stale-panel toast).
//  2. Worker action strings (hook-prompt-v7.1 §F): strings like
//     "goal:12", "goal_done:12", "feed_move:u1", "opt:q1:2". These are
//     never callback_data themselves; the bot registers them in
//     actions.json and hands the user "act:<key>" buttons, and a tap
//     comes back as "[دکمه] <action>". ParseWorkerAction parses them.
//
// A string can be meaningful in one layer and meaningless in the
// other: "goal:3" is a real worker action but an unknown callback_data
// (stale toast), while "lib_file:3" is a live bot callback but a stale
// legacy worker action (reply: LegacyLibraryReply).
//
// This package is pure: no I/O, no Telegram transport, no state files.
// Callers supply the data (tasks, groups, library entries, dash cache)
// and get back a Panel (text + inline keyboard) to send or edit.
package panels

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"musebridge/lang"
)

// RLM is the right-to-left mark the Python bot prefixes to Persian
// panel text so lines stay anchored.
const RLM = "\u200f"

// TehranOffset is Asia/Tehran's fixed UTC offset in seconds
// (the old bot used a fixed offset, not a tz database).
const TehranOffset = 12600

// StaleToast is the answer for an unknown or stale callback tap.
const StaleToast = "این پنل قدیمیه، دوباره بازش کن 👇"

// ExpiredButtonToast is the answer when an act:<key> button's action
// is no longer registered (older than 7 days in the old bot).
const ExpiredButtonToast = "این دکمه منقضی شده."

// LegacyLibraryReply is the exact reply for a stale lib_* worker
// action: the library moved bot-local in v7.1 and old buttons must
// only say this and do nothing else.
const LegacyLibraryReply = "کتابخانه عوض شده؛ /library رو دوباره باز کن."

// PermDecisionReply is the exact reply after a perm_approve/perm_deny
// tap. The tap itself never approves or denies anything; the decision
// is only relayed to the app's own approval card.
const PermDecisionReply = "ثبت شد — تأیید نهایی روی کارت خود اپ انجام می‌شود."

// Button is one inline-keyboard button.
type Button struct {
	Text         string `json:"text"`
	CallbackData string `json:"callback_data"`
}

// Keyboard is a Telegram inline keyboard.
type Keyboard struct {
	InlineKeyboard [][]Button `json:"inline_keyboard"`
}

// Panel is a rendered panel: text plus its keyboard.
type Panel struct {
	Text     string
	Keyboard Keyboard
}

// ---------------------------------------------------------------- text
// helpers

// esc escapes text for Telegram HTML parse mode the way the old bot
// did (html.escape with quote=False): only &, <, > — never quotes.
func esc(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")
	return r.Replace(s)
}

// code wraps text in a <code> span.
func code(s string) string { return "<code>" + esc(s) + "</code>" }

var (
	boldRe = regexp.MustCompile(`(?s)\*\*(.+?)\*\*`)
	codeRe = regexp.MustCompile("`([^`]+)`")
)

// mdLiteToHTML converts the light Markdown workers write (**bold**,
// `code`) to Telegram HTML, mirroring md_lite_to_html: escape first,
// then convert the markers.
func mdLiteToHTML(text string) string {
	t := esc(text)
	t = boldRe.ReplaceAllString(t, "<b>$1</b>")
	t = codeRe.ReplaceAllString(t, "<code>$1</code>")
	return RLM + t
}

// humanSize renders a byte count like the old bot's _human_size.
func humanSize(n int64) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	if n < 1024*1024 {
		return fmt.Sprintf("%d KB", n/1024)
	}
	return fmt.Sprintf("%.1f MB", float64(n)/1048576)
}

// ---------------------------------------------------------------- time

// timeUnix is time.Unix in UTC, the base for Tehran wall time
// (epoch + TehranOffset, then read as UTC fields).
func timeUnix(sec int64) time.Time { return time.Unix(sec, 0).UTC() }

// tehranStr formats an epoch in Tehran wall time. fmt uses strftime
// verbs; %Y %m %d %H %M %S are supported (the only ones the panels use).
func tehranStr(epoch int64, format string) string {
	t := timeUnix(epoch + TehranOffset)
	rep := strings.NewReplacer(
		"%Y", fmt.Sprintf("%04d", t.Year()),
		"%m", fmt.Sprintf("%02d", int(t.Month())),
		"%d", fmt.Sprintf("%02d", t.Day()),
		"%H", fmt.Sprintf("%02d", t.Hour()),
		"%M", fmt.Sprintf("%02d", t.Minute()),
		"%S", fmt.Sprintf("%02d", t.Second()),
	)
	return rep.Replace(format)
}

// gregorianToJalali converts a Gregorian date to Jalali (y, m, d)
// with the 33-year / 12053-day cycle algorithm the old bot used
// (from jalaali-js). Verified against the old bot's own checks:
// 2024-03-20 -> 1403/01/01, 2025-03-21 -> 1404/01/01,
// 2026-03-21 -> 1405/01/01, 2026-11-29 -> 1405/09/08.
func gregorianToJalali(gy, gm, gd int) (jy, jm, jd int) {
	gdm := []int{0, 31, 59, 90, 120, 151, 181, 212, 243, 273, 304, 334}
	if gy > 1600 {
		jy = 979
		gy -= 1600
	} else {
		jy = 0
		gy -= 621
	}
	gy2 := gy
	if gm > 2 {
		gy2 = gy + 1
	}
	days := 365*gy + (gy2+3)/4 - (gy2+99)/100 + (gy2+399)/400 - 80 + gd + gdm[gm-1]
	jy += 33 * (days / 12053)
	days %= 12053
	jy += 4 * (days / 1461)
	days %= 1461
	if days > 365 {
		jy += (days - 1) / 365
		days = (days - 1) % 365
	}
	if days < 186 {
		jm = 1 + days/31
		jd = 1 + days%31
	} else {
		jm = 7 + (days-186)/30
		jd = 1 + (days-186)%30
	}
	return jy, jm, jd
}

// jalaliStr renders an epoch as a Jalali date in Tehran, e.g. 1405/09/08.
func jalaliStr(epoch int64, format string) string {
	t := timeUnix(epoch + TehranOffset)
	jy, jm, jd := gregorianToJalali(t.Year(), int(t.Month()), t.Day())
	rep := strings.NewReplacer(
		"%Y", strconv.Itoa(jy),
		"%m", fmt.Sprintf("%02d", jm),
		"%d", fmt.Sprintf("%02d", jd),
	)
	return rep.Replace(format)
}

// tehranDayStart returns the epoch of the start of the Tehran day
// containing now.
func tehranDayStart(now int64) int64 {
	shifted := now + TehranOffset
	return shifted - shifted%86400 - TehranOffset
}

// ---------------------------------------------------------------- keyboards

// Foot appends the standard panel footer — [⬅️ برگشت] [🏠 منوی اصلی]
// — dropping any pre-existing home-only row first so a panel never
// grows two home buttons.
func Foot(kb Keyboard, back string) Keyboard {
	rows := make([][]Button, 0, len(kb.InlineKeyboard)+1)
	for _, row := range kb.InlineKeyboard {
		if len(row) == 1 && row[0].CallbackData == "menu" {
			continue
		}
		rows = append(rows, append([]Button(nil), row...))
	}
	foot := []Button{}
	if back != "" {
		foot = append(foot, Button{Text: "⬅️ برگشت", CallbackData: back})
	}
	foot = append(foot, Button{Text: "🏠 منوی اصلی", CallbackData: "menu"})
	return Keyboard{InlineKeyboard: append(rows, foot)}
}

// CancelKB is the one-button markup under a "⏳ در حال آماده‌سازی"
// ack: a real cancel for the worker note dropped with that update id.
func CancelKB(updateID int64) Keyboard {
	return Keyboard{InlineKeyboard: [][]Button{
		{{Text: "❌ لغو", CallbackData: fmt.Sprintf("cancel:%d", updateID)}},
	}}
}

// MenuKB is the main menu: 6 categories (v7.1). The Muse-app
// panel lives under "📱 پنل‌های اپ" (v0.6.18 merge, renamed
// v0.6.24).
var MenuKB = Keyboard{InlineKeyboard: [][]Button{
	{{Text: "📋 کارها", CallbackData: "cat:work"},
		{Text: "📱 پنل‌های اپ", CallbackData: "app:menu"}},
	{{Text: "🎮 بازی‌ها", CallbackData: "gm:menu"},
		{Text: "⚙️ سیستم", CallbackData: "cat:sys"}},
	{{Text: "💬 چت‌ها", CallbackData: "cat:chats"},
		{Text: "❓ راهنما", CallbackData: "help"}},
}}

// AppMenuKB is the 📱 پنل‌های اپ hub (the Muse-app panels). The
// 📚 کتابخانه button is gone: the library lives in the merged
// 📁 فایل‌ها hub now (v0.6.18). The ⚙️ تنظیمات اپ button is
// gone too (v0.6.24): app settings live under سیستم ← تنظیمات.
var AppMenuKB = Keyboard{InlineKeyboard: [][]Button{
	{{Text: "🔄 به‌روزرسانی زنده", CallbackData: "app:dashboard"},
		{Text: "🎯 اهداف", CallbackData: "app:goals"}},
	{{Text: "📰 فید", CallbackData: "app:feed"},
		{Text: "🧩 Spaces", CallbackData: "app:spaces"}},
	{{Text: "💡 ایده‌ها", CallbackData: "app:ideas"},
		{Text: "📄 سند جدید", CallbackData: "app:newdoc"}},
	{{Text: "💳 اشتراک", CallbackData: "app:subscription"},
		{Text: "📱 دستگاه‌ها", CallbackData: "app:devices"}},
	{{Text: "🔐 مجوزها", CallbackData: "app:permissions"},
		{Text: "💬 تاپیک‌ها", CallbackData: "app:topics"}},
	{{Text: "🏠 منوی اصلی", CallbackData: "menu"}},
}}

// SysMenuKB is the ⚙️ سیستم و تنظیمات hub (its last row is already
// the standard footer).
var SysMenuKB = Keyboard{InlineKeyboard: [][]Button{
	{{Text: "🔄 تازه‌سازی وضعیت", CallbackData: "sys:show"},
		{Text: "🗄 بک‌آپ بریج", CallbackData: "sys:backup"}},
	{{Text: "📬 صف پیام‌ها", CallbackData: "sys:queue"},
		{Text: "📜 لاگ‌های بریج", CallbackData: "sys:logs"}},
	{{Text: "♻️ ری‌استارت بریج", CallbackData: "sys:restart_bridge"},
		{Text: "🚀 تست سرعت", CallbackData: "sys:speed"}},
	{{Text: "🧹 پاکسازی", CallbackData: "sys:cleanup"}},
	{{Text: "⬅️ برگشت", CallbackData: "cat:sys"},
		{Text: "🏠 منوی اصلی", CallbackData: "menu"}},
}}

// CatWorkKB is the 📋 کارها hub (v0.6.24 split): three
// submenus instead of one long list. The merged reports
// (v0.6.18): only "📅 امروز من" and "📅 نمای هفته" remain.
var CatWorkKB = Keyboard{InlineKeyboard: [][]Button{
	{{Text: "📋 تسک و پروژه", CallbackData: "cat:work:tasks"},
		{Text: "⏰ روزمره", CallbackData: "cat:work:daily"}},
	{{Text: "📝 یادداشت و بایگانی", CallbackData: "cat:work:notes"}},
	{{Text: "🏠 منوی اصلی", CallbackData: "menu"}},
}}

// CatWorkTasksKB is the تسک و پروژه submenu of کارها
// (v0.6.26 merges): «➕ پروژه جدید» is gone — its button is in
// the projects list panel — and «📋 صف کار» is gone too: the
// queue is the top section of the 📋 تسک‌ها list now.
var CatWorkTasksKB = Keyboard{InlineKeyboard: [][]Button{
	{{Text: "📋 تسک‌ها", CallbackData: "tk:list"}},
	{{Text: "🗂 پروژه‌ها", CallbackData: "pj:list"}},
	{{Text: "📅 امروز من", CallbackData: "today"},
		{Text: "📅 نمای هفته", CallbackData: "week"}},
	{{Text: "⚡ میان‌برها", CallbackData: "sc:list"}},
	{{Text: "⬅️ برگشت", CallbackData: "cat:work"},
		{Text: "🏠 منوی اصلی", CallbackData: "menu"}},
}}

// CatWorkDailyKB is the روزمره submenu of کارها.
var CatWorkDailyKB = Keyboard{InlineKeyboard: [][]Button{
	{{Text: "⏰ یادآوری‌ها", CallbackData: "rem:list"}},
	{{Text: "🔁 عادت‌ها", CallbackData: "habits"},
		{Text: "🎯 آمار تمرکز", CallbackData: "focusstats"}},
	{{Text: "⬅️ برگشت", CallbackData: "cat:work"},
		{Text: "🏠 منوی اصلی", CallbackData: "menu"}},
}}

// CatWorkNotesKB is the یادداشت و بایگانی submenu of کارها
// (v0.6.26 merge): «📖 صف مطالعه» is gone — it lives inside
// 📝 یادداشت‌ها now, as the «خواندنی» filter.
var CatWorkNotesKB = Keyboard{InlineKeyboard: [][]Button{
	{{Text: "📝 یادداشت‌ها", CallbackData: "nt:list"}},
	{{Text: "🗂 بایگانی", CallbackData: "ar:list"}},
	{{Text: "⬅️ برگشت", CallbackData: "cat:work"},
		{Text: "🏠 منوی اصلی", CallbackData: "menu"}},
}}

// CatSysKB is the ⚙️ سیستم hub (v0.6.24 split): three
// submenus instead of one long list. Files (v0.6.18 merge):
// one "📁 فایل‌ها" hub instead of the separate browse /
// received-files buttons.
var CatSysKB = Keyboard{InlineKeyboard: [][]Button{
	{{Text: "🩺 سلامت بریج", CallbackData: "cat:sys:health"},
		{Text: "📁 فایل و محتوا", CallbackData: "cat:sys:files"}},
	{{Text: "⚙️ تنظیمات", CallbackData: "cat:sys:settings"}},
	{{Text: "🏠 منوی اصلی", CallbackData: "menu"}},
}}

// CatSysHealthKB is the سلامت بریج submenu of سیستم
// (v0.6.26 merge): داشبورد، وضعیت سیستم و معاینهٔ بریج are one
// panel now — a single «🩺 سلامت بریج» button (sys:health);
// the three commands /status, /health and /doctor still work.
var CatSysHealthKB = Keyboard{InlineKeyboard: [][]Button{
	{{Text: "🩺 سلامت بریج", CallbackData: "sys:health"}},
	{{Text: "⏱ کرون‌ها", CallbackData: "cr:list"},
		{Text: "📬 صف پیام‌ها", CallbackData: "sys:queue"}},
	{{Text: "🗄 بک‌آپ", CallbackData: "sys:backup"}},
	{{Text: "⬅️ برگشت", CallbackData: "cat:sys"},
		{Text: "🏠 منوی اصلی", CallbackData: "menu"}},
}}

// CatSysFilesKB is the فایل و محتوا submenu of سیستم.
var CatSysFilesKB = Keyboard{InlineKeyboard: [][]Button{
	{{Text: "📁 فایل‌ها", CallbackData: "fl:hub"}},
	{{Text: "🔎 جستجو", CallbackData: "srch:ask"},
		{Text: "📤 خروجی کامل", CallbackData: "ex:send"}},
	{{Text: "⬅️ برگشت", CallbackData: "cat:sys"},
		{Text: "🏠 منوی اصلی", CallbackData: "menu"}},
}}

// CatSysSettingsKB is the تنظیمات submenu of سیستم.
var CatSysSettingsKB = Keyboard{InlineKeyboard: [][]Button{
	{{Text: "🔔 تنظیمات اعلان‌ها", CallbackData: "st:show"}},
	{{Text: "⚙️ تنظیمات اپ", CallbackData: "app:settings"}},
	{{Text: "⬅️ برگشت", CallbackData: "cat:sys"},
		{Text: "🏠 منوی اصلی", CallbackData: "menu"}},
}}

// CatChatsKB is the 💬 چت‌ها hub. The /catchup button is gone
// (v0.6.18 merge): the side-chat summary lives in the Week
// panel now.
// CatChatsKB is the 💬 چت‌ها hub (v0.6.26): 👥 گروه‌ها moved
// here from فایل و محتوا, and 💬 تاپیک‌های اپ is gone from
// this menu — it lives in 📱 پنل‌های اپ (app:topics) now.
var CatChatsKB = Keyboard{InlineKeyboard: [][]Button{
	{{Text: "🗂 چت‌ها", CallbackData: "ses:list"},
		{Text: "👥 گروه‌ها", CallbackData: "grp:list"}},
	{{Text: "🗂 سابقه گفت‌وگو", CallbackData: "hi:page:0"}},
	{{Text: "🏠 منوی اصلی", CallbackData: "menu"}},
}}

// BackMainKB is just the home button (panels usually pass it through
// Foot, which drops it and appends the real footer).
var BackMainKB = Keyboard{InlineKeyboard: [][]Button{
	{{Text: "🏠 منوی اصلی", CallbackData: "menu"}},
}}

// PendingKB sits under every bot-side pending prompt: a real cancel.
var PendingKB = Keyboard{InlineKeyboard: [][]Button{
	{{Text: "❌ لغو", CallbackData: "cancel:pending"}},
}}

// DashKBFor is the dashboard's own keyboard in language l:
// refresh + live refresh.
func DashKBFor(l lang.Lang) Keyboard {
	return Foot(Keyboard{InlineKeyboard: [][]Button{
		{{Text: lang.T(l, "dash.refresh"), CallbackData: "dash"},
			{Text: lang.T(l, "dash.live_refresh"), CallbackData: "app:dashboard"}},
	}}, "cat:sys")
}

// DashKB is DashKBFor in Persian (pre-i18n behaviour).
func DashKB() Keyboard { return DashKBFor(lang.FA) }

// ---------------------------------------------------------------- panel tables

// AppPanelByCallback maps the app: callbacks to the worker panel kind
// they open (APP_PANEL_BY_CALLBACK in the old bot).
var AppPanelByCallback = map[string]string{
	"app:goals":        "goals",
	"app:feed":         "feed",
	"app:spaces":       "spaces",
	"app:ideas":        "ideas",
	"app:newdoc":       "newdoc",
	"app:subscription": "subscription",
	"app:devices":      "devices",
	"app:permissions":  "permissions",
	"app:topics":       "topics",
	"app:settings":     "settings",
	"app:dashboard":    "dashboard",
}

// AppPanelTitles is the Persian title of each worker panel kind.
var AppPanelTitles = map[string]string{
	"goals":        "اهداف",
	"feed":         "فید",
	"spaces":       "Spaces",
	"ideas":        "ایده‌ها",
	"library":      "کتابخانه",
	"newdoc":       "سند جدید",
	"subscription": "اشتراک",
	"devices":      "دستگاه‌ها",
	"permissions":  "مجوزها",
	"topics":       "تاپیک‌ها",
	"settings":     "تنظیمات اپ",
	"dashboard":    "داشبورد زنده",
}

// CacheablePanels are the worker panels whose renders are mirrored
// into state.panel_cache and re-open instantly, cache-first.
var CacheablePanels = map[string]bool{
	"goals": true, "feed": true, "spaces": true,
	"ideas": true, "topics": true, "permissions": true,
}

// PanelFooters maps an outbox "panel_footer" value to the category
// its ⬅️ برگشت points to.
var PanelFooters = map[string]string{
	"app": "app:menu", "sys": "cat:sys",
	"work": "cat:work", "chats": "cat:chats",
}

// PanelPendingActions are the worker actions that open a pending
// prompt (the bot sets pending "panel:<action>" and waits for the
// user's text reply, "[پنل‌پاسخ: <action>] ...").
var PanelPendingActions = map[string]bool{
	"newgoal": true, "newspace": true, "newdoc": true, "newtopic": true,
	"feed_search": true, "feed_prompt_edit": true,
	"persona_edit": true, "topic_rename": true,
}

// PanelPendingPrefixes are the same, for actions with an id/slug suffix.
var PanelPendingPrefixes = []string{"goal_rename:", "goal_entry:", "feed_move:"}

// panelPendingPrompts are the exact prompt texts the bot shows for a
// pending panel action.
var panelPendingPrompts = map[string]string{
	"newgoal":          "🎯 هدفت چیه؟ بنویس و بفرست 👇",
	"newspace":         "🧩 Space برای چی بسازی؟ چی توش باشد؟ بنویس و بفرست 👇",
	"newdoc":           "📄 سند چی باشه؟ چی توش بنویسم؟ بنویس و بفرست 👇",
	"newtopic":         "💬 اسم تاپیک جدید چیه؟ بنویس و بفرست 👇",
	"feed_search":      "🔍 چی رو توی فید بگردم؟ بنویس و بفرست 👇",
	"feed_prompt_edit": "⚙️ متن جدید پرامپت فید رو بنویس و بفرست 👇",
	"persona_edit":     "🎭 متن لحن/شخصیت جدید رو بنویس و بفرست 👇",
	"topic_rename":     "✏️ اسم جدید تاپیک رو بنویس و بفرست 👇",
}

// PanelPendingPrompt renders the bot's prompt for a pending panel
// action (kind may carry an id suffix, e.g. "goal_rename:5").
func PanelPendingPrompt(kind string) string {
	text, ok := panelPendingPrompts[kind]
	if !ok {
		switch {
		case strings.HasPrefix(kind, "goal_rename:"):
			text = "✏️ اسم جدید هدف رو بنویس و بفرست 👇"
		case strings.HasPrefix(kind, "goal_entry:"):
			text = "📝 متن پیشرفت هدف رو بنویس و بفرست 👇"
		case strings.HasPrefix(kind, "feed_move:"):
			text = "↕️ شماره ردیف جدید پست رو بنویس و بفرست 👇"
		default:
			text = "✍️ پاسخ رو بنویس و بفرست 👇"
		}
	}
	return RLM + "<b>✍️ پاسخ پنل</b>\n" + text
}

// ---------------------------------------------------------------- callback
// routing (layer 1: bot callback_data)

// Gate says how a callback tap must be answered so the user's client
// never spins forever.
type Gate int

const (
	// GateSilent: an exact or prefix callback — answered silently up
	// front, before the branch runs.
	GateSilent Gate = iota
	// GateDeferred: a deferred callback — the branch answers itself
	// (with the stale toast when the tap is stale).
	GateDeferred
	// GateStale: unknown callback — the router's final else answers
	// with StaleToast.
	GateStale
)

// Callback is a parsed bot callback_data string.
type Callback struct {
	Data string // the raw callback_data
	Kind string // canonical kind, e.g. "tk:done", "menu", "act", "gm:hg"
	ID   string // raw id segment ("" when none)
	// IDInt is the parsed integer id, or -1 when the id is not a
	// plain integer (mirrors the old bot's cb_int).
	IDInt int
	// Verb is the extra segment for multi-part callbacks:
	// priority level (tk:pri), due word (tk:due), trigger value
	// (grp:trig), game cell, etc.
	Verb string
	// VerbInt is Verb parsed as an integer, or -1 (subtask index,
	// milestone id, snooze minutes, game cell).
	VerbInt int
	Gate    Gate
	// Known is false for strings the router does not recognise at all.
	Known bool
}

// ExactCallbacks is the full set of bare callback_data strings the
// old bot answered silently up front (_CB_EXACT), plus "qu:list":
// a Go alias for qu:show carried by old clear-confirm buttons
// (Python had no qu:list branch; its stale "❌ نه" toasted).
var ExactCallbacks = map[string]bool{
	"menu": true, "dash": true, "help": true,
	"cat:work": true, "cat:sys": true, "cat:chats": true,
	"cat:work:tasks": true, "cat:work:daily": true, "cat:work:notes": true,
	"cat:sys:health": true, "cat:sys:files": true, "cat:sys:settings": true,
	"sys:doctor": true, "srch:ask": true,
	"today": true, "weekly": true, "catchup": true,
	"sc:list": true, "sc:new": true,
	"week": true, "review": true, "habits": true, "hb:new": true,
	"digestpreview": true,
	"ar:list":       true, "focusstats": true,
	"app:menu": true, "app:dashboard": true, "app:goals": true,
	"app:feed": true, "app:spaces": true, "app:ideas": true,
	"app:library": true, "app:newdoc": true, "app:subscription": true,
	"app:devices": true, "app:permissions": true, "app:topics": true,
	"app:settings": true,
	"sys:show":     true, "sys:health": true, "sys:queue": true, "sys:backup": true, "sys:logs": true,
	"sys:speed": true, "sys:cleanup": true,
	"sys:restart_bridge": true, "sys:restart_bridgeok": true,
	"sys:backup_cancel": true,
	"pro:mute":          true, "pro:unmute": true,
	"tk:list": true, "tk:new": true, "rem:list": true, "nt:list": true,
	"nt:new": true, "nt:reads": true, "rd:list": true,
	"fl:list": true, "ex:send": true, "hi:file": true,
	"ses:new": true, "ses:list": true,
	"gm:menu": true, "gm:noop": true, "gm:hnew": true, "gm:stats": true,
	"fl:hub":  true,
	"st:show": true, "st:alerts": true, "br:show": true, "br:up": true,
	"qu:show": true, "qu:add": true, "qu:start": true, "qu:pause": true,
	"qu:clear": true, "qu:clearok": true, "qu:list": true,
	"cr:list": true, "cr:new": true, "cr:arch": true,
	"pj:list": true, "pj:new": true,
	"grp:list": true,
	"lang":     true,
}

// PrefixCallbacks are the callback prefixes answered silently up
// front (_CB_PREFIXES). Note gm:quit: is deliberately NOT here: its
// branch answers itself (plain answer when the game exists, stale
// toast when the gid is gone), and a prefix answer would swallow
// the stale toast.
var PrefixCallbacks = []string{
	"tk:done:", "tk:del:", "tk:delok:", "tk:queue:",
	"tk:show:", "tk:pri:", "tk:due:", "tk:pin:", "tk:rep:",
	"tk:proj:", "tk:restore:", "tsub:", "sc:del:",
	"pj:show:", "pj:act:", "pj:ren:", "pj:desc:", "pj:st:",
	"pj:ms:", "pj:msdone:", "pj:msdel:", "pj:note:", "pj:ndel:",
	"pj:ndelok:", "pj:qstart:", "pj:qpause:",
	"pj:up:", "pj:down:", "pj:arch:", "pj:unarch:", "pj:del:",
	"pj:delok:",
	"hb:done:", "hb:del:", "hb:delok:",
	"nt:pin:",
	"rem:snz:", "rem:del:", "rem:delok:",
	"nt:del:", "nt:delok:", "nt:tag:", "rd:done:", "rd:del:",
	"fl:send:", "fl:del:", "fl:delok:", "hi:page:", "help:pg:",
	"ses:switch:", "ses:ren:", "ses:delask:", "ses:delyes:",
	"st:q:", "br:pg:", "br:d:", "br:f:", "qu:up:", "qu:rm:",
	"cr:show:", "cr:toggle:", "cr:del:", "cr:delok:", "cr:run:",
	"cr:rest:", "lib_file:", "lib_send:", "lib_del:",
	"lib_delok:",
	"grp:show:", "grp:trig:", "grp:aud:", "grp:toggle:",
	"grp:del:", "grp:delok:",
	"lang:",
}

// DeferPrefixes are the callback prefixes whose branch answers
// itself (_CB_DEFER).
var DeferPrefixes = []string{
	"gm:hg:", "gm:claude:", "act:",
	"tk:run:", "cancel:", "appfresh:",
}

// cbInt parses an id the way the old bot's cb_int did: a plain
// integer, or -1 for anything else (empty, letters, "pending").
func cbInt(s string) int {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil {
		return -1
	}
	return n
}

// isDigits reports whether s is a non-empty run of ASCII digits.
func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// firstSeg returns the segment of rest before the next ":", or rest.
func firstSeg(rest string) string {
	if i := strings.Index(rest, ":"); i >= 0 {
		return rest[:i]
	}
	return rest
}

// ParseCallback parses one bot callback_data string into its kind,
// id and verb, plus the answer gate. Unknown strings (including
// worker action strings like "goal:3" used as callback_data, and
// invented ones like "gorewrite:step3") come back Known=false with
// GateStale — exactly what the old router's final else did with them.
func ParseCallback(data string) Callback {
	cb := Callback{Data: data, IDInt: -1, VerbInt: -1}

	for _, p := range DeferPrefixes {
		if strings.HasPrefix(data, p) {
			cb.Gate = GateDeferred
			cb.Known = true
			cb.Kind = strings.TrimSuffix(p, ":")
			parseDeferred(data, p, &cb)
			return cb
		}
	}
	if ExactCallbacks[data] {
		cb.Gate = GateSilent
		cb.Known = true
		cb.Kind = data
		return cb
	}
	for _, p := range PrefixCallbacks {
		if strings.HasPrefix(data, p) {
			cb.Gate = GateSilent
			cb.Known = true
			cb.Kind = strings.TrimSuffix(p, ":")
			parsePrefixed(data, p, &cb)
			return cb
		}
	}
	// gm:quit: is deliberately outside the prefix table: the branch
	// answers itself.
	if strings.HasPrefix(data, "gm:quit:") {
		cb.Gate = GateDeferred
		cb.Known = true
		cb.Kind = "gm:quit"
		cb.ID = data[len("gm:quit:"):]
		return cb
	}
	cb.Gate = GateStale
	cb.Kind = "unknown"
	return cb
}

// parseDeferred fills ID/Verb for the _CB_DEFER prefixes.
func parseDeferred(data, prefix string, cb *Callback) {
	rest := data[len(prefix):]
	switch cb.Kind {
	case "tk:run":
		cb.ID = firstSeg(rest)
		cb.IDInt = cbInt(cb.ID)
	case "cancel":
		cb.ID = rest
		cb.IDInt = cbInt(rest)
	case "appfresh", "act", "gm:claude":
		cb.ID = rest
	case "gm:hg":
		parts := strings.SplitN(rest, ":", 2)
		cb.ID = parts[0]
		cb.IDInt = cbInt(parts[0])
		if len(parts) > 1 {
			cb.Verb = parts[1]
		}
	}
}

// parsePrefixed fills ID/Verb for the _CB_PREFIXES prefixes.
func parsePrefixed(data, prefix string, cb *Callback) {
	rest := data[len(prefix):]
	parts := strings.Split(rest, ":")
	switch cb.Kind {
	// Single integer id.
	case "tk:done", "tk:del", "tk:delok", "tk:queue", "tk:show",
		"tk:pin", "tk:restore", "sc:del",
		"pj:show", "pj:act", "pj:ren", "pj:desc", "pj:ms", "pj:note",
		"pj:qstart", "pj:qpause", "pj:up", "pj:down",
		"pj:arch", "pj:unarch", "pj:del", "pj:delok",
		"hb:done", "hb:del", "hb:delok",
		"nt:pin", "nt:del", "nt:delok",
		"rem:del", "rem:delok", "rd:done", "rd:del",
		"hi:page", "help:pg", "br:pg", "br:d", "br:f", "qu:up", "qu:rm",
		"cr:show", "cr:toggle", "cr:del", "cr:delok", "cr:run", "cr:rest",
		"grp:show", "grp:toggle", "grp:del", "grp:delok":
		cb.ID = parts[0]
		cb.IDInt = cbInt(parts[0])
	// A language code ("fa" | "en").
	case "lang":
		cb.ID = parts[0]
	// Integer id plus a word verb.
	case "tk:pri", "tk:due", "tk:rep", "pj:st":
		cb.ID = parts[0]
		cb.IDInt = cbInt(parts[0])
		if len(parts) > 1 {
			cb.Verb = parts[1]
		}
	// Two integer ids (project + milestone/note).
	case "pj:msdone", "pj:msdel", "pj:ndel", "pj:ndelok":
		cb.ID = parts[0]
		cb.IDInt = cbInt(parts[0])
		if len(parts) > 1 {
			cb.Verb = parts[1]
			cb.VerbInt = cbInt(parts[1])
		}
	// Task id + subtask index.
	case "tsub":
		cb.ID = parts[0]
		cb.IDInt = cbInt(parts[0])
		if len(parts) > 1 {
			cb.Verb = parts[1]
			cb.VerbInt = cbInt(parts[1])
		}
	// Snooze key + minutes; non-numeric minutes default to 10.
	case "rem:snz":
		cb.ID = parts[0]
		if len(parts) > 1 {
			cb.Verb = parts[1]
			if isDigits(parts[1]) {
				cb.VerbInt, _ = strconv.Atoi(parts[1])
			} else {
				cb.VerbInt = 10
			}
		} else {
			cb.VerbInt = 10
		}
	// Free-form remainder: tag, project name, session id, quiet key,
	// file index.
	case "nt:tag", "tk:proj", "ses:switch", "ses:ren", "ses:delask",
		"ses:delyes", "st:q", "fl:send", "fl:del", "fl:delok":
		cb.ID = rest
	// Library index.
	case "lib_file", "lib_send", "lib_del", "lib_delok":
		cb.ID = parts[0]
		cb.IDInt = cbInt(parts[0])
	// Group id + value.
	case "grp:trig", "grp:aud":
		cb.ID = parts[0]
		cb.IDInt = cbInt(parts[0])
		if len(parts) > 1 {
			cb.Verb = parts[1]
		}
	}
}

// ---------------------------------------------------------------- worker
// actions (layer 2: "[دکمه] <action>" strings, hook-prompt §F)

// WorkerAction is a parsed worker action string.
type WorkerAction struct {
	Action string // the raw action string
	Kind   string // e.g. "goal", "goal_done", "feed_move", "opt"
	ID     string // id / slug / approval id
	Verb   string // extra segment (opt index)
	// Panel is the worker panel kind this action belongs to
	// ("goals", "feed", "spaces", "ideas", "topics",
	// "permissions", "devices", "subscription", "settings", "").
	Panel string
	// Pending is true when tapping this action opens a pending
	// prompt ("panel:<action>") instead of acting at once.
	Pending bool
	// LegacyLibrary is true for a stale lib_* action: the only
	// correct reply is LegacyLibraryReply, nothing else.
	LegacyLibrary bool
	// Reply is the exact Telegram reply for actions that have a
	// fixed one (legacy library, permission decisions), else "".
	Reply string
	// Known is false for action strings no panel defines
	// (e.g. "gorewrite:step3" — it exists nowhere in the old
	// bot or the hook prompt).
	Known bool
}

// ParseWorkerAction parses a worker action string (the "action" of a
// panel button, delivered back as "[دکمه] <action>").
func ParseWorkerAction(s string) WorkerAction {
	a := WorkerAction{Action: s, Known: true}
	// Stale library actions: the library moved bot-local in v7.1.
	if strings.HasPrefix(s, "lib_") {
		a.LegacyLibrary = true
		a.Reply = LegacyLibraryReply
		a.Kind = strings.SplitN(s, ":", 2)[0]
		if i := strings.Index(s, ":"); i >= 0 {
			a.ID = s[i+1:]
		}
		return a
	}
	if idx := strings.Index(s, ":"); idx >= 0 {
		a.Kind, a.ID = s[:idx], s[idx+1:]
	} else {
		a.Kind, a.ID = s, ""
	}
	// opt:<id>:<index> carries a second segment.
	if a.Kind == "opt" {
		if i := strings.Index(a.ID, ":"); i >= 0 {
			a.Verb, a.ID = a.ID[i+1:], a.ID[:i]
		}
	}
	switch a.Kind {
	case "goal", "goal_done", "goal_reopen", "goal_rename",
		"goal_entry", "goal_del", "goal_delok":
		a.Panel = "goals"
	case "feed", "feed_del", "feed_delok", "feed_move",
		"feed_prompt", "feed_prompt_edit", "feed_regen", "feed_search":
		a.Panel = "feed"
	case "space", "space_share", "space_shareok", "space_del", "space_delok":
		a.Panel = "spaces"
	case "idea", "idea_run", "idea_dismiss":
		a.Panel = "ideas"
	case "opt":
		// Options are not a panel; they resolve a pending_options entry.
	case "followup":
		// ✏️ اضافه کردن جمله (v0.6.14): not a panel either; the
		// tap arms the next plain-text message as a follow-up to
		// the tapped reply. Known here so handleCallback drops
		// the tap as an inbox record instead of toasting it stale.
	case "proactive_mute":
		// 🔇 خاموش‌کردن پیشنهادهای فعالانه (v0.6.27): handled
		// inline by the engine, not a panel. Known here so the
		// tap is not toasted stale (v0.6.28: the button under
		// the v0.6.27 announcement was dead on arrival — the
		// engine handler existed but the gate rejected it).
	case "perm_approve", "perm_deny":
		a.Panel = "permissions"
		a.Reply = PermDecisionReply
	case "device":
		a.Panel = "devices"
	case "sub_plans":
		a.Panel = "subscription"
	case "persona", "memory", "notify", "wallet", "feedgoal":
		a.Panel = "settings"
	case "topic", "topic_rename", "topic_archive", "topic_del", "topic_delok":
		a.Panel = "topics"
	case "relay_main":
		a.Panel = "topics"
	case "newgoal", "newspace", "newdoc", "newtopic":
		// Creation prompts; the panel is implied by the action.
	default:
		a.Known = false
		a.Kind = "unknown"
		return a
	}
	a.Pending = PanelPendingActions[s] || hasPendingPrefix(s)
	return a
}

// hasPendingPrefix reports whether s starts with one of the pending
// action prefixes (goal_rename:, goal_entry:, feed_move:).
func hasPendingPrefix(s string) bool {
	for _, p := range PanelPendingPrefixes {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}

// CachePanelRender renders a cached worker panel (state.panel_cache
// entry) the way the old bot's _panel_cache_get did: Markdown-lite
// or raw HTML text, the worker buttons, a "🔄 تازه‌سازی" row, the
// "از حافظه" note, and the standard app footer. It returns false
// when there is no usable cache (unknown kind, empty text).
func CachePanelRender(kind, text string, buttons [][]Button, ts int64) (Panel, bool) {
	if !CacheablePanels[kind] || text == "" {
		return Panel{}, false
	}
	var body string
	switch {
	case strings.Contains(text, "**") || strings.Contains(text, "`"):
		body = mdLiteToHTML(text)
	case strings.Contains(text, "<b>") || strings.Contains(text, "<i>") ||
		strings.Contains(text, "<code>"):
		body = text
	default:
		body = RLM + esc(text)
	}
	rows := make([][]Button, 0, len(buttons)+1)
	for _, row := range buttons {
		rows = append(rows, append([]Button(nil), row...))
	}
	rows = append(rows, []Button{{Text: "🔄 تازه‌سازی",
		CallbackData: "appfresh:" + kind}})
	when := "؟"
	if ts != 0 {
		when = tehranStr(ts, "%H:%M")
	}
	body += "\n\n<i>🕐 از حافظه (" + code(when) +
		") — برای دادهٔ تازه «🔄 تازه‌سازی» رو بزن.</i>"
	return Panel{Text: body, Keyboard: Foot(Keyboard{InlineKeyboard: rows}, "app:menu")}, true
}

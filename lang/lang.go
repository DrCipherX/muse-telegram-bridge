// Package lang is the i18n layer of the Go bridge (v0.6.39).
//
// Every user-facing string the bridge sends lives here as a
// FA/EN pair, keyed by a stable id. T falls back to Persian for
// keys not yet migrated (the rest of the tree still carries its
// Persian literals; docs/I18N-COVERAGE.md lists what is left),
// so a missing English entry can never produce an empty or
// key-named reply — it just stays Persian until migrated.
//
// Language is stored in state.json under "lang" ("fa" | "en").
// An install that has no lang field keeps Persian (the current
// owner's install); a fresh install via install.sh writes
// "en", so new users start in English.
package lang

// Lang is a UI language code.
type Lang string

const (
	// FA is Persian, the default for installs without a lang field.
	FA Lang = "fa"
	// EN is English, the default for fresh installs.
	EN Lang = "en"
)

// Default is the language for an install with no stored choice.
const Default = FA

// FreshInstall is the language a fresh install starts in.
const FreshInstall = EN

// Normalize maps free-form input ("en", "English", "fa", …) to a
// known language; anything unrecognised is Persian.
func Normalize(s string) Lang {
	switch s {
	case "en", "EN", "En", "english", "English", "ENGLISH":
		return EN
	default:
		return FA
	}
}

// Valid reports whether s is a supported language code.
func Valid(s string) bool { return s == string(FA) || s == string(EN) }

// pair is one string in both languages: [0] Persian, [1] English.
type pair struct{ fa, en string }

// table holds the migrated strings. Keys are stable ids grouped
// by surface; add new keys here, never inline a user-facing
// literal in a handler.
var table = map[string]pair{
	// ---- common replies ----
	"common.unknown_command": {
		"این دستور رو نمی‌شناسم 🤔\nلیست دستورها با /help",
		"I don't know that command 🤔\nSee the command list with /help",
	},
	"common.online": {"آنلاینم ✅", "I'm online ✅"},
	"common.cancelled": {
		"لغو شد ✅",
		"Cancelled ✅",
	},
	"common.nothing_to_cancel": {
		"چیزی برای لغو نیست.",
		"Nothing to cancel.",
	},
	"common.done": {"انجام شد ✅", "Done ✅"},
	"common.error": {
		"خطایی پیش اومد؛ دوباره امتحان کن.",
		"Something went wrong; please try again.",
	},
	"common.back":    {"⬅️ برگشت", "⬅️ Back"},
	"common.home":    {"🏠 منوی اصلی", "🏠 Main menu"},
	"common.cancel":  {"❌ لغو", "❌ Cancel"},
	"common.yes":     {"✅ بله", "✅ Yes"},
	"common.no":      {"❌ نه", "❌ No"},
	"common.next":    {"بعدی ➡️", "Next ➡️"},
	"common.prev":    {"⬅️ قبلی", "⬅️ Previous"},
	"common.refresh": {"🔄 تازه‌سازی", "🔄 Refresh"},
	"common.write_text": {
		"متن رو بنویس و بفرست 👇",
		"Write the text and send it 👇",
	},
	"common.choose_one": {
		"یک گزینه رو انتخاب کن.",
		"Pick one option.",
	},
	"common.openbot_gone": {
		"OpenBot دیگه روی این سرور نیست — ۲۰۲۶-۱۱-۲۹ به دستور خودت حذف شد (رم سرور کم بود). بک‌آپش نگه داشته شده (~/workspace/openbot-install/backup/) و اگر روزی سرور بزرگ‌تری گرفتی برمی‌گرده؛ فعلاً همهٔ کارها از همین‌جا با خود Muse انجام می‌شه.",
		"OpenBot is no longer on this server — it was removed on 2026-11-29 at your request (the server is low on RAM). Its backup is kept (~/workspace/openbot-install/backup/) and it can come back if you ever move to a bigger server; for now everything runs here with Muse itself.",
	},

	// ---- language ----
	"lang.pick": {
		"🌐 زبان بریج رو انتخاب کن:",
		"🌐 Choose the bridge language:",
	},
	"lang.fa": {"🇮🇷 فارسی", "🇮🇷 Persian (فارسی)"},
	"lang.en": {"🇬🇧 انگلیسی (English)", "🇬🇧 English"},
	"lang.set_fa": {
		"زبان بریج شد فارسی 🇮🇷\nاز این به بعد جواب‌ها فارسی میاد.\nدکمه‌های کیپد پایین صفحه هم فارسی شدن.",
		"Bridge language set to Persian 🇮🇷\nReplies will now be in Persian.\nThe keypad buttons switched to Persian too.",
	},
	"lang.set_en": {
		"زبان بریج شد انگلیسی 🇬🇧\nاز این به بعد جواب‌ها انگلیسی میاد.\nدکمه‌های کیپد پایین صفحه هم انگلیسی شدن.",
		"Bridge language set to English 🇬🇧\nFrom now on, replies come in English.\nThe keypad buttons switched to English too.",
	},
	"lang.current_fa": {
		"زبان فعلی: فارسی 🇮🇷",
		"Current language: Persian 🇮🇷",
	},
	"lang.current_en": {
		"زبان فعلی: انگلیسی 🇬🇧",
		"Current language: English 🇬🇧",
	},

	// ---- persistent reply keyboard (keypad) ----
	// The 4-button keypad the phone keeps showing (Python's
	// MAIN_KB, v7.1): unlike inline menus it only changes when
	// the bot SENDS it, so a language switch must re-send it
	// (v0.6.40) or the phone keeps the old language's labels.
	"kb.menu":   {"🏠 منو", "🏠 Menu"},
	"kb.status": {"📊 وضعیت", "📊 Status"},
	"kb.tasks":  {"📋 کارها", "📋 Tasks"},
	"kb.cancel": {"❌ لغو", "❌ Cancel"},

	// ---- main menu ----
	"menu.title": {"🎛 منوی کنترل Muse", "🎛 Muse control menu"},
	"menu.subtitle": {
		"یک دسته رو بزن تا زیرمنوهاش باز بشه.",
		"Tap a category to open its submenu.",
	},
	"menu.work":  {"📋 کارها", "📋 Tasks"},
	"menu.app":   {"📱 پنل‌های اپ", "📱 App panels"},
	"menu.games": {"🎮 بازی‌ها", "🎮 Games"},
	"menu.sys":   {"⚙️ سیستم", "⚙️ System"},
	"menu.chats": {"💬 چت‌ها", "💬 Chats"},
	"menu.help":  {"❓ راهنما", "❓ Help"},
	"menu.lang":  {"🌐 زبان / Language", "🌐 Language / زبان"},

	// ---- app panel menu ----
	"app.title": {
		"📱 پنل‌های اپ",
		"📱 App panels",
	},
	"app.subtitle": {
		"پنل‌های زندهٔ اپ Muse — دادهٔ تازه از اپ میاد.",
		"Live Muse app panels — fresh data comes from the app.",
	},
	"app.live":         {"🔄 به‌روزرسانی زنده", "🔄 Live update"},
	"app.goals":        {"🎯 اهداف", "🎯 Goals"},
	"app.feed":         {"📰 فید", "📰 Feed"},
	"app.spaces":       {"🧩 Spaces", "🧩 Spaces"},
	"app.ideas":        {"💡 ایده‌ها", "💡 Ideas"},
	"app.newdoc":       {"📄 سند جدید", "📄 New document"},
	"app.subscription": {"💳 اشتراک", "💳 Subscription"},
	"app.devices":      {"📱 دستگاه‌ها", "📱 Devices"},
	"app.permissions":  {"🔐 مجوزها", "🔐 Permissions"},
	"app.topics":       {"💬 تاپیک‌ها", "💬 Topics"},

	// ---- work category ----
	"work.title": {"📋 کارها", "📋 Tasks"},
	"work.subtitle": {
		"تسک و پروژه، روزمره، یادداشت و بایگانی — یک بخش رو انتخاب کن.",
		"Tasks and projects, daily life, notes and archive — pick a section.",
	},
	"work.tasks": {"📋 تسک و پروژه", "📋 Tasks & projects"},
	"work.tasks_sub": {
		"تسک‌ها، پروژه‌ها، امروز و هفته و میان‌برها اینجاست.",
		"Tasks, projects, today, the week and shortcuts are here.",
	},
	"work.daily_sub": {
		"یادآوری، عادت و آمار تمرکز.",
		"Reminders, habits and focus stats.",
	},
	"work.notes_sub": {
		"یادداشت‌ها و بایگانی تسک‌های انجام‌شده.",
		"Notes and the archive of finished tasks.",
	},
	"work.daily":      {"⏰ روزمره", "⏰ Daily"},
	"work.notes":      {"📝 یادداشت و بایگانی", "📝 Notes & archive"},
	"work.tasklist":   {"📋 تسک‌ها", "📋 Tasks"},
	"work.projects":   {"🗂 پروژه‌ها", "🗂 Projects"},
	"work.today":      {"📅 امروز من", "📅 My today"},
	"work.week":       {"📅 نمای هفته", "📅 Week view"},
	"work.shortcuts":  {"⚡ میان‌برها", "⚡ Shortcuts"},
	"work.reminders":  {"⏰ یادآوری‌ها", "⏰ Reminders"},
	"work.habits":     {"🔁 عادت‌ها", "🔁 Habits"},
	"work.focusstats": {"🎯 آمار تمرکز", "🎯 Focus stats"},
	"work.notes_list": {"📝 یادداشت‌ها", "📝 Notes"},
	"work.archive":    {"🗂 بایگانی", "🗂 Archive"},

	// ---- system category ----
	"sys.title": {"⚙️ سیستم", "⚙️ System"},
	"sys.subtitle": {
		"سلامت بریج، فایل و محتوا، تنظیمات.",
		"Bridge health, files and content, settings.",
	},
	"sys.health": {"🩺 سلامت بریج", "🩺 Bridge health"},
	"sys.health_sub": {
		"وضعیت زندهٔ بریج، کرون‌ها، صف پیام‌ها و بک‌آپ.",
		"Live bridge status, crons, message queue and backup.",
	},
	"sys.files_sub": {
		"فایل‌ها، جستجو و خروجی کامل.",
		"Files, search and full export.",
	},
	"sys.settings_sub": {
		"اعلان‌ها و تنظیمات اپ.",
		"Notifications and app settings.",
	},
	"sys.files":       {"📁 فایل و محتوا", "📁 Files & content"},
	"sys.settings":    {"⚙️ تنظیمات", "⚙️ Settings"},
	"sys.crons":       {"⏱ کرون‌ها", "⏱ Crons"},
	"sys.queue":       {"📬 صف پیام‌ها", "📬 Message queue"},
	"sys.backup":      {"🗄 بک‌آپ", "🗄 Backup"},
	"sys.files_list":  {"📁 فایل‌ها", "📁 Files"},
	"sys.search":      {"🔎 جستجو", "🔎 Search"},
	"sys.export":      {"📤 خروجی کامل", "📤 Full export"},
	"sys.notif":       {"🔔 تنظیمات اعلان‌ها", "🔔 Notification settings"},
	"sys.appsettings": {"⚙️ تنظیمات اپ", "⚙️ App settings"},

	// ---- chats category ----
	"chats.title": {"💬 چت‌ها", "💬 Chats"},
	"chats.subtitle": {
		"چت‌های جدا، گروه‌ها و سابقهٔ گفت‌وگو.",
		"Separate chats, groups and conversation history.",
	},
	"chats.list":    {"🗂 چت‌ها", "🗂 Chats"},
	"chats.groups":  {"👥 گروه‌ها", "👥 Groups"},
	"chats.history": {"🗂 سابقه گفت‌وگو", "🗂 Conversation history"},

	// ---- dashboard / status ----
	"dash.title":        {"📊 داشبورد", "📊 Dashboard"},
	"dash.bridge":       {"پل تلگرام", "Telegram bridge"},
	"dash.relay":        {"📍 الان توی", "📍 Currently in"},
	"dash.freemem":      {"🧠 حافظه آزاد", "🧠 Free memory"},
	"dash.open_tasks":   {"📋 تسک‌های باز", "📋 Open tasks"},
	"dash.notes":        {"📝 یادداشت‌ها", "📝 Notes"},
	"dash.reminders":    {"⏰ یادآوری‌ها", "⏰ Reminders"},
	"dash.crons":        {"⏱ کرون‌های فعال", "⏱ Active crons"},
	"dash.goals_active": {"🎯 اهداف فعال", "🎯 Active goals"},
	"dash.feed_latest":  {"📰 تازه‌ترین فید", "📰 Latest feed"},
	"dash.spaces":       {"🧩 Spaces", "🧩 Spaces"},
	"dash.last_backup":  {"🗄 آخرین بک‌آپ بریج", "🗄 Last bridge backup"},
	"dash.no_backup":    {"هنوز گرفته نشده", "Not taken yet"},
	"dash.main_chat":    {"چت اصلی", "Main chat"},
	"dash.refresh":      {"🔄 تازه‌سازی", "🔄 Refresh"},
	"dash.live_refresh": {"🔄 به‌روزرسانی زنده", "🔄 Live update"},

	// ---- tasks / queue ----
	"tasks.new_prompt": {"متن تسک رو بنویس:", "Write the task text:"},
	"tasks.saved":      {"تسک ساخته شد.", "Task created."},
	"tasks.done":       {"تسک انجام شد ✅", "Task done ✅"},
	"tasks.empty": {
		"تسکی نیست.",
		"No tasks.",
	},
	"queue.title": {"📋 صف کار", "📋 Work queue"},
	"queue.off": {
		"صف کار خاموش است.",
		"Work queue is off.",
	},
	"queue.on": {
		"صف کار روشن است.",
		"Work queue is on.",
	},

	// ---- games menu ----
	"games.title": {"🎮 بازی‌ها", "🎮 Games"},
	"games.subtitle": {
		"بازی با Muse و حدس کلمه — یک بازی رو انتخاب کن.",
		"Games with Muse and word guessing — pick a game.",
	},
	"games.muse_games": {
		"بازی با Muse",
		"Games with Muse",
	},
	"games.quiz":   {"🎓 کوئیز", "🎓 Quiz"},
	"games.twenty": {"❓ بیست سؤالی", "❓ Twenty questions"},
	"games.story":  {"📖 داستان تعاملی", "📖 Interactive story"},
	"games.chain":  {"🔤 زنجیره کلمات", "🔤 Word chain"},
	"games.end":    {"🏁 پایان بازی", "🏁 End game"},
	"games.stats":  {"📊 آمار بازی‌ها", "📊 Game stats"},

	"games.auto": {
		"بازی خودکار (منطق ربات) 👇",
		"Automatic games (bot logic) 👇",
	},
	"games.with_muse": {
		"اینا رو خودِ Muse نوبتی باهات بازی می‌کنه و باهاش رقابت می‌کنی 👇",
		"Muse takes turns playing these with you — and you compete with it 👇",
	},
	"games.mid_note": {
		"وسط بازی با Muse، نوشتن «پایان بازی» یا <code>/endgame</code> بازی رو تموم می‌کنه؛ بازی حدس کلمه هم دکمهٔ «❌ پایان بازی» داره.",
		"Mid-game with Muse, writing «end game» or <code>/endgame</code> ends the game; the word-guessing game has its own «❌ End game» button.",
	},
	"games.word_guess": {"🔤 حدس کلمه", "🔤 Guess the word"},
	"games.quiz_muse":  {"🎓 کوئیز با Muse", "🎓 Quiz with Muse"},
	"games.number":     {"🔢 حدس عدد", "🔢 Guess the number"},
	"games.riddle":     {"🧩 چیستان", "🧩 Riddle"},
	"games.math":       {"➕ ریاضی سریع", "➕ Quick maths"},
	"games.menu_games": {"🎮 منوی بازی‌ها", "🎮 Games menu"},

	// ---- proactive ----
	"proactive.title": {"💡 پیشنهاد فعالانه", "💡 Proactive suggestions"},
	"proactive.on":    {"روشن است ✅", "On ✅"},
	"proactive.off":   {"خاموش است ⏸", "Off ⏸"},
	"pro.mute":        {"🔇 خاموش کردن پیشنهادها", "🔇 Mute suggestions"},
	"pro.unmute":      {"🔊 روشن کردن پیشنهادها", "🔊 Unmute suggestions"},

	// ---- tasks panel ----
	"tasks.title":           {"📋 تسک‌ها", "📋 Tasks"},
	"tasks.new_task":        {"➕ تسک جدید", "➕ New task"},
	"tasks.priority_high":   {"بالا", "High"},
	"tasks.priority_normal": {"معمولی", "Normal"},
	"tasks.priority_low":    {"کم", "Low"},
	"tasks.open":            {"📋 تسک‌های باز (%d)", "📋 Open tasks (%d)"},
	"tasks.open_project":    {"📋 تسک‌های باز — 🗂 %s (%d)", "📋 Open tasks — 🗂 %s (%d)"},
	"tasks.empty_hint": {
		"تسکی نیست. با <code>/newtask</code> بساز.",
		"No tasks yet. Create one with <code>/newtask</code>.",
	},
	"tasks.queue": {
		"📋 صف کار: %s — %d در حال اجرا · %d در صف",
		"📋 Work queue: %s — %d running · %d queued",
	},
	"tasks.queue_empty": {
		"📋 صف کار: %s — خالیه",
		"📋 Work queue: %s — empty",
	},
	"tasks.queue_on":  {"▶️ فعال", "▶️ On"},
	"tasks.queue_off": {"⏸ متوقف", "⏸ Paused"},
	"tasks.queue_more": {
		"<i>…و %d کار دیگه توی صف</i>",
		"<i>…and %d more in the queue</i>",
	},
	"tasks.shown_note": {
		"<i>(۲۰ تای اول نشون داده می‌شه؛ %d تای دیگه هم هست)</i>",
		"<i>(showing the first 20; %d more)</i>",
	},
	"tasks.queued_mark":    {" 📋 توی صف", " 📋 queued"},
	"tasks.running_mark":   {" 🏃 در حال اجرا", " 🏃 running"},
	"tasks.done_recent":    {"✔️ انجام‌شده‌های اخیر", "✔️ Recently done"},
	"tasks.run":            {"▶️ اجرای #%d", "▶️ Run #%d"},
	"tasks.queue_add":      {"➕ صف #%d", "➕ Queue #%d"},
	"tasks.queue_show":     {"📋 صف #%d", "📋 Queue #%d"},
	"tasks.done_btn":       {"✅ اتمام #%d", "✅ Done #%d"},
	"tasks.del_btn":        {"🗑 #%d", "🗑 #%d"},
	"tasks.settings_btn":   {"⚙️ #%d", "⚙️ #%d"},
	"tasks.all_projects":   {"🗂 همه", "🗂 All"},
	"tasks.overdue":        {" 📅 ⏰ موعد گذشته", " 📅 ⏰ overdue"},
	"tasks.due_today":      {" 📅 امروز", " 📅 today"},
	"tasks.due_tomorrow":   {" 📅 فردا", " 📅 tomorrow"},
	"tasks.repeat_daily":   {"روزانه", "daily"},
	"tasks.repeat_weekly":  {"هفتگی", "weekly"},
	"tasks.repeat_monthly": {"ماهانه", "monthly"},

	// ---- today / week panels ----
	"today.title":      {"📅 امروز من", "📅 My today"},
	"today.open_tasks": {"📋 تسک‌های باز: %d", "📋 Open tasks: %d"},
	"today.overdue_n":  {"⏰ %d موعد گذشته", "⏰ %d overdue"},
	"today.more_tasks": {
		"<i>…و %d تسک دیگه</i>",
		"<i>…and %d more tasks</i>",
	},
	"today.done_today": {
		"✔️ امروز تموم شد: <b>%d</b> تسک",
		"✔️ Done today: <b>%d</b> tasks",
	},
	"today.overdue_head": {
		"⏰ موعد گذشته (%d) — اول اینا رو جمع کن:",
		"⏰ Overdue (%d) — clear these first:",
	},
	"today.reminders": {"⏰ یادآوری‌های امروز: %d", "⏰ Today's reminders: %d"},
	"today.crons":     {"⏱ کرون‌های امروز: %d", "⏱ Today's crons: %d"},
	"today.tomorrow":  {"🌅 برنامهٔ فردا", "🌅 Tomorrow's plan"},
	"today.tomorrow_empty": {
		"<i>فردا چیزی برنامه‌ریزی نشده.</i>",
		"<i>Nothing planned for tomorrow.</i>",
	},
	"today.reads_notes": {
		"📖 صف مطالعه: <b>%d</b> · 📝 یادداشت‌ها: <b>%d</b>",
		"📖 Reading queue: <b>%d</b> · 📝 Notes: <b>%d</b>",
	},
	"today.crons_btn":  {"⏱ کرون‌ها", "⏱ Crons"},
	"week.title":       {"📅 نمای هفته", "📅 Week view"},
	"week.title_range": {"<b>📅 نمای هفته</b> — %s تا %s", "<b>📅 Week view</b> — %s to %s"},
	"week.today":       {"امروز", "Today"},
	"week.tomorrow":    {"فردا", "Tomorrow"},
	"week.empty_day":   {"<i>چیزی نیست 🙂</i>", "<i>Nothing 🙂</i>"},
	"week.past":        {"📊 ۷ روز گذشته", "📊 Past 7 days"},
	"week.past_head":   {"<b>📊 ۷ روز گذشته</b> — %s تا %s", "<b>📊 Past 7 days</b> — %s to %s"},
	"week.messages": {
		"💬 پیام‌ها: <b>%d</b> (تو %d · من %d)",
		"💬 Messages: <b>%d</b> (you %d · me %d)",
	},
	"week.messages_day": {"• %s — %d پیام %s", "• %s — %d messages %s"},
	"week.busiest": {
		"📈 شلوغ‌ترین روز: %s (%d پیام)",
		"📈 Busiest day: %s (%d messages)",
	},
	"week.no_messages": {
		"<i>این هفته پیامی ثبت نشده.</i>",
		"<i>No messages recorded this week.</i>",
	},
	"week.totals": {
		"📋 تسک‌های باز: <b>%d</b> · ✔️ انجام‌شده (کل): <b>%d</b> · ⏰ یادآوری‌های در انتظار: <b>%d</b>",
		"📋 Open tasks: <b>%d</b> · ✔️ Done (total): <b>%d</b> · ⏰ Pending reminders: <b>%d</b>",
	},
	"week.focus":      {"🎯 تمرکز این هفته: <b>%d دقیقه</b>", "🎯 Focus this week: <b>%d minutes</b>"},
	"week.chats":      {"💬 چت‌های جانبی", "💬 Side chats"},
	"week.no_chats":   {"<i>چت جانبی‌ای نیست 🙂</i>", "<i>No side chats 🙂</i>"},
	"week.chat_empty": {"هنوز پیامی نیست.", "No messages yet."},
	"week.more_chats": {"<i>…و %d چت دیگه</i>", "<i>…and %d more chats</i>"},

	// ---- work queue panel ----
	"queue.active": {
		"وضعیت صف: ▶️ فعاله — هر پروژه صف جدا داره و صف‌ها هم‌زمان جلو می‌رن",
		"Queue status: ▶️ active — each project has its own queue and they run in parallel",
	},
	"queue.paused": {"وضعیت صف: ⏸ متوقفه", "Queue status: ⏸ paused"},
	"queue.empty_hint": {
		"صف خالیه. با «➕ افزودن کار» یا از لیست تسک‌ها (دکمه ➕ صف) کار اضافه کن.",
		"Queue is empty. Add work with «➕ Add task» or from the task list (➕ Queue button).",
	},
	"queue.no_project": {"📋 بدون پروژه", "📋 No project"},
	"queue.running":    {"🏃 در حال اجرا: <b>#%d</b> — %s", "🏃 Running: <b>#%d</b> — %s"},
	"queue.more":       {"<i>…و %d کار دیگه توی صف</i>", "<i>…and %d more in the queue</i>"},
	"queue.up":         {"⬆️ بالا #%d", "⬆️ Up #%d"},
	"queue.remove":     {"🗑 از صف #%d", "🗑 Remove #%d"},
	"queue.add":        {"➕ افزودن کار", "➕ Add task"},
	"queue.pause":      {"⏸ توقف صف", "⏸ Pause queue"},
	"queue.start":      {"▶️ شروع صف", "▶️ Start queue"},
	"queue.clear":      {"🧹 خالی‌کردن صف", "🧹 Clear queue"},

	// ---- ping / time / system ----
	"ping.ok": {"🏓 پونگ! ✅", "🏓 Pong! ✅"},
	"ping.ms": {"🏓 پونگ! API تلگرام: %d ms", "🏓 Pong! Telegram API: %d ms"},
	"ping.noapi": {
		"🏓 پونگ! ولی API تلگرام الان جواب نمی‌ده.",
		"🏓 Pong! But the Telegram API isn't answering right now.",
	},
	"sys.status_title": {"🖥 وضعیت سیستم", "🖥 System status"},
	"sys.bridge":       {"بریج تلگرام: %s", "Telegram bridge: %s"},
	"sys.active":       {"✅ فعال", "✅ Active"},
	"sys.inactive":     {"❌ غیرفعال", "❌ Inactive"},
	"sys.uptime":       {"⏱ آپتایم: %s", "⏱ Uptime: %s"},
	"sys.since":        {"از کی روشنه: %s", "🕐 Running since: %s"},
	"sys.freemem":      {"رم آزاد: %s MB", "Free RAM: %s MB"},
	"sys.diskfree":     {"دیسک آزاد: %s", "Free disk: %s"},
	"sys.last_backup":  {"🗄 آخرین بک‌آپ بریج: %s", "🗄 Last bridge backup: %s"},
	"sys.msgqueue": {
		"📬 صف پیام‌ها: %d در حال انجام · %d در انتظار",
		"📬 Message queue: %d working · %d waiting",
	},

	// ---- settings / help ----
	"settings.title": {"⚙️ تنظیمات", "⚙️ Settings"},
	"help.title":     {"🤖 راهنمای Muse در تلگرام", "🤖 Muse on Telegram — guide"},
	"help.menu_line": {
		"با «⬅️ برگشت» یک مرحله عقب می‌ری و با «🏠 منوی اصلی» مستقیم به منوی اصلی برمی‌گردی.",
		"Use «⬅️ Back» to go one step back and «🏠 Main menu» to jump straight to the main menu.",
	},
}

// T returns the string for key in language l. Unknown keys fall
// back to Persian, then to the key itself — never an empty reply.
func T(l Lang, key string) string {
	p, ok := table[key]
	if !ok {
		return key
	}
	if l == EN && p.en != "" {
		return p.en
	}
	return p.fa
}

// Tfa is the Persian text of a key (the pre-i18n behaviour).
func Tfa(key string) string { return T(FA, key) }

// Keys returns every migrated key (for tests and coverage docs).
func Keys() []string {
	out := make([]string, 0, len(table))
	for k := range table {
		out = append(out, k)
	}
	return out
}

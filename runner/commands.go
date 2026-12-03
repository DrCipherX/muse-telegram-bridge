// BotFather command list: the Python bridge's BOT_COMMANDS
// (76 commands, v7.10 audit) plus health, backuptest and failed
// (v0.6.15) and digestpreview (v0.6.22), minus the v0.6.23
// cleanup: /weekly, /catchup, /summary, /review (aliases of
// /week and /today), /system, /stats (duplicates of /status,
// /health, /doctor), /browse (subset of the /files hub) and
// /chats (same list as /topics) — 80 → 72 — and minus the
// v0.6.24 cleanup: /expense, /expenses, /budget (standalone
// expenses, never used) — 72 → 69 — and minus the v0.6.25
// cleanup: /pbudget, /pexpense, /pdeadline (project budget,
// expense and due date, hidden from the project panel in
// v0.6.25) — 69 → 66. The v0.6.23 removals still work when
// typed (hidden aliases in bot/handlers.go); the v0.6.24 and
// v0.6.26 removals do not — there is no handler left for
// them, so a typed /expense or /pbudget is an unknown command
// (v0.6.26 deleted the project budget/expense/due code
// entirely). /openbot was never in this list; its handler is
// gone too (v0.6.23). Registered once at startup via setMyCommands; a
// mismatch here would show stale commands in the Telegram client.
package runner

// botCommand is one /command entry for setMyCommands.
type botCommand struct {
	Command     string `json:"command"`
	Description string `json:"description"`
}

var botCommands = []botCommand{
	{Command: "menu", Description: "منوی اصلی کنترل"},
	{Command: "status", Description: "داشبورد: وضعیت بریج، رم، تسک‌ها"},
	{Command: "tasks", Description: "مدیریت تسک‌ها"},
	{Command: "newtask", Description: "ساخت تسک جدید"},
	{Command: "today", Description: "خلاصه امروز: تسک‌ها، یادآوری‌ها، کرون‌ها، ناتمام‌ها و برنامه فردا"},
	{Command: "task", Description: "جزئیات تسک: /task #N"},
	{Command: "priority", Description: "اولویت تسک: /priority #N بالا|معمولی|کم"},
	{Command: "due", Description: "موعد تسک: /due #N فردا|امروز|3d|تاریخ"},
	{Command: "focus", Description: "تایمر تمرکز: /focus 25 یا /focus off"},
	{Command: "shortcut", Description: "میان‌بر شخصی: /shortcut نام متن"},
	{Command: "shortcuts", Description: "لیست میان‌برهای شخصی"},
	{Command: "queue", Description: "صف کار: انجام خودکار کارها پشت سر هم"},
	{Command: "history", Description: "سابقه گفت‌وگو با Muse"},
	{Command: "health", Description: "سلامت لحظه‌ای بریج: آپتایم، رم، پیام بی‌جواب، بک‌آپ، صف ناموفق"},
	{Command: "digestpreview", Description: "پیش‌نمایش دیجست صبح فردا (۸:۳۰)"},
	{Command: "backup", Description: "بک‌آپ بریج تلگرام (فایلش هم فرستاده می‌شه)"},
	{Command: "backuptest", Description: "تست خشک بازیابی بک‌آپ"},
	{Command: "failed", Description: "صف پیام‌های ناموفق و تلاش مجدد خودکار"},
	{Command: "proactive", Description: "چرخهٔ پیشنهاد فعالانه: وضعیت و اسلات‌ها"},
	{Command: "search", Description: "جستجو در سابقه، تسک‌ها و یادداشت‌ها"},
	{Command: "remind", Description: "یادآوری: /remind 30m یا 08:30 متن"},
	{Command: "reminders", Description: "لیست یادآوری‌ها"},
	{Command: "note", Description: "ذخیره یادداشت سریع"},
	{Command: "notes", Description: "لیست یادداشت‌ها"},
	{Command: "files", Description: "فایل‌ها: دریافتی، مرور سرور، کتابخانه"},
	{Command: "export", Description: "خروجی کامل (سابقه، تسک، یادداشت)"},
	{Command: "doctor", Description: "معاینه کامل بریج: سرویس، پیام‌های گیرکرده، رم، بک‌آپ"},
	{Command: "cancel", Description: "لغو سوال جاری ربات"},
	{Command: "newchat", Description: "ساخت چت جدید با سابقه جدا"},
	{Command: "alerts", Description: "هشدارهای اخیر سیستم"},
	{Command: "games", Description: "بازی‌ها: حدس کلمه و بازی با Muse"},
	{Command: "gamestats", Description: "آمار بازی‌های با Muse"},
	{Command: "endgame", Description: "پایان بازی با Muse"},
	{Command: "settings", Description: "تنظیمات اعلان‌ها و ساعت سکوت"},
	{Command: "groups", Description: "گروه‌ها: اتصال به گروه و تنظیم تریگر و مخاطب"},
	{Command: "read", Description: "صف مطالعه: /read لینک یا متن"},
	{Command: "reads", Description: "لیست «بعداً بخون»"},
	{Command: "quiet", Description: "ساعت سکوت: /quiet 23:00-07:00 یا off"},
	{Command: "crons", Description: "مدیریت کارهای زمان‌بندی‌شده"},
	{Command: "newcron", Description: "ساخت کرون روزانه جدید"},
	{Command: "poll", Description: "نظرسنجی سریع: /poll سوال | گزینه | گزینه"},
	{Command: "pin", Description: "پین کردن: /pin #N تسک، /pin note #N یادداشت، /pin داشبورد"},
	{Command: "goals", Description: "اهداف Muse"},
	{Command: "feed", Description: "فید Muse"},
	{Command: "spaces", Description: "Spaces و اپ‌های Muse"},
	{Command: "ideas", Description: "ایده‌های Muse"},
	{Command: "library", Description: "کتابخانه فایل‌ها و Spaces"},
	{Command: "newdoc", Description: "ساخت سند جدید"},
	{Command: "subscription", Description: "اشتراک و مصرف Muse"},
	{Command: "devices", Description: "دستگاه‌های جفت‌شده"},
	{Command: "week", Description: "نمای هفته: ۷ روز آینده + گزارش ۷ روز گذشته و چت‌های جانبی"},
	{Command: "habit", Description: "عادت روزانه: /habit نام"},
	{Command: "habits", Description: "لیست عادت‌ها و زنجیره روزها"},
	{Command: "habitdel", Description: "حذف عادت: /habitdel #N"},
	{Command: "focusstats", Description: "آمار تمرکز هفته"},
	{Command: "repeat", Description: "تسک تکرارشونده: /repeat #N روزانه|هفتگی|ماهانه|خاموش"},
	{Command: "sub", Description: "زیروظیفه: /sub #N متن"},
	{Command: "project", Description: "پروژه: /project <id> جزئیات، /project #N نام وصل تسک"},
	{Command: "projects", Description: "پروژه‌ها: لیست و مدیریت پروژه‌ها"},
	{Command: "projectnew", Description: "ساخت پروژه: /projectnew نام"},
	{Command: "milestone", Description: "مایل‌استون: /milestone <id> متن | موعد"},
	{Command: "active", Description: "پروژه فعال: /active <id>"},
	{Command: "pnote", Description: "یادداشت پروژه: /pnote <id> متن"},
	{Command: "archive", Description: "بایگانی تسک‌های قدیمی و آمار ماهانه"},
	{Command: "permissions", Description: "مجوزها و رله تصمیم"},
	{Command: "topics", Description: "تاپیک‌ها و چت‌های جانبی Muse"},
	{Command: "help", Description: "راهنما"},
	{Command: "lang", Description: "زبان / Language"},
}

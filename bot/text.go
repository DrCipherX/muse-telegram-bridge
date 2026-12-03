package bot

import (
	"strings"
	"unicode/utf8"

	"musebridge/lang"
	"musebridge/panels"
	"musebridge/shared"
)

// HelpText is the /help text (RLM prefix + Telegram HTML,
// <code>/cmd</code> spans). It started byte-identical to the
// Python bridge's HELP; the "کدوم پیام؟" section is Go-only
// (v0.6.6): it explains the reply-to threading, the ⏳ card
// and the 📬 صف پیام‌ها panel, so the guide, the buttons and
// the behaviour stay coordinated.
const HelpText = "\u200f<b>🤖 راهنمای Muse در تلگرام</b>\n\n" +
	"<b>💬 حرف زدن با من</b>\n" +
	"• هر پیام معمولی مستقیم می‌رسه به من؛ فقط بنویس.\n" +
	"• عکس، فایل و ویدیو هم می‌تونی بفرستی؛ عکس و فایل رو می‌بینم.\n" +
	"• ویس رو نمی‌تونم گوش بدم؛ متنش رو بنویس.\n\n" +
	"<b>🎛 منوی اصلی — ۶ دسته</b>\n" +
	"📋 <b>کارها</b> — تسک و پروژه · روزمره · یادداشت و بایگانی\n" +
	"📱 <b>پنل‌های اپ</b> — پنل‌های زندهٔ اپ (اهداف، فید، Spaces، ایده‌ها…)\n" +
	"🎮 <b>بازی‌ها</b> — بازی با Muse و حدس کلمه\n" +
	"⚙️ <b>سیستم</b> — سلامت بریج · فایل و محتوا · تنظیمات\n" +
	"💬 <b>چت‌ها</b> — چت‌های جدا و سابقهٔ گفت‌وگو\n" +
	"<code>/help</code> — همین راهنما\n" +
	"<code>/menu</code> — منوی اصلی\n" +
	"با «⬅️ برگشت» یک مرحله عقب می‌ری و با «🏠 منوی اصلی» مستقیم به منوی اصلی برمی‌گردی.\n\n" +
	"<b>⚡ دستورهای فوری</b>\n" +
	"<code>/ping</code> — بررسی زنده‌بودن بریج (فوری، بدون نوبت Muse)\n" +
	"<code>/time</code> — ساعت و تاریخ الان به وقت تهران\n" +
	"<code>/lang</code> — تغییر زبان بریج (فارسی / English)\n\n" +
	"<b>💬 کدوم پیام؟ — جواب‌ها و صف پیام‌ها</b>\n" +
	"• هر جواب به پیام خودش چسبیده می‌شه؛ اگه چند پیام فرستادی، هر جواب سر جای خودشه.\n" +
	"• موقع کار، کارت ⏳ خودش ریپلای پیامته — نوار پیشرفت زیر همون پیام نشون داده می‌شه؛ باز کردن دکمه‌ها و منوها کارتش رو پاک نمی‌کنه.\n" +
	"• اگه وسط کار یادت اومد جمله‌ای اضافه کنی، همون‌جا ادامه بده — جمله‌های تازه به همون کار می‌چسبن، نه اینکه پیام بعدی حساب بشن.\n" +
	"• موقع کار، روی کارت ⏳ دکمهٔ «✏️ اضافه کردن جمله» هست؛ بزنش و جمله رو بفرست تا به همون کار وصل بشه، نه اینکه سؤال تازه حساب بشه. زیر جواب کامل‌شده دیگه اون دکمه نیست؛ فقط دکمه‌های مربوط به همون جواب میاد.\n" +
	"• پنل «📬 صف پیام‌ها» توی ⚙️ سیستم (سلامت بریج) نشون می‌ده کدوم پیام در حال انجامه و کدوم در انتظاره.\n" +
	"• همین راهنما هم صفحه‌بندی شده؛ با «بعدی ➡️» و «⬅️ قبلی» زیر اون ورق بزن.\n\n" +
	"<b>👥 گروه‌ها</b>\n" +
	"<code>/groups</code> — گروه‌هایی که ربات عضوشونه؛ برای هر گروه تریگر (منشن/ریپلای/دستور/همه) و مخاطب (فقط سایفر/همه/ادمین‌ها/منشن‌کننده‌ها) رو از داخل خود ربات عوض کن؛ پیش‌فرض: منشن یا ریپلای + فقط سایفر\n" +
	"ربات رو به گروه اضافه کن؛ پیام‌های گروه با سشن جدا میرن پیش Muse. «همهٔ پیام‌ها» نیازمند خاموش‌کردن Privacy Mode در BotFather است؛ جواب‌ها در گروه برای همه دیده می‌شه.\n\n" +
	"<b>📋 تسک و صف کار</b>\n" +
	"<code>/newtask متن</code> — ساخت تسک تازه\n" +
	"<code>/tasks</code> — لیست و مدیریت تسک‌ها\n" +
	"<code>/task #N</code> — جزئیات تسک؛ اولویت و موعد رو از اونجا عوض کن\n" +
	"<code>/priority #N بالا</code> — اولویت تسک (بالا/معمولی/کم)\n" +
	"<code>/due #N فردا</code> — موعد تسک (امروز/فردا/پس‌فردا/3d/تاریخ)\n" +
	"<code>/repeat #N روزانه</code> — تسک تکرارشونده (روزانه/هفتگی/ماهانه/خاموش)؛ با اتمام، نسخهٔ بعدی خودش ساخته می‌شه\n" +
	"<code>/sub #N متن</code> — زیروظیفه (چک‌لیست) داخل تسک؛ تیک‌زدن از جزئیات تسک\n" +
	"<code>/project #N نام</code> — تسک رو به پروژه وصل می‌کنه؛ توی <code>/tasks</code> فیلتر پروژه هست\n" +
	"<code>/queue</code> — صف کار: انجام خودکار تسک‌ها پشت سر هم\n\n" +
	"<b>🗂 پروژه‌ها</b>\n" +
	"<code>/projects</code> — لیست پروژه‌ها؛ هر پروژه پیشرفت، مایل‌استون و صف جدا داره\n" +
	"<code>/projectnew نام</code> — ساخت پروژهٔ تازه\n" +
	"<code>/project &lt;id&gt;</code> — جزئیات پروژه؛ از اونجا ویرایش، مایل‌استون، یادداشت و آرشیو\n" +
	"<code>/milestone &lt;id&gt; متن | فردا</code> — مایل‌استون با موعد\n" +
	"<code>/active &lt;id&gt;</code> — این پروژه «فعال» می‌شه؛ تسک تازه خودکار می‌ره توش و <code>/tasks</code> و <code>/today</code> اول اون رو نشون می‌دن\n" +
	"<code>/pnote &lt;id&gt; متن</code> — یادداشت برای پروژه\n" +
	"صف هر پروژه جداست و صف‌ها هم‌زمان جلو می‌رن: وقتی تسک‌های یک پروژه دارن انجام می‌شن، می‌تونی بری سراغ پروژهٔ بعدی و بهش تسک بدی؛ صف اون پروژه هم هم‌زمان جلو می‌ره. با <code>/queue</code> وضعیت همهٔ صف‌ها رو می‌بینی.\n\n" +
	"<b>⏰ یادآوری</b>\n" +
	"<code>/remind 30m متن</code> — بعد از ۳۰ دقیقه\n" +
	"<code>/remind 08:30 متن</code> — سر ساعت (تهران)\n" +
	"<code>/remind daily 08:30 متن</code> — تکرار روزانه (weekly هم هست)\n" +
	"<code>/remind فردا ساعت ۹ صبح متن</code> یا <code>/remind ۱۰ دقیقه دیگه متن</code> — به زبان طبیعی فارسی\n" +
	"<code>/reminders</code> — لیست یادآوری‌ها\n" +
	"<code>/focus 25</code> — تایمر تمرکز ۲۵ دقیقه‌ای (پایان استراحت ۵ دقیقه‌ای هم یادآوری می‌شه؛ /focus off لغوش می‌کنه)\n\n" +
	"<b>💬 چت و سابقه</b>\n" +
	"<code>/newchat نام</code> — چت جدید با سابقهٔ جدا (جابه‌جایی با <code>/topics</code>)\n" +
	"<code>/history</code> — سابقهٔ گفت‌وگو با Muse\n\n" +
	"<b>🔍 جستجو و فایل</b>\n" +
	"<code>/search متن</code> — جستجوی یکپارچه: سابقهٔ زنده + بایگانی، تسک‌ها، یادداشت‌ها، یادآوری‌ها، عادت‌ها و صف مطالعه\n" +
	"<code>/note متن</code> و <code>/notes</code> — یادداشت سریع و لیستش؛ #برچسب توی متن ذخیره می‌شه و با <code>/notes #برچسب</code> فیلتر می‌شه\n" +
	"<code>/read لینک یا متن</code> و <code>/reads</code> — «بعداً بخون»\n" +
	"<code>/files</code> — فایل‌ها: دریافتی، مرور سرور، کتابخانه (<code>/library</code> هم مستقیم می‌رسه)\n" +
	"جستجوی اینلاین: توی هر چتی <code>@your-bot متن</code> رو بنویس تا تسک‌ها، یادداشت‌ها و سابقه رو بگردم.\n" +
	"<code>/export</code> — خروجی کامل (سابقه، تسک، یادداشت)\n\n" +
	"<b>📅 امروز و هفته</b>\n" +
	"<code>/today</code> — خلاصهٔ امروز: تسک‌ها، یادآوری‌ها، کرون‌ها، ناتمام‌ها + برنامهٔ فردا\n" +
	"<code>/digestpreview</code> — پیش‌نمایش دیجست صبح فردا (همان خلاصهٔ ۰۸:۳۰، یک روز جلوتر)\n" +
	"<code>/week</code> — نمای هفته: ۷ روز آینده + گزارش ۷ روز گذشته و چت‌های جانبی\n" +
	"<code>/shortcut نام متن</code> — میان‌بر شخصی؛ بعدش فقط «نام» رو بنویس تا همون متن اجرا بشه\n" +
	"<code>/shortcuts</code> — لیست میان‌برها\n\n" +
	"<b>🔁 عادت و تمرکز</b>\n" +
	"<code>/habit نام</code> — عادت روزانه بساز؛ <code>/habits</code> لیست و زنجیرهٔ روزها (✅ امروز)؛ <code>/habitdel نام</code> حذف عادت\n" +
	"<code>/focusstats</code> — مجموع دقیقه‌های تمرکز هفته\n\n" +
	"<b>🗂 بایگانی و پین</b>\n" +
	"<code>/archive</code> — تسک‌های انجام‌شدهٔ قدیمی‌تر از ۳۰ روز خودکار بایگانی می‌شن؛ آمار ماهانه و بازگردانی\n" +
	"<code>/pin #N</code> — پین تسک بالای لیست؛ <code>/pin note #N</code> پین یادداشت؛ <code>/pin</code> پین داشبورد\n\n" +
	"<b>⚙️ سیستم</b>\n" +
	"<code>/status</code> — داشبورد زنده (بریج، رم، تسک‌ها)\n" +
	"<code>/health</code> — سلامت لحظه‌ای بریج: آپتایم، رم، پیام بی‌جواب، آخرین بک‌آپ، صف ناموفق\n" +
	"<code>/doctor</code> — معاینهٔ کامل بریج\n" +
	"<code>/backup</code> — بک‌آپ بریج (فایلش هم فرستاده می‌شه)\n" +
	"<code>/backuptest</code> — تست خشک بازیابی بک‌آپ (سالم‌بودنش چک می‌شه)\n" +
	"<code>/failed</code> — صف پیام‌های ناموفق و تلاش مجدد خودکار\n" +
	"<code>/crons</code> — مدیریت کارهای زمان‌بندی‌شده\n" +
	"<code>/newcron</code> — ساخت کرون روزانه\n" +
	"<code>/settings</code> — اعلان‌ها و ساعت سکوت\n" +
	"<code>/quiet 23:00-07:00</code> یا <code>/quiet off</code> — ساعت سکوت\n" +
	"<code>/alerts</code> — هشدارهای اخیر\n" +
	"<code>/pin</code> — پین کردن داشبورد بالای چت\n\n" +
	"<b>🎮 بازی و نظرسنجی</b>\n" +
	"<code>/games</code> — بازی‌ها: حدس کلمه + ۷ بازی با Muse (کوئیز، بیست سؤالی، داستان، زنجیره کلمات، حدس عدد، چیستان، ریاضی سریع)؛ <code>/gamestats</code> آمار بازی‌های با Muse\n" +
	"<code>/endgame</code> — پایان بازی با Muse\n" +
	"<code>/poll سوال | گزینه ۱ | گزینه ۲</code> — نظرسنجی (تا ۱۰ گزینه)\n\n" +
	"<b>📱 پنل‌های اپ — پنل‌های اپ Muse</b>\n" +
	"پنل‌ها رو خود Muse باز می‌کنه و دادهٔ زنده میاره؛ دفعه‌های بعد از حافظه فوری باز می‌شن و با «🔄 تازه‌سازی» به‌روز می‌شن:\n" +
	"<code>/goals</code> اهداف · <code>/feed</code> فید · <code>/spaces</code> ‏Spaces · <code>/ideas</code> ایده‌ها · <code>/library</code> کتابخانه · <code>/newdoc</code> سند جدید · <code>/subscription</code> اشتراک و مصرف · <code>/devices</code> دستگاه‌ها · <code>/permissions</code> مجوزها · <code>/topics</code> تاپیک‌ها\n\n" +
	"<b>💡 پیشنهاد فعالانه</b>\n" +
	"هر روز ساعت ۹، ۱۳، ۱۷ و ۲۱ (تهران) خودم یک پیشنهاد کوتاه می‌دم — از روی تسک‌ها، یادداشت‌ها و حرف‌های تازه‌ت؛ اگه چیزی تازه نباشه ساکت می‌مونم و چیزی نمی‌فرستم.\n" +
	"<code>/proactive</code> — وضعیت چرخهٔ پیشنهاد؛ از همون‌جا خاموش یا روشنش کن؛ موضوعی رو هم می‌تونی بی‌صدا کنی تا دیگه پیشنهادش ندم.\n\n" +
	"<b>❌ لغو</b>\n" +
	"زیر هر کار طولانی دکمهٔ «❌ لغو» هست؛ دکمهٔ «❌ لغو» پایین صفحه و <code>/cancel</code> هم هر سؤال باز رو لغو می‌کنن — لغو یعنی توقف کامل کار، نه فقط بی‌صدا موندن جواب. موقع رسیدن جواب هم «در حال نوشتن…» رو می‌بینی.\n\n" +
	"<b>📬 تماس با سازنده</b>\n" +
	"باگ یا پیشنهادی برای بهتر شدن بریج داری؟ به سازنده بگو:\n" +
	"• گروه پشتیبانی: <a href=\"https://t.me/group_cipher\">t.me/group_cipher</a>\n" +
	"• پیام مستقیم: <a href=\"tg://user?id=5508154883\">سازنده در تلگرام</a>\n\n" +
	"💡 لیست کامل دستورها رو از دکمهٔ «/» توی تلگرام می‌بینی."

// HelpTextFor returns the /help text in the owner's language.
// HelpTextEN is the English translation of HelpText (same
// sections and commands; the bot handle in the inline-search line
// is filled in by the runner at send time — see HelpTextFor).
const HelpTextEN = "\u200f<b>🤖 Muse on Telegram — guide</b>\n\n" +
	"<b>💬 Talking to me</b>\n" +
	"• Any ordinary message goes straight to me; just write.\n" +
	"• You can send photos, files and videos too; I can see photos and files.\n" +
	"• I can't listen to voice messages; write the text instead.\n\n" +
	"<b>🎛 Main menu — 6 categories</b>\n" +
	"📋 <b>Tasks</b> — tasks and projects · daily life · notes and archive\n" +
	"📱 <b>App panels</b> — live app panels (goals, feed, Spaces, ideas…)\n" +
	"🎮 <b>Games</b> — games with Muse and word guessing\n" +
	"⚙️ <b>System</b> — bridge health · files and content · settings\n" +
	"💬 <b>Chats</b> — separate chats and conversation history\n" +
	"<code>/help</code> — this guide\n" +
	"<code>/menu</code> — main menu\n" +
	"Use «⬅️ Back» to go one step back and «🏠 Main menu» to jump straight to the main menu.\n\n" +
	"<b>⚡ Instant commands</b>\n" +
	"<code>/ping</code> — check the bridge is alive (instant, no Muse turn)\n" +
	"<code>/time</code> — current time and date (Tehran)\n" +
	"<code>/lang</code> — switch language (Persian / English)\n\n" +
	"<b>💬 Which message? — replies and the message queue</b>\n" +
	"• Every reply is attached to its own message; if you sent several messages, each answer lands in the right place.\n" +
	"• While I'm working, the ⏳ card is a reply to your message — the progress bar shows under that same message; opening buttons and menus doesn't clear the card.\n" +
	"• If you remember something mid-task, just continue in the same place — the new sentences attach to that same task, they don't count as a new question.\n" +
	"• While working, the ⏳ card has an «✏️ Add a sentence» button; tap it and send the sentence to attach it to the same task. Under a finished reply that button is gone; only that reply's own buttons remain.\n" +
	"• The «📬 Message queue» panel under ⚙️ System (bridge health) shows which message is running and which is waiting.\n" +
	"• This guide is paginated too; flip pages with «Next ➡️» and «⬅️ Previous» below it.\n\n" +
	"<b>👥 Groups</b>\n" +
	"<code>/groups</code> — groups the bot is in; for each group change the trigger (mention/reply/command/all) and the audience (only you/everyone/admins/mentioners) from inside the bot; defaults: mention or reply + only you\n" +
	"Add the bot to a group; group messages go to Muse in a separate session. «All messages» needs Privacy Mode switched off in BotFather; replies in a group are visible to everyone.\n\n" +
	"<b>📋 Tasks and the work queue</b>\n" +
	"<code>/newtask text</code> — create a new task\n" +
	"<code>/tasks</code> — list and manage tasks\n" +
	"<code>/task #N</code> — task details; change priority and due date there\n" +
	"<code>/priority #N high</code> — task priority (high/normal/low)\n" +
	"<code>/due #N tomorrow</code> — due date (today/tomorrow/day after/3d/date)\n" +
	"<code>/repeat #N daily</code> — repeating task (daily/weekly/monthly/off); when finished, the next copy is created automatically\n" +
	"<code>/sub #N text</code> — subtask (checklist) inside a task; tick it from the task details\n" +
	"<code>/project #N name</code> — attach a task to a project; <code>/tasks</code> has a project filter\n" +
	"<code>/queue</code> — work queue: tasks run automatically one after another\n\n" +
	"<b>🗂 Projects</b>\n" +
	"<code>/projects</code> — project list; each project has its own progress, milestones and queue\n" +
	"<code>/projectnew name</code> — create a new project\n" +
	"<code>/project &lt;id&gt;</code> — project details; edit, milestones, notes and archive from there\n" +
	"<code>/milestone &lt;id&gt; text | tomorrow</code> — milestone with a due date\n" +
	"<code>/active &lt;id&gt;</code> — makes this project «active»; new tasks go into it automatically and <code>/tasks</code> and <code>/today</code> show it first\n" +
	"<code>/pnote &lt;id&gt; text</code> — a note for a project\n" +
	"Each project has its own queue and queues run in parallel: while one project's tasks are running, you can move on to the next project and give it tasks; that project's queue runs at the same time. <code>/queue</code> shows all queues.\n\n" +
	"<b>⏰ Reminders</b>\n" +
	"<code>/remind 30m text</code> — in 30 minutes\n" +
	"<code>/remind 08:30 text</code> — at that time (Tehran)\n" +
	"<code>/remind daily 08:30 text</code> — daily repeat (weekly works too)\n" +
	"<code>/reminders</code> — reminder list\n" +
	"<code>/focus 25</code> — 25-minute focus timer (the end of the 5-minute break is reminded too; /focus off cancels it)\n\n" +
	"<b>💬 Chats and history</b>\n" +
	"<code>/newchat name</code> — a new chat with separate history (switch with <code>/topics</code>)\n" +
	"<code>/history</code> — conversation history with Muse\n\n" +
	"<b>🔍 Search and files</b>\n" +
	"<code>/search text</code> — unified search: live history + archive, tasks, notes, reminders, habits and the reading queue\n" +
	"<code>/note text</code> and <code>/notes</code> — quick note and its list; #tags in the text are saved and filter with <code>/notes #tag</code>\n" +
	"<code>/read link or text</code> and <code>/reads</code> — «read later»\n" +
	"<code>/files</code> — files: received, server browse, library (<code>/library</code> goes straight there too)\n" +
	"<code>/export</code> — full export (history, tasks, notes)\n\n" +
	"<b>📅 Today and the week</b>\n" +
	"<code>/today</code> — today's summary: tasks, reminders, crons, unfinished items + tomorrow's plan\n" +
	"<code>/digestpreview</code> — preview of tomorrow morning's digest (the same 08:30 summary, one day ahead)\n" +
	"<code>/week</code> — week view: next 7 days + the past 7 days' report and side chats\n" +
	"<code>/shortcut name text</code> — personal shortcut; after that just write «name» to run the same text\n" +
	"<code>/shortcuts</code> — shortcut list\n\n" +
	"<b>🔁 Habits and focus</b>\n" +
	"<code>/habit name</code> — create a daily habit; <code>/habits</code> lists them with day streaks (✅ today); <code>/habitdel name</code> deletes a habit\n" +
	"<code>/focusstats</code> — total focus minutes this week\n\n" +
	"<b>🗂 Archive and pins</b>\n" +
	"<code>/archive</code> — finished tasks older than 30 days are archived automatically; monthly stats and restore\n" +
	"<code>/pin #N</code> — pin a task to the top of the list; <code>/pin note #N</code> pins a note; <code>/pin</code> pins the dashboard\n\n" +
	"<b>⚙️ System</b>\n" +
	"<code>/status</code> — live dashboard (bridge, RAM, tasks)\n" +
	"<code>/health</code> — bridge health right now: uptime, RAM, unanswered messages, last backup, failed queue\n" +
	"<code>/doctor</code> — full bridge check-up\n" +
	"<code>/backup</code> — bridge backup (its file is sent too)\n" +
	"<code>/backuptest</code> — dry-run backup restore test (checks it's healthy)\n" +
	"<code>/failed</code> — failed-message queue and automatic retry\n" +
	"<code>/crons</code> — manage scheduled jobs\n" +
	"<code>/newcron</code> — create a daily cron\n" +
	"<code>/settings</code> — notifications and quiet hours\n" +
	"<code>/quiet 23:00-07:00</code> or <code>/quiet off</code> — quiet hours\n" +
	"<code>/alerts</code> — recent alerts\n" +
	"<code>/pin</code> — pin the dashboard at the top of the chat\n\n" +
	"<b>🎮 Games and polls</b>\n" +
	"<code>/games</code> — games: word guessing + 7 games with Muse (quiz, twenty questions, interactive story, word chain, number guessing, riddles, quick maths); <code>/gamestats</code> game stats with Muse\n" +
	"<code>/endgame</code> — end the game with Muse\n" +
	"<code>/poll question | option 1 | option 2</code> — quick poll (up to 10 options)\n\n" +
	"<b>📱 App panels — Muse app panels</b>\n" +
	"Muse opens the panels itself and brings live data; later opens are instant from memory and refresh with «🔄 Refresh»:\n" +
	"<code>/goals</code> goals · <code>/feed</code> feed · <code>/spaces</code> Spaces · <code>/ideas</code> ideas · <code>/library</code> library · <code>/newdoc</code> new document · <code>/subscription</code> subscription and usage · <code>/devices</code> devices · <code>/permissions</code> permissions · <code>/topics</code> topics\n\n" +
	"<b>💡 Proactive suggestions</b>\n" +
	"Every day at 09:00, 13:00, 17:00 and 21:00 (Tehran) I send one short suggestion — from your tasks, notes and recent messages; if nothing is new I stay quiet and send nothing.\n" +
	"<code>/proactive</code> — suggestion-cycle status; turn it off or on from there; you can also mute a topic so I never suggest it again.\n\n" +
	"<b>❌ Cancel</b>\n" +
	"Under every long job there's a «❌ Cancel» button; the «❌ Cancel» button at the bottom of the screen and <code>/cancel</code> cancel any open question too — cancel means fully stopping the work, not just staying silent about the answer. While an answer is coming you also see «typing…».\n\n" +
	"<b>📬 Contact the author</b>\n" +
	"Found a bug, or have an idea to make the bridge better? Tell the author:\n" +
	"• Support group: <a href=\"https://t.me/group_cipher\">t.me/group_cipher</a>\n" +
	"• Direct message: <a href=\"tg://user?id=5508154883\">the author on Telegram</a>\n\n" +
	"💡 You can see the full command list from the «/» button in Telegram."

// HelpTextFor returns the /help text in language l.
func HelpTextFor(l lang.Lang) string {
	if l == lang.EN {
		return HelpTextEN
	}
	return HelpText
}

// HelpPagesFor splits the help text for l into whole-section
// pages (same rule as HelpPages: joining with "\n\n" reproduces
// the full text exactly).
func HelpPagesFor(l lang.Lang) []string { return splitHelpPages(HelpTextFor(l)) }

// character message limit, so /help arrives as a single message
// with prev/next buttons instead of several long messages.
const helpPageMaxRunes = 3000

// HelpPages is HelpText split into whole-section pages for the
// paginated /help (buttons help:pg:N edit the message in place).
// Sections are never split mid-section; joining the pages with
// "\n\n" reproduces HelpText exactly.
var HelpPages = splitHelpPages(HelpText)

func splitHelpPages(text string) []string {
	sections := strings.Split(text, "\n\n")
	var pages []string
	var cur strings.Builder
	curLen := 0
	flush := func() {
		if curLen > 0 {
			pages = append(pages, cur.String())
			cur.Reset()
			curLen = 0
		}
	}
	for _, s := range sections {
		n := utf8.RuneCountInString(s)
		if curLen > 0 && curLen+2+n > helpPageMaxRunes {
			flush()
		}
		if curLen > 0 {
			cur.WriteString("\n\n")
			curLen += 2
		}
		cur.WriteString(s)
		curLen += n
	}
	flush()
	if len(pages) == 0 {
		return []string{text}
	}
	return pages
}

// menuKeyboardFor is the 6-category main menu (Python MENU) in
// language l. The Muse-app panel lives under "📱 پنل‌های اپ"
// (v0.6.18 merge, renamed v0.6.24).
func menuKeyboardFor(l lang.Lang) [][]panels.Button {
	return [][]panels.Button{
		{{Text: lang.T(l, "menu.work"), CallbackData: "cat:work"}, {Text: lang.T(l, "menu.app"), CallbackData: "app:menu"}},
		{{Text: lang.T(l, "menu.games"), CallbackData: "gm:menu"}, {Text: lang.T(l, "menu.sys"), CallbackData: "cat:sys"}},
		{{Text: lang.T(l, "menu.chats"), CallbackData: "cat:chats"}, {Text: lang.T(l, "menu.help"), CallbackData: "help"}},
		{{Text: lang.T(l, "menu.lang"), CallbackData: "lang"}},
	}
}

// menuKeyboard is menuKeyboardFor in Persian (pre-i18n behaviour).
func menuKeyboard() [][]panels.Button { return menuKeyboardFor(lang.FA) }

// appMenuKeyboard is the Muse-app panel menu (Python APP_MENU),
// reached from the main menu's "📱 پنل‌های اپ" (v0.6.18). The
// 📚 کتابخانه button is gone: the library lives in the merged
// 📁 فایل‌ها hub now. The ⚙️ تنظیمات اپ button is gone too
// (v0.6.24): app settings live under سیستم ← تنظیمات now, so
// the app hub lists panels only.
func appMenuKeyboardFor(l lang.Lang) [][]panels.Button {
	return [][]panels.Button{
		{{Text: lang.T(l, "app.live"), CallbackData: "app:dashboard"}, {Text: lang.T(l, "app.goals"), CallbackData: "app:goals"}},
		{{Text: lang.T(l, "app.feed"), CallbackData: "app:feed"}, {Text: lang.T(l, "app.spaces"), CallbackData: "app:spaces"}},
		{{Text: lang.T(l, "app.ideas"), CallbackData: "app:ideas"}, {Text: lang.T(l, "app.newdoc"), CallbackData: "app:newdoc"}},
		{{Text: lang.T(l, "app.subscription"), CallbackData: "app:subscription"}, {Text: lang.T(l, "app.devices"), CallbackData: "app:devices"}},
		{{Text: lang.T(l, "app.permissions"), CallbackData: "app:permissions"}, {Text: lang.T(l, "app.topics"), CallbackData: "app:topics"}},
		{{Text: lang.T(l, "common.home"), CallbackData: "menu"}},
	}
}

// appMenuKeyboard is appMenuKeyboardFor in Persian.
func appMenuKeyboard() [][]panels.Button { return appMenuKeyboardFor(lang.FA) }

// workKeyboard is the work category hub (v0.6.24 split): three
// submenus instead of one long list.
func workKeyboardFor(l lang.Lang) [][]panels.Button {
	return [][]panels.Button{
		{{Text: lang.T(l, "work.tasks"), CallbackData: "cat:work:tasks"}, {Text: lang.T(l, "work.daily"), CallbackData: "cat:work:daily"}},
		{{Text: lang.T(l, "work.notes"), CallbackData: "cat:work:notes"}},
		{{Text: lang.T(l, "common.home"), CallbackData: "menu"}},
	}
}

// workKeyboard is workKeyboardFor in Persian.
func workKeyboard() [][]panels.Button { return workKeyboardFor(lang.FA) }

// workTasksKeyboard is the تسک و پروژه submenu of کارها
// (v0.6.26 merges): «➕ پروژه جدید» is gone — its button is in
// the projects list panel — and «📋 صف کار» is gone too: the
// queue is the top section of the 📋 تسک‌ها list now.
func workTasksKeyboardFor(l lang.Lang) [][]panels.Button {
	return [][]panels.Button{
		{{Text: lang.T(l, "work.tasklist"), CallbackData: "tk:list"}},
		{{Text: lang.T(l, "work.projects"), CallbackData: "pj:list"}},
		{{Text: lang.T(l, "work.today"), CallbackData: "today"}, {Text: lang.T(l, "work.week"), CallbackData: "week"}},
		{{Text: lang.T(l, "work.shortcuts"), CallbackData: "sc:list"}},
		{{Text: lang.T(l, "common.back"), CallbackData: "cat:work"}, {Text: lang.T(l, "common.home"), CallbackData: "menu"}},
	}
}

// workTasksKeyboard is workTasksKeyboardFor in Persian.
func workTasksKeyboard() [][]panels.Button { return workTasksKeyboardFor(lang.FA) }

// workDailyKeyboard is the روزمره submenu of کارها.
func workDailyKeyboardFor(l lang.Lang) [][]panels.Button {
	return [][]panels.Button{
		{{Text: lang.T(l, "work.reminders"), CallbackData: "rem:list"}},
		{{Text: lang.T(l, "work.habits"), CallbackData: "habits"}, {Text: lang.T(l, "work.focusstats"), CallbackData: "focusstats"}},
		{{Text: lang.T(l, "common.back"), CallbackData: "cat:work"}, {Text: lang.T(l, "common.home"), CallbackData: "menu"}},
	}
}

// workDailyKeyboard is workDailyKeyboardFor in Persian.
func workDailyKeyboard() [][]panels.Button { return workDailyKeyboardFor(lang.FA) }

// workNotesKeyboard is the یادداشت و بایگانی submenu of کارها
// (v0.6.26 merge): «📖 صف مطالعه» is gone — it lives inside
// 📝 یادداشت‌ها now, as the «خواندنی» filter.
func workNotesKeyboardFor(l lang.Lang) [][]panels.Button {
	return [][]panels.Button{
		{{Text: lang.T(l, "work.notes_list"), CallbackData: "nt:list"}},
		{{Text: lang.T(l, "work.archive"), CallbackData: "ar:list"}},
		{{Text: lang.T(l, "common.back"), CallbackData: "cat:work"}, {Text: lang.T(l, "common.home"), CallbackData: "menu"}},
	}
}

// workNotesKeyboard is workNotesKeyboardFor in Persian.
func workNotesKeyboard() [][]panels.Button { return workNotesKeyboardFor(lang.FA) }

// sysKeyboard is the system category hub (v0.6.24 split): three
// submenus instead of one long list.
func sysKeyboardFor(l lang.Lang) [][]panels.Button {
	return [][]panels.Button{
		{{Text: lang.T(l, "sys.health"), CallbackData: "cat:sys:health"}, {Text: lang.T(l, "sys.files"), CallbackData: "cat:sys:files"}},
		{{Text: lang.T(l, "sys.settings"), CallbackData: "cat:sys:settings"}},
		{{Text: lang.T(l, "common.home"), CallbackData: "menu"}},
	}
}

// sysKeyboard is sysKeyboardFor in Persian.
func sysKeyboard() [][]panels.Button { return sysKeyboardFor(lang.FA) }

// sysHealthKeyboard is the سلامت بریج submenu of سیستم
// (v0.6.26 merge): داشبورد، وضعیت سیستم و معاینهٔ بریج are one
// panel now — a single «🩺 سلامت بریج» button (sys:health);
// the three commands /status, /health and /doctor still work.
func sysHealthKeyboardFor(l lang.Lang) [][]panels.Button {
	return [][]panels.Button{
		{{Text: lang.T(l, "sys.health"), CallbackData: "sys:health"}},
		{{Text: lang.T(l, "sys.crons"), CallbackData: "cr:list"}, {Text: lang.T(l, "sys.queue"), CallbackData: "sys:queue"}},
		{{Text: lang.T(l, "sys.backup"), CallbackData: "sys:backup"}},
		{{Text: lang.T(l, "common.back"), CallbackData: "cat:sys"}, {Text: lang.T(l, "common.home"), CallbackData: "menu"}},
	}
}

// sysHealthKeyboard is sysHealthKeyboardFor in Persian.
func sysHealthKeyboard() [][]panels.Button { return sysHealthKeyboardFor(lang.FA) }

// sysFilesKeyboard is the فایل و محتوا submenu of سیستم.
func sysFilesKeyboardFor(l lang.Lang) [][]panels.Button {
	return [][]panels.Button{
		{{Text: lang.T(l, "sys.files_list"), CallbackData: "fl:hub"}},
		{{Text: lang.T(l, "sys.search"), CallbackData: "srch:ask"}, {Text: lang.T(l, "sys.export"), CallbackData: "ex:send"}},
		{{Text: lang.T(l, "common.back"), CallbackData: "cat:sys"}, {Text: lang.T(l, "common.home"), CallbackData: "menu"}},
	}
}

// sysFilesKeyboard is sysFilesKeyboardFor in Persian.
func sysFilesKeyboard() [][]panels.Button { return sysFilesKeyboardFor(lang.FA) }

// sysSettingsKeyboard is the تنظیمات submenu of سیستم.
func sysSettingsKeyboardFor(l lang.Lang) [][]panels.Button {
	return [][]panels.Button{
		{{Text: lang.T(l, "sys.notif"), CallbackData: "st:show"}},
		{{Text: lang.T(l, "sys.appsettings"), CallbackData: "app:settings"}},
		{{Text: lang.T(l, "menu.lang"), CallbackData: "lang"}},
		{{Text: lang.T(l, "common.back"), CallbackData: "cat:sys"}, {Text: lang.T(l, "common.home"), CallbackData: "menu"}},
	}
}

// sysSettingsKeyboard is sysSettingsKeyboardFor in Persian.
func sysSettingsKeyboard() [][]panels.Button { return sysSettingsKeyboardFor(lang.FA) }

// chatsKeyboard is the chats category panel (Python CAT_CHATS).
// The /catchup button is gone (v0.6.18 merge): the side-chat
// summary lives in the Week panel now.
// chatsKeyboard is the chats category panel (v0.6.26): the
// 👥 گروه‌ها button moved here from فایل و محتوا, and
// 💬 تاپیک‌های اپ is gone from this menu — it lives in
// 📱 پنل‌های اپ (app:topics) now.
func chatsKeyboardFor(l lang.Lang) [][]panels.Button {
	return [][]panels.Button{
		{{Text: lang.T(l, "chats.list"), CallbackData: "ses:list"}, {Text: lang.T(l, "chats.groups"), CallbackData: "grp:list"}},
		{{Text: lang.T(l, "chats.history"), CallbackData: "hi:page:0"}},
		{{Text: lang.T(l, "common.home"), CallbackData: "menu"}},
	}
}

// chatsKeyboard is chatsKeyboardFor in Persian.
func chatsKeyboard() [][]panels.Button { return chatsKeyboardFor(lang.FA) }

// menuReplyFor renders the main menu panel in language l.
func menuReplyFor(chatID int64, l lang.Lang) Reply {
	return Reply{
		ChatID: chatID, Text: shared.RLM + "<b>" + lang.T(l, "menu.title") + "</b>\n" + lang.T(l, "menu.subtitle"),
		ParseMode: "html", Inline: menuKeyboardFor(l),
	}
}

// menuReply renders the main menu panel in Persian (pre-i18n).
func menuReply(chatID int64) Reply { return menuReplyFor(chatID, lang.FA) }

// MenuKeyboard is the 6-category main menu (Python MENU), exported
// for the live runner's outbox flush ("menu": true files).
func MenuKeyboard() [][]panels.Button { return menuKeyboard() }

// MenuKeyboardFor is MenuKeyboard in language l.
func MenuKeyboardFor(l lang.Lang) [][]panels.Button { return menuKeyboardFor(l) }

// langPickerReply is the /lang panel: two language buttons.
func langPickerReply(chatID int64, l lang.Lang) Reply {
	return Reply{
		ChatID: chatID, Text: shared.RLM + lang.T(l, "lang.pick"),
		ParseMode: "html",
		Inline: [][]panels.Button{
			{{Text: lang.T(l, "lang.fa"), CallbackData: "lang:fa"}, {Text: lang.T(l, "lang.en"), CallbackData: "lang:en"}},
			{{Text: lang.T(l, "common.home"), CallbackData: "menu"}},
		},
	}
}

// MainReplyKB is the persistent 4-button reply keyboard
// (the phone's keypad) in language l — Python's MAIN_KB
// (bot.py v7.1), 2x2: menu / status / tasks / cancel.
// Telegram keeps showing the last-sent reply keyboard until
// the bot sends a new one, so this must be re-sent on every
// language switch (v0.6.40): v0.6.39 translated the menus
// but never re-sent the keypad, so the phone kept the
// Persian buttons after switching to English.
func MainReplyKB(l lang.Lang) map[string]any {
	return map[string]any{
		"keyboard": [][]map[string]any{
			{{"text": lang.T(l, "kb.menu")}, {"text": lang.T(l, "kb.status")}},
			{{"text": lang.T(l, "kb.tasks")}, {"text": lang.T(l, "kb.cancel")}},
		},
		"resize_keyboard": true,
		"is_persistent":   true,
	}
}

// langSetReply confirms a language switch and re-sends the
// keypad in the new language. It is a FRESH message (NoEdit)
// with the reply keyboard and no inline keyboard: an edit
// cannot carry a reply keyboard (editMessageText takes inline
// keyboards only), and one message carries one reply_markup.
// The menu itself is one tap away on the new keypad (🏠).
func langSetReply(chatID int64, l lang.Lang) Reply {
	key := "lang.set_fa"
	if l == lang.EN {
		key = "lang.set_en"
	}
	return Reply{
		ChatID: chatID, Text: shared.RLM + lang.T(l, key),
		ParseMode: "html", ReplyKB: MainReplyKB(l), NoEdit: true,
	}
}

// HandleCallback routes one callback_query's data through the
// engine, like Dispatch does for inbox records. A Deferred reply
// means a Muse worker turn is needed; the live runner drops it to
// inbox as "[دکمه] <data>" instead. msgID is the tapped
// message's id (0 when unknown).
func (b *Bot) HandleCallback(chatID int64, data string, msgID int64) Reply {
	return b.dispatchCallback(chatID, data, msgID)
}

// OpenBotGoneReply is the answer for any old "[به ایجنت … بگو]" style
// message: OpenBot and 9Router were removed 2026-11-29.
const OpenBotGoneReply = "\u200fOpenBot دیگه روی این سرور نیست — ۲۰۲۶-۱۱-۲۹ به دستور خودت حذف شد (رم سرور کم بود). بک‌آپش نگه داشته شده (~/workspace/openbot-install/backup/) و اگر روزی سرور بزرگ‌تری گرفتی برمی‌گرده؛ فعلاً همهٔ کارها از همین‌جا با خود Muse انجام می‌شه."

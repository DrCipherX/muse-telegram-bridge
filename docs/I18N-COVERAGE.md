# پوشش i18n — میوز بریج نسخهٔ ۰٫۶٫۴۱

> **English version below** — نسخهٔ انگلیسی پایین است.

بریج از نسخهٔ ۰٫۶٫۳۹ دوزبانه است (فارسی / انگلیسی). این فایل رکورد صادقانهٔ
چیزی است که ترجمه شده و چیزی که هنوز به فارسی برمی‌گردد. از کامنت مستند
پکیج `lang` به آن ارجاع داده شده.

## چطور کار می‌کند

- یک جدول: `lang/lang.go` (‏`table`، ‏۲۲۱ کلید در نسخهٔ ۰٫۶٫۴۱). هر رشتهٔ
  کاربرپسند مهاجرت‌کرده آنجا به‌صورت جفت FA/EN با یک شناسهٔ پایدار است.
  ‏`lang.T(l, key)` آن را رندر می‌کند؛ کلید ناشناخته خود کلید را برمی‌گرداند،
  هرگز جواب خالی.
- زبان در `state.json` زیر `"lang"` (‏`"fa"` یا `"en"`) است؛ `Bot.Lang()`
  می‌خواند و `Bot.SetLang()` می‌نویسد.
- نصبی که فیلد `lang` ندارد فارسی می‌ماند (نصب فعلی owner نباید با ارتقا
  زبانش عوض شود). نصب تازه `"en"` می‌نویسد (`install.sh`)، پس کاربران تازه
  با انگلیسی شروع می‌کنند.
- ‏`/lang`، ‏`/lang fa`، ‏`/lang en` فوراً عوض می‌کنند؛ `/lang` خالی انتخاب‌گر
  را باز می‌کند. همان انتخاب‌گر دکمه‌ای در منوی اصلی و در تنظیمات است
  (⚙️ سیستم ← تنظیمات). callbackهای `lang:fa` / `lang:en` عوض می‌کنند و به
  زبان تازه تأیید می‌دهند.
- ‏`lang.T` آرگومان قالب ندارد: با `fmt.Sprintf(lang.T(l, key), args...)` در
  محل فراخوانی قالب‌بندی کن.
- تاریخ‌ها: فارسی تاریخ جلالی می‌دهد (`JalaliStr`)؛ انگلیسی تاریخ میلادی
  تهران (`TehranStr`) و نام انگلیسی روز هفته.
- پرامپت هوک ورکر (پروتکل داخلی ورکر) عمداً دوزبانه نیست — کاربرپسند نیست.

## مهاجرت‌شده (انگلیسی سرتاسری کار می‌کند)

- منوی اصلی + همهٔ زیرمنوهای دسته‌ها (کار / پنل‌های اپ / بازی‌ها / سیستم /
  چت‌ها)، دکمه‌های برگشت/خانه در فوتر، زیرمنوی تنظیمات (شامل دکمهٔ زبان).
- ‏`/help` — متن کامل به هر دو زبان (`HelpText` / `HelpTextEN`)، همان
  صفحه‌بندی (`HelpPagesFor`)؛ ‏`/start` هم همان را دنبال می‌کند؛ بخش
  «📬 تماس با سازنده» آخر راهنما در هر دو زبان است (نسخهٔ ۰٫۶٫۴۱).
- داشبورد `/status` (‏`panels.DashboardText`، شامل سن آخرین بک‌آپ).
- متن وضعیت `/system`؛ ‏`/ping`، ‏`/time` (در انگلیسی میلادی + نام انگلیسی
  روز هفته).
- پنل لیست `/tasks` (‏`panels.TasksPanel`): سربرگ، بخش صف، علامت‌ها، دکمه‌های
  اجرا/صف/انجام/حذف/تنظیمات، فیلتر پروژه، برچسب‌های موعد (امروز/فردا/عقب‌مانده
  + تاریخ میلادی)، برچسب‌های تکرار و اولویت.
- پنل‌های `/today`، ‏`/week` (شامل گزارش تجمیعی ۷ روز گذشته و چت‌های جانبی)،
  ‏`/queue` (‏`digest`): سربرگ‌ها، عنوان بخش‌ها، دکمه‌ها.
- انتخاب‌گر `/lang` + تأییدها؛ جواب دستور ناشناخته؛ توضیح حذف‌شدن OpenBot.
- کیپد دائمی پایین صفحه (۴ دکمه: منو / وضعیت / کارها / لغو): با عوض‌شدن زبان دوباره فرستاده می‌شود (`MainReplyKB`، نسخهٔ ۰٫۶٫۴۰) — تلگرام کیبورد دائمی را فقط وقتی بات دوباره بفرستد عوض می‌کند.
- دکمه‌های منوی بازی‌ها (`panels/gamesmenu.go`).
- لیست دستورهای BotFather شامل `/lang` است (۶۸ دستور).

## هنوز فارسی (fallback، نه انگلیسی شکسته)

این سطح‌ها هنوز رشته‌های فارسی خام دارند و حتی وقتی زبان انگلیسی است فارسی
رندر می‌شوند. اینجا فهرست شده‌اند تا دور بعدی i18n دقیقاً بداند چه مانده؛
هیچ‌کدام جواب خالی یا نام کلید تولید نمی‌کند.

- پنل جزئیات تسک (`panels.TaskDetailPanel`) و دکمه‌های اولویت/موعد آن.
- پنل‌های پروژه‌ها (`projects/` شامل `TodayLines` در `/today`)، عادت‌ها،
  هزینه‌ها، یادآوری‌ها و پنل‌های آمار تمرکز.
- گزارش‌های سلامت (`health/`)، متن‌های تست بک‌آپ و صف ناموفق، متن وضعیت
  پیشنهاد فعالانه، نتایج جستجو، پنل دکتر.
- بازی‌های با Muse (کوئیز / بیست سؤالی / داستان / زنجیره کلمات): روند بازی
  با نوبت ورکر به فارسی پیش می‌رود.
- تأییدها و متن‌های خطای صف/تسک/یادآوری در `bot/local.go` و `bot/handlers.go`
  بیرون از مسیرهای مهاجرت‌شده (پرامپت‌های ورودی معلق، روندهای `/newtask` /
  ‏`/remind` / ‏`/note`).
- جواب‌های متنی آزاد ورکر: ورکر (Muse) به زبان پیام کاربر جواب می‌دهد؛ بریج
  آن‌ها را ترجمه نمی‌کند.
- ‏`FocusStatsPanel`، پنل‌های یادداشت/بایگانی، پنل‌های گروه/تاپیک.

## اضافه‌کردن یک رشته

۱. یک جفت `"section.key": {"fa…", "en…"}` به `lang/lang.go` اضافه کن.
۲. با `lang.T(l, key)` رندرش کن (قالب‌بندی با `fmt.Sprintf` در محل فراخوانی).
   هرگز رشتهٔ کاربرپسند خام در هندلر ننویس — ‏`l` را از `b.Lang()` پایین ببر.
۳. اگر دو طرف یک کلید یکسان باشند (جز `*.spaces` و allowlist ‏`identicalOK`
   برای دکمه‌های فقط ایموجی+عدد) یا یک طرف خالی باشد، `lang_test.go` تست را
   fail می‌کند.
۴. این فایل را به‌روز کن: سطح را از «هنوز فارسی» به «مهاجرت‌شده» ببر.

---

# i18n coverage — Muse Bridge v0.6.41

The bridge is bilingual (Persian / English) since v0.6.39. This file
is the honest record of what is translated and what still falls back
to Persian. It is referenced from the `lang` package doc comment.

## How it works

- One table: `lang/lang.go` (`table`, 221 keys in v0.6.41). Every
  migrated user-facing string lives there as a FA/EN pair, keyed by
  a stable id. `lang.T(l, key)` renders it; an unknown key returns
  the key itself, never an empty reply.
- Language lives in `state.json` under `"lang"` (`"fa"` | `"en"`),
  read by `Bot.Lang()` and written by `Bot.SetLang()`.
- An install with no `lang` field keeps Persian (the current owner's
  install must not flip on upgrade). A fresh install writes `"en"`
  (`install.sh`), so new users start in English.
- `/lang`, `/lang fa`, `/lang en` switch at once; bare `/lang` opens
  the picker. The same picker is a button in the main menu and in
  Settings (⚙️ سیستم ← تنظیمات). `lang:fa` / `lang:en` callbacks
  switch and confirm in the new language.
- `lang.T` has no format arguments: format with
  `fmt.Sprintf(lang.T(l, key), args...)` at the call site.
- Dates: Persian renders Jalali dates (`JalaliStr`); English renders
  Gregorian Tehran dates (`TehranStr`) and English weekday names.
- The worker hook prompt (the internal worker protocol) is
  intentionally NOT bilingual — it is not user-facing.

## Migrated (English works end to end)

- Main menu + all category submenus (work / app / games / system /
  chats), footer back/home buttons, settings submenu (incl. the
  language button).
- `/help` — full text in both languages (`HelpText` / `HelpTextEN`),
  same pagination (`HelpPagesFor`); `/start` follows it; the
  «📬 Contact the author» section at the end of the guide is in
  both languages (v0.6.41).
- `/status` dashboard (`panels.DashboardText`, incl. last-backup age).
- `/system` status text; `/ping`, `/time` (Gregorian + English
  weekday in English).
- `/tasks` list panel (`panels.TasksPanel`): header, queue section,
  marks, run/queue/done/delete/settings buttons, project filter,
  due labels (today/tomorrow/overdue + Gregorian dates), repeat and
  priority labels.
- `/today`, `/week` (incl. merged 7-day-past report and side chats),
  `/queue` panels (`digest`): headers, section titles, buttons.
- `/lang` picker + confirmations; unknown-command reply; the
  OpenBot-is-gone explanation.
- Persistent 4-button keypad (menu / status / tasks / cancel):
  re-sent on every language switch (`MainReplyKB`, v0.6.40) —
  Telegram only changes a reply keyboard when the bot sends a
  new one.
- Games menu buttons (`panels/gamesmenu.go`).
- BotFather command list includes `/lang` (68 commands).

## Still Persian (fallback, not broken English)

These surfaces still carry Persian literals and render in Persian
even when the language is English. They are listed here so the
next i18n pass knows exactly what is left; nothing here produces
an empty or key-named reply.

- Task detail panel (`panels.TaskDetailPanel`) and its
  priority/due buttons.
- Projects panels (`projects/` incl. `TodayLines` inside /today),
  habits, expenses, reminders and focus-stats panels.
- Health reports (`health/`), backup-test and failed-queue texts,
  proactive status text, search results, doctor panel.
- Games with Muse (quiz / twenty questions / story / word chain):
  the game flow is driven by the worker turn in Persian.
- Queue/task/reminder confirmations and error texts in
  `bot/local.go` and `bot/handlers.go` outside the migrated paths
  (pending-input prompts, `/newtask` / `/remind` / `/note` flows).
- Free-text worker replies: the worker (Muse) answers in the
  language of the user's message; the bridge does not translate
  those.
- `FocusStatsPanel`, notes/archive panels, group/topic panels.

## Adding a string

1. Add a `"section.key": {"fa…", "en…"}` pair to `lang/lang.go`.
2. Render it with `lang.T(l, key)` (format via `fmt.Sprintf`
   at the call site). Never inline a user-facing literal in a
   handler — pass `l` down from `b.Lang()` instead.
3. `lang_test.go` fails the build if a key's two sides are
   identical (except `*.spaces` and the `identicalOK` allowlist
   for emoji+number-only buttons) or either side is empty.
4. Update this file: move the surface from "Still Persian" to
   "Migrated".

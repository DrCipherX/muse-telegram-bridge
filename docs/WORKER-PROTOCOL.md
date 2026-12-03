# پروتکل ورکر — هاست Muse چطور نوبت‌های تلگرام را جواب می‌دهد

> **English version below** — نسخهٔ انگلیسی پایین است.

رانر (`musebridge run`) فقط حمل‌ونقل است: تلگرام را long-poll می‌کند، به‌ازای
هر پیام یک فایل JSON در `<live-dir>/inbox/` می‌اندازد و جواب‌های
`<live-dir>/outbox/` را به تلگرام برمی‌گرداند. **جواب‌دادن کار یک ورکر جداست.**
این سند قراردادی است که هاست ورکر باید پیاده کند تا هر نصب Muse بتواند مغز
پشت بریج باشد.

پیاده‌سازی مرجع: [`scripts/poll-worker.sh`](../scripts/poll-worker.sh) — پولر
عمومی مینیمال در همین repo. (ورکر هوک/کرون روی هاست اصلی، `telegram-inbox.sh`
+ گیت‌وی، در این repo نیست؛ ببینید RELEASE-CHECKLIST).

## پوشه‌ها (همه زیر live-dir)

| مسیر | کاربرد |
|---|---|
| `inbox/msg-<update_id>.json` | یک پیام تازهٔ کاربر (رکورد زیر را ببینید) |
| `inbox/claimed-msg-<update_id>.json` | همان رکورد، بعد از claim ورکر |
| `outbox/reply-<update_id>.json` | جواب ورکر؛ رانر آن را می‌فرستد |
| `sent/reply-<update_id>.json` | رانر فایل‌های جواب‌داده‌شده را به اینجا می‌برد |
| `progress-<update_id>.json` | وضعیت زندهٔ ورکر برای کارت ⏳ |
| `state.json` | وضعیت مشترک (`owner_chat_id`، `cancelled`، صف‌ها، `lang`) |
| `transcript.md` | سابقهٔ گفت‌وگو، append-only (سشن `main`؛ وگرنه `transcript-<session>.md`) |

## رکورد inbox

```json
{"update_id": 570038953, "chat_id": 123456789, "text": "...",
 "date": 1796291926, "from": "CIPHER", "session": "main", "message_id": 823}
```

نکته‌ها: رکورد در مسیر بیدارباش **متن پیام را ندارد** — ورکر متن را فقط با
claim کردن و خواندن فایل می‌فهمد. `message_id` ممکن است نباشد (مثلاً رکوردهای
چرخهٔ پیشنهاد فعالانه). رکوردهای `[دکمه] <action>` لمس دکمه‌اند؛
`[صف کار — تسک #N] <text>` اعزام تسک صف‌اند؛ `[بازی با Muse: <name>] ...`
نوبت بازی را شروع می‌کند؛ `[پنل: <kind>]` پنل زندهٔ اپ را باز می‌کند.

## نوبت، قدم‌به‌قدم

۱. **اول چک کهنه‌بودن.** اگر `sent/reply-<update_id>.json` یا
   `outbox/reply-<update_id>.json` از قبل هست، نوبت قبلاً جواب داده شده
   (بیدارباش تکراری): یک خط به ترنسکریپت اضافه کن که بیدارباش کهنه رد شد، و
   تمام. هیچ کار دیگری نکن.
۲. **claim اتمیک.** اگر `inbox/claimed-<basename>` از قبل هست، ورکر دیگری
   صاحب نوبت است — کامل عقب بنشین، هرگز روی آن `mv` نکن. وگرنه
   `mv inbox/msg-<id>.json inbox/claimed-msg-<id>.json` **و در همان دستور**
   `progress-<update_id>.json` را بنویس (پایین را ببینید). claim بدون فایل
   progress بعد از ~۱۵ ثانیه مرده پس گرفته می‌شود؛ claim زنده با progress
   تازه ~۱۲۰ ثانیه امن است.
۳. **چک لغو.** `state.json` را بخوان؛ اگر `update_id` رکورد در `cancelled`
   بود، بی‌صدا بایست: فایل progress را پاک کن، پرچم را بردار، فایل claimed
   را پاک کن، چیزی نفرست.
۴. **کار.** ~۴۰ خط آخر ترنسکریپت سشن را برای کانتکست بخوان، کاری که پیام
   می‌خواهد را انجام بده (تسک‌ها در `tasks.json`؛ وضعیت بازی‌ها در
   `claude_games.json`؛ صف‌ها در `tasks.json` + `state.json`).
۵. **پیشرفت (کارت ⏳ زنده).** `progress-<update_id>.json` را اتمیک بازنویسی
   کن (فایل موقت + rename) در شروع و در هر قدم واقعی، در نوبت‌های طولانی
   حداقل هر ۳۰ ثانیه:
   ```json
   {"text": "قدم فعلی", "steps": [{"t": "...", "s": "doing|todo|done"}],
    "started": 1796291929, "ts": 1796291929, "update_id": 570038953}
   ```
   یک فایل به‌ازای هر نوبت — هرگز `progress.json` مشترک. هرگز اسکریپت
   پس‌زمینهٔ «نگهبان» که آن را تازه کند نساز؛ بعد از نوبتت زنده می‌ماند و
   زنده‌بودن نوبت‌های بعدی را خراب می‌کند.
۶. **پیش از جواب، فایل claimed را دوباره بخوان:** ممکن است کاربر وسط نوبت
   جمله‌های `[پیام تکمیلی]: ...` اضافه کرده باشد — در همان جواب پوشش‌شان بده.
۷. **جواب** با نوشتن `outbox/reply-<update_id>.json`:
   ```json
   {"chat_id": 123456789, "text": "...", "reply_to": 823}
   ```
   اختیاری: `"parse_mode": "html"`، `"buttons": [[{"text": "...",
   "action": "..."}]]`، `"file": "/abs/path"` (فرستادن فایل)،
   `"task_done": 12` (برای اعزام صف — رانر تسک را done می‌کند و تسک بعدی
   همان پروژه را اعزام می‌کند). پیش از نوشتن جواب دوباره `cancelled` را چک کن.
۸. **تمام.** تبادل (متن کاربر + جواب) را به ترنسکریپت سشن اضافه کن و فایل
   claimed را پاک کن.

## زنجیرهٔ صف (اختیاری، به‌ازای هر تسک یک بیدارباش صرفه‌جویی می‌کند)

در اعزام `[صف کار — تسک #N]`، بعد از جواب با `"task_done": N`، ورکر می‌تواند
**فقط در همان پروژه** زنجیره کند: `project_id` تسک #N را در `tasks.json`
ببین؛ اگر تسک دیگری در همان پروژه `queued` است، آن را `running` +
`dispatched_at: now` کن، انجامش بده، با `"task_done"` خودش جواب بده و تکرار
کن. هرگز به صف پروژهٔ دیگر زنجیره نکن؛ وقتی هیچی `queued` نیست، وقتی
`queue_active` در `state.json` خاموش است، یا وقتی تسک ورودی کاربر می‌خواهد،
بایست.

## قوانین ایمنی ورکرها

- هرگز توکن ربات را چاپ یا لاگ نکن؛ فقط در `token.txt` (0600) است.
- هرگز نوبتی که claim نکردی کار نکن؛ هرگز برای `update_id`ای که مال تو نیست
  جواب ننویس.
- هرگز از بیرون مسیر outbox نفرست (رانر مالک dedup و sent registry است) —
  جز ارسال مستقیم به سبک `tgsend` برای به‌روزرسانی زندهٔ وسط نوبت، که هرگز
  نباید جواب نهایی را تکرار کند.
- زبان جواب: زبان انتخاب‌شدهٔ کاربر (`state.json` → `lang`: ‏`"fa"` یا
  `"en"`؛ نبودن یعنی فارسی). رشته‌های کاربرپسند در پکیج `lang` جدول‌بندی
  شده‌اند (`lang.T(lang, key)`) — در هندلرها رشتهٔ خام ننویس. متن خود کاربر
  و ورودی‌اش همیشه به همان زبان خودش جواب داده می‌شود.

---

# Worker protocol — how a Muse host answers Telegram turns

The runner (`musebridge run`) is only the transport: it polls Telegram,
drops one JSON file per message into `<live-dir>/inbox/`, and flushes
`<live-dir>/outbox/` back to Telegram. **Answering is a separate worker's
job.** This document is the contract a worker host must implement so any
Muse installation can be the brain behind the bridge.

Reference implementation: [`scripts/poll-worker.sh`](../scripts/poll-worker.sh) —
the minimal generic poller in this repo. (The hook/cron worker on the
original host, `telegram-inbox.sh` + gateway, is not in this repo — see
RELEASE-CHECKLIST).

## Directories (all under the live dir)

| Path | Purpose |
|---|---|
| `inbox/msg-<update_id>.json` | one new user message (see record below) |
| `inbox/claimed-msg-<update_id>.json` | the same record, after a worker claims it |
| `outbox/reply-<update_id>.json` | the worker's answer; the runner sends it |
| `sent/reply-<update_id>.json` | the runner moves answered files here |
| `progress-<update_id>.json` | the worker's live status for the ⏳ card |
| `state.json` | shared state (`owner_chat_id`, `cancelled`, queues) |
| `transcript.md` | append-only chat history (session `main`; `transcript-<session>.md` otherwise) |

## Inbox record

```json
{"update_id": 570038953, "chat_id": 123456789, "text": "...",
 "date": 1796291926, "from": "CIPHER", "session": "main", "message_id": 823}
```

Notes: the record carries **no** message text in the wake path — the worker
learns the text only by claiming and reading the file. `message_id` may be
absent (e.g. proactive-cycle records). `[دکمه] <action>` records are button
taps; `[صف کار — تسک #N] <text>` records are queued-task dispatches;
`[بازی با Muse: <name>] ...` starts a game turn; `[پنل: <kind>]` opens a
live app panel.

## The turn, step by step

1. **Stale check first.** If `sent/reply-<update_id>.json` or
   `outbox/reply-<update_id>.json` already exists, the turn was already
   answered (duplicate wake): append one line to the transcript noting the
   skipped stale wake, and stop. Do nothing else.
2. **Claim atomically.** If `inbox/claimed-<basename>` already exists,
   another worker owns the turn — stand down entirely, never `mv` over it.
   Otherwise `mv inbox/msg-<id>.json inbox/claimed-msg-<id>.json` **and in
   the same command** write `progress-<update_id>.json` (see below). A claim
   with no progress file is reclaimed as dead after ~15s; a live claim
   with fresh progress is safe for ~120s.
3. **Cancel check.** Read `state.json`; if the record's `update_id` is in
   `cancelled`, stop silently: delete the progress file, remove the flag,
   delete the claimed file, send nothing.
4. **Work.** Read the last ~40 lines of the session transcript for context,
   do what the message asks (tasks live in `tasks.json`; games state in
   `claude_games.json`; queues in `tasks.json` + `state.json`).
5. **Progress (live ⏳ card).** Overwrite `progress-<update_id>.json`
   atomically (temp file + rename) at start and at each real step, at
   least every 30s on long turns:
   ```json
   {"text": "قدم فعلی", "steps": [{"t": "...", "s": "doing|todo|done"}],
    "started": 1796291929, "ts": 1796291929, "update_id": 570038953}
   ```
   One file per turn — never a shared `progress.json`. Never build a
   background "keeper" script that refreshes it; it outlives the turn and
   corrupts later turns' liveness.
6. **Re-read the claimed file** before answering: the user may have appended
   `[پیام تکمیلی]: ...` lines mid-turn — cover them in the same answer.
7. **Answer** by writing `outbox/reply-<update_id>.json`:
   ```json
   {"chat_id": 123456789, "text": "...", "reply_to": 823}
   ```
   Optional: `"parse_mode": "html"`, `"buttons": [[{"text": "...",
   "action": "..."}]]`, `"file": "/abs/path"` (send a file back),
   `"task_done": 12` (for a queue dispatch — the runner marks the task done
   and dispatches the next task of the same project). Re-check `cancelled`
   before writing the answer.
8. **Finish.** Append the exchange (user text + reply) to the session
   transcript and delete the claimed inbox file.

## Queue chaining (optional, saves a wake per task)

On a `[صف کار — تسک #N]` dispatch, after answering with `"task_done": N`,
the worker may chain within the **same project only**: find task #N's
`project_id` in `tasks.json`; if another task in that project is `queued`,
set it `running` + `dispatched_at: now`, do it, answer it with its own
`"task_done"`, and repeat. Never chain into another project's queue; stop
when none is `queued`, when `state.json`'s `queue_active` is false, or
when a task needs the user's input.

## Safety rules for workers

- Never print or log the bot token; it lives only in `token.txt` (0600).
- Never work a turn you did not claim; never write an answer for an
  `update_id` you do not own.
- Never send from outside the outbox path (the runner owns dedup and the
  sent registry) — except `tgsend`-style direct sends for mid-turn live
  updates, which must never repeat the final answer.
- Reply language: the owner's selected language (`state.json` → `lang`:
  `"fa"` or `"en"`; absent means Persian). User-facing strings are
  tabled in the `lang` package (`lang.T(lang, key)`) — never inline a raw
  literal in a handler. The user's own text is always answered in the
  language they wrote it in.

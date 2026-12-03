# Muse Bridge — میوز بریج

> **نام ریپو: `muse-telegram-bridge`** — راهی برای وصل کردن Muse به تلگرام.

**Muse Bridge** رباتی تلگرامی است که **Muse** (دستیار شخصی) را به تلگرام وصل
می‌کند: پیام می‌دی، Muse جواب می‌ده؛ تسک، پروژه، یادآوری، عادت، چت‌های جدا،
بازی، دیجست صبح و شب — همه از تلگرام.

متن‌باز است (MIT) و **self-hosted**: هرکسی می‌تواند ربات خودش را بالا بیاورد
و Muse خودش را به تلگرام وصل کند. هیچ سرور مرکزی، هیچ اکانت اشتراکی، هیچ
هزینه‌ای نیست — توکن و داده‌ها فقط روی ماشین خودت می‌مانند.

> **وضعیت: نسخهٔ ۰٫۶٫۴۱** — برای یک کاربر (owner) کاملاً کار می‌کند و در حال
> استفادهٔ روزانه است (تست‌های Go سبز). برای انتشار عمومی، فهرست کارهای
> باقی‌مانده در [RELEASE-CHECKLIST.md](RELEASE-CHECKLIST.md) است.

> **🌐 دوزبانه:** بریج فارسی و انگلیسی حرف می‌زند. نصب تازه با انگلیسی شروع
> می‌کند؛ با `/lang` یا دکمهٔ «🌐 زبان / Language» در منو می‌توانی عوضش کنی.
> زبان انتخاب‌شده در `state.json` (فیلد `lang`) ذخیره می‌شود.

## 📬 تماس با سازنده

باگ، پیشنهاد یا نظری برای بهتر شدن بریج داری؟ به سازنده بگو:

- **گروه پشتیبانی:** https://t.me/group_cipher
- **پیام مستقیم:** [سازنده در تلگرام](tg://user?id=5508154883)

همین تماس آخر راهنمای داخل ربات (`/help`) هم هست.

## این repo چیست و چه چیزی نیست

این repo **رانر Go** است: long-poll تلگرام، گیت owner/pairing، منوها و پنل‌ها،
صف کار، دیجست، بازی‌ها، و پروتکل فایلی ورکر.

معماری دو تکه است:

```
Telegram  ⇄  musebridge run (این repo)  ⇄  فایل‌های live-dir  ⇄  ورکر Muse
                                     inbox/msg-<id>.json → claim → خواندن
                                     outbox/reply-<id>.json ← نوشتن جواب
```

- **رانر** (این repo) پیام‌ها را می‌گیرد، در `inbox/` می‌گذارد و جواب‌های
  `outbox/` را می‌فرستد. مغز متفکر نیست.
- **ورکر Muse** نوبت‌ها را انجام می‌دهد: فایل inbox را claim می‌کند، پیام را
  می‌خواند، کار را انجام می‌دهد و جواب را در `outbox/` می‌نویسد. در نصب
  مرجع، ورکر را یک هاستِ Muse (با هوک/کرون بیدارباش) اجرا می‌کند — یعنی
  برای استفاده، به جایی نیاز داری که Muse بتواند روی همین ماشین نوبت اجرا
  کند. پروتکل فایلی در [docs/WORKER-PROTOCOL.md](docs/WORKER-PROTOCOL.md)
  مستند است تا هر هاستی بتواند ورکر خودش را پیاده کند. یک هاست مرجع مینیمال
  هم هست: [`scripts/poll-worker.sh`](scripts/poll-worker.sh) که `inbox/` را
  می‌بیند و به‌ازای هر رکوردِ claimشده دستور ورکر تو را اجرا می‌کند (سربرگ
  همان فایل را ببین).

## نصب سریع

```sh
git clone https://github.com/YOUR-USERNAME/muse-telegram-bridge ~/workspace/muse-bridge
cd ~/workspace/muse-bridge
./install.sh
# بعد توکن ربات را در ~/workspace/muse-bridge-data/token.txt بگذار
# و سرویس را استارت کن — جزئیات پایین.
```

پیش‌نیاز: **Go 1.24+** و یک ربات تلگرام (از [@BotFather](https://t.me/BotFather)
با `/newbot`؛ توکن را نگه دار).

### قدم‌به‌قدم

1. **ساخت:**
   ```sh
   ./install.sh   # باینری musebridge + پوشهٔ داده + یونیت systemd کاربر
   ```
   نصب تازه زبان پیش‌فرض را انگلیسی می‌گذارد (`"lang": "en"` در
   `state.json`)؛ بعد از اتصال با `/lang fa` فارسی می‌شود.
2. **توکن:** توکن BotFather را در `~/workspace/muse-bridge-data/token.txt`
   بگذار (فایل `0600` است؛ توکن را هرگز commit یا share نکن).
3. **شروع سرویس:**
   ```sh
   systemctl --user enable --now muse-bridge.service
   ```
4. **اتصال (pairing):** کد اتصال در
   `~/workspace/muse-bridge-data/pairing_code.txt` است (۸ کاراکتر). در
   تلگرام به ربات بفرست:
   ```
   /start <کد>
   ```
   جواب «وصل شدی ✅» می‌آید و از آن به بعد فقط تو (owner) می‌توانی با ربات
   حرف بزنی. کد بعد از اتصال عوض می‌شود.
5. **تست:** `/menu` را بفرست — منوی ۶ دسته باید بیاید.

### به‌روزرسانی خودکار

`install.sh` یک کرون می‌سازد که هر ۶ ساعت `scripts/check-update.sh` را
اجرا می‌کند: اگر نسخهٔ تازه‌ای در گیت‌هاب باشد، `pull` می‌کند (فقط
fast-forward — تغییرهای محلی تو دست نمی‌خورد)، بیلد تازه می‌سازد و سرویس
را ری‌استارت می‌کند. لاگ در `~/workspace/muse-bridge-data/update.log`
است. برای خاموش‌کردن: `MUSE_BRIDGE_NO_AUTO_UPDATE=1 ./install.sh` را
بزن یا خط کرون را از `crontab -e` بردار. نصب از tarball (بدون git)
خودکار آپدیت نمی‌شود — چون چیزی برای `pull` کردن نیست.

### جستجوی اینلاین (اختیاری)

در BotFather روی رباتت `/setinline` را بزن تا `@your-bot متن` در هر چتی
تسک‌ها و یادداشت‌ها را بگردد.

## چه چیزی داخل live-dir است

`~/workspace/muse-bridge-data/` (داده‌های تو — **هرگز** در git نیست):

| فایل/پوشه | چیست |
|---|---|
| `token.txt` (0600) | توکن ربات — فقط همین‌جا |
| `pairing_code.txt` (0600) | کد اتصال یک‌بارمصرف |
| `state.json` | owner، تنظیمات (`lang`)، صف، لغوها |
| `inbox/` ، `outbox/` ، `sent/` | پیام‌های ورودی/جواب‌ها |
| `tasks.json` ، `transcript.md` | تسک‌ها و سابقهٔ گفت‌وگو |
| `backup/` | بک‌آپ‌های شبانه |

## دستورها

`/menu` — منوی اصلی · `/tasks` — تسک‌ها · `/today` — خلاصهٔ امروز ·
`/week` — نمای هفته · `/remind` — یادآوری · `/habit` — عادت ·
`/projects` — پروژه‌ها · `/queue` — صف کار · `/lang` — تغییر زبان ·
`/help` — راهنمای کامل
(راهنما داخل ربات، به زبان انتخاب‌شده، با دکمه‌های صفحه‌بندی است).

## توسعه

```sh
go test ./...        # همهٔ تست‌ها
go vet ./... && gofmt -l .
go build -o musebridge .
```

`PLAN.md` و `RUNNER.md` لاگ ساخت مرحله‌به‌مرحلهٔ نسخه‌های قبلی‌اند (تاریخچهٔ
پروژه، نه راهنمای نصب).

## حریم خصوصی

- تک‌کاربره by design: فقط یک owner. پیام‌های بقیه drop می‌شوند.
- توکن فقط از `token.txt` خوانده می‌شود و هرگز لاگ نمی‌شود (خطاها sanitize
  می‌شوند).
- داده‌ها فایل‌های JSON/Markdown ساده روی ماشین خودت‌اند؛ رمزنگاری دیسک با
  خودت است.
- جزئیات کامل در [docs/PRIVACY.md](docs/PRIVACY.md).

---

## English

Muse Bridge connects **Muse**, your personal AI assistant, to Telegram:
tasks, projects, reminders, habits, separate chats, games, morning/evening
digests — all from Telegram.

It is open source (MIT) and **self-hosted**: anyone can run their own bot
and connect their own Muse to Telegram. No central server, no shared
account, no cost — the token and the data stay only on your own machine.

> **Status: version 0.6.41** — fully working for a single user (owner) and
> in daily use (Go tests green). For the public release, the remaining work
> is in [RELEASE-CHECKLIST.md](RELEASE-CHECKLIST.md).

> **🌐 Bilingual:** the bridge speaks Persian and English. A fresh install
> starts in English; switch anytime with `/lang` or the «🌐 Language / زبان»
> button in the menu. The choice is stored in `state.json` (the `lang`
> field).

### 📬 Contact the author

Found a bug, or have an idea to make the bridge better? Tell the author:

- **Support group:** https://t.me/group_cipher
- **Direct message:** [the author on Telegram](tg://user?id=5508154883)

The same contact is at the end of the in-bot guide (`/help`).

### What this repo is, and what it is not

This repo is the **Go runner**: Telegram long-polling, the owner/pairing
gate, menus and panels, the work queue, digests, games, and the file
protocol for the worker.

The architecture has two parts:

```
Telegram  ⇄  musebridge run (this repo)  ⇄  live-dir files  ⇄  Muse worker
                                     inbox/msg-<id>.json → claim → read
                                     outbox/reply-<id>.json ← write answer
```

- **Runner** (this repo) receives messages, drops them in `inbox/`, and
  sends the answers from `outbox/`. It is not the brain.
- **Muse worker** does the turns: it claims the inbox file, reads the
  message, does the work, and writes the answer in `outbox/`. In the
  reference install, a Muse host (wake hook/cron) runs the worker — so to
  use it you need a place where Muse can run turns on the same machine.
  The file protocol is documented in
  [docs/WORKER-PROTOCOL.md](docs/WORKER-PROTOCOL.md) so any host can
  implement its own worker. A minimal reference host is included:
  [`scripts/poll-worker.sh`](scripts/poll-worker.sh) watches `inbox/` and
  runs your worker command per claimed record (see its header).

### Quick install

```sh
git clone https://github.com/YOUR-USERNAME/muse-telegram-bridge ~/workspace/muse-bridge
cd ~/workspace/muse-bridge
./install.sh
# then put the bot token in ~/workspace/muse-bridge-data/token.txt
# and start the service — details below.
```

Prerequisites: **Go 1.24+** and a Telegram bot (from
[@BotFather](https://t.me/BotFather) with `/newbot`; keep the token).

#### Step by step

1. **Build:**
   ```sh
   ./install.sh   # musebridge binary + data dir + systemd user unit
   ```
   A fresh install defaults the language to English (`"lang": "en"` in
   `state.json`); after pairing, `/lang fa` switches to Persian.
2. **Token:** put the BotFather token in
   `~/workspace/muse-bridge-data/token.txt` (the file is `0600`; never
   commit or share the token).
3. **Start the service:**
   ```sh
   systemctl --user enable --now muse-bridge.service
   ```
4. **Pairing:** the pairing code is in
   `~/workspace/muse-bridge-data/pairing_code.txt` (8 characters). Send it
   to the bot in Telegram:
   ```
   /start <code>
   ```
   You get a «connected ✅» reply, and from then on only you (the owner)
   can talk to the bot. The code rotates after pairing.
5. **Test:** send `/menu` — the 6-category menu should appear.

#### Automatic updates

`install.sh` installs a cron job that runs
`scripts/check-update.sh` every 6 hours: if a newer version is on
GitHub, it pulls (fast-forward only — your local changes are never
touched), rebuilds, and restarts the service. The log is in
`~/workspace/muse-bridge-data/update.log`. To switch it off, run
`MUSE_BRIDGE_NO_AUTO_UPDATE=1 ./install.sh` or remove the cron line
with `crontab -e`. A tarball install (no git) never auto-updates —
there is nothing to pull from.

#### Inline search (optional)

In BotFather, run `/setinline` on your bot so `@your-bot text` searches
tasks and notes in any chat.

### What is inside the live dir

`~/workspace/muse-bridge-data/` (your data — **never** in git):

| File/dir | What it is |
|---|---|
| `token.txt` (0600) | bot token — only here |
| `pairing_code.txt` (0600) | one-time pairing code |
| `state.json` | owner, settings (`lang`), queues, cancellations |
| `inbox/`, `outbox/`, `sent/` | incoming messages / answers |
| `tasks.json`, `transcript.md` | tasks and conversation history |
| `backup/` | nightly backups |

### Commands

`/menu` — main menu · `/tasks` — tasks · `/today` — today summary ·
`/week` — week view · `/remind` — reminder · `/habit` — habit ·
`/projects` — projects · `/queue` — work queue · `/lang` — change language ·
`/help` — full guide
(the in-bot guide is in the selected language, with paging buttons).

### Development

```sh
go test ./...        # all tests
go vet ./... && gofmt -l .
go build -o musebridge .
```

`PLAN.md` and `RUNNER.md` are the step-by-step build logs of earlier
versions (project history, not install docs).

### Privacy

- Single-user by design: only one owner. Messages from anyone else are
  dropped.
- The token is only read from `token.txt` and never logged (errors are
  sanitized).
- Data is plain JSON/Markdown files on your own machine; disk encryption is
  up to you.
- Full details in [docs/PRIVACY.md](docs/PRIVACY.md).

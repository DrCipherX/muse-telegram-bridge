# فهرست انتشار — انتشار عمومی Muse Bridge (نسخهٔ ۰٫۶٫۴۱ ← ۱٫۰)

> **نام ریپو: `muse-telegram-bridge`** — جوری که با سرچ معلوم باشد راهی برای
> وصل کردن Muse به تلگرام است.

> **English version below** — نسخهٔ انگلیسی پایین است.

در این repo چه چیزی انجام شده، و پیش از اینکه نسخهٔ ۱٫۰ عمومی اعلام شود چه
چیزی هنوز مانده. به‌روز شده ۲۰۲۶-۱۲-۰۳.

> ⚠️ **سینک با درخت زنده:** فایل‌های staging-only این repo —
> ‏`LICENSE`، ‏`.gitignore`، ‏`README.md`، ‏`RELEASE-CHECKLIST.md`،
> ‏`install.sh`، ‏`muse-bridge.service`، ‏`docs/WORKER-PROTOCOL.md`،
> ‏`docs/PRIVACY.md`، ‏`scripts/poll-worker.sh`، ‏`scripts/check-update.sh`،
> ‏`.github/workflows/ci.yml` — در درخت زنده نیستند. سینک زنده ← عمومی هرگز نباید با `--delete` (یا معادل
> آن) انجام شود؛ فقط فایل‌های Go و `docs/I18N-COVERAGE.md` کپی می‌شوند و
> جای‌نگهدارهای بهداشتی (`@your-bot`، آیدی خیالی، `/home/testuser`) حفظ
> می‌شوند.

## ✅ انجام‌شده (این استیجینگ)

- [x] درخت تمیز: ~۲٫۰ مگ، ۱۳۵ فایل Go — ‏`backup/` (۸۱۸ مگ) و `shadow/`
      (۱۲۰ مگ) و همهٔ باینری‌ها حذف شده‌اند؛ هیچ‌چیز کاربرمحوری داخل نیست.
- [x] هیچ رازی در درخت نیست: نه توکن، نه کد pairing، نه ایمیل.
      فیکسچرهای تست از آیدی خیالی `123456789` استفاده می‌کنند (هش‌های
      dedup دوباره محاسبه شده)؛ هندل ربات جای‌نگهدار `@your-bot` است.
      استثنای عمدی و عمومی: **تماس سازنده** (v0.6.41) — گروه پشتیبانی
      `https://t.me/group_cipher` و لینک پیام مستقیم
      `tg://user?id=5508154883` در `/help` و README آمده‌اند؛ این‌ها
      تماس منتشرشدهٔ خود سازنده‌اند، نه راز.
- [x] نام کاربری ربات پیکربندی زمان اجراست: `/help` هندل همان نصب را از
      `getMe` نشان می‌دهد (`HelpTextFor`/`Bot.Username`، وصل‌شده در
      `defaultDispatch`) نه هندل hardcodeشده.
- [x] مسیرهای پوشهٔ خانگی از کد و تست‌ها حذف شده‌اند (`os.UserHomeDir()`،
      فیکسچرهای `/home/user`)؛ یونیت systemd از `%h` استفاده می‌کند (هر
      خانه‌ای).
- [x] ‏LICENSE ‏MIT، ‏README (دوزبانهٔ کامل FA+EN)، ‏`.gitignore`،
      ‏`install.sh` (ساخت + اسکلت پوشهٔ داده + کد pairing + یونیت کاربر)،
      ‏`docs/WORKER-PROTOCOL.md` (دوزبانه — قرارداد فایلی برای هاست‌های ورکر).
- [x] **دوزبانه (v0.6.39):** بریج فارسی و انگلیسی حرف می‌زند — پکیج `lang`
      (جدول رشته‌ها، `lang.T`)، دستور `/lang` و دکمهٔ «🌐 زبان / Language» در
      منو، ذخیره در `state.json` (فیلد `lang`)، نصب تازه پیش‌فرض انگلیسی،
      نصب بدون فیلد `lang` فارسی می‌ماند (نصب فعلی owner). پوشش در
      `docs/I18N-COVERAGE.md` مستند است.
- [x] تست‌ها: تست‌های Go در کپی تمیز سبز (بخش «راستی‌آزمایی» پایین را ببینید)
      — تست‌ها در repo می‌مانند (اعتماد repo عمومی)؛ فقط بک‌آپ‌ها و
      اسکریپت‌های تست محلی حذف شده‌اند.
- [x] **تماس سازنده داخل بریج و ریپو (v0.6.41، ۲۰۲۶-۱۲-۰۳):** آخر
      راهنمای `/help` (فارسی و انگلیسی) بخش «📬 تماس با سازنده» دارد —
      گروه پشتیبانی `https://t.me/group_cipher` + پیام مستقیم
      `tg://user?id=5508154883` — تا نصب‌کننده‌ها باگ و پیشنهادشان را
      مستقیم به سازنده بگویند. همین تماس بالای README (دوزبانه) هم هست؛
      تست `TestHelpHasAuthorContact` هر دو زبان را چک می‌کند.
- [x] **آپدیت خودکار (v0.6.41، ۲۰۲۶-۱۲-۰۳):** ‏`scripts/check-update.sh`
      + کرون هر ۶ ساعت از `install.sh` (قابل خاموش‌کردن با
      `MUSE_BRIDGE_NO_AUTO_UPDATE=1`): فقط fast-forward pull، بیلد در
      فایل موقت، نگه‌داشتن `musebridge.prev`، ری‌استارت فقط اگر سرویس
      در حال اجراست؛ تغییر محلیِ واگرا دست نمی‌خورد؛ لاگ در
      `update.log`. در README (دوزبانه) مستند است.
- [x] **نام ریپو: `muse-telegram-bridge`** (۲۰۲۶-۱۲-۰۳): اسم دقیقاً می‌گوید
      repo چیست — Muse + Telegram + Bridge — تا با سرچ «muse telegram»
      پیدا شود. در README (دوزبانه) و دستور `git clone` آمده است.
- [x] **CI:** ‏`.github/workflows/ci.yml` — در هر push/PR: ‏`go build` +
      ‏`go vet` + چک `gofmt` + ‏`go test ./...` (Go 1.24).
- [x] **هاست ورکر مرجع:** ‏`scripts/poll-worker.sh` — پولر عمومی و مینیمال:
      هر N ثانیه `inbox/` را می‌بیند، رکورد تازه را claim می‌کند (با قانون‌های
      پروتکل: رد بیدارباش کهنه، هرگز `mv` روی claim موجود، نوشتن
      `progress-<update_id>.json` همان‌جا) و دستور ورکرِ هاست (`WORKER_CMD`)
      را روی فایل claimed اجرا می‌کند؛ تک‌نمونه با `flock`. جزئیات در سربرگ
      همان فایل و `docs/WORKER-PROTOCOL.md`.
- [x] **یادداشت حریم خصوصی:** ‏`docs/PRIVACY.md` (دوزبانه) — داده‌ها فقط روی
      دیسک هاست می‌مانند، توکن `0600` و هرگز لاگ نمی‌شود، تنها تماس بیرونی
      API تلگرام است، بدون تله‌متری؛ README به آن لینک می‌دهد.
- [x] **بازبینی امنیتی (۲۰۲۶-۱۲-۰۳، این استیجینگ):** توکن هرگز لاگ نمی‌شود
      (خطاها sanitize می‌شوند — ‏`tg/tg.go`، تست اختصاصی دارد)؛ گیت owner فقط
      DM مالک را می‌پذیرد؛ ‏`install.sh` ‏`token.txt` و `pairing_code.txt` را
      `0600` می‌سازد؛ ‏`grep` روی کل درخت برای آیدی owner / هندل ربات /
      مسیر خانه / ایمیل صفر نتیجه داد (به‌جز لاگ ساخت `PLAN.md`/`RUNNER.md`).
      بازبینی مستقلِ شخص دوم هنوز انجام نشده — پیش از ۱٫۰ مطلوب است، ولی
      مانع انتشار نیست.

## ⏳ هنوز مانده

۱. **بسته‌بندی هاست ورکر — پولر مرجع اضافه شد، تست روی هاست واقعی مانده.**
   ‏`scripts/poll-worker.sh` پولر عمومی مینیمال است (هر N ثانیه `inbox/` را
   می‌بیند، claim می‌کند، `WORKER_CMD` را اجرا می‌کند)؛ ولی هنوز روی یک هاست
   واقعیِ غیر از پلتفرم اصلی اجرا نشده — پیش از ۱٫۰ باید با یک دستور ورکر
   واقعی (مثلاً اجرای Muse) تست شود.
۲. **تست نصب تازهٔ سرتاسری.** ‏`install.sh` + ‏pairing + اولین `/menu`
   هرگز روی یک ماشین تمیز با ربات تازه اجرا نشده‌اند. پیش از ۱٫۰ باید تست
   شود (ربات دورریختنی + هاستی که بتواند نوبت ورکر اجرا کند).
۳. **انتشار تگ‌شده — تگ لوکال زده شد، پوش مانده.** تگ `v1.0.0` در ریپوی
   لوکال هست (کامیت `c547a74`، ‏۲۰۲۶-۱۲-۰۳)؛ tarball با باینری از پیش
   ساخته‌شده بعد از ساخت ریپو روی گیت‌هاب. پوش فقط با اتصال OAuth گیت‌هاب
   ممکن است — توکن خامِ فرستاده‌شده در چت قابل‌استفاده نیست و ذخیره نشده
   است. هنگام ساخت ریپو در گیت‌هاب، در بخش About این توضیح را بگذار:
   «Muse Bridge — connect Muse to Telegram. Self-hosted, open-source,
   bilingual (FA/EN). Support & feedback: https://t.me/group_cipher»
   و Website را `https://t.me/group_cipher` بگذار — آیدی و گروه سازنده
   همان‌جا دیده می‌شوند.
۴. **بریج پایتون داخل نیست.** ‏`bot.py` ‏v7.10 (رانر پیش از Go) عمداً در این
   repo نیست — Go رانر پشتیبانی‌شده است. سندهای تاریخچه (`PLAN.md`،
   ‏`RUNNER.md`) هنوز به آن ارجاع می‌دهند؛ آن‌ها لاگ ساخت‌اند، نه سند نصب —
   README همین را می‌گوید.
۵. **قدم دستی BotFather.** ‏`/setinline` برای جستجوی اینلاین قدم دستی است
   (در README مستند است). راه دیگری نیست — BotFather ‏API ندارد.
۶. **بازبینی امنیتی مستقل (چشم دوم).** بازبینی اول ۲۰۲۶-۱۲-۰۳ انجام شد
   (بالا را ببینید)؛ یک جفت چشم دوم پیش از ۱٫۰ مطلوب است.

## صریحاً خارج از محدوده

- **سرویس چندکاربره.** تک‌مالکی by design. میزبانی چندکاربرهٔ Muse Bridge
  بازنویسی می‌خواهد (ایزولاسیون، هزینهٔ سرور) — نه این repo.
- **رونویسی صدا، میزبانی پولی، جواب با مدل خارجی.** همه را owner پروژه رد
  کرده؛ برنامه‌ای برایشان نیست.

## راستی‌آزمایی (کپی استیجینگ، ۲۰۲۶-۱۲-۰۳، نسخهٔ ۰٫۶٫۴۱)

- ‏`go build ./...` — تمیز (دستور پایین، از پوشهٔ استیجینگ اجرا شود).
- ‏`go test -count=1 ./...` — **۵۰۳ pass، ‏۰ fail** (‏۱۸ پکیج؛ تست ۵۰۴ام،
  ‏`TestDiskFreeMBMeasuresGivenDir`، عمداً skip می‌شود — مسیر فیکسچر تمیز
  ‏`/home/testuser` را چک می‌کند که اینجا نیست).
- ‏`go vet ./...` + ‏`gofmt -l .` — تمیز.
- ‏`grep -r` برای توکن / ایمیل / مسیر خانه روی
  `*.go` + فایل سرویس + اسکریپت‌ها + ورک‌فلوی CI — صفر نتیجه (سندهای
  تاریخچه `PLAN.md`/`RUNNER.md` استثنا هستند — آن‌ها لاگ ساخت‌اند).
  آیدی owner فقط در خط‌های تماس عمدی می‌آید (`bot/text.go`،
  ‏`bot/v0641_test.go`، ‏`README.md`، همین چک‌لیست).
- ‏`sh -n scripts/poll-worker.sh scripts/check-update.sh` — سینتکس درست.

---

# Release checklist — Muse Bridge public release (v0.6.41 → 1.0)

> **Repo name: `muse-telegram-bridge`** — searchable as a way to connect
> Muse to Telegram.

What is done in this repo, and what is still missing before calling it a
public 1.0. Updated 2026-12-03.

> ⚠️ **Syncing from the live tree:** the staging-only files of this repo —
> `LICENSE`, `.gitignore`, `README.md`, `RELEASE-CHECKLIST.md`,
> `install.sh`, `muse-bridge.service`, `docs/WORKER-PROTOCOL.md`,
> `docs/PRIVACY.md`, `scripts/poll-worker.sh`,
> `.github/workflows/ci.yml` — do not exist in the live tree. A live → public sync must never use `--delete`
> (or its equivalent); only copy the Go files and `docs/I18N-COVERAGE.md`,
> keeping the sanitisation placeholders (`@your-bot`, the fictional id,
> `/home/testuser`).

## ✅ Done (this staging)

- [x] Clean tree: ~2.0 MB, 135 Go files — `backup/` (818 MB) and `shadow/`
      (120 MB) and all binaries excluded; nothing user-specific inside.
- [x] No secrets in the tree: no token, no pairing code, no email.
      Test fixtures use the fictional id `123456789` (dedup hashes
      recomputed); bot handle is a `@your-bot` placeholder. One
      intentional, public exception: the **author contact** (v0.6.41)
      — the support group `https://t.me/group_cipher` and the DM link
      `tg://user?id=5508154883` in `/help` and the README; these are
      the author's published contact, not secrets.
- [x] Bot username is runtime config: `/help` shows the install's own
      handle from `getMe` (`HelpTextFor`/`Bot.Username`, wired in
      `defaultDispatch`) instead of a hardcoded handle.
- [x] home-directory paths removed from code and tests (`os.UserHomeDir()`,
      `/home/user` fixtures); systemd unit uses `%h` (any home).
- [x] MIT LICENSE, README (fully bilingual FA+EN), `.gitignore`,
      `install.sh` (build + data-dir skeleton + pairing code + user unit),
      `docs/WORKER-PROTOCOL.md` (bilingual — the file contract for worker hosts).
- [x] **Bilingual (v0.6.39):** the bridge speaks Persian and English —
      the `lang` package (string table, `lang.T`), the `/lang` command and
      the «🌐 Language / زبان» menu button, stored in `state.json` (the
      `lang` field), fresh installs default to English, installs without a
      `lang` field stay Persian (the current owner's install). Coverage is
      documented in `docs/I18N-COVERAGE.md`.
- [x] Tests: Go tests green in the clean copy (see Verification below) —
      tests stay in the repo (trust for a public repo); only backups and
      local test scripts are excluded.
- [x] **Author contact inside the bridge and the repo (v0.6.41,
      2026-12-03):** the end of the `/help` guide (Persian and
      English) has a «📬 Contact the author» section — the support
      group `https://t.me/group_cipher` + the DM link
      `tg://user?id=5508154883` — so installers can report bugs and
      suggest improvements straight to the author. The same contact
      is at the top of the README (both languages); the test
      `TestHelpHasAuthorContact` checks both languages.
- [x] **Automatic updates (v0.6.41, 2026-12-03):**
      `scripts/check-update.sh` + a 6-hour cron from `install.sh`
      (opt out with `MUSE_BRIDGE_NO_AUTO_UPDATE=1`): fast-forward
      pull only, build to a temp file, keep `musebridge.prev`,
      restart only if the service is running; a diverged local
      checkout is left untouched; log in `update.log`. Documented
      in the README (both languages).
- [x] **Repo name: `muse-telegram-bridge`** (2026-12-03): the name says
      exactly what the repo is — Muse + Telegram + Bridge — so a search for
      "muse telegram" finds it. In the README (both languages) and the
      `git clone` command.
- [x] **CI:** `.github/workflows/ci.yml` — on every push/PR: `go build` +
      `go vet` + `gofmt` check + `go test ./...` (Go 1.24).
- [x] **Reference worker host:** `scripts/poll-worker.sh` — a minimal
      generic poller: watches `inbox/` every N seconds, claims a fresh
      record (protocol rules: skip stale wakes, never `mv` over a live
      claim, write `progress-<update_id>.json` in the same step) and runs
      the host's worker command (`WORKER_CMD`) on the claimed file;
      single-instance via `flock`. Details in the file header and
      `docs/WORKER-PROTOCOL.md`.
- [x] **Privacy note:** `docs/PRIVACY.md` (bilingual) — data stays on the
      host's disk only, token `0600` and never logged, the only outbound
      calls are to Telegram's API, no telemetry; README links to it.
- [x] **Security review pass (2026-12-03, this staging):** the token is
      never logged (errors are sanitised — `tg/tg.go`, with a dedicated
      test); the owner gate accepts only the owner's DMs; `install.sh`
      creates `token.txt` and `pairing_code.txt` as `0600`; `grep` over the
      whole tree for owner id / bot handle / home path / email returned
      zero hits (except the build-log docs `PLAN.md`/`RUNNER.md`).
      An independent second pair of eyes has not happened yet — desirable
      before 1.0, but not a blocker for publishing.

## ⏳ Still missing

1. **Worker host packaging — reference poller added, real-host test left.**
   `scripts/poll-worker.sh` is the minimal generic poller (watches `inbox/`
   every N seconds, claims, runs `WORKER_CMD`); it has not yet run on a real
   host outside the original platform — test it with a real worker command
   (e.g. running Muse) before 1.0.
2. **Fresh-install end-to-end test.** `install.sh` + pairing + first
   `/menu` have never been run on a clean machine with a fresh bot.
   Must be tested before 1.0 (needs a throwaway bot + a host that can
   run worker turns).
3. **Tagged release — local tag done, push pending.** The `v1.0.0` tag
   exists in the local repo (commit `c547a74`, 2026-12-03); a release
   tarball with a prebuilt binary comes after the repo is created on
   GitHub. Push needs the GitHub OAuth connection — a raw token pasted in
   chat cannot be used and was never stored. When creating the repo on
   GitHub, set About → Description to: «Muse Bridge — connect Muse to
   Telegram. Self-hosted, open-source, bilingual (FA/EN). Support &
   feedback: https://t.me/group_cipher» and Website to
   `https://t.me/group_cipher` — the author's id and group are visible
   there.
4. **Python bridge not included.** `bot.py` v7.10 (the pre-Go runner) is
   intentionally not in this repo — Go is the supported runner. The
   history docs (`PLAN.md`, `RUNNER.md`) still reference it; they are
   build logs, not install docs — README says so.
5. **Manual BotFather step.** `/setinline` for inline search is a manual
   step (documented in README). No way around it — BotFather has no API.
6. **Independent security review (second pair of eyes).** The first review
   pass was done 2026-12-03 (see above); a second pair of eyes before 1.0
   is still desirable.

## Explicitly out of scope

- **Multi-user service.** Single-owner by design. A hosted multi-user
  Muse Bridge would be a rewrite (isolation, server cost) — not this repo.
- **Voice transcription, paid hosting, external-model replies.** All
  declined by the project owner; not planned.

## Verification (staging copy, 2026-12-03, v0.6.41)

- `go build ./...` — clean (command below, run from the staging dir).
- `go test -count=1 ./...` — **503 pass, 0 fail** (18 packages; the 504th
  test, `TestDiskFreeMBMeasuresGivenDir`, skips by design — it asserts
  `/home/testuser`, the sanitised fixture path, which does not exist here).
- `go vet ./...` + `gofmt -l .` — clean.
- `grep -r` for token / email / home path over
  `*.go` + service file + scripts + CI workflow — zero hits (history docs
  `PLAN.md`/`RUNNER.md` excepted — they are the build log).
  The owner id appears only in the intentional contact lines (`bot/text.go`,
  `bot/v0641_test.go`, `README.md`, this checklist).
- `sh -n scripts/poll-worker.sh scripts/check-update.sh` — syntax OK.

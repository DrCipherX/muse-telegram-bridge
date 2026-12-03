# حریم خصوصی — Privacy note

## فارسی

Muse Bridge **self-hosted** است: هیچ سرور مرکزی، هیچ حساب ابری و هیچ
ارسال داده به شخص ثالثی وجود ندارد.

- **داده‌ها کجا می‌مانند؟** همه‌چیز — ترنسکریپت گفت‌وگوها، تسک‌ها، پروژه‌ها،
  یادآوری‌ها، عادت‌ها و تنظیمات — به‌صورت فایل‌های سادهٔ JSON و Markdown روی
  دیسک همان ماشینی که بریج را اجرا می‌کند ذخیره می‌شود (پوشهٔ داده، پیش‌فرض
  `~/workspace/muse-bridge-data/`). هیچ‌کس جز کسی که به آن ماشین دسترسی دارد
  نمی‌تواند آن‌ها را بخواند.
- **توکن ربات تلگرام** فقط در `token.txt` با دسترسی `0600` نگه داشته می‌شود و
  هرگز لاگ نمی‌شود. کد pairing هم `0600` است.
- **چه چیزی به بیرون می‌رود؟** فقط درخواست‌های لازم به API تلگرام
  (`api.telegram.org`) برای دریافت و فرستادن پیام‌ها — همان چیزی که هر ربات
  تلگرامی می‌فرستد. هیچ تله‌متری، هیچ آنالیتیکس و هیچ تماس دیگری وجود ندارد.
- **بک‌آپ‌ها** روی همان ماشین ساخته می‌شوند؛ اگر ماشین را با کسی به اشتراک
  می‌گذاری، پوشهٔ داده و بک‌آپ‌ها را هم به اشتراک گذاشته‌ای — مراقب باش.
- **تک‌مالکی:** بریج فقط به پیام‌های مستقیم (DM) مالکِ paired جواب می‌دهد؛
  پیام بقیه نادیده گرفته می‌شود.

## English

Muse Bridge is **self-hosted**: no central server, no cloud account, and no
data sent to any third party.

- **Where does data live?** Everything — chat transcripts, tasks, projects,
  reminders, habits and settings — is stored as plain JSON and Markdown files
  on the disk of the machine running the bridge (the data dir, by default
  `~/workspace/muse-bridge-data/`). Only someone with access to that machine
  can read them.
- **The Telegram bot token** lives only in `token.txt` with `0600`
  permissions and is never logged. The pairing code is `0600` too.
- **What leaves the machine?** Only the requests Telegram's API needs
  (`api.telegram.org`) to receive and send messages — the same as any
  Telegram bot. No telemetry, no analytics, no other calls.
- **Backups** are made on the same machine; if you share the machine, you
  share the data dir and backups too — keep that in mind.
- **Single-owner:** the bridge only answers the paired owner's direct
  messages; everyone else is ignored.

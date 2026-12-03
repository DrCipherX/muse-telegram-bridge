// Background health jobs (v0.6.15): the low-RAM watchdog, the
// failed-outbox retry sweeper, and the monthly dry-run backup
// test. All three are cheap file reads/writes on the bridge dir,
// so they run inside the existing jobsLoop ticks — the watchdog
// tick (60s) for RAM + failed retry, the hourly tick for the
// monthly backup test.
package runner

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"time"

	"musebridge/health"
	"musebridge/reminders"
	"musebridge/shared"
	"musebridge/tasks"
)

// freeMemMB reports MemAvailable in MB through the Config seam
// (tests inject a fixed reading; live it is /proc/meminfo).
func (r *Runner) freeMemMB() int64 {
	if r.cfg.FreeMem != nil {
		return r.cfg.FreeMem()
	}
	return health.FreeMemMB()
}

// ramWatchdog is the early-warning RAM guard: when MemAvailable
// drops under RAMLowMB it frees the Go heap back to the OS at
// once (debug.FreeOSMemory) and raises one alert per cooldown
// window; when memory recovers past RAMRecoverMB the latch
// re-arms silently. A failed probe (-1) is ignored — a missing
// /proc/meminfo must not page the user.
func (r *Runner) ramWatchdog() {
	avail := r.freeMemMB()
	if avail < 0 {
		return
	}
	now := r.now()
	st := health.LoadState(r.dir)
	if avail < health.RAMLowMB {
		// Free extra memory right away, on every low
		// observation — not only when the alert fires.
		debug.FreeOSMemory()
		if !st.RAMLow || now-st.LastRAMAlert >= int64(health.RAMAlertCooldown/time.Second) {
			st.RAMLow = true
			st.LastRAMAlert = now
			_ = health.SaveState(r.dir, st)
			appendAlert(r.dir, fmt.Sprintf("⚠️ رم آزاد کم است: %d MB — حافظهٔ اضافی خالی شد.", avail))
			r.logf("runner: low RAM alert: %d MB free", avail)
		}
		return
	}
	if st.RAMLow && avail > health.RAMRecoverMB {
		st.RAMLow = false
		_ = health.SaveState(r.dir, st)
		r.logf("runner: RAM recovered: %d MB free", avail)
	}
}

// diskFreeMB reports free disk in MB through the Config seam
// (tests inject a fixed reading; live it is statfs on the bridge
// dir — not "/", whose small overlay cried wolf).
func (r *Runner) diskFreeMB() int64 {
	if r.cfg.DiskFree != nil {
		return r.cfg.DiskFree()
	}
	return health.DiskFreeMB(r.dir)
}

// diskWatchdog is the low-disk early warning (v0.6.20, thresholds
// recalibrated v0.6.21), the same latch/cooldown shape as the RAM
// watchdog: alert once per cooldown while free disk stays under
// DiskLowMB (1 GB), re-arm silently once it recovers past
// DiskRecoverMB (2 GB). A failed probe (-1) is ignored — a missing
// statfs must not page the user.
func (r *Runner) diskWatchdog() {
	free := r.diskFreeMB()
	if free < 0 {
		return
	}
	now := r.now()
	st := health.LoadState(r.dir)
	if free < health.DiskLowMB {
		if !st.DiskLow || now-st.LastDiskAlert >= int64(health.DiskAlertCooldown/time.Second) {
			st.DiskLow = true
			st.LastDiskAlert = now
			_ = health.SaveState(r.dir, st)
			appendAlert(r.dir, fmt.Sprintf("⚠️ فضای آزاد دیسک کم است: %.1f GB — بک‌آپ‌های قدیمی را هرس کن یا فضا خالی کن.", float64(free)/1024))
			r.logf("runner: low disk alert: %d MB free", free)
		}
		return
	}
	if st.DiskLow && free > health.DiskRecoverMB {
		st.DiskLow = false
		_ = health.SaveState(r.dir, st)
		r.logf("runner: disk recovered: %d MB free", free)
	}
}

// retryFailedQueue re-queues parked outbox files whose backoff
// has elapsed (health.RetryFailed): a reply lost in a 429 storm
// comes back on its own instead of sitting in failed/ forever.
// It also prunes parked files that will never send again
// (v0.6.20): older than a week with no retry left, moved to
// trash/ instead of growing failed/ forever.
func (r *Runner) retryFailedQueue() {
	if retried := health.RetryFailed(r.dir, r.now()); len(retried) > 0 {
		r.logf("runner: failed retry re-queued %d file(s): %v", len(retried), retried)
	}
	if pruned := health.PruneStaleFailed(r.dir, r.now()); len(pruned) > 0 {
		r.logf("runner: failed prune moved %d stale file(s) to trash: %v", len(pruned), pruned)
	}
	// Orphaned chunk-resume sidecars (v0.6.33): a crash between
	// a doc leaving the outbox and its sidecar delete leaves
	// litter; a live doc always has its outbox file.
	if pruned := pruneChunkProgress(r.dir); len(pruned) > 0 {
		r.logf("runner: chunk-progress pruned %d orphaned file(s): %v", len(pruned), pruned)
	}
}

// monthlyBackupTest runs the dry-run restore test when the last
// one is older than BackupTestInterval (~monthly): the newest
// archive is extracted to a temp dir and its brain files are
// verified. Success is a short outbox message; failure is an
// alert (alerts.json + alert:true outbox file, quiet-gated like
// every other alert).
func (r *Runner) monthlyBackupTest() {
	st := health.LoadState(r.dir)
	now := r.now()
	if st.LastBackupTest > 0 && now-st.LastBackupTest < int64(health.BackupTestInterval/time.Second) {
		return
	}
	rep := health.TestBackup(r.dir)
	st.LastBackupTest = now
	st.LastBackupTestOK = rep.OK
	if rep.OK {
		st.LastBackupTestText = fmt.Sprintf("سالم: %s (%d فایل)", rep.Archive, rep.Files)
	} else {
		st.LastBackupTestText = "ناموفق: " + rep.Archive
	}
	_ = health.SaveState(r.dir, st)
	if rep.OK {
		r.queueRunnerMessage(
			fmt.Sprintf("backuptest-%d", now),
			fmt.Sprintf("✅ تست ماهانهٔ بازیابی بک‌آپ سالم بود: %s — %d فایل، %.2f MB. جزئیات با /backuptest",
				rep.Archive, rep.Files, rep.SizeMB),
			false)
		r.logf("runner: monthly backup test OK: %s", rep.Archive)
		return
	}
	appendAlert(r.dir, "❌ تست ماهانهٔ بازیابی بک‌آپ ناموفق بود — /backuptest رو بزن و جزئیات رو ببین.")
	r.logf("runner: monthly backup test FAILED: %+v", rep.Checks)
}

// nightlyBackupHour is the Tehran hour the nightly backup file
// is sent to the owner (03:00–03:59): deep night, so the
// document does not interrupt the day. The hourly tick runs
// once inside the window; the delivery stamp in health-state.json
// (NightlyBackupDay, written on send — not on queue) guards
// against a second send after a restart inside the same window.
const nightlyBackupHour = "03"

// maxNightlyBackupFails caps the failed delivery attempts of one
// night's backup before the failure alert fires (v0.6.22): the
// failed-queue sweeper re-queues a parked nightly-backup file
// up to 3 rounds on its own, so each park is one fail here —
// the alert means the backup really did not land tonight.
const maxNightlyBackupFails = 3

// eveningDigestHour is the Tehran hour the automatic evening
// digest is sent (23:00–23:59, v0.6.22): a short day summary
// before the quiet hours start. LastDigest23Day in
// health-state.json guards against a second send after a
// restart inside the same hour.
const eveningDigestHour = "23"

// maxNightlyBackupMB is the Bot API sendDocument ceiling: an
// archive over it cannot be sent as a document at all.
const maxNightlyBackupMB = 50

// nightlyBackupSend sends the newest bridge archive to the
// owner as a document, once per night (v0.6.20, proposal 2),
// with failure alert + retry (v0.6.22, proposal 2): the stamp
// is written only when the file is actually sent
// (nightlyBackupSent, from the flush loop), never on queue —
// a queued file that parks in failed/ is re-queued by the
// failed-queue sweeper (3 rounds, 10m/1h/6h backoff) and, once
// its parks reach maxNightlyBackupFails, the owner is alerted
// instead of the night silently passing as "sent". The Bot API
// cannot write into the user's Saved Messages directly — that
// chat belongs to the user, not the bot — so the file lands as
// a document in the owner's DM with the bot, one forward away
// from Saved Messages; the caption says so.
func (r *Runner) nightlyBackupSend() {
	now := r.now()
	if shared.TehranStr(now, "%H") != nightlyBackupHour {
		return
	}
	today := shared.TehranStr(now, "%Y-%m-%d")
	st := health.LoadState(r.dir)
	if st.NightlyBackupDay == today {
		return // already delivered tonight
	}
	if st.NightlyBackupFails >= maxNightlyBackupFails {
		if !st.NightlyBackupAlerted {
			st.NightlyBackupAlerted = true
			_ = health.SaveState(r.dir, st)
			appendAlert(r.dir, "❌ بک‌آپ شبانه فرستاده نشد — بعد از ۳ تلاش ناموفق بود؛ /backup رو بزن و دستی بفرست، یا /failed رو چک کن.")
			r.logf("runner: nightly backup: failed %d times, alerted", st.NightlyBackupFails)
		}
		return
	}
	outName := fmt.Sprintf("nightly-backup-%s.json", today)
	if _, err := os.Stat(filepath.Join(r.dir, "outbox", outName)); err == nil {
		return // already queued, awaiting send (or a retry)
	}
	if _, err := os.Stat(filepath.Join(r.dir, "sent", outName)); err == nil {
		// Sent by a previous process that died before stamping.
		r.nightlyBackupSent(outName)
		return
	}
	owner := ownerChatID(r.dir)
	if owner == 0 {
		return
	}
	archive := health.NewestBridgeArchive(r.dir)
	if archive == "" {
		// No archive at all: the backup chain itself is broken
		// (auto-backup makes one hourly when older than a day),
		// not a send failure — alert once for the night.
		if !st.NightlyBackupAlerted {
			st.NightlyBackupAlerted = true
			_ = health.SaveState(r.dir, st)
			appendAlert(r.dir, "❌ بک‌آپ شبانه فرستاده نشد: هیچ بایگانی‌ای نیست — بک‌آپ خودکار خراب است؛ /backup رو بزن.")
			r.logf("runner: nightly backup: no bridge archive to send")
		}
		return
	}
	info, err := os.Stat(archive)
	if err != nil {
		r.logf("runner: nightly backup: stat %s: %v", archive, err)
		return
	}
	if info.Size() > maxNightlyBackupMB*1024*1024 {
		appendAlert(r.dir, fmt.Sprintf("⚠️ بک‌آپ شبانه فرستاده نشد: فایل %.1f MB است و تلگرام بیش از %d MB نمی‌فرستد.",
			float64(info.Size())/(1024*1024), maxNightlyBackupMB))
		r.logf("runner: nightly backup: archive too large: %d bytes", info.Size())
		return
	}
	name := filepath.Base(archive)
	caption := fmt.Sprintf("🗄 <b>بک‌آپ شبانهٔ بریج</b> — %s\n<code>%s</code> (%.2f MB)\nفورواردش کن به Saved Messages تا یه نسخه هم پیش تو باشه. ⚠️ توش توکن بات هست؛ خصوصی نگهش دار.",
		shared.Esc(today), shared.Esc(name), float64(info.Size())/(1024*1024))
	doc := OutboxDoc{ChatID: owner, Text: caption, File: archive, ParseMode: "html"}
	data, err := json.Marshal(doc)
	if err != nil {
		r.logf("runner: nightly backup: marshal: %v", err)
		return
	}
	if err := shared.WriteFileAtomic(filepath.Join(r.dir, "outbox", outName), data, 0o644); err != nil {
		r.logf("runner: nightly backup: queue: %v", err)
		return
	}
	r.wakeFlush()
	r.logf("runner: nightly backup queued: %s", name)
}

// nightlyBackupSent records a successful nightly-backup send
// (called from the flush loop when a nightly-backup-* file
// leaves the outbox): the Tehran date is stamped as delivered
// and the night's fail count resets, so the hourly tick will
// not send it again — and a restart can no longer mistake a
// queued-but-unsent file for a delivered one.
func (r *Runner) nightlyBackupSent(name string) {
	day := strings.TrimSuffix(strings.TrimPrefix(name, "nightly-backup-"), ".json")
	if day == "" {
		return
	}
	st := health.LoadState(r.dir)
	st.NightlyBackupDay = day
	st.NightlyBackupFails = 0
	st.NightlyBackupAlerted = false
	_ = health.SaveState(r.dir, st)
	// last_backup_sent.txt stays the human-readable stamp
	// (/backup and the health report read it).
	_ = os.WriteFile(filepath.Join(r.dir, "last_backup_sent.txt"),
		[]byte(fmt.Sprintf("%d", r.now())), 0o644)
	r.logf("runner: nightly backup delivered for %s", day)
}

// nightlyBackupParked records a failed nightly-backup send
// (called from the flush loop when a nightly-backup-* file is
// parked in failed/): one fail per park — the sweeper re-queues
// the file for another round, and the alert fires from the
// hourly tick once the fails reach maxNightlyBackupFails.
func (r *Runner) nightlyBackupParked(name string) {
	if !strings.HasPrefix(name, "nightly-backup-") {
		return
	}
	st := health.LoadState(r.dir)
	st.NightlyBackupFails++
	_ = health.SaveState(r.dir, st)
	r.logf("runner: nightly backup parked (%d/%d fails): %s",
		st.NightlyBackupFails, maxNightlyBackupFails, name)
}

// eveningDigestSend sends the automatic 23:00 digest (v0.6.22,
// proposal 3): a short day summary — tasks finished today,
// open tasks, tomorrow's reminders, today's spending and focus
// minutes, one health line — before the quiet hours start.
// Once per Tehran day (LastDigest23Day); the file is stamped on
// queue, and a parked digest is re-queued by the failed-queue
// sweeper like any other outbox file, so no second copy is ever
// queued for the same night.
func (r *Runner) eveningDigestSend() {
	now := r.now()
	if shared.TehranStr(now, "%H") != eveningDigestHour {
		return
	}
	today := shared.TehranStr(now, "%Y-%m-%d")
	st := health.LoadState(r.dir)
	if st.LastDigest23Day == today {
		return
	}
	owner := ownerChatID(r.dir)
	if owner == 0 {
		return
	}
	text := eveningDigestText(r.dir, now)
	// Stamp only AFTER the queue succeeds (v0.6.33): stamping
	// first meant a failed queue still counted the digest as
	// sent for the night and it was silently lost.
	if err := r.queueRunnerMessage(fmt.Sprintf("digest23-%s", today), text, false); err != nil {
		r.logf("runner: evening digest queue failed: %v", err)
		return
	}
	st.LastDigest23Day = today
	_ = health.SaveState(r.dir, st)
	r.wakeFlush()
	r.logf("runner: evening digest queued for %s", today)
}

// eveningDigestText renders the 23:00 digest from the live
// stores (tasks, reminders, focus, health): only
// counts and short lines, no cron data — the runner has no cron
// scan, and printing "کرون‌های امروز: 0" would be a lie.
func eveningDigestText(dir string, now int64) string {
	start := shared.TehranDayStart(now)
	end := start + 86400
	var b strings.Builder
	b.WriteString(fmt.Sprintf("%s🌙 <b>دیجست شبانه — %s</b>\n",
		shared.RLM, shared.Esc(shared.JalaliStr(now, "%Y/%m/%d"))))
	doneToday, openN, overdue := 0, 0, 0
	var open []string
	var tmrTasks []string
	tmrDueN := 0
	if store, err := tasks.Open(filepath.Join(dir, "tasks.json")); err == nil {
		for _, t := range store.All() {
			switch t.Status {
			case tasks.StatusDone:
				if t.DoneAt >= start && t.DoneAt < end {
					doneToday++
				}
			case tasks.StatusOpen, tasks.StatusQueued, tasks.StatusRunning:
				openN++
				if t.Due != 0 && t.Due < start {
					overdue++
				}
				if len(open) < 5 {
					open = append(open, fmt.Sprintf("• <b>#%d</b> — %s",
						t.ID, shared.Esc(shared.Truncate(t.Text, 70))))
				}
				// Tomorrow's due tasks feed the morning preview
				// below (v0.6.22, proposal 4).
				if t.Due != 0 && end <= t.Due && t.Due < end+86400 {
					tmrDueN++
					if len(tmrTasks) < 3 {
						tmrTasks = append(tmrTasks, fmt.Sprintf("• 📋 <b>#%d</b> — %s",
							t.ID, shared.Esc(shared.Truncate(t.Text, 70))))
					}
				}
			}
		}
	}
	b.WriteString(fmt.Sprintf("\n✔️ امروز تموم شد: <b>%d</b> تسک · 📋 باز: <b>%d</b>", doneToday, openN))
	if overdue > 0 {
		b.WriteString(fmt.Sprintf(" · ⏰ %d موعد گذشته", overdue))
	}
	b.WriteString("\n")
	for _, ln := range open {
		b.WriteString(ln + "\n")
	}
	// Tomorrow's reminders.
	var tmr []string
	if rems, err := (&reminders.Store{Path: filepath.Join(dir, "reminders.json")}).Load(); err == nil {
		for _, rem := range rems {
			if end <= rem.At && rem.At < end+86400 {
				tmr = append(tmr, fmt.Sprintf("• ⏰ %s — %s",
					shared.Code(shared.TehranStr(rem.At, "%H:%M")),
					shared.Esc(shared.Truncate(rem.Text, 70))))
			}
		}
	}
	if len(tmr) > 0 {
		b.WriteString("\n<b>🌅 فردا:</b>\n")
		for _, ln := range tmr[:min(len(tmr), 5)] {
			b.WriteString(ln + "\n")
		}
	}
	// Short preview of tomorrow morning's digest (v0.6.22,
	// proposal 4): the morning digest's own headline numbers
	// for tomorrow — due tasks + reminders — so the night
	// digest already shows what the morning will open with.
	// The full preview is on demand with /digestpreview.
	b.WriteString(fmt.Sprintf("\n<b>🔍 پیش‌نمایش صبح فردا:</b> 📋 %d تسک موعد فردا · ⏰ %d یادآوری\n",
		tmrDueN, len(tmr)))
	for _, ln := range tmrTasks {
		b.WriteString(ln + "\n")
	}
	// Today's focus minutes.
	focusMin := 0
	if sessions, err := (&reminders.FocusStore{Path: filepath.Join(dir, "focus.json")}).Load(); err == nil {
		for _, s := range sessions {
			if s.Done && start <= s.Started && s.Started < end {
				focusMin += s.Minutes
			}
		}
	}
	if focusMin > 0 {
		b.WriteString(fmt.Sprintf("\n🎯 تمرکز امروز: <b>%d</b> دقیقه\n", focusMin))
	}
	rep := health.Report(dir, now)
	healthLine := fmt.Sprintf("🩺 رم آزاد: %d MB · دیسک آزاد: %d MB · صف ناموفق: %d",
		rep.FreeMemMB, rep.DiskFreeMB, rep.Failed)
	if rep.Pending > 0 {
		healthLine += fmt.Sprintf(" · پیام بی‌جواب: %d", rep.Pending)
	}
	b.WriteString("\n" + healthLine + "\n\n<i>جزئیات: /today · پیش‌نمایش صبح: /digestpreview</i>")
	return b.String()
}

// queueRunnerMessage writes one plain outbox message from the
// runner itself (health reports, not a turn reply): the flusher
// delivers it like any other outbox file. The name must be
// unique per message so a re-run does not collide. It reports
// a write failure so the caller can decide whether the message
// counts as queued (v0.6.33: the evening digest used to stamp
// "sent" before knowing the queue succeeded).
func (r *Runner) queueRunnerMessage(name, text string, alert bool) error {
	owner := ownerChatID(r.dir)
	if owner == 0 || text == "" {
		return nil
	}
	doc := OutboxDoc{ChatID: owner, Text: text, ParseMode: "html", Alert: alert}
	data, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	return shared.WriteFileAtomic(filepath.Join(r.dir, "outbox", name+".json"), data, 0o644)
}

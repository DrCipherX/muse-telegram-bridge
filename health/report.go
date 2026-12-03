package health

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"musebridge/shared"
)

// HealthReport is the one-shot /health snapshot: every number is
// read live at render time, never cached.
type HealthReport struct {
	ServiceActive bool
	MachineUptime string
	ServiceStart  string
	FreeMemMB     int64
	TotalMemMB    int64
	DiskFreeMB    int64
	Pending       int   // unclaimed inbox messages
	Claimed       int   // messages inside a worker turn
	OldestPending int64 // age of the oldest unclaimed message, -1 = none
	LastBackup    BackupInfo
	Failed        int
	HeartbeatAge  int64 // -1 = missing
	PollAge       int64 // -1 = missing
}

// Report gathers a live health snapshot for dir at now.
func Report(dir string, now int64) HealthReport {
	pending, claimed, oldest := InboxCounts(dir, now)
	return HealthReport{
		ServiceActive: ServiceActive(),
		MachineUptime: MachineUptime(),
		ServiceStart:  ServiceStart(),
		FreeMemMB:     FreeMemMB(),
		TotalMemMB:    TotalMemMB(),
		DiskFreeMB:    DiskFreeMB(dir),
		Pending:       pending,
		Claimed:       claimed,
		OldestPending: oldest,
		LastBackup:    LastBackup(dir),
		Failed:        FailedCount(dir),
		HeartbeatAge:  FileAge(filepath.Join(dir, "heartbeat.txt"), now),
		PollAge:       FileAge(filepath.Join(dir, "poll_ok.txt"), now),
	}
}

// Render formats the report as a short Persian HTML message
// (the /health reply and the morning digest's health block).
func (r HealthReport) Render() string {
	var b strings.Builder
	b.WriteString(shared.RLM + "<b>🩺 سلامت بریج</b>\n\n")
	status := "❌ غیرفعال"
	if r.ServiceActive {
		status = "✅ فعال"
	}
	b.WriteString("بریج: " + status + "\n")
	if r.MachineUptime != "" {
		b.WriteString("⏱ آپتایم سرور: " + shared.Esc(r.MachineUptime) + "\n")
	}
	if r.ServiceStart != "" {
		b.WriteString("از کی روشنه: " + shared.Esc(r.ServiceStart) + "\n")
	}
	if r.FreeMemMB >= 0 && r.TotalMemMB > 0 {
		b.WriteString(fmt.Sprintf("رم آزاد: %d از %d MB", r.FreeMemMB, r.TotalMemMB))
		if r.FreeMemMB < RAMLowMB {
			b.WriteString(" ⚠️ کم!")
		}
		b.WriteString("\n")
	} else {
		b.WriteString("رم آزاد: ؟\n")
	}
	if r.DiskFreeMB >= 0 {
		b.WriteString(fmt.Sprintf("دیسک آزاد: %d MB\n", r.DiskFreeMB))
	}
	if r.HeartbeatAge >= 0 {
		b.WriteString("ضربان: " + AgeStr(r.HeartbeatAge) + "\n")
	}
	if r.PollAge >= 0 {
		b.WriteString("آخرین دریافت از تلگرام: " + AgeStr(r.PollAge) + "\n")
	}
	if r.Pending > 0 {
		b.WriteString(fmt.Sprintf("📬 پیام بی‌جواب: %d", r.Pending))
		if r.OldestPending > 0 {
			b.WriteString(" (قدیمی‌ترین: " + AgeStr(r.OldestPending) + ")")
		}
		b.WriteString("\n")
	} else {
		b.WriteString("📬 پیام بی‌جواب: هیچی ✅\n")
	}
	if r.Claimed > 0 {
		b.WriteString(fmt.Sprintf("🔄 در حال انجام: %d\n", r.Claimed))
	}
	if r.LastBackup.Age >= 0 {
		b.WriteString("🗄 آخرین بک‌آپ: " + AgeStr(r.LastBackup.Age) + "\n")
	} else {
		b.WriteString("🗄 آخرین بک‌آپ: هنوز گرفته نشده\n")
	}
	if r.Failed > 0 {
		b.WriteString(fmt.Sprintf("📤 صف ناموفق: %d فایل (تلاش مجدد خودکار)\n", r.Failed))
	} else {
		b.WriteString("📤 صف ناموفق: خالی ✅\n")
	}
	return strings.TrimSpace(b.String())
}

// RenderBackupReport formats a dry-run restore test as a short
// Persian HTML message (the /backuptest reply and the monthly
// auto-test report).
func RenderBackupReport(rep BackupReport) string {
	var b strings.Builder
	if rep.OK {
		b.WriteString(shared.RLM + "✅ <b>تست بازیابی بک‌آپ: سالم</b>\n\n")
	} else {
		b.WriteString(shared.RLM + "❌ <b>تست بازیابی بک‌آپ: مشکل دارد</b>\n\n")
	}
	if rep.Archive != "" {
		b.WriteString("آرشیو: " + shared.Code(rep.Archive) + "\n")
		b.WriteString(fmt.Sprintf("حجم: %.2f MB · %d فایل · %s\n\n", rep.SizeMB, rep.Files, shared.Code(rep.Duration.Round(100*time.Millisecond).String())))
	}
	for _, c := range rep.Checks {
		mark := "✅"
		if !c.OK {
			mark = "❌"
		}
		b.WriteString(mark + " " + shared.Esc(c.Name))
		if c.Detail != "" {
			b.WriteString(" — " + shared.Esc(c.Detail))
		}
		b.WriteString("\n")
	}
	if !rep.OK {
		b.WriteString("\nبک‌آپ خراب است؛ قبل از اینکه لازمش بشه بررسیش کن.")
	}
	return strings.TrimSpace(b.String())
}

// Package health is the bridge's self-check layer (v0.6.15): the
// dry-run backup restore test, the one-shot health report, the
// low-RAM watchdog inputs, and the failed-outbox retry queue.
//
// It is a leaf package: only stdlib + shared, no imports from bot
// or runner, so both the bot commands (/health, /backuptest,
// /failed) and the runner's background jobs can use it. Every
// probe is best-effort — a failed probe yields "؟" or -1, never an
// error that takes a reply down.
package health

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Thresholds (v0.6.15, from the user's six suggestions):
// RAMLowMB alerts when MemAvailable drops below it; RAMRecoverMB
// re-arms the alert once memory is back above it (hysteresis, so
// the warning does not flap every minute around the line).
// RAMAlertCooldown is the quiet period between repeat low-RAM
// alerts while memory stays low.
//
// Disk thresholds (v0.6.20, recalibrated v0.6.21): DiskLowMB alerts
// when free disk drops below it; DiskRecoverMB re-arms once free
// space is back above it. v0.6.20 used 10/20 GB, sized for the
// ~150 GB btrfs /home/testuser — but the runner's mount namespace
// never sees that disk: its bridge dir sits on the 7.5 GB overlay
// (live reading 7618 MB free), so 10 GB could never clear and
// disk_low latched forever, alerting every 6 h. 1/2 GB fits the
// filesystem the runner actually measures; bridge data is ~100 MB,
// so 1 GB free is still ample headroom. Disk fills slowly, so the
// repeat-alert cooldown is hours, not minutes.
const (
	RAMLowMB         = 400
	RAMRecoverMB     = 500
	RAMAlertCooldown = 30 * time.Minute

	DiskLowMB         = 1024
	DiskRecoverMB     = 2048
	DiskAlertCooldown = 6 * time.Hour
)

// FreeMemMB reads MemAvailable from /proc/meminfo, in MB; -1 when
// the file cannot be read or parsed.
func FreeMemMB() int64 {
	raw, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return -1
	}
	for _, ln := range strings.Split(string(raw), "\n") {
		f := strings.Fields(ln)
		if len(f) >= 2 && f[0] == "MemAvailable:" {
			if n, err := strconv.ParseInt(f[1], 10, 64); err == nil {
				return n / 1024
			}
		}
	}
	return -1
}

// TotalMemMB reads MemTotal from /proc/meminfo, in MB; -1 on error.
func TotalMemMB() int64 {
	raw, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return -1
	}
	for _, ln := range strings.Split(string(raw), "\n") {
		f := strings.Fields(ln)
		if len(f) >= 2 && f[0] == "MemTotal:" {
			if n, err := strconv.ParseInt(f[1], 10, 64); err == nil {
				return n / 1024
			}
		}
	}
	return -1
}

// DiskFreeMB reports free bytes on the filesystem holding dir,
// in MB; -1 on error. The bridge dir lives on the big data disk
// (/home, ~150 GB); the container root (/) is a small overlay
// (~7.5 GB) — measuring "/" cried wolf on a healthy bridge
// (v0.6.20 fix, found live minutes after deploy: the watchdog
// alerted "7.4 GB free" while the bridge disk had 143 GB free).
// An empty dir measures "/" for callers without a bridge dir.
func DiskFreeMB(dir string) int64 {
	if dir == "" {
		dir = "/"
	}
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return -1
	}
	return int64(st.Bavail * uint64(st.Bsize) / (1024 * 1024))
}

// ServiceActive reports whether the live Go runner unit is active.
// The Python unit is gone since the cutover and must not be checked.
func ServiceActive() bool {
	out, err := exec.Command("systemctl", "is-active", "telegram-bridge-go.service").Output()
	return err == nil && strings.TrimSpace(string(out)) == "active"
}

// MachineUptime returns `uptime -p` output ("up 3 days, 2 hours"),
// or "" on error.
func MachineUptime() string {
	out, err := exec.Command("uptime", "-p").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// ServiceStart returns the runner unit's ActiveEnterTimestamp, or
// "" when systemctl cannot answer.
func ServiceStart() string {
	out, err := exec.Command("systemctl", "show", "telegram-bridge-go.service",
		"-p", "ActiveEnterTimestamp", "--value").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// FileAge returns the age of path in seconds at now, or -1 when the
// file is missing/unreadable.
func FileAge(path string, now int64) int64 {
	info, err := os.Stat(path)
	if err != nil {
		return -1
	}
	return now - info.ModTime().Unix()
}

// BackupInfo is the newest bridge archive in backup/.
type BackupInfo struct {
	Name string
	Age  int64 // seconds; -1 when there is no archive
	Size int64 // bytes; -1 when unknown
}

// LastBackup finds the newest *.tar.gz in dir/backup (both the
// manual telegram-bridge-* and the auto muse-bridge-go-* prefixes).
func LastBackup(dir string) BackupInfo {
	ents, err := os.ReadDir(filepath.Join(dir, "backup"))
	if err != nil {
		return BackupInfo{Age: -1, Size: -1}
	}
	var newest time.Time
	var name string
	var size int64 = -1
	for _, e := range ents {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".tar.gz") {
			continue
		}
		if info, err := e.Info(); err == nil && info.ModTime().After(newest) {
			newest, name, size = info.ModTime(), e.Name(), info.Size()
		}
	}
	if name == "" {
		return BackupInfo{Age: -1, Size: -1}
	}
	return BackupInfo{Name: name, Age: time.Now().Unix() - newest.Unix(), Size: size}
}

// InboxCounts counts unclaimed (msg-*.json) and claimed
// (claimed-*.json) inbox records, plus the oldest unclaimed age.
func InboxCounts(dir string, now int64) (pending, claimed int, oldestPending int64) {
	ents, err := os.ReadDir(filepath.Join(dir, "inbox"))
	if err != nil {
		return 0, 0, -1
	}
	oldestPending = -1
	for _, e := range ents {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		age := FileAge(filepath.Join(dir, "inbox", e.Name()), now)
		switch {
		case strings.HasPrefix(e.Name(), "claimed-"):
			claimed++
		case strings.HasPrefix(e.Name(), "msg-"):
			pending++
			if oldestPending < 0 || age > oldestPending {
				oldestPending = age
			}
		}
	}
	return pending, claimed, oldestPending
}

// FailedCount counts parked outbox files in failed/.
func FailedCount(dir string) int {
	ents, err := os.ReadDir(filepath.Join(dir, "failed"))
	if err != nil {
		return 0
	}
	n := 0
	for _, e := range ents {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".json") {
			n++
		}
	}
	return n
}

// AgeStr renders seconds as a short Persian age ("۵ دقیقه",
// "۳ ساعت", "۲ روز"). Values are already Persian-digit safe: the
// caller formats numbers through shared.FormatInt when needed;
// this helper keeps plain digits for the health lines.
func AgeStr(secs int64) string {
	if secs < 0 {
		return "؟"
	}
	switch {
	case secs < 60:
		return "همین حالا"
	case secs < 3600:
		return strconv.FormatInt(secs/60+1, 10) + " دقیقه پیش"
	case secs < 86400:
		return strconv.FormatInt(secs/3600+1, 10) + " ساعت پیش"
	default:
		return strconv.FormatInt(secs/86400+1, 10) + " روز پیش"
	}
}

package runner

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"musebridge/health"
	"musebridge/tg"
)

// --- disk watchdog (v0.6.20) ------------------------------------

// TestDiskWatchdogAlertsOnce mirrors TestRAMWatchdogAlertsOnce:
// under DiskLowMB the watchdog raises one alert, then stays
// quiet for the cooldown window even while disk stays low.
func TestDiskWatchdogAlertsOnce(t *testing.T) {
	dir := fixtureDir(t)
	now := int64(1796133000)
	r := New(Config{LiveDir: dir, Now: func() int64 { return now }, DiskFree: func() int64 { return 512 }})
	r.diskWatchdog()
	st := health.LoadState(dir)
	if !st.DiskLow || st.LastDiskAlert != now {
		t.Fatalf("state after low disk = %+v", st)
	}
	alerts := readAlerts(t, dir)
	if len(alerts) != 1 || !strings.Contains(alerts[0], "0.5") {
		t.Fatalf("alerts = %v", alerts)
	}
	// Same reading 5 minutes later: no repeat alert.
	r.cfg.Now = func() int64 { return now + 300 }
	r.diskWatchdog()
	if got := readAlerts(t, dir); len(got) != 1 {
		t.Fatalf("repeat alert inside cooldown: %v", got)
	}
	// After the 6h cooldown: a fresh alert.
	r.cfg.Now = func() int64 { return now + 6*3600 + 60 }
	r.diskWatchdog()
	if got := readAlerts(t, dir); len(got) != 2 {
		t.Fatalf("no repeat alert after cooldown: %v", got)
	}
}

// TestDiskWatchdogRecovery: once free disk is back above
// DiskRecoverMB the latch re-arms, so the next dip alerts again.
func TestDiskWatchdogRecovery(t *testing.T) {
	dir := fixtureDir(t)
	now := int64(1796133000)
	free := int64(512)
	r := New(Config{LiveDir: dir, Now: func() int64 { return now }, DiskFree: func() int64 { return free }})
	r.diskWatchdog()
	if !health.LoadState(dir).DiskLow {
		t.Fatalf("latch not set")
	}
	free = 3 * 1024
	r.diskWatchdog()
	if health.LoadState(dir).DiskLow {
		t.Fatalf("latch not cleared after recovery")
	}
	free = 512
	r.cfg.Now = func() int64 { return now + 60 }
	r.diskWatchdog()
	if got := readAlerts(t, dir); len(got) != 2 {
		t.Fatalf("no alert after recovery + new dip: %v", got)
	}
}

// TestDiskWatchdogHealthySilent: plenty of disk means no alert
// file, no state change.
func TestDiskWatchdogHealthySilent(t *testing.T) {
	dir := fixtureDir(t)
	r := New(Config{LiveDir: dir, DiskFree: func() int64 { return 144 * 1024 }})
	r.diskWatchdog()
	if got := health.LoadState(dir); got.DiskLow {
		t.Fatalf("healthy disk latched: %+v", got)
	}
	if got := readAlerts(t, dir); len(got) != 0 {
		t.Fatalf("healthy disk alerted: %v", got)
	}
}

// TestDiskWatchdogOverlayReadingSilent (v0.6.21 regression): the
// runner's mount namespace sees the bridge dir on the 7.5 GB
// overlay, not the 150 GB btrfs — the live reading at deploy
// time was 7618 MB free. Under the v0.6.20 10 GB threshold that
// latched disk_low forever and alerted every 6 h; with the
// recalibrated 1 GB threshold it must stay silent.
func TestDiskWatchdogOverlayReadingSilent(t *testing.T) {
	dir := fixtureDir(t)
	r := New(Config{LiveDir: dir, DiskFree: func() int64 { return 7618 }})
	r.diskWatchdog()
	if got := health.LoadState(dir); got.DiskLow {
		t.Fatalf("overlay reading latched: %+v", got)
	}
	if got := readAlerts(t, dir); len(got) != 0 {
		t.Fatalf("overlay reading alerted: %v", got)
	}
}

// --- nightly backup send (v0.6.20) -------------------------------

func makeNightlyArchive(t *testing.T, dir string) string {
	t.Helper()
	stage := t.TempDir()
	if err := os.WriteFile(filepath.Join(stage, "state.json"), []byte(`{"owner_chat_id":111}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "backup"), 0o755); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(dir, "backup", "muse-bridge-go-20261202-010000.tar.gz")
	cmd := exec.Command("tar", "-czf", dest, "-C", stage, ".")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("tar: %v: %s", err, out)
	}
	return dest
}

// tehran0330 returns the unix time of 03:30 Tehran on 2026-12-02
// (= 00:00 UTC, Tehran is UTC+3:30).
func tehran0330() int64 {
	return time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC).Unix()
}

func TestNightlyBackupSend(t *testing.T) {
	dir := fixtureDir(t)
	archive := makeNightlyArchive(t, dir)
	now := tehran0330()
	// Last sent yesterday: tonight it must send.
	if err := os.WriteFile(filepath.Join(dir, "last_backup_sent.txt"),
		[]byte(fmt.Sprintf("%d", now-86400)), 0o644); err != nil {
		t.Fatal(err)
	}
	r := New(Config{LiveDir: dir, Now: func() int64 { return now }})
	r.nightlyBackupSend()
	outName := filepath.Join(dir, "outbox", "nightly-backup-2026-12-02.json")
	raw, err := os.ReadFile(outName)
	if err != nil {
		t.Fatalf("nightly outbox doc missing: %v", err)
	}
	var doc OutboxDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("unmarshal nightly doc: %v", err)
	}
	if doc.ChatID != 111 || doc.File != archive {
		t.Fatalf("nightly doc = %+v, want chat 111 file %s", doc, archive)
	}
	if !strings.Contains(doc.Text, "Saved Messages") {
		t.Fatalf("nightly caption lacks the Saved Messages note: %q", doc.Text)
	}
	// The stamp is NOT written on queue (v0.6.22): only a real
	// delivery stamps the night, so a queued-but-unsent file
	// is retried by the failed-queue sweeper instead of being
	// mistaken for delivered. last_backup_sent.txt still holds
	// yesterday until nightlyBackupSent runs.
	stamp, err := os.ReadFile(filepath.Join(dir, "last_backup_sent.txt"))
	if err != nil || strings.TrimSpace(string(stamp)) != fmt.Sprintf("%d", now-86400) {
		t.Fatalf("stamp = %q, err = %v, want %d (unstamped until delivery)", stamp, err, now-86400)
	}
	// …so a second run in the same window sends nothing more.
	r.nightlyBackupSend()
	ents, _ := os.ReadDir(filepath.Join(dir, "outbox"))
	if len(ents) != 1 {
		t.Fatalf("outbox after second run = %d files, want 1", len(ents))
	}
	// Simulating the flush loop's delivery stamps the night,
	// and a run after that stays silent too.
	r.nightlyBackupSent("nightly-backup-2026-12-02.json")
	stamp, err = os.ReadFile(filepath.Join(dir, "last_backup_sent.txt"))
	if err != nil || strings.TrimSpace(string(stamp)) != fmt.Sprintf("%d", now) {
		t.Fatalf("stamp after delivery = %q, err = %v, want %d", stamp, err, now)
	}
	r.nightlyBackupSend()
	ents, _ = os.ReadDir(filepath.Join(dir, "outbox"))
	if len(ents) != 1 {
		t.Fatalf("outbox after delivered run = %d files, want 1", len(ents))
	}
}

func TestNightlyBackupSendSkipsDaytime(t *testing.T) {
	dir := fixtureDir(t)
	makeNightlyArchive(t, dir)
	// 10:00 Tehran: outside the 03:00 window — silence.
	now := time.Date(2026, 12, 2, 6, 30, 0, 0, time.UTC).Unix()
	r := New(Config{LiveDir: dir, Now: func() int64 { return now }})
	r.nightlyBackupSend()
	if ents, _ := os.ReadDir(filepath.Join(dir, "outbox")); len(ents) != 0 {
		t.Fatalf("daytime run queued %d file(s), want none", len(ents))
	}
}

func TestNightlyBackupSendNoArchive(t *testing.T) {
	dir := fixtureDir(t)
	r := New(Config{LiveDir: dir, Now: func() int64 { return tehran0330() }})
	r.nightlyBackupSend() // no archive: no nightly doc, but the
	// owner hears about it once (v0.6.22: a broken backup chain
	// must not pass silently as "sent").
	ents, _ := os.ReadDir(filepath.Join(dir, "outbox"))
	if len(ents) != 1 || !strings.HasPrefix(ents[0].Name(), "alert-") {
		t.Fatalf("no-archive run queued %v, want one alert file", ents)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "outbox", ents[0].Name()))
	if err != nil {
		t.Fatal(err)
	}
	var doc OutboxDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if !doc.Alert || !strings.Contains(doc.Text, "بک‌آپ شبانه") {
		t.Fatalf("no-archive alert doc = %+v", doc)
	}
	// Second run the same night: the alert is not repeated.
	r.nightlyBackupSend()
	ents, _ = os.ReadDir(filepath.Join(dir, "outbox"))
	if len(ents) != 1 {
		t.Fatalf("no-archive second run queued %d file(s), want 1", len(ents))
	}
}

// --- fast path (v0.6.20) -----------------------------------------

func fastPathMsg(chatID, fromID int64, chatType, text string) map[string]any {
	return map[string]any{
		"message_id": int64(55),
		"chat":       map[string]any{"id": chatID, "type": chatType},
		"from":       map[string]any{"id": fromID},
		"text":       text,
	}
}

func TestTryFastPath(t *testing.T) {
	dir := fixtureDir(t)
	now := int64(1796133000)
	sender := &fakeSender{}
	r := New(Config{LiveDir: dir, Now: func() int64 { return now }})
	r.sender = sender
	upd := tg.Update{UpdateID: 777, Raw: map[string]any{
		"message": fastPathMsg(111, 111, "private", "/status"),
	}}
	if !r.tryFastPath(context.Background(), upd, fastPathMsg(111, 111, "private", "/status")) {
		t.Fatalf("tryFastPath(/status) = false, want true")
	}
	if sender.messageCount() != 1 {
		t.Fatalf("sender got %d message(s), want 1", sender.messageCount())
	}
	// The exchange is in the main transcript.
	raw, err := os.ReadFile(filepath.Join(dir, "transcript.md"))
	if err != nil || !strings.Contains(string(raw), "/status") {
		t.Fatalf("transcript = %q, err = %v, want the /status exchange", raw, err)
	}
	// Non-owner, group chat, mutating command, free text:
	// all fall through (false) and send nothing.
	for _, tc := range []struct {
		name string
		msg  map[string]any
	}{
		{"non-owner", fastPathMsg(999, 999, "private", "/status")},
		{"group", fastPathMsg(111, 111, "group", "/status")},
		{"mutating", fastPathMsg(111, 111, "private", "/backup")},
		{"free-text", fastPathMsg(111, 111, "private", "سلام چطوری")},
		{"unknown-cmd", fastPathMsg(111, 111, "private", "/nosuchcmd")},
	} {
		if r.tryFastPath(context.Background(), upd, tc.msg) {
			t.Errorf("tryFastPath(%s) = true, want false", tc.name)
		}
	}
	if sender.messageCount() != 1 {
		t.Fatalf("sender got %d message(s) after rejects, want 1", sender.messageCount())
	}
}

// TestHandleUpdateFastPath: the full update path answers /status
// without dropping an inbox record (no worker wake, no ⏳).
func TestHandleUpdateFastPath(t *testing.T) {
	dir := fixtureDir(t)
	sender := &fakeSender{}
	r := New(Config{LiveDir: dir, Now: func() int64 { return 1796133000 }})
	r.sender = sender
	msg := fastPathMsg(111, 111, "private", "/menu")
	upd := tg.Update{UpdateID: 778, Raw: map[string]any{"message": msg}}
	if err := r.handleUpdate(context.Background(), upd); err != nil {
		t.Fatalf("handleUpdate: %v", err)
	}
	if sender.messageCount() != 1 {
		t.Fatalf("sender got %d message(s), want 1", sender.messageCount())
	}
	if ents, _ := os.ReadDir(filepath.Join(dir, "inbox")); len(ents) != 0 {
		t.Fatalf("inbox has %d file(s) after fast path, want none", len(ents))
	}
}

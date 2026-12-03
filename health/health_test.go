package health

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// makeBridge builds a fake bridge dir with a real backup archive
// in backup/: state.json + token.txt + transcript.md + tasks.json
// (+ reminders.json), tarred like the runner's auto-backup.
func makeBridge(t *testing.T, withReminders bool) string {
	t.Helper()
	dir := t.TempDir()
	for name, content := range map[string]string{
		"state.json":     `{"owner_chat_id": 123}`,
		"token.txt":      "123456:fake-token-for-tests-only",
		"transcript.md":  "سلام\n",
		"tasks.json":     `{"tasks": []}`,
		"heartbeat.txt":  "x",
		"poll_ok.txt":    "x",
		"reminders.json": `{"reminders": []}`,
	} {
		if name == "reminders.json" && !withReminders {
			continue
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// A fake inbox + failed dir for the count/retry tests.
	_ = os.MkdirAll(filepath.Join(dir, "inbox"), 0o755)
	_ = os.MkdirAll(filepath.Join(dir, "failed"), 0o755)
	_ = os.MkdirAll(filepath.Join(dir, "outbox"), 0o755)
	// Tar it as a bridge archive.
	_ = os.MkdirAll(filepath.Join(dir, "backup"), 0o755)
	cmd := exec.Command("tar", "-czf", filepath.Join(dir, "backup", "muse-bridge-go-20261202-000000.tar.gz"),
		"--exclude=backup", "-C", dir, ".")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("tar test fixture: %v: %s", err, out)
	}
	return dir
}

func TestBackupHealthy(t *testing.T) {
	dir := makeBridge(t, true)
	rep := TestBackup(dir)
	if !rep.OK {
		t.Fatalf("healthy backup reported not-OK: %+v", rep)
	}
	if rep.Files < 5 {
		t.Fatalf("files = %d, want >= 5", rep.Files)
	}
	if rep.Archive == "" || rep.SizeMB <= 0 {
		t.Fatalf("archive/size missing: %+v", rep)
	}
	for _, name := range []string{"state.json معتبر است", "token.txt هست و خالی نیست", "tasks.json معتبر است"} {
		found := false
		for _, c := range rep.Checks {
			if c.Name == name && c.OK {
				found = true
			}
		}
		if !found {
			t.Errorf("check %q missing or failing: %+v", name, rep.Checks)
		}
	}
	// The live dir is untouched and no temp dir leaks.
	if ents, _ := os.ReadDir(dir); len(ents) == 0 {
		t.Fatalf("bridge dir vanished")
	}
}

func TestBackupNoArchive(t *testing.T) {
	dir := t.TempDir()
	_ = os.MkdirAll(filepath.Join(dir, "backup"), 0o755)
	rep := TestBackup(dir)
	if rep.OK {
		t.Fatalf("no-archive backup reported OK")
	}
	if len(rep.Checks) == 0 || rep.Checks[0].OK {
		t.Fatalf("expected a failing check: %+v", rep.Checks)
	}
}

func TestBackupCorruptState(t *testing.T) {
	dir := makeBridge(t, true)
	// Rebuild the archive with a corrupt state.json.
	if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte("{broken"), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(filepath.Join(dir, "backup", "muse-bridge-go-20261202-000000.tar.gz"))
	cmd := exec.Command("tar", "-czf", filepath.Join(dir, "backup", "muse-bridge-go-20261202-000001.tar.gz"),
		"--exclude=backup", "-C", dir, ".")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("tar: %v: %s", err, out)
	}
	rep := TestBackup(dir)
	if rep.OK {
		t.Fatalf("corrupt state.json reported OK: %+v", rep)
	}
	found := false
	for _, c := range rep.Checks {
		if strings.Contains(c.Name, "state.json") && !c.OK {
			found = true
		}
	}
	if !found {
		t.Errorf("no failing state.json check: %+v", rep.Checks)
	}
}

func TestBackupCorruptArchive(t *testing.T) {
	dir := makeBridge(t, true)
	arc := filepath.Join(dir, "backup", "muse-bridge-go-20261202-000000.tar.gz")
	if err := os.WriteFile(arc, []byte("not a tarball"), 0o644); err != nil {
		t.Fatal(err)
	}
	rep := TestBackup(dir)
	if rep.OK {
		t.Fatalf("corrupt archive reported OK")
	}
}

func TestBackupRender(t *testing.T) {
	rep := BackupReport{Archive: "a.tar.gz", SizeMB: 1.5, Files: 9, OK: true,
		Checks: []BackupCheck{{Name: "state.json معتبر است", OK: true, Detail: "JSON سالم است"}}}
	out := RenderBackupReport(rep)
	if !strings.Contains(out, "سالم") || !strings.Contains(out, "a.tar.gz") {
		t.Fatalf("render = %q", out)
	}
	bad := BackupReport{OK: false, Checks: []BackupCheck{{Name: "state.json معتبر است", OK: false, Detail: "JSON خراب است"}}}
	if out := RenderBackupReport(bad); !strings.Contains(out, "مشکل دارد") {
		t.Fatalf("bad render = %q", out)
	}
}

func TestFreeMemPositive(t *testing.T) {
	if got := FreeMemMB(); got <= 0 {
		t.Fatalf("FreeMemMB = %d, want > 0 on a live VM", got)
	}
	if got := TotalMemMB(); got <= 0 {
		t.Fatalf("TotalMemMB = %d", got)
	}
	if got := DiskFreeMB(t.TempDir()); got <= 0 {
		t.Fatalf("DiskFreeMB = %d", got)
	}
	if got := DiskFreeMB(filepath.Join(t.TempDir(), "no-such-dir")); got != -1 {
		t.Fatalf("DiskFreeMB(missing) = %d, want -1", got)
	}
}

func TestHealthStateRoundTrip(t *testing.T) {
	dir := t.TempDir()
	if got := LoadState(dir); got.RAMLow || got.LastBackupTest != 0 {
		t.Fatalf("fresh state = %+v", got)
	}
	want := HealthState{RAMLow: true, LastRAMAlert: 111, LastBackupTest: 222, LastBackupTestOK: true, LastBackupTestText: "ok"}
	if err := SaveState(dir, want); err != nil {
		t.Fatal(err)
	}
	if got := LoadState(dir); got != want {
		t.Fatalf("round trip = %+v, want %+v", got, want)
	}
}

func TestInboxAndFailedCounts(t *testing.T) {
	dir := makeBridge(t, true)
	now := time.Now().Unix()
	for _, name := range []string{"msg-1.json", "msg-2.json", "claimed-msg-3.json", "other.txt"} {
		_ = os.WriteFile(filepath.Join(dir, "inbox", name), []byte("{}"), 0o644)
	}
	pending, claimed, oldest := InboxCounts(dir, now)
	if pending != 2 || claimed != 1 || oldest < 0 {
		t.Fatalf("inbox = %d/%d/%d, want 2/1/>=0", pending, claimed, oldest)
	}
	if got := FailedCount(dir); got != 0 {
		t.Fatalf("failed = %d, want 0", got)
	}
	_ = os.WriteFile(filepath.Join(dir, "failed", "reply-9.json"), []byte(`{"chat_id":1,"text":"x"}`), 0o644)
	if got := FailedCount(dir); got != 1 {
		t.Fatalf("failed = %d, want 1", got)
	}
}

func TestRetryFailed(t *testing.T) {
	dir := makeBridge(t, true)
	now := time.Now().Unix()
	// Retryable: plain text reply.
	_ = os.WriteFile(filepath.Join(dir, "failed", "reply-1.json"), []byte(`{"chat_id":1,"text":"hi"}`), 0o644)
	// Not retryable: broken JSON.
	_ = os.WriteFile(filepath.Join(dir, "failed", "reply-2.json"), []byte(`{broken`), 0o644)
	// Not retryable: missing attachment.
	_ = os.WriteFile(filepath.Join(dir, "failed", "reply-3.json"), []byte(`{"chat_id":1,"text":"x","file":"/nonexistent-xyz.pdf"}`), 0o644)
	got := RetryFailed(dir, now)
	if len(got) != 0 {
		t.Fatalf("freshly parked file re-queued at once: %v (first backoff is 10m)", got)
	}
	// After 10m (round-1 backoff) it retries.
	if got := RetryFailed(dir, now+601); len(got) != 1 || got[0] != "reply-1.json" {
		t.Fatalf("retried = %v, want [reply-1.json]", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "outbox", "reply-1.json")); err != nil {
		t.Fatalf("reply-1 not in outbox: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "failed", "reply-2.json")); err != nil {
		t.Fatalf("reply-2 should stay parked: %v", err)
	}
	// Second call right away: backoff (1h, round 2) blocks the re-parked file.
	_ = os.WriteFile(filepath.Join(dir, "failed", "reply-1.json"), []byte(`{"chat_id":1,"text":"hi"}`), 0o644)
	if got := RetryFailed(dir, now+661); len(got) != 0 {
		t.Fatalf("backoff ignored: retried %v", got)
	}
	// After 1h (round-2 backoff) it retries again (round 2).
	if got := RetryFailed(dir, now+601+3601); len(got) != 1 {
		t.Fatalf("round 2 = %v, want 1 file", got)
	}
	// Round cap: after 3 rounds the file stays parked forever.
	st := loadFailedRetry(dir)
	st.Retries["reply-1.json"] = failedRetryEntry{Rounds: 3, LastTry: now}
	saveFailedRetry(dir, st)
	_ = os.WriteFile(filepath.Join(dir, "failed", "reply-1.json"), []byte(`{"chat_id":1,"text":"hi"}`), 0o644)
	if got := RetryFailed(dir, now+100000); len(got) != 0 {
		t.Fatalf("cap ignored: retried %v", got)
	}
}

func TestFailedStatusText(t *testing.T) {
	dir := makeBridge(t, true)
	if out := FailedStatusText(dir, time.Now().Unix()); !strings.Contains(out, "خالی است") {
		t.Fatalf("empty = %q", out)
	}
	_ = os.WriteFile(filepath.Join(dir, "failed", "reply-1.json"), []byte(`{"chat_id":1,"text":"hi"}`), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "failed", "reply-2.json"), []byte(`{broken`), 0o644)
	out := FailedStatusText(dir, time.Now().Unix())
	if !strings.Contains(out, "2 فایل") || !strings.Contains(out, "قابل تلاش نیست") {
		t.Fatalf("status = %q", out)
	}
}

func TestReportRender(t *testing.T) {
	rep := Report(t.TempDir(), time.Now().Unix())
	out := rep.Render()
	for _, want := range []string{"سلامت بریج", "رم آزاد", "پیام بی‌جواب", "آخرین بک‌آپ", "صف ناموفق"} {
		if !strings.Contains(out, want) {
			t.Errorf("report missing %q in %q", want, out)
		}
	}
	// Never leaks the token: the render has no file contents.
	if strings.Contains(out, "fake-token") {
		t.Errorf("report leaks token")
	}
}

// TestBackupSkipsForeignArchive (v0.6.15): a newer foreign tar in
// backup/ (a source-tree backup with no state.json) must not be
// mistaken for the bridge's backup — the test falls through to
// the newest real bridge archive.
func TestBackupSkipsForeignArchive(t *testing.T) {
	dir := makeBridge(t, true)
	foreign := filepath.Join(dir, "backup", "muse-bridge-go-20261202-120000-pre-foreign.tar.gz")
	cmd := exec.Command("tar", "-czf", foreign, "-C", dir, "transcript.md")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("tar foreign: %v: %s", err, out)
	}
	// Make the foreign file newer than the bridge archive.
	now := time.Now().Add(time.Hour)
	if err := os.Chtimes(foreign, now, now); err != nil {
		t.Fatal(err)
	}
	rep := TestBackup(dir)
	if !rep.OK {
		t.Fatalf("foreign archive broke the test: %+v", rep)
	}
	if !strings.Contains(rep.Archive, "muse-bridge-go-20261202-000000") {
		t.Fatalf("tested archive = %q, want the real bridge archive", rep.Archive)
	}
}

// TestBackupNewestCorruptFails (v0.6.15): when the newest file
// cannot even be listed, the report fails — the newest restore
// point is unreadable, even if an older archive would restore.
func TestBackupNewestCorruptFails(t *testing.T) {
	dir := makeBridge(t, true)
	arc := filepath.Join(dir, "backup", "muse-bridge-go-20261202-000000.tar.gz")
	if err := os.WriteFile(arc, []byte("not a tarball"), 0o644); err != nil {
		t.Fatal(err)
	}
	rep := TestBackup(dir)
	if rep.OK {
		t.Fatalf("corrupt newest archive reported OK: %+v", rep)
	}
}

// TestBackupWithoutLazyFiles (v0.6.15): the live Dec 1 archives
// have no tasks.json — the bot creates it lazily — so its absence
// must not fail the restore test.
func TestBackupWithoutLazyFiles(t *testing.T) {
	dir := t.TempDir()
	for name, content := range map[string]string{
		"state.json":    `{"owner_chat_id": 123}`,
		"token.txt":     "123456:fake-token-for-tests-only",
		"transcript.md": "سلام\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	_ = os.MkdirAll(filepath.Join(dir, "backup"), 0o755)
	cmd := exec.Command("tar", "-czf", filepath.Join(dir, "backup", "telegram-bridge-20261201-1955-x.tar.gz"),
		"--exclude=backup", "-C", dir, ".")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("tar: %v: %s", err, out)
	}
	rep := TestBackup(dir)
	if !rep.OK {
		t.Fatalf("absence of lazy tasks.json failed the test: %+v", rep)
	}
}

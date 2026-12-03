package runner

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"musebridge/health"
)

// TestRAMWatchdogAlertsOnce (v0.6.15): under RAMLowMB the watchdog
// frees memory and raises one alert, then stays quiet for the
// cooldown window even while memory stays low.
func TestRAMWatchdogAlertsOnce(t *testing.T) {
	dir := fixtureDir(t)
	now := int64(1796133000)
	r := New(Config{LiveDir: dir, Now: func() int64 { return now }, FreeMem: func() int64 { return 350 }})
	r.ramWatchdog()
	st := health.LoadState(dir)
	if !st.RAMLow || st.LastRAMAlert != now {
		t.Fatalf("state after low RAM = %+v", st)
	}
	alerts := readAlerts(t, dir)
	if len(alerts) != 1 || !strings.Contains(alerts[0], "350") {
		t.Fatalf("alerts = %v", alerts)
	}
	// Same reading 5 minutes later: no repeat alert.
	r.cfg.Now = func() int64 { return now + 300 }
	r.ramWatchdog()
	if got := readAlerts(t, dir); len(got) != 1 {
		t.Fatalf("repeat alert inside cooldown: %v", got)
	}
	// After the 30m cooldown: a fresh alert.
	r.cfg.Now = func() int64 { return now + 31*60 }
	r.ramWatchdog()
	if got := readAlerts(t, dir); len(got) != 2 {
		t.Fatalf("no repeat alert after cooldown: %v", got)
	}
}

// TestRAMWatchdogRecovery (v0.6.15): once memory is back above
// RAMRecoverMB the latch re-arms, so the next dip alerts again.
func TestRAMWatchdogRecovery(t *testing.T) {
	dir := fixtureDir(t)
	now := int64(1796133000)
	mem := int64(350)
	r := New(Config{LiveDir: dir, Now: func() int64 { return now }, FreeMem: func() int64 { return mem }})
	r.ramWatchdog()
	if !health.LoadState(dir).RAMLow {
		t.Fatalf("latch not set")
	}
	mem = 600
	r.ramWatchdog()
	if health.LoadState(dir).RAMLow {
		t.Fatalf("latch not cleared after recovery")
	}
	// A fresh dip alerts again (the cooldown is per-latch, not global).
	mem = 300
	r.cfg.Now = func() int64 { return now + 60 }
	r.ramWatchdog()
	if got := readAlerts(t, dir); len(got) != 2 {
		t.Fatalf("no alert after recovery + new dip: %v", got)
	}
}

// TestRAMWatchdogHealthySilent (v0.6.15): plenty of memory means
// no alert file, no state change.
func TestRAMWatchdogHealthySilent(t *testing.T) {
	dir := fixtureDir(t)
	r := New(Config{LiveDir: dir, FreeMem: func() int64 { return 1200 }})
	r.ramWatchdog()
	if got := health.LoadState(dir); got.RAMLow {
		t.Fatalf("healthy RAM latched: %+v", got)
	}
	if got := readAlerts(t, dir); len(got) != 0 {
		t.Fatalf("healthy RAM alerted: %v", got)
	}
}

// TestRetryFailedQueue (v0.6.15): a parked reply whose backoff has
// elapsed comes back to outbox/. (v0.6.33: the first backoff is
// 10m from the park time, so the parked file is aged past it.)
func TestRetryFailedQueue(t *testing.T) {
	dir := fixtureDir(t)
	parked := filepath.Join(dir, "failed", "reply-7.json")
	if err := os.WriteFile(parked,
		[]byte(`{"chat_id":111,"text":"hi"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-11 * time.Minute)
	if err := os.Chtimes(parked, old, old); err != nil {
		t.Fatal(err)
	}
	r := New(Config{LiveDir: dir})
	r.retryFailedQueue()
	if _, err := os.Stat(filepath.Join(dir, "outbox", "reply-7.json")); err != nil {
		t.Fatalf("reply-7 not re-queued: %v", err)
	}
}

// TestMonthlyBackupTest (v0.6.15): no test on record means run
// one now; the report lands in outbox and the state is stamped,
// so a second call in the same month is a no-op.
func TestMonthlyBackupTest(t *testing.T) {
	dir := fixtureDir(t)
	for name, content := range map[string]string{
		"transcript.md":  "سلام\n",
		"tasks.json":     `{"tasks": []}`,
		"reminders.json": `{"reminders": []}`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	_ = os.MkdirAll(filepath.Join(dir, "backup"), 0o755)
	cmd := exec.Command("tar", "-czf", filepath.Join(dir, "backup", "muse-bridge-go-20261202-000000.tar.gz"),
		"--exclude=backup", "-C", dir, ".")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("tar fixture: %v: %s", err, out)
	}
	now := int64(1796133000)
	r := New(Config{LiveDir: dir, Now: func() int64 { return now }})
	r.monthlyBackupTest()
	st := health.LoadState(dir)
	if st.LastBackupTest != now || !st.LastBackupTestOK {
		t.Fatalf("state after test = %+v", st)
	}
	ents, _ := os.ReadDir(filepath.Join(dir, "outbox"))
	found := false
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), "backuptest-") {
			found = true
		}
	}
	if !found {
		t.Fatalf("no monthly report in outbox: %v", ents)
	}
	// Second call: no second report.
	r.monthlyBackupTest()
	ents, _ = os.ReadDir(filepath.Join(dir, "outbox"))
	n := 0
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), "backuptest-") {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("monthly test re-ran: %d reports", n)
	}
}

// TestMonthlyBackupTestFailure (v0.6.15): with no archive at all
// the monthly run records a failure and raises an alert.
func TestMonthlyBackupTestFailure(t *testing.T) {
	dir := fixtureDir(t)
	r := New(Config{LiveDir: dir})
	r.monthlyBackupTest()
	st := health.LoadState(dir)
	if st.LastBackupTestOK || st.LastBackupTest == 0 {
		t.Fatalf("failure not recorded: %+v", st)
	}
	if got := readAlerts(t, dir); len(got) != 1 {
		t.Fatalf("no failure alert: %v", got)
	}
}

// TestBotCommandsIncludeHealth (v0.6.15): the three new commands
// are registered with BotFather, or the Telegram client never
// offers them. (v0.6.23 cleanup: the 8 removed commands must be
// absent from the list, while their canonical replacements stay.)
func TestBotCommandsIncludeHealth(t *testing.T) {
	for _, want := range []string{"health", "backuptest", "failed", "digestpreview", "proactive"} {
		found := false
		for _, c := range botCommands {
			if c.Command == want {
				found = true
			}
		}
		if !found {
			t.Fatalf("botCommands lacks /%s", want)
		}
	}
	for _, gone := range []string{"weekly", "catchup", "summary", "review", "system", "stats", "browse", "chats", "expense", "expenses", "budget", "pbudget", "pexpense", "pdeadline"} {
		for _, c := range botCommands {
			if c.Command == gone {
				t.Fatalf("botCommands still lists removed /%s (v0.6.23/v0.6.24/v0.6.25 cleanup)", gone)
			}
		}
	}
	for _, want := range []string{"today", "week", "status", "health", "doctor", "files", "topics"} {
		found := false
		for _, c := range botCommands {
			if c.Command == want {
				found = true
			}
		}
		if !found {
			t.Fatalf("botCommands lacks canonical /%s", want)
		}
	}
	if len(botCommands) != 68 {
		t.Fatalf("botCommands = %d, want 68 (76 audit + 4 new - 8 removed in v0.6.23 - 3 removed in v0.6.24 - 3 removed in v0.6.25 + 1 proactive in v0.6.27 + 1 lang in v0.6.39)", len(botCommands))
	}
}

func readAlerts(t *testing.T, dir string) []string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, "alerts.json"))
	if err != nil {
		return nil
	}
	var alerts []struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &alerts); err != nil {
		t.Fatalf("alerts.json: %v", err)
	}
	var out []string
	for _, a := range alerts {
		out = append(out, a.Text)
	}
	return out
}

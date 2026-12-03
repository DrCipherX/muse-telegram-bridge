package health

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// makeBridgeArchive tars a staging dir holding state.json into
// dir/backup/<name>: a real bridge archive for the nightly-send
// selection tests.
func makeBridgeArchive(t *testing.T, dir, name string) string {
	t.Helper()
	stage := t.TempDir()
	if err := os.WriteFile(filepath.Join(stage, "state.json"), []byte(`{"owner_chat_id":111}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "backup"), 0o755); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(dir, "backup", name)
	cmd := exec.Command("tar", "-czf", dest, "-C", stage, ".")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("tar: %v: %s", err, out)
	}
	return dest
}

// makeForeignArchive tars a dir WITHOUT state.json: it must
// never be mistaken for a bridge archive.
func makeForeignArchive(t *testing.T, dir, name string) string {
	t.Helper()
	stage := t.TempDir()
	if err := os.WriteFile(filepath.Join(stage, "notes.txt"), []byte("not a bridge"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "backup"), 0o755); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(dir, "backup", name)
	cmd := exec.Command("tar", "-czf", dest, "-C", stage, ".")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("tar: %v: %s", err, out)
	}
	return dest
}

// TestDiskFreeMBMeasuresGivenDir (v0.6.20 fix): the probe must
// measure the filesystem holding the given dir, not "/": on this
// VM / is a ~7.5 GB overlay while /home holds ~143 GB free —
// measuring "/" alerted "7.4 GB free" on a healthy bridge, and
// the alert was actually sent to the owner before the fix.
func TestDiskFreeMBMeasuresGivenDir(t *testing.T) {
	if _, err := os.Stat("/home/testuser"); err != nil {
		t.Skip("no /home/testuser on this machine")
	}
	if got := DiskFreeMB("/home/testuser"); got < 100*1024 {
		t.Fatalf("DiskFreeMB(/home/testuser) = %d MB, want > 100 GB free", got)
	}
}

// TestNewestBridgeArchive (v0.6.20): the newest bridge archive
// wins; a newer foreign tar is skipped, and an empty backup
// dir yields "".
func TestNewestBridgeArchive(t *testing.T) {
	dir := t.TempDir()
	if got := NewestBridgeArchive(dir); got != "" {
		t.Fatalf("empty backup dir: got %q, want empty", got)
	}
	want := makeBridgeArchive(t, dir, "muse-bridge-go-20261202-010000.tar.gz")
	// A newer foreign archive must not shadow the bridge one.
	foreign := makeForeignArchive(t, dir, "zzz-foreign-20261202-020000.tar.gz")
	now := time.Now()
	if err := os.Chtimes(foreign, now, now); err != nil {
		t.Fatal(err)
	}
	if got := NewestBridgeArchive(dir); got != want {
		t.Fatalf("NewestBridgeArchive = %q, want %q", got, want)
	}
}

// TestPruneStaleFailed (v0.6.20): a week-old parked file with
// no retry left (rounds exhausted, or unretryable) moves to
// trash/; a young file, or an old file with rounds left, stays.
func TestPruneStaleFailed(t *testing.T) {
	dir := t.TempDir()
	failed := filepath.Join(dir, "failed")
	if err := os.MkdirAll(failed, 0o755); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Unix()
	old := time.Unix(now-8*86400, 0)
	writeFailed := func(name, body string) {
		p := filepath.Join(failed, name)
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatal(err)
		}
	}
	// Old, rounds exhausted → pruned.
	writeFailed("old-done.json", `{"chat_id":111,"text":"x"}`)
	// Old, broken JSON (never retryable) → pruned.
	writeFailed("old-broken.json", `{broken`)
	// Old, rounds left and retryable → stays (the sweeper
	// still owns it).
	writeFailed("old-retryable.json", `{"chat_id":111,"text":"y"}`)
	// Young, rounds exhausted → stays (not stale yet).
	young := filepath.Join(failed, "young-done.json")
	if err := os.WriteFile(young, []byte(`{"chat_id":111,"text":"z"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	st := failedRetryState{Retries: map[string]failedRetryEntry{
		"old-done.json":      {Rounds: 3, LastTry: now - 8*86400},
		"old-retryable.json": {Rounds: 0},
		"young-done.json":    {Rounds: 3, LastTry: now},
	}}
	saveFailedRetry(dir, st)

	pruned := PruneStaleFailed(dir, now)
	if len(pruned) != 2 {
		t.Fatalf("pruned = %v, want [old-done.json old-broken.json]", pruned)
	}
	for _, name := range []string{"old-done.json", "old-broken.json"} {
		if _, err := os.Stat(filepath.Join(failed, name)); !os.IsNotExist(err) {
			t.Errorf("%s still in failed/", name)
		}
	}
	for _, name := range []string{"old-retryable.json", "young-done.json"} {
		if _, err := os.Stat(filepath.Join(failed, name)); err != nil {
			t.Errorf("%s missing from failed/: %v", name, err)
		}
	}
	// Pruned files land in trash/ (recoverable), and their
	// retry bookkeeping is dropped.
	ents, err := os.ReadDir(filepath.Join(dir, "trash"))
	if err != nil || len(ents) != 2 {
		t.Fatalf("trash = %v, err = %v, want 2 files", ents, err)
	}
	if st := loadFailedRetry(dir); len(st.Retries) != 2 {
		t.Fatalf("retry state after prune = %v, want 2 entries left", st.Retries)
	}
	// A second prune right away finds nothing more.
	if pruned := PruneStaleFailed(dir, now); len(pruned) != 0 {
		t.Fatalf("second prune = %v, want none", pruned)
	}
}

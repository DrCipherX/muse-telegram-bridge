package shadow

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"musebridge/bot"
)

// buildLiveFixture creates a fake live bridge dir: one task, three
// inbox records (/tasks, free text, broken JSON), one claimed file,
// a token (which must never be copied) and a sent reply for the
// /help record (used by the mismatch test via a second fixture).
func buildLiveFixture(t *testing.T) string {
	t.Helper()
	live := t.TempDir()
	now := int64(1796133000)
	b, err := bot.Open(live, func() int64 { return now })
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.Tasks.Add("خرید شیر", "", "telegram", time.Unix(now, 0)); err != nil {
		t.Fatal(err)
	}
	write := func(rel, content string) {
		t.Helper()
		p := filepath.Join(live, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("state.json", `{"owner_chat_id": 1}`)
	write("token.txt", "SECRET-TOKEN")
	write("pairing_code.txt", "SECRET-PAIRING")
	write("inbox/msg-100.json", `{"update_id": 100, "chat_id": 1, "text": "/tasks", "session": "main"}`)
	write("inbox/msg-101.json", `{"update_id": 101, "chat_id": 1, "text": "هوا امروز چطوره؟", "session": "main"}`)
	write("inbox/msg-102.json", `{"update_id": 102, "chat_id": 1, "text": "/help", "session": "main"}`)
	write("inbox/msg-103.json", `{not json`)
	write("inbox/claimed-msg-104.json", `{"update_id": 104, "chat_id": 1, "text": "/menu", "session": "main"}`)
	return live
}

func listFiles(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	_ = filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			rel, _ := filepath.Rel(dir, p)
			out = append(out, rel)
		}
		return nil
	})
	return out
}

func TestSnapshotSafety(t *testing.T) {
	live := buildLiveFixture(t)
	root := t.TempDir()

	// Destination == live, or inside live: refused.
	if err := Snapshot(live, live); err == nil {
		t.Fatal("Snapshot(live, live) must fail")
	}
	if err := Snapshot(live, filepath.Join(live, "shadow")); err == nil {
		t.Fatal("Snapshot into live dir must fail")
	}
	if err := Snapshot(live, filepath.Join(root, "snap")); err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	snap := filepath.Join(root, "snap")
	for _, banned := range []string{"token.txt", "pairing_code.txt", "inbox/claimed-msg-104.json"} {
		if _, err := os.Stat(filepath.Join(snap, banned)); !os.IsNotExist(err) {
			t.Fatalf("snapshot must never contain %s", banned)
		}
	}
	for _, want := range []string{"state.json", "tasks.json", "inbox/msg-100.json", "inbox/msg-101.json", "inbox/msg-103.json"} {
		if _, err := os.Stat(filepath.Join(snap, want)); err != nil {
			t.Fatalf("snapshot missing %s: %v", want, err)
		}
	}
	if got := CountClaimed(live); got != 1 {
		t.Fatalf("CountClaimed = %d, want 1", got)
	}
}

func TestNormalize(t *testing.T) {
	if got := Normalize("\u200f<b>سلام</b> &lt;tag&gt;  دنیا"); got != "سلام <tag> دنیا" {
		t.Fatalf("Normalize = %q", got)
	}
}

func TestCompareMatchMismatchSilent(t *testing.T) {
	goReply := bot.Reply{ChatID: 1, Text: "<b>سلام</b> دنیا"}
	py := PythonReply{UpdateID: "1", ChatID: 1, Text: "سلام دنیا"}
	if d := Compare("1", goReply, py, true); d.Kind != KindMatch {
		t.Fatalf("identical texts should match, got %s (%s)", d.Kind, d.Detail)
	}
	py.Text = "سلام ماه"
	if d := Compare("1", goReply, py, true); d.Kind != KindMismatch || d.Detail == "" {
		t.Fatalf("different texts should mismatch, got %s", d.Kind)
	}
	if d := Compare("1", goReply, py, false); d.Kind != KindGoAnsweredPythonSilent {
		t.Fatalf("no python reply should be silent, got %s", d.Kind)
	}
	// Buttons matter: same text, different actions = mismatch.
	py.Text = "سلام دنیا"
	py.Buttons = [][]struct {
		Text   string `json:"text"`
		Action string `json:"action"`
	}{{{Text: "x", Action: "menu"}}}
	if d := Compare("1", goReply, py, true); d.Kind != KindMismatch {
		t.Fatalf("different buttons should mismatch, got %s", d.Kind)
	}
}

func TestRunEndToEndTwoPhase(t *testing.T) {
	live := buildLiveFixture(t)
	root := t.TempDir()
	before := listFiles(t, live)
	now := int64(1796133000)

	// Pass 1: /tasks and /help answered (awaiting python), free
	// text deferred, broken JSON unparsable, claimed skipped.
	sum1, err := Run(Options{LiveDir: live, Root: root, RunID: "p1", Now: now})
	if err != nil {
		t.Fatalf("Run p1: %v", err)
	}
	if sum1.Records != 3 || sum1.Awaiting != 2 || sum1.Deferred != 1 || sum1.Unparsable != 1 {
		t.Fatalf("p1 summary: %+v", sum1)
	}
	if sum1.ClaimedSkipped != 1 {
		t.Fatalf("p1 claimed skipped = %d, want 1", sum1.ClaimedSkipped)
	}
	// Live dir untouched.
	after := listFiles(t, live)
	if strings.Join(before, "|") != strings.Join(after, "|") {
		t.Fatalf("live dir changed: before=%v after=%v", before, after)
	}
	if _, err := os.Stat(filepath.Join(live, "token.txt")); err != nil {
		t.Fatal("live token vanished?!")
	}
	// Would-be replies + pending entries exist; no sends anywhere.
	for _, id := range []string{"100", "102"} {
		if _, err := os.Stat(filepath.Join(root, "p1", "outbox", "reply-"+id+".json")); err != nil {
			t.Fatalf("missing would-be reply %s: %v", id, err)
		}
		if _, err := os.Stat(filepath.Join(root, "pending", "reply-"+id+".json")); err != nil {
			t.Fatalf("missing pending reply %s: %v", id, err)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "p1", "outbox", "reply-101.json")); !os.IsNotExist(err) {
		t.Fatal("deferred record must not get a would-be reply")
	}

	// Python now answers: /tasks exactly like Go (match), /help
	// differently (mismatch). The inbox records are gone (answered).
	if err := os.Remove(filepath.Join(live, "inbox", "msg-100.json")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(live, "inbox", "msg-102.json")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(live, "sent"), 0o755); err != nil {
		t.Fatal(err)
	}
	goTasks, _ := os.ReadFile(filepath.Join(root, "p1", "outbox", "reply-100.json"))
	var doc map[string]any
	if err := json.Unmarshal(goTasks, &doc); err != nil {
		t.Fatal(err)
	}
	writeSent := func(id, text string) {
		b, _ := json.Marshal(map[string]any{"chat_id": 1, "text": text})
		if err := os.WriteFile(filepath.Join(live, "sent", "reply-"+id+".json"), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeSent("100", doc["text"].(string)) // exact match
	writeSent("102", "راهنمای دیگری")      // mismatch

	sum2, err := Run(Options{LiveDir: live, Root: root, RunID: "p2", Now: now + 60})
	if err != nil {
		t.Fatalf("Run p2: %v", err)
	}
	if sum2.Matched != 1 || sum2.Mismatched != 1 {
		t.Fatalf("p2 summary: matched=%d mismatched=%d (want 1/1): %+v", sum2.Matched, sum2.Mismatched, sum2)
	}
	// Pending store drained for resolved entries.
	if ents, _ := os.ReadDir(filepath.Join(root, "pending")); len(ents) != 0 {
		t.Fatalf("pending not drained: %v", ents)
	}
	// diffs.jsonl of p2 carries both verdicts.
	diffs, err := os.ReadFile(filepath.Join(root, "p2", "diffs.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(diffs), `"kind":"match"`) || !strings.Contains(string(diffs), `"kind":"mismatch"`) {
		t.Fatalf("p2 diffs.jsonl missing verdicts: %s", diffs)
	}
}

func TestRunPendingExpiry(t *testing.T) {
	live := buildLiveFixture(t)
	root := t.TempDir()
	now := int64(1796133000)
	if _, err := Run(Options{LiveDir: live, Root: root, RunID: "p1", Now: now, PendingMaxAge: time.Hour}); err != nil {
		t.Fatalf("Run p1: %v", err)
	}
	// Two hours later, still no Python reply: both pendings expire.
	// (Inbox records are gone — Python took them — but no reply came.)
	for _, id := range []string{"100", "102"} {
		_ = os.Remove(filepath.Join(live, "inbox", "msg-"+id+".json"))
	}
	sum2, err := Run(Options{LiveDir: live, Root: root, RunID: "p2", Now: now + 2*3600, PendingMaxAge: time.Hour})
	if err != nil {
		t.Fatalf("Run p2: %v", err)
	}
	if sum2.GoAnsweredPythonSilent != 2 {
		t.Fatalf("expired pendings = %d, want 2: %+v", sum2.GoAnsweredPythonSilent, sum2)
	}
	if ents, _ := os.ReadDir(filepath.Join(root, "pending")); len(ents) != 0 {
		t.Fatalf("expired pendings not removed: %v", ents)
	}
}

func TestRunWatchBounded(t *testing.T) {
	live := buildLiveFixture(t)
	root := t.TempDir()
	sums, err := RunWatch(Options{LiveDir: live, Root: root, Now: int64(1796133000)}, 2, 0)
	if err != nil {
		t.Fatalf("RunWatch: %v", err)
	}
	if len(sums) != 2 {
		t.Fatalf("RunWatch returned %d summaries, want 2", len(sums))
	}
}

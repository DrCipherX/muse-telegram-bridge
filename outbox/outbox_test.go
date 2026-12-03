package outbox

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestReplyUID(t *testing.T) {
	cases := []struct {
		name string
		want string
		ok   bool
	}{
		{"reply-570038561.json", "570038561", true},
		{"reply-00123.json", "123", true}, // Python str(int(...)) drops leading zeros
		{"reply-0.json", "0", true},
		{"announce-x.json", "", false},
		{"reply-abc.json", "", false},
		{"reply-12.txt", "", false}, // strict now: only ".json" names are reply files (the old slicing quirk is gone — it was unreachable input)
		{"reply-.json", "", false},
		{"reply-12.json.bak", "", false},
		{"areply-12.json", "", false},
	}
	for _, c := range cases {
		got, ok := ReplyUID(c.name)
		if got != c.want || ok != c.ok {
			t.Errorf("ReplyUID(%q) = (%q, %v), want (%q, %v)", c.name, got, ok, c.want, c.ok)
		}
	}
}

func TestDedupeKeyMatchesPython(t *testing.T) {
	// Expected values computed with Python hashlib.sha1(f"{chat_id}\n{text}").
	cases := []struct {
		chat int64
		text string
		want string
	}{
		{1234567890, "سلام", "fa997495455b748b44f7bcaf9beb106220ab278e"},
		{1234567890, "test", "040b6c1dce1106cfd39a8bdfab46c139a8da7acd"},
		{123, "✅ انجام شد", "ad94f6e948dfec70c3f69a96075925507b958ae3"},
	}
	for _, c := range cases {
		if got := DedupeKey(c.chat, c.text); got != c.want {
			t.Errorf("DedupeKey(%d, %q) = %q, want %q", c.chat, c.text, got, c.want)
		}
	}
}

func TestRetryDelay(t *testing.T) {
	// Python: min(300, 3 * 2**(attempts-1)).
	cases := []struct{ attempts, want int }{
		{1, 3}, {2, 6}, {3, 12}, {4, 24}, {5, 48}, {6, 96}, {10, 300}, {0, 3},
	}
	for _, c := range cases {
		if got := RetryDelay(c.attempts); got != c.want {
			t.Errorf("RetryDelay(%d) = %d, want %d", c.attempts, got, c.want)
		}
	}
}

func TestRegistryWindow(t *testing.T) {
	dir := t.TempDir()
	reg, err := LoadRegistry(filepath.Join(dir, "sent_registry.json"))
	if err != nil {
		t.Fatal(err)
	}
	key := DedupeKey(1, "hi")
	if reg.RecentlySent(key, 1000) {
		t.Error("empty registry should not report recently sent")
	}
	if err := reg.Record(key, 1000); err != nil {
		t.Fatal(err)
	}
	if !reg.RecentlySent(key, 1000+599) {
		t.Error("should be recently sent within 600s")
	}
	if reg.RecentlySent(key, 1000+600) {
		t.Error("should NOT be recently sent at exactly 600s (Python: now-ts < 600)")
	}
	// Reload from disk: record must persist, stale entries pruned.
	reg2, err := LoadRegistry(filepath.Join(dir, "sent_registry.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !reg2.RecentlySent(key, 1000+10) {
		t.Error("recorded key must survive reload")
	}
}

// fixture builds temp outbox/sent/failed/trash dirs and a Flusher with a
// controllable clock starting at now=10000.
func fixture(t *testing.T) (*Flusher, string, *int64) {
	t.Helper()
	base := t.TempDir()
	outbox := filepath.Join(base, "outbox")
	sent := filepath.Join(base, "sent")
	failed := filepath.Join(base, "failed")
	trash := filepath.Join(base, "trash")
	for _, d := range []string{outbox, sent, failed, trash} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	reg, err := LoadRegistry(filepath.Join(base, "sent_registry.json"))
	if err != nil {
		t.Fatal(err)
	}
	now := int64(10000)
	f := NewFlusher(outbox, sent, failed, trash, reg, map[string]int64{})
	f.Now = func() int64 { return now }
	return f, outbox, &now
}

func write(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func TestProcessDuplicateReplyGoesToTrash(t *testing.T) {
	f, outbox, _ := fixture(t)
	// sent/ already has a reply for this update_id (answered before).
	write(t, f.Sent, "reply-570038561.json", `{"chat_id":1,"text":"old"}`)
	write(t, outbox, "reply-570038561.json", `{"chat_id":1,"text":"new"}`)
	act, err := f.Process("reply-570038561.json")
	if err != nil {
		t.Fatal(err)
	}
	if act != ActionSuppressDuplicate {
		t.Fatalf("action = %v, want suppress-duplicate", act)
	}
	if exists(filepath.Join(outbox, "reply-570038561.json")) {
		t.Error("duplicate must leave outbox")
	}
	entries, _ := os.ReadDir(f.Trash)
	if len(entries) != 1 || len(entries[0].Name()) < 4 || entries[0].Name()[:4] != "dup-" {
		t.Errorf("expected one dup- file in trash, got %v", entries)
	}
}

func TestProcessCancelledReplyIsDropped(t *testing.T) {
	f, outbox, _ := fixture(t)
	f.Cancelled["570038561"] = 9990
	write(t, outbox, "reply-570038561.json", `{"chat_id":1,"text":"late"}`)
	act, err := f.Process("reply-570038561.json")
	if err != nil {
		t.Fatal(err)
	}
	if act != ActionSuppressCancelled {
		t.Fatalf("action = %v, want suppress-cancelled", act)
	}
	if exists(filepath.Join(outbox, "reply-570038561.json")) {
		t.Error("cancelled reply must be removed")
	}
	if _, ok := f.Cancelled["570038561"]; ok {
		t.Error("cancelled uid must be cleared")
	}
}

func TestProcessCancelledDoesNotBlockTaskDone(t *testing.T) {
	f, outbox, _ := fixture(t)
	f.Cancelled["570038561"] = 9990
	write(t, outbox, "reply-570038561.json", `{"chat_id":1,"text":"done","task_done":5}`)
	act, err := f.Process("reply-570038561.json")
	if err != nil {
		t.Fatal(err)
	}
	if act != ActionSend {
		t.Fatalf("task_done reply must still send, got %v", act)
	}
}

func TestProcessUnparsableParksAfter30Tries(t *testing.T) {
	f, outbox, now := fixture(t)
	write(t, outbox, "broken.json", `{"chat_id": 1, "text": `) // torn JSON
	var act Action
	var err error
	for i := 0; i < 30; i++ {
		act, err = f.Process("broken.json")
		if err != nil {
			t.Fatal(err)
		}
		if i < 29 && act != ActionRetry {
			t.Fatalf("try %d: action = %v, want retry", i+1, act)
		}
		*now += 3 // past the 2s retry gate
	}
	if act != ActionParkUnparsable {
		t.Fatalf("30th try: action = %v, want park-unparsable", act)
	}
	if !exists(filepath.Join(f.Failed, "broken.json")) {
		t.Error("broken file must be parked in failed/")
	}
}

func TestProcessVanishedFileDropsAfter30Tries(t *testing.T) {
	f, _, now := fixture(t)
	var act Action
	for i := 0; i < 30; i++ {
		var err error
		act, err = f.Process("ghost.json")
		if err != nil {
			t.Fatal(err)
		}
		if i < 29 && act != ActionRetry {
			t.Fatalf("try %d: action = %v, want retry", i+1, act)
		}
		*now += 3
	}
	if act != ActionDropVanished {
		t.Fatalf("30th try: action = %v, want drop-vanished", act)
	}
}

func TestProcessTextDedupeSkipsNonReply(t *testing.T) {
	f, outbox, _ := fixture(t)
	dkey := DedupeKey(1234567890, "سلام")
	if err := f.Registry.Record(dkey, 10000); err != nil {
		t.Fatal(err)
	}
	write(t, outbox, "alert-1.json", `{"chat_id":1234567890,"text":"سلام"}`)
	act, err := f.Process("alert-1.json")
	if err != nil {
		t.Fatal(err)
	}
	if act != ActionDedupeSkip {
		t.Fatalf("action = %v, want dedupe-skip", act)
	}
	if !exists(filepath.Join(f.Sent, "alert-1.json")) {
		t.Error("deduped file must move to sent/")
	}
}

func TestProcessReplyIsNeverTextDeduped(t *testing.T) {
	f, outbox, _ := fixture(t)
	dkey := DedupeKey(1234567890, "سلام")
	if err := f.Registry.Record(dkey, 10000); err != nil {
		t.Fatal(err)
	}
	write(t, outbox, "reply-570038561.json", `{"chat_id":1234567890,"text":"سلام"}`)
	act, err := f.Process("reply-570038561.json")
	if err != nil {
		t.Fatal(err)
	}
	if act != ActionSend {
		t.Fatalf("identical reply text must still send, got %v", act)
	}
}

func TestProcessForceBypassesDedupe(t *testing.T) {
	f, outbox, _ := fixture(t)
	dkey := DedupeKey(1234567890, "سلام")
	if err := f.Registry.Record(dkey, 10000); err != nil {
		t.Fatal(err)
	}
	write(t, outbox, "alert-2.json", `{"chat_id":1234567890,"text":"سلام","force":true}`)
	act, err := f.Process("alert-2.json")
	if err != nil {
		t.Fatal(err)
	}
	if act != ActionSend {
		t.Fatalf("force must bypass dedupe, got %v", act)
	}
}

func TestMarkSentMovesAndRecords(t *testing.T) {
	f, outbox, _ := fixture(t)
	write(t, outbox, "reply-1.json", `{"chat_id":7,"text":"hi"}`)
	dkey := DedupeKey(7, "hi")
	if err := f.MarkSent("reply-1.json", dkey); err != nil {
		t.Fatal(err)
	}
	if !exists(filepath.Join(f.Sent, "reply-1.json")) {
		t.Error("MarkSent must move file to sent/")
	}
	if !f.Registry.RecentlySent(dkey, 10000) {
		t.Error("MarkSent must record the dedupe key")
	}
}

func TestNoteSendErrorBackoffAndPark(t *testing.T) {
	f, outbox, now := fixture(t)
	write(t, outbox, "alert-3.json", `{"chat_id":1,"text":"x"}`)
	// 429: no budget burned, retry after the given delay.
	act, err := f.NoteSendError("alert-3.json", true, 62)
	if err != nil {
		t.Fatal(err)
	}
	if act != ActionRetry {
		t.Fatalf("429 action = %v, want retry", act)
	}
	*now += 63
	act, err = f.Process("alert-3.json")
	if err != nil {
		t.Fatal(err)
	}
	if act != ActionSend {
		t.Fatalf("after 429 delay, action = %v, want send", act)
	}
	// Generic failures: park after 6 attempts.
	for i := 1; i <= 6; i++ {
		act, err = f.NoteSendError("alert-3.json", false, 0)
		if err != nil {
			t.Fatal(err)
		}
		if i < 6 && act != ActionRetry {
			t.Fatalf("attempt %d: action = %v, want retry", i, act)
		}
		*now += 400 // past any backoff
	}
	if act != ActionParkFailed {
		t.Fatalf("6th failure: action = %v, want park-failed", act)
	}
	if !exists(filepath.Join(f.Failed, "alert-3.json")) {
		t.Error("failed file must be parked in failed/")
	}
}

func TestRegistryCorruptIsExplicit(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "sent_registry.json")
	_ = os.WriteFile(p, []byte(`{corrupt`), 0o644)
	reg, err := LoadRegistry(p)
	if err == nil || !strings.Contains(err.Error(), "corrupt") {
		t.Fatalf("corrupt registry must be an explicit error: %v", err)
	}
	if reg == nil || reg.RecentlySent("x", 1000) {
		t.Fatal("corrupt registry must still be usable (empty)")
	}
	// And usable: recording after corruption works.
	if err := reg.Record(DedupeKey(1, "hi"), 1000); err != nil {
		t.Fatal(err)
	}
	if !reg.RecentlySent(DedupeKey(1, "hi"), 1001) {
		t.Fatal("record after corrupt load must work")
	}
}

func TestRegistryFloatTimestamps(t *testing.T) {
	// Python writes time.time() floats; Go must load them, not
	// drop the whole dedup history (live cutover bug, 2026-12-01).
	dir := t.TempDir()
	p := filepath.Join(dir, "sent_registry.json")
	key := DedupeKey(1, "hi")
	_ = os.WriteFile(p, []byte(`{"`+key+`": 1796138300.3002768}`), 0o644)
	reg, err := LoadRegistry(p)
	if err != nil {
		t.Fatalf("float timestamps must load: %v", err)
	}
	if !reg.RecentlySent(key, 1796138300+10) {
		t.Fatal("float-timestamp entry must be recently sent")
	}
	if reg.RecentlySent(key, 1796138300+601) {
		t.Fatal("float-timestamp entry must expire after 600s")
	}
}

func TestRegistryConcurrentRecord(t *testing.T) {
	dir := t.TempDir()
	reg, err := LoadRegistry(filepath.Join(dir, "sent_registry.json"))
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			for j := 0; j < 25; j++ {
				_ = reg.Record(DedupeKey(int64(n), "x"), 1000)
				_ = reg.RecentlySent(DedupeKey(int64(n), "x"), 1001)
			}
		}(i)
	}
	wg.Wait()
}

func TestProcessUnparsableIsLogged(t *testing.T) {
	f, outbox, _ := fixture(t)
	var logged []string
	f.Log = func(format string, args ...any) {
		logged = append(logged, fmt.Sprintf(format, args...))
	}
	write(t, outbox, "broken.json", `{"chat_id": 1, "text": `)
	act, err := f.Process("broken.json")
	if err != nil || act != ActionRetry {
		t.Fatalf("action = %v err = %v", act, err)
	}
	if len(logged) != 1 || !strings.Contains(logged[0], "broken.json") || !strings.Contains(logged[0], "unparsable") {
		t.Fatalf("unparsable file must be logged once on first sight: %v", logged)
	}
	// Second sighting: no second log line (no spam while retrying).
	if _, err := f.Process("broken.json"); err != nil {
		t.Fatal(err)
	}
	if len(logged) != 1 {
		t.Fatalf("retry must not re-log: %v", logged)
	}
}

func TestProcessEmptyFileParks(t *testing.T) {
	// An empty file is a half-written write, not valid JSON: it
	// rides the same ~60s budget and is then parked, never
	// silently skipped.
	f, outbox, now := fixture(t)
	write(t, outbox, "empty.json", ``)
	var act Action
	for i := 0; i < 30; i++ {
		var err error
		act, err = f.Process("empty.json")
		if err != nil {
			t.Fatal(err)
		}
		*now += 3
	}
	if act != ActionParkUnparsable {
		t.Fatalf("empty file: action = %v, want park-unparsable", act)
	}
	if !exists(filepath.Join(f.Failed, "empty.json")) {
		t.Error("empty file must be parked in failed/")
	}
}

func TestProcessNonJSONNameSkipped(t *testing.T) {
	f, outbox, _ := fixture(t)
	write(t, outbox, "reply-1.txt", `{"chat_id":1,"text":"x"}`)
	act, err := f.Process("reply-1.txt")
	if err != nil || act != ActionSkip {
		t.Fatalf("non-json: action = %v err = %v", act, err)
	}
}

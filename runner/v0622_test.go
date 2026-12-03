// Tests for v0.6.22 (msg 570038764/570038768 — "build all except
// the menu"): the post-restart flush delay, the nightly-backup
// failure alert, the 23:00 auto digest, and in-order replies.
// The /digestpreview and inline-search tests live with their own
// features (bot/handlers_test.go, TestInlineResults* below).
package runner

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"musebridge/health"
)

// --- 1) post-restart flush delay -------------------------------

// TestFlushLoopScansImmediately is the regression test for the
// v0.6.17/v0.6.20 flush delay: after a restart the outbox sat
// ~3–4 min before flushing, because the loops started only after
// the (unbounded, 30s-attempt) getMe retry loop. Since v0.6.22
// the loops start first and identity resolves in the background,
// so the first flush scan must run at once — here the ticker is
// an hour away, yet the file is sent within 200 ms.
func TestFlushLoopScansImmediately(t *testing.T) {
	dir := fixtureDir(t)
	r, sender := testFlusher(t, dir)
	r.cfg.ScanInterval = time.Hour
	writeJSONFile(t, filepath.Join(dir, "outbox", "reply-1.json"), map[string]any{
		"chat_id": 111, "text": "فوری",
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { r.flushLoop(ctx); close(done) }()
	time.Sleep(200 * time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("flushLoop did not stop after cancel")
	}
	if got := sender.count("sendMessage") + sender.count("sendMessageReply"); got != 1 {
		t.Fatalf("sent = %d, want 1: the first scan must run at once, not after a tick (calls=%v)", got, sender.calls)
	}
}

// --- 2) nightly backup failure alert + retry --------------------

// TestNightlyBackupRetryAlert: three parked sends of one night's
// backup fire the failure alert exactly once; a delivered backup
// resets the night's fail count and the alert latch.
func TestNightlyBackupRetryAlert(t *testing.T) {
	dir := fixtureDir(t)
	now := tehran0330()
	r := New(Config{LiveDir: dir, Now: func() int64 { return now }})
	st := health.LoadState(dir)
	st.NightlyBackupFails = 2
	if err := health.SaveState(dir, st); err != nil {
		t.Fatal(err)
	}
	// The third parked send of the night…
	r.nightlyBackupParked("nightly-backup-2026-12-02.json")
	if got := health.LoadState(dir).NightlyBackupFails; got != 3 {
		t.Fatalf("fails after park = %d, want 3", got)
	}
	// …makes the hourly tick alert once (alert:true semantics:
	// one outbox alert file + one alerts.json entry).
	r.nightlyBackupSend()
	if got := readAlerts(t, dir); len(got) != 1 || !strings.Contains(got[0], "۳ تلاش") {
		t.Fatalf("alerts = %v, want one '۳ تلاش' alert", got)
	}
	ents, _ := os.ReadDir(filepath.Join(dir, "outbox"))
	if len(ents) != 1 || !strings.HasPrefix(ents[0].Name(), "alert-") {
		t.Fatalf("outbox = %v, want one alert file", ents)
	}
	// A second tick the same night does not repeat the alert.
	r.nightlyBackupSend()
	if got := readAlerts(t, dir); len(got) != 1 {
		t.Fatalf("second tick repeated the alert: %v", got)
	}
	// A delivered backup resets the night.
	r.nightlyBackupSent("nightly-backup-2026-12-02.json")
	got := health.LoadState(dir)
	if got.NightlyBackupFails != 0 || got.NightlyBackupAlerted || got.NightlyBackupDay != "2026-12-02" {
		t.Fatalf("state after delivery = %+v", got)
	}
}

// --- 3) 23:00 auto digest ---------------------------------------

// tehran2300 returns the unix time of 23:00 Tehran on 2026-12-02
// (= 19:30 UTC).
func tehran2300() int64 {
	return time.Date(2026, 12, 2, 19, 30, 0, 0, time.UTC).Unix()
}

// TestEveningDigestSend: at 23:00 Tehran the digest is queued
// once for the night (and carries the morning preview), a second
// run in the same hour queues nothing more.
func TestEveningDigestSend(t *testing.T) {
	dir := fixtureDir(t)
	r := New(Config{LiveDir: dir, Now: func() int64 { return tehran2300() }})
	r.eveningDigestSend()
	name := filepath.Join(dir, "outbox", "digest23-2026-12-02.json")
	raw, err := os.ReadFile(name)
	if err != nil {
		t.Fatalf("evening digest outbox doc missing: %v", err)
	}
	var doc OutboxDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.ChatID != 111 || !strings.Contains(doc.Text, "دیجست شبانه") {
		t.Fatalf("evening digest doc = %+v", doc)
	}
	if !strings.Contains(doc.Text, "پیش‌نمایش صبح") {
		t.Fatalf("evening digest lacks the morning preview section: %q", doc.Text)
	}
	if got := health.LoadState(dir).LastDigest23Day; got != "2026-12-02" {
		t.Fatalf("LastDigest23Day = %q, want 2026-12-02", got)
	}
	r.eveningDigestSend()
	ents, _ := os.ReadDir(filepath.Join(dir, "outbox"))
	if len(ents) != 1 {
		t.Fatalf("outbox after second run = %d files, want 1", len(ents))
	}
}

// TestEveningDigestSendSkipsDaytime: outside 23:00–23:59 the
// evening digest stays silent.
func TestEveningDigestSendSkipsDaytime(t *testing.T) {
	dir := fixtureDir(t)
	// 10:00 Tehran.
	now := time.Date(2026, 12, 2, 6, 30, 0, 0, time.UTC).Unix()
	r := New(Config{LiveDir: dir, Now: func() int64 { return now }})
	r.eveningDigestSend()
	if ents, _ := os.ReadDir(filepath.Join(dir, "outbox")); len(ents) != 0 {
		t.Fatalf("daytime run queued %d file(s), want none", len(ents))
	}
}

// --- 6) in-order replies ----------------------------------------

// sentTexts returns the message texts the recording sender got,
// in call order, for the send methods.
func sentTexts(s *recordingSender) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for _, c := range s.calls {
		if c.method == "sendMessage" || c.method == "sendMessageReply" {
			out = append(out, c.text)
		}
	}
	return out
}

func containsText(texts []string, want string) bool {
	for _, t := range texts {
		if strings.Contains(t, want) {
			return true
		}
	}
	return false
}

// TestFlushOrderByMtime: files leave in creation order (mtime,
// then name) even when the names sort the other way — a later
// reply must not overtake an earlier one.
func TestFlushOrderByMtime(t *testing.T) {
	dir := fixtureDir(t)
	r, sender := testFlusher(t, dir)
	writeJSONFile(t, filepath.Join(dir, "outbox", "reply-1.json"), map[string]any{
		"chat_id": 111, "text": "دوم",
	})
	writeJSONFile(t, filepath.Join(dir, "outbox", "reply-2.json"), map[string]any{
		"chat_id": 111, "text": "اول",
	})
	now := time.Unix(1700000000, 0)
	if err := os.Chtimes(filepath.Join(dir, "outbox", "reply-1.json"), now, now); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(filepath.Join(dir, "outbox", "reply-2.json"), now.Add(-120*time.Second), now.Add(-120*time.Second)); err != nil {
		t.Fatal(err)
	}
	r.flushScan(context.Background())
	got := sentTexts(sender)
	if len(got) != 2 || !strings.Contains(got[0], "اول") || !strings.Contains(got[1], "دوم") {
		t.Fatalf("send order = %v, want [اول دوم] (mtime order, not name order)", got)
	}
}

// TestFlushPerChatFIFO: when a file for a chat stays in the
// outbox (generic send failure → retry backoff), the next file
// for the SAME chat waits; another chat's file still sends. Once
// the backoff elapses the held files go out in their original
// order.
func TestFlushPerChatFIFO(t *testing.T) {
	dir := fixtureDir(t)
	r, sender := testFlusher(t, dir)
	writeJSONFile(t, filepath.Join(dir, "outbox", "reply-1.json"), map[string]any{
		"chat_id": 111, "text": "الف-اول",
	})
	writeJSONFile(t, filepath.Join(dir, "outbox", "reply-2.json"), map[string]any{
		"chat_id": 222, "text": "ب",
	})
	writeJSONFile(t, filepath.Join(dir, "outbox", "reply-3.json"), map[string]any{
		"chat_id": 111, "text": "الف-بعد",
	})
	now := time.Unix(1700000000, 0)
	for i, name := range []string{"reply-1.json", "reply-2.json", "reply-3.json"} {
		ts := now.Add(time.Duration(-120+i*60) * time.Second)
		if err := os.Chtimes(filepath.Join(dir, "outbox", name), ts, ts); err != nil {
			t.Fatal(err)
		}
	}
	sender.sendMessageOnce = errors.New("boom")
	r.flushScan(context.Background())
	// Only B left the outbox in this pass.
	ents, _ := os.ReadDir(filepath.Join(dir, "outbox"))
	if len(ents) != 2 {
		t.Fatalf("outbox after pass 1 = %v, want reply-1 + reply-3 (reply-2 sent)", ents)
	}
	if _, err := os.Stat(filepath.Join(dir, "sent", "reply-2.json")); err != nil {
		t.Fatalf("reply-2 must be in sent/: %v", err)
	}
	if got := sentTexts(sender); !containsText(got, "ب") || containsText(got, "الف-بعد") {
		t.Fatalf("pass 1 sends = %v, want only B (الف-بعد held behind الف-اول)", got)
	}
	// Past the 3s first-retry backoff: the held chat drains in
	// its original order.
	mark := len(sender.calls)
	r.flusher.Now = func() int64 { return 1700000000 + 60 }
	r.flushScan(context.Background())
	ents, _ = os.ReadDir(filepath.Join(dir, "outbox"))
	if len(ents) != 0 {
		t.Fatalf("outbox after pass 2 = %v, want empty", ents)
	}
	rest := sentTexts(&recordingSender{calls: sender.calls[mark:]})
	if len(rest) != 2 || !strings.Contains(rest[0], "الف-اول") || !strings.Contains(rest[1], "الف-بعد") {
		t.Fatalf("pass 2 sends = %v, want [الف-اول الف-بعد]", rest)
	}
}

// TestFlushStopsOn429: a rate-limited send stops the whole pass,
// so the next file cannot overtake the rate-limited one.
func TestFlushStopsOn429(t *testing.T) {
	dir := fixtureDir(t)
	r, sender := testFlusher(t, dir)
	writeJSONFile(t, filepath.Join(dir, "outbox", "reply-1.json"), map[string]any{
		"chat_id": 111, "text": "اول",
	})
	writeJSONFile(t, filepath.Join(dir, "outbox", "reply-2.json"), map[string]any{
		"chat_id": 222, "text": "دوم",
	})
	now := time.Unix(1700000000, 0)
	if err := os.Chtimes(filepath.Join(dir, "outbox", "reply-1.json"), now.Add(-60*time.Second), now.Add(-60*time.Second)); err != nil {
		t.Fatal(err)
	}
	sender.sendMessageOnce = &RateLimitedError{RetryAfter: 5}
	r.flushScan(context.Background())
	if len(sender.calls) != 1 {
		t.Fatalf("calls = %v, want exactly the rate-limited attempt", sender.calls)
	}
	if _, err := os.Stat(filepath.Join(dir, "outbox", "reply-2.json")); err != nil {
		t.Fatalf("reply-2 must still be in the outbox after a 429 stop: %v", err)
	}
}

// Tests for the flush gate (quiet-hours alert deferral) and the
// missing-attachment fallback. All file state lives in temp dirs.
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

	"musebridge/shared"
)

// alertDeferred must hold alerts inside the quiet window and while
// alerts are disabled, and let them through otherwise. No
// settings.json means quiet off, alerts on (nothing changes until
// the user enables /quiet).
func TestAlertDeferred(t *testing.T) {
	dir := t.TempDir()
	if alertDeferred(dir, 1796133000) {
		t.Fatalf("no settings.json must not defer")
	}
	settings := map[string]any{
		"quiet_enabled": true, "quiet_start": "23:00", "quiet_end": "07:00",
		"alerts_enabled": true,
	}
	if err := shared.SaveJSON(filepath.Join(dir, "settings.json"), settings); err != nil {
		t.Fatal(err)
	}
	// 2026-12-01 02:00 Tehran: inside 23:00–07:00.
	night := time.Date(2026, 12, 1, 2, 0, 0, 0, time.UTC).Unix() - shared.TehranOffset
	if !alertDeferred(dir, night) {
		t.Fatalf("02:00 Tehran must defer")
	}
	// 2026-12-01 12:00 Tehran: outside the window.
	day := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC).Unix() - shared.TehranOffset
	if alertDeferred(dir, day) {
		t.Fatalf("12:00 Tehran must not defer")
	}
	// Alerts disabled: deferred at any hour.
	settings["alerts_enabled"] = false
	if err := shared.SaveJSON(filepath.Join(dir, "settings.json"), settings); err != nil {
		t.Fatal(err)
	}
	if !alertDeferred(dir, day) {
		t.Fatalf("alerts_enabled=false must defer")
	}
}

// A missing attachment with text must still send the text
// (Python parity); only a missing file with NO text parks.
// (fakeSender lives in runner_test.go.)
func TestDeliverMissingFileSendsText(t *testing.T) {
	dir := t.TempDir()
	s := &fakeSender{}
	doc := OutboxDoc{ChatID: 111, Text: "سلام", File: filepath.Join(dir, "gone.pdf")}
	reg := newActionsRegistry(dir)
	if err := deliverDoc(context.Background(), s, reg, doc, 0, 1796133000, dir, "reply-missing.json"); err != nil {
		t.Fatalf("deliverDoc: %v", err)
	}
	if len(s.texts) != 1 || !strings.Contains(s.texts[0], "سلام") {
		t.Fatalf("texts=%v, want the message text sent", s.texts)
	}
	docNoText := OutboxDoc{ChatID: 111, File: filepath.Join(dir, "gone.pdf")}
	if err := deliverDoc(context.Background(), s, reg, docNoText, 0, 1796133000, dir, "reply-missing2.json"); err == nil {
		t.Fatalf("missing file without text must fail")
	}
}

// A poll outbox doc goes out through SendPoll (v0.6.12: the
// /poll reply carries Poll; without this the flusher would send
// an empty text and the vote would never arrive).
// (fakeSender lives in runner_test.go.)
func TestDeliverPollSendsPoll(t *testing.T) {
	dir := t.TempDir()
	s := &fakeSender{}
	doc := OutboxDoc{ChatID: 111, Poll: &OutboxPoll{Question: "بریم؟", Options: []string{"آره", "نه"}}}
	reg := newActionsRegistry(dir)
	if err := deliverDoc(context.Background(), s, reg, doc, 0, 1796133000, dir, "reply-poll.json"); err != nil {
		t.Fatalf("deliverDoc: %v", err)
	}
	if len(s.polls) != 1 || s.polls[0].Question != "بریم؟" || len(s.polls[0].Options) != 2 {
		t.Fatalf("polls=%v, want one poll بریم؟ with 2 options", s.polls)
	}
	if len(s.texts) != 0 {
		t.Fatalf("texts=%v, want no text sent alongside the poll", s.texts)
	}
}

// alertGateUntil mirrors Python's alert_gate: 0 when an alert may
// be sent now, the quiet-window end inside the window, now+3600
// while alerts are off (and the quiet end wins when both apply).
func TestAlertGateUntil(t *testing.T) {
	dir := t.TempDir()
	if got := alertGateUntil(dir, 1796133000); got != 0 {
		t.Fatalf("no settings.json must not gate (got %d)", got)
	}
	settings := map[string]any{
		"quiet_enabled": true, "quiet_start": "23:00", "quiet_end": "07:00",
		"alerts_enabled": true,
	}
	if err := shared.SaveJSON(filepath.Join(dir, "settings.json"), settings); err != nil {
		t.Fatal(err)
	}
	night := time.Date(2026, 12, 1, 2, 0, 0, 0, time.UTC).Unix() - shared.TehranOffset
	wantEnd := time.Date(2026, 12, 1, 7, 0, 0, 0, time.UTC).Unix() - shared.TehranOffset
	if got := alertGateUntil(dir, night); got != wantEnd {
		t.Fatalf("gate at night = %d, want quiet end %d", got, wantEnd)
	}
	day := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC).Unix() - shared.TehranOffset
	if got := alertGateUntil(dir, day); got != 0 {
		t.Fatalf("gate at noon = %d, want 0", got)
	}
	// Alerts disabled: a 1h re-check outside the window...
	settings["alerts_enabled"] = false
	if err := shared.SaveJSON(filepath.Join(dir, "settings.json"), settings); err != nil {
		t.Fatal(err)
	}
	if got := alertGateUntil(dir, day); got != day+3600 {
		t.Fatalf("gate with alerts off = %d, want %d", got, day+3600)
	}
	// ...but inside the window the quiet end still wins.
	if got := alertGateUntil(dir, night); got != wantEnd {
		t.Fatalf("gate with alerts off at night = %d, want quiet end %d", got, wantEnd)
	}
}

// appendAlert logs to alerts.json AND pushes an outbox file with
// "alert": true (the quiet-hours gate's input); the same text
// collapses to one file, and a deferred file keeps its stamps.
func TestAppendAlertPushesOutboxFile(t *testing.T) {
	dir := fixtureDir(t)
	appendAlert(dir, "هشدار تست")
	// alerts.json log half.
	var alerts []map[string]any
	shared.LoadJSON(filepath.Join(dir, "alerts.json"), &alerts)
	if len(alerts) != 1 || alerts[0]["text"] != "هشدار تست" {
		t.Fatalf("alerts.json = %v", alerts)
	}
	// outbox push half: exactly one alert file.
	ents, err := os.ReadDir(filepath.Join(dir, "outbox"))
	if err != nil {
		t.Fatal(err)
	}
	if len(ents) != 1 || !strings.HasPrefix(ents[0].Name(), "alert-") {
		t.Fatalf("outbox = %v, want one alert file", ents)
	}
	var doc OutboxDoc
	raw, err := os.ReadFile(filepath.Join(dir, "outbox", ents[0].Name()))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if !doc.Alert || doc.ChatID != 111 || doc.Text != "هشدار تست" {
		t.Fatalf("alert doc = %+v", doc)
	}
	// Same text again: same file, no duplicate.
	appendAlert(dir, "هشدار تست")
	ents, _ = os.ReadDir(filepath.Join(dir, "outbox"))
	if len(ents) != 1 {
		t.Fatalf("repeat alert must not duplicate the file: %v", ents)
	}
	// A deferred file keeps its stamps across a repeat push.
	doc.NotBefore = 1700019000
	doc.DeferSince = 1700000000
	raw, _ = json.Marshal(doc)
	if err := os.WriteFile(filepath.Join(dir, "outbox", ents[0].Name()), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	appendAlert(dir, "هشدار تست")
	raw, err = os.ReadFile(filepath.Join(dir, "outbox", ents[0].Name()))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.NotBefore != 1700019000 || doc.DeferSince != 1700000000 {
		t.Fatalf("repeat push must keep deferral stamps: %+v", doc)
	}
	// A different alert is a second file.
	appendAlert(dir, "هشدار دیگر")
	ents, _ = os.ReadDir(filepath.Join(dir, "outbox"))
	if len(ents) != 2 {
		t.Fatalf("two different alerts must be two files: %v", ents)
	}
}

// flushOne holds an alert file inside the quiet window (stamping
// not_before to the quiet end, Python parity) and sends nothing;
// a second pass while still deferred also sends nothing.
func TestFlushOneDefersAlertInQuietHours(t *testing.T) {
	dir := fixtureDir(t)
	writeJSONFile(t, filepath.Join(dir, "settings.json"), map[string]any{
		"quiet_enabled": true, "quiet_start": "23:00", "quiet_end": "07:00",
		"alerts_enabled": true,
	})
	r, sender := testFlusher(t, dir)
	// r.now() is the fixed 1700000000 = 01:43 Tehran, inside
	// 23:00–07:00; the quiet end is 07:00 Tehran = 1700019000.
	writeJSONFile(t, filepath.Join(dir, "outbox", "alert-1.json"), map[string]any{
		"chat_id": 111, "alert": true, "text": "هشدار شبانه",
	})
	r.flushOne(context.Background(), "alert-1.json")
	if len(sender.calls) != 0 {
		t.Fatalf("alert inside quiet hours must not send: %v", sender.calls)
	}
	var doc OutboxDoc
	raw, err := os.ReadFile(filepath.Join(dir, "outbox", "alert-1.json"))
	if err != nil {
		t.Fatalf("deferred alert must stay in the outbox: %v", err)
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.NotBefore != 1700019000 || doc.DeferSince != 1700000000 {
		t.Fatalf("deferred alert stamps = %+v, want not_before 1700019000 defer_since 1700000000", doc)
	}
	r.flushOne(context.Background(), "alert-1.json")
	if len(sender.calls) != 0 {
		t.Fatalf("second pass while deferred must not send: %v", sender.calls)
	}
}

// A failing alert file must not raise a fresh alert about itself
// (feedback loop); a failing ordinary reply still alerts.
func TestFlushOneAlertFailureNoLoop(t *testing.T) {
	dir := fixtureDir(t)
	r, sender := testFlusher(t, dir)
	sender.sendMessageErr = &PermanentError{Err: errors.New("boom")}
	writeJSONFile(t, filepath.Join(dir, "outbox", "alert-1.json"), map[string]any{
		"chat_id": 111, "alert": true, "text": "هشدار خراب",
	})
	r.flushOne(context.Background(), "alert-1.json")
	if _, err := os.Stat(filepath.Join(dir, "alerts.json")); !os.IsNotExist(err) {
		t.Fatal("a failed alert must not raise a fresh alert")
	}
	ents, _ := os.ReadDir(filepath.Join(dir, "outbox"))
	if len(ents) != 0 {
		t.Fatalf("failed alert must be parked, outbox = %v", ents)
	}
	// Control: the same failure on an ordinary reply DOES alert.
	writeJSONFile(t, filepath.Join(dir, "outbox", "reply-9.json"), map[string]any{
		"chat_id": 111, "text": "جواب",
	})
	r.flushOne(context.Background(), "reply-9.json")
	var alerts []map[string]any
	shared.LoadJSON(filepath.Join(dir, "alerts.json"), &alerts)
	if len(alerts) != 1 {
		t.Fatalf("a failed reply must raise one alert: %v", alerts)
	}
	ents, _ = os.ReadDir(filepath.Join(dir, "outbox"))
	if len(ents) != 1 || !strings.HasPrefix(ents[0].Name(), "alert-") {
		t.Fatalf("the raised alert must be pushed to the outbox: %v", ents)
	}
}

// A deferred alert must not hold later replies for the same
// chat behind it (v0.6.32, audit #1): one alert deferred to
// 07:00 used to block every worker reply in that chat until
// then. The reply sends on this pass; the alert stays put.
func TestFlushScanDeferredAlertDoesNotBlockReply(t *testing.T) {
	dir := fixtureDir(t)
	r, sender := testFlusher(t, dir)
	// r.now() is the fixed 1700000000; the alert waits until
	// 1700019000 (07:00 Tehran).
	writeJSONFile(t, filepath.Join(dir, "outbox", "alert-1.json"), map[string]any{
		"chat_id": 111, "alert": true, "text": "هشدار شبانه",
		"not_before": 1700019000,
	})
	writeJSONFile(t, filepath.Join(dir, "outbox", "reply-9.json"), map[string]any{
		"chat_id": 111, "text": "جواب",
	})
	r.flushScan(context.Background())
	if _, err := os.Stat(filepath.Join(dir, "outbox", "alert-1.json")); err != nil {
		t.Fatalf("deferred alert must stay in the outbox: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "sent", "reply-9.json")); err != nil {
		t.Fatalf("reply behind a deferred alert must send: %v", err)
	}
	if len(sender.calls) != 1 {
		t.Fatalf("sender calls = %d, want exactly the reply", len(sender.calls))
	}
}

// A text reply that ends a waited-for worker turn shows a brief
// "typing…" before it lands (v0.6.19, msg 570038761): the flash
// fires only while the uid is still in inflight_uids, and comes
// before the send so the user sees the answer coming.
func TestTypingFlashBeforeWaitedReply(t *testing.T) {
	dir := fixtureDir(t)
	writeJSONFile(t, filepath.Join(dir, "state.json"), map[string]any{
		"owner_chat_id": 111, "inflight_uids": map[string]any{"401": 1700000000},
	})
	r, sender := testFlusher(t, dir)
	var slept []time.Duration
	r.cfg.Sleep = func(d time.Duration) { slept = append(slept, d) }
	writeJSONFile(t, filepath.Join(dir, "outbox", "reply-401.json"), map[string]any{
		"chat_id": 111, "text": "جواب",
	})
	r.flushScan(context.Background())
	if len(sender.calls) < 2 {
		t.Fatalf("calls = %v, want typing + send", sender.calls)
	}
	if sender.calls[0].method != "sendChatAction" || sender.calls[0].text != "typing" {
		t.Fatalf("first call = %+v, want sendChatAction typing", sender.calls[0])
	}
	if sender.calls[1].method != "sendMessage" && sender.calls[1].method != "sendMessageReply" {
		t.Fatalf("second call = %+v, want the reply send", sender.calls[1])
	}
	if len(slept) != 1 || slept[0] != typingFlashDelay {
		t.Fatalf("slept = %v, want one %v pause", slept, typingFlashDelay)
	}
}

// An instant engine answer (uid never deferred) gets no flash
// and no delay: it already arrives in ~1s.
func TestNoTypingFlashForInstantReply(t *testing.T) {
	dir := fixtureDir(t)
	r, sender := testFlusher(t, dir)
	var slept []time.Duration
	r.cfg.Sleep = func(d time.Duration) { slept = append(slept, d) }
	writeJSONFile(t, filepath.Join(dir, "outbox", "reply-402.json"), map[string]any{
		"chat_id": 111, "text": "جواب فوری",
	})
	r.flushScan(context.Background())
	if sender.count("sendChatAction") != 0 {
		t.Fatalf("instant reply must not flash typing: %v", sender.calls)
	}
	if len(slept) != 0 {
		t.Fatalf("instant reply must not sleep: %v", slept)
	}
	if sender.count("sendMessage")+sender.count("sendMessageReply") != 1 {
		t.Fatalf("instant reply must still send: %v", sender.calls)
	}
}

// In-place edits and file docs never flash typing, even for a
// waited-for turn (an edit has no "incoming" moment; a file
// send shows its own upload progress).
func TestNoTypingFlashForEditOrFile(t *testing.T) {
	dir := fixtureDir(t)
	writeJSONFile(t, filepath.Join(dir, "state.json"), map[string]any{
		"owner_chat_id": 111,
		"inflight_uids": map[string]any{"403": 1700000000, "404": 1700000000},
	})
	r, sender := testFlusher(t, dir)
	var slept []time.Duration
	r.cfg.Sleep = func(d time.Duration) { slept = append(slept, d) }
	writeJSONFile(t, filepath.Join(dir, "outbox", "reply-403.json"), map[string]any{
		"chat_id": 111, "text": "ویرایش", "edit_message_id": 99,
	})
	att := filepath.Join(dir, "note.txt")
	if err := os.WriteFile(att, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeJSONFile(t, filepath.Join(dir, "outbox", "reply-404.json"), map[string]any{
		"chat_id": 111, "text": "فایل", "file": att,
	})
	r.flushScan(context.Background())
	if sender.count("sendChatAction") != 0 {
		t.Fatalf("edit/file replies must not flash typing: %v", sender.calls)
	}
	if len(slept) != 0 {
		t.Fatalf("edit/file replies must not sleep: %v", slept)
	}
}

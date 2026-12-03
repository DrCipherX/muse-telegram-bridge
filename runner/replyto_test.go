// Reply-to fallback (v0.6.9, msg 570038677): a worker-written
// outbox reply that forgets "reply_to" still threads onto the
// turn's own message instead of going out as a plain send.
// The "ریپلای کار نمی‌کنه" gap: v0.6.5's replies depended on
// the worker remembering reply_to, and some (e.g.
// sent/reply-570038674, no reply_to) did not thread.
package runner

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// replyToOf returns the replyTo of the first sendMessageReply
// call, or -1 when the reply went out as a plain sendMessage.
func replyToOf(t *testing.T, s *recordingSender) int64 {
	t.Helper()
	for _, c := range s.calls {
		if c.method == "sendMessageReply" {
			return c.replyTo
		}
	}
	return -1
}

// A reply without reply_to defaults to the claimed turn's
// message_id (recorded at claim time).
func TestFlushDefaultsReplyToFromClaim(t *testing.T) {
	dir := fixtureDir(t)
	r, sender := testFlusher(t, dir)
	r.setReplyTo(301, 777)
	writeJSONFile(t, filepath.Join(dir, "outbox", "reply-301.json"), map[string]any{
		"chat_id": 111, "text": "جواب",
	})
	r.flushScan(context.Background())
	if got := replyToOf(t, sender); got != 777 {
		t.Fatalf("replyTo = %d, want 777 (claimed message_id)", got)
	}
}

// An explicit reply_to always wins over the fallback.
func TestFlushKeepsExplicitReplyTo(t *testing.T) {
	dir := fixtureDir(t)
	r, sender := testFlusher(t, dir)
	r.setReplyTo(302, 777)
	writeJSONFile(t, filepath.Join(dir, "outbox", "reply-302.json"), map[string]any{
		"chat_id": 111, "text": "جواب", "reply_to": 555,
	})
	r.flushScan(context.Background())
	if got := replyToOf(t, sender); got != 555 {
		t.Fatalf("replyTo = %d, want 555 (explicit reply_to)", got)
	}
}

// Without the in-memory record (runner restarted mid-turn),
// the claimed inbox file is the fallback.
func TestFlushDefaultsReplyToFromClaimedFile(t *testing.T) {
	dir := fixtureDir(t)
	r, sender := testFlusher(t, dir)
	writeJSONFile(t, filepath.Join(dir, "inbox", "claimed-msg-303.json"), map[string]any{
		"update_id": 303, "chat_id": 111, "text": "سؤال",
		"message_id": 888, "from": "tester", "session": "main",
	})
	writeJSONFile(t, filepath.Join(dir, "outbox", "reply-303.json"), map[string]any{
		"chat_id": 111, "text": "جواب",
	})
	r.flushScan(context.Background())
	if got := replyToOf(t, sender); got != 888 {
		t.Fatalf("replyTo = %d, want 888 (claimed file message_id)", got)
	}
}

// In-place edits never thread, even when a claim is known.
func TestFlushNoReplyToForEdits(t *testing.T) {
	dir := fixtureDir(t)
	r, sender := testFlusher(t, dir)
	r.setReplyTo(304, 777)
	writeJSONFile(t, filepath.Join(dir, "outbox", "reply-304.json"), map[string]any{
		"chat_id": 111, "text": "ویرایش", "edit_message_id": 999,
	})
	r.flushScan(context.Background())
	if got := replyToOf(t, sender); got != -1 {
		t.Fatalf("replyTo = %d, want no sendMessageReply for an edit", got)
	}
	if sender.count("editMessageText") != 1 {
		t.Fatalf("editMessageText calls = %d, want 1", sender.count("editMessageText"))
	}
}

// With nothing known about the turn, the reply goes out as
// a plain send (no threading to invent).
func TestFlushNoReplyToWhenUnknown(t *testing.T) {
	dir := fixtureDir(t)
	r, sender := testFlusher(t, dir)
	writeJSONFile(t, filepath.Join(dir, "outbox", "reply-305.json"), map[string]any{
		"chat_id": 111, "text": "جواب",
	})
	r.flushScan(context.Background())
	if got := replyToOf(t, sender); got != -1 {
		t.Fatalf("replyTo = %d, want a plain send when the turn is unknown", got)
	}
	if sender.count("sendMessage") != 1 {
		t.Fatalf("sendMessage calls = %d, want 1", sender.count("sendMessage"))
	}
}

// The threading is forgotten once the turn's reply leaves
// the outbox, so nothing lingers for a later file.
func TestDropReplyToAfterSend(t *testing.T) {
	dir := fixtureDir(t)
	r, sender := testFlusher(t, dir)
	r.setReplyTo(306, 777)
	writeJSONFile(t, filepath.Join(dir, "outbox", "reply-306.json"), map[string]any{
		"chat_id": 111, "text": "جواب",
	})
	r.flushScan(context.Background())
	if got := replyToOf(t, sender); got != 777 {
		t.Fatalf("replyTo = %d, want 777", got)
	}
	if mid := r.lookupReplyTo("306"); mid != 0 {
		t.Fatalf("lookupReplyTo after send = %d, want 0 (forgotten)", mid)
	}
	if _, err := os.Stat(filepath.Join(dir, "outbox", "reply-306.json")); !os.IsNotExist(err) {
		t.Fatalf("reply still in outbox after send")
	}
}

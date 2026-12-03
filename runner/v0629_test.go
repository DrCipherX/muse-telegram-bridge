// Tests for v0.6.29 (msg 570038871): a delivered reply carries
// no generic ✏️ «اضافه کردن جمله» button anymore — only the
// buttons its own answer calls for — and the one-shot cancel
// swap restores the tapped message's keyboard when the turn
// ends instead of destroying its sibling buttons forever.
package runner

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"musebridge/tg"
)

func readSavedKeyboards(t *testing.T, dir string) map[string]savedKeyboard {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	var saved map[string]savedKeyboard
	if b, ok := m["saved_keyboards"]; ok {
		if err := json.Unmarshal(b, &saved); err != nil {
			t.Fatal(err)
		}
	}
	return saved
}

func markupWithButtons(t *testing.T, dir string) map[string]any {
	t.Helper()
	return map[string]any{"inline_keyboard": []any{
		[]any{
			map[string]any{"text": "اهداف", "callback_data": "act:aaa"},
			map[string]any{"text": "وضعیت", "callback_data": "act:bbb"},
		},
	}}
}

// saveKeyboardForTap stores the keyboard; restoreSavedKeyboard
// puts it back through the sender and consumes the entry.
func TestSaveRestoreKeyboardRoundTrip(t *testing.T) {
	dir := fixtureDir(t)
	sender := &recordingSender{}
	r := newTestRunner(dir)
	r.sender = sender
	mk := markupWithButtons(t, dir)
	saveKeyboardForTap(dir, "5000", 111, 42, mk, 1700000000)
	if saved := readSavedKeyboards(t, dir); len(saved) != 1 || saved["5000"].MessageID != 42 {
		t.Fatalf("saved = %+v, want one entry for message 42", saved)
	}
	r.restoreSavedKeyboard(context.Background(), "5000", 0)
	if n := sender.count("editMessageReplyMarkup"); n != 1 {
		t.Fatalf("editMessageReplyMarkup calls = %d, want 1", n)
	}
	var restored map[string]any
	sender.mu.Lock()
	for _, c := range sender.calls {
		if c.method == "editMessageReplyMarkup" {
			restored = c.kb
		}
	}
	sender.mu.Unlock()
	rows, _ := restored["inline_keyboard"].([]any)
	if len(rows) != 1 {
		t.Fatalf("restored keyboard = %v, want the original two-button row", restored)
	}
	if saved := readSavedKeyboards(t, dir); len(saved) != 0 {
		t.Fatalf("saved = %+v, want the entry consumed by the restore", saved)
	}
	// A second restore is a no-op: nothing left to restore.
	r.restoreSavedKeyboard(context.Background(), "5000", 0)
	if n := sender.count("editMessageReplyMarkup"); n != 1 {
		t.Fatalf("editMessageReplyMarkup calls = %d, want still 1", n)
	}
}

// When the turn's reply edited the tapped message itself, the
// edit's keyboard is authoritative: no restore happens.
func TestRestoreKeyboardSkippedForOwnEdit(t *testing.T) {
	dir := fixtureDir(t)
	sender := &recordingSender{}
	r := newTestRunner(dir)
	r.sender = sender
	saveKeyboardForTap(dir, "5000", 111, 42, markupWithButtons(t, dir), 1700000000)
	r.restoreSavedKeyboard(context.Background(), "5000", 42)
	if n := sender.count("editMessageReplyMarkup"); n != 0 {
		t.Fatalf("editMessageReplyMarkup calls = %d, want 0 (own edit owns the keyboard)", n)
	}
	if saved := readSavedKeyboards(t, dir); len(saved) != 0 {
		t.Fatalf("saved = %+v, want the entry consumed even when skipped", saved)
	}
}

// Saving prunes entries older than the TTL, and a message with
// no keyboard saves nothing.
func TestSaveKeyboardPrunesStale(t *testing.T) {
	dir := fixtureDir(t)
	saveKeyboardForTap(dir, "5000", 111, 42, markupWithButtons(t, dir), 1700000000)
	saveKeyboardForTap(dir, "5001", 111, 43, markupWithButtons(t, dir), 1700000000+4000)
	if saved := readSavedKeyboards(t, dir); len(saved) != 1 || saved["5001"].MessageID != 43 {
		t.Fatalf("saved = %+v, want only the fresh entry", saved)
	}
	saveKeyboardForTap(dir, "5002", 111, 44, nil, 1700000000+4000)
	if saved := readSavedKeyboards(t, dir); len(saved) != 1 {
		t.Fatalf("saved = %+v, want no entry for a keyboard-less message", saved)
	}
}

// handleCallback saves the tapped message's keyboard before the
// one-shot swap replaces it with the lone ❌ لغو button.
func TestHandleCallbackSavesKeyboardBeforeSwap(t *testing.T) {
	dir := fixtureDir(t)
	sender := &recordingSender{}
	r := newTestRunner(dir)
	r.sender = sender
	r.botID = 1
	r.botUsername = "TestBot"
	reg := newActionsRegistry(dir)
	reg.now = func() int64 { return 1700000000 }
	key := reg.mint("وضعیت بریج رو نشون بده", 1700000000)
	upd := tg.Update{UpdateID: 400, Raw: map[string]any{
		"callback_query": map[string]any{
			"id":   "cq-v0629",
			"data": "act:" + key,
			"from": map[string]any{"id": 111, "first_name": "tester"},
			"message": map[string]any{
				"message_id": 7,
				"chat":       map[string]any{"id": 111, "type": "private"},
				"reply_markup": map[string]any{"inline_keyboard": []any{
					[]any{map[string]any{"text": "اهداف", "callback_data": "act:aaa"}},
				}},
			},
		},
	}}
	if err := r.handleCallback(context.Background(), upd); err != nil {
		t.Fatalf("handleCallback: %v", err)
	}
	saved := readSavedKeyboards(t, dir)
	kb, ok := saved["400"]
	if !ok || kb.MessageID != 7 || kb.ChatID != 111 {
		t.Fatalf("saved = %+v, want an entry for message 7", saved)
	}
	// The swap itself still happened (one-shot cancel).
	if n := sender.count("editMessageReplyMarkup"); n != 1 {
		t.Fatalf("editMessageReplyMarkup calls = %d, want 1 (the cancel swap)", n)
	}
}

// A lone-❌ keyboard is the swap's own leftover, not an
// original: saving it would later restore a dead cancel button
// over the real buttons.
func TestSaveKeyboardSkipsCancelOnly(t *testing.T) {
	dir := fixtureDir(t)
	cancelOnly := map[string]any{"inline_keyboard": []any{
		[]any{map[string]any{"text": "❌ لغو", "callback_data": "cancel:5000"}},
	}}
	saveKeyboardForTap(dir, "5000", 111, 42, cancelOnly, 1700000000)
	if saved := readSavedKeyboards(t, dir); len(saved) != 0 {
		t.Fatalf("saved = %+v, want nothing for a lone-❌ keyboard", saved)
	}
	// A real two-button keyboard still saves (the guard is narrow).
	saveKeyboardForTap(dir, "5000", 111, 42, markupWithButtons(t, dir), 1700000000)
	if saved := readSavedKeyboards(t, dir); len(saved) != 1 {
		t.Fatalf("saved = %+v, want one entry for a real keyboard", saved)
	}
}

// A tap that arrives after the one-shot swap already replaced
// the message's keyboard with the lone ❌ is the first tap's
// in-flight double: no second turn, no re-swap, no save.
func TestHandleCallbackDropsDoubleTapOnSwappedMessage(t *testing.T) {
	dir := fixtureDir(t)
	sender := &recordingSender{}
	r := newTestRunner(dir)
	r.sender = sender
	r.botID = 1
	r.botUsername = "TestBot"
	reg := newActionsRegistry(dir)
	reg.now = func() int64 { return 1700000000 }
	key := reg.mint("وضعیت بریج رو نشون بده", 1700000000)
	upd := tg.Update{UpdateID: 400, Raw: map[string]any{
		"callback_query": map[string]any{
			"id":   "cq-v0629-double",
			"data": "act:" + key,
			"from": map[string]any{"id": 111, "first_name": "tester"},
			"message": map[string]any{
				"message_id": 7,
				"chat":       map[string]any{"id": 111, "type": "private"},
				"reply_markup": map[string]any{"inline_keyboard": []any{
					[]any{map[string]any{"text": "❌ لغو", "callback_data": "cancel:399"}},
				}},
			},
		},
	}}
	if err := r.handleCallback(context.Background(), upd); err != nil {
		t.Fatalf("handleCallback: %v", err)
	}
	if saved := readSavedKeyboards(t, dir); len(saved) != 0 {
		t.Fatalf("saved = %+v, want nothing saved for a double-tap", saved)
	}
	if n := sender.count("editMessageReplyMarkup"); n != 0 {
		t.Fatalf("editMessageReplyMarkup calls = %d, want 0 (no re-swap)", n)
	}
	if _, err := os.Stat(filepath.Join(dir, "inbox", "msg-400.json")); !os.IsNotExist(err) {
		t.Fatalf("inbox msg-400.json exists, want no second turn dispatched")
	}
}

func TestFlushRestoresKeyboardOnSend(t *testing.T) {
	dir := fixtureDir(t)
	r, sender := testFlusher(t, dir)
	saveKeyboardForTap(dir, "5000", 111, 42, markupWithButtons(t, dir), 1700000000)
	writeJSONFile(t, filepath.Join(dir, "outbox", "reply-5000.json"), map[string]any{
		"chat_id": 111, "text": "جواب کامل",
	})
	if stopped := r.flushOne(context.Background(), "reply-5000.json"); stopped {
		t.Fatal("flushOne stopped the pass (rate limit?)")
	}
	if n := sender.count("sendMessage"); n != 1 {
		t.Fatalf("sendMessage calls = %d, want 1", n)
	}
	if n := sender.count("editMessageReplyMarkup"); n != 1 {
		t.Fatalf("editMessageReplyMarkup calls = %d, want 1 (the restore)", n)
	}
	if saved := readSavedKeyboards(t, dir); len(saved) != 0 {
		t.Fatalf("saved = %+v, want the entry consumed by the flush", saved)
	}
	// And the delivered reply itself carries no ✏️ row: a plain
	// answer with no buttons has no keyboard at all.
	sender.mu.Lock()
	var sentKB map[string]any
	for _, c := range sender.calls {
		if c.method == "sendMessage" {
			sentKB = c.kb
		}
	}
	sender.mu.Unlock()
	if sentKB != nil {
		t.Fatalf("sent keyboard = %v, want nil (no generic follow-up row)", sentKB)
	}
}

// A reply with its own buttons keeps exactly those — no ✏️
// row is appended by the flusher anymore.
func TestFlushKeepsWorkerButtonsOnly(t *testing.T) {
	dir := fixtureDir(t)
	r, sender := testFlusher(t, dir)
	writeJSONFile(t, filepath.Join(dir, "outbox", "reply-5000.json"), map[string]any{
		"chat_id": 111, "text": "وضعیت",
		"buttons": []any{[]any{map[string]any{"text": "جزئیات", "action": "وضعیت بریج رو نشون بده"}}},
	})
	if stopped := r.flushOne(context.Background(), "reply-5000.json"); stopped {
		t.Fatal("flushOne stopped the pass (rate limit?)")
	}
	sender.mu.Lock()
	var sentKB map[string]any
	for _, c := range sender.calls {
		if c.method == "sendMessage" {
			sentKB = c.kb
		}
	}
	sender.mu.Unlock()
	rows, _ := sentKB["inline_keyboard"].([]any)
	if len(rows) != 1 {
		t.Fatalf("sent keyboard rows = %d, want 1 (the worker's own button, no ✏️)", len(rows))
	}
	row, _ := rows[0].([]any)
	cell, _ := row[0].(map[string]any)
	cb, _ := cell["callback_data"].(string)
	if !strings.HasPrefix(cb, "act:") {
		t.Fatalf("button callback = %q, want an act: key", cb)
	}
}

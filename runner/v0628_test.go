// Tests for the v0.6.28 button fixes (msg 570038870): worker
// buttons that used to toast "این پنل قدیمیه", the ✏️ button
// missing from replies with buttons and from the ⏳ card, and
// the typing flash nobody could see.
package runner

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"musebridge/bot"
	"musebridge/tg"
)

func callbackUpdate(updateID int64, data string) tg.Update {
	return tg.Update{UpdateID: updateID, Raw: map[string]any{
		"callback_query": map[string]any{
			"id":   "cq-v0628",
			"data": data,
			"from": map[string]any{"id": 111, "first_name": "tester"},
			"message": map[string]any{
				"message_id": 7,
				"chat":       map[string]any{"id": 111, "type": "private"},
			},
		},
	}}
}

// A worker button with a free-text action (the hook prompt's
// option-button style) reaches the worker instead of the stale
// toast: the runner minted the act: key, so the action is real
// by construction.
func TestHandleCallbackFreeTextActKey(t *testing.T) {
	dir := fixtureDir(t)
	sender := &recordingSender{}
	r := newTestRunner(dir)
	r.sender = sender
	r.botID = 1
	r.botUsername = "TestBot"
	reg := newActionsRegistry(dir)
	reg.now = func() int64 { return 1700000000 }
	key := reg.mint("چرخهٔ پیشنهاد فعالانه را بساز", 1700000000)
	if err := r.handleCallback(context.Background(), callbackUpdate(400, "act:"+key)); err != nil {
		t.Fatalf("handleCallback: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "inbox", "msg-400.json"))
	if err != nil {
		t.Fatalf("free-text button must drop an inbox record: %v", err)
	}
	if !strings.Contains(string(raw), `"[دکمه] چرخهٔ پیشنهاد فعالانه را بساز"`) {
		t.Fatalf("button record must carry the free-text action: %s", raw)
	}
}

// The 🔇 mute button under the v0.6.27 announcement: minted as
// act:proactive_mute, it must reach the engine instead of the
// stale toast (it was dead on arrival — the engine handler
// existed but the gate rejected the action).
func TestHandleCallbackProactiveMuteActKey(t *testing.T) {
	dir := fixtureDir(t)
	sender := &recordingSender{}
	r := newTestRunner(dir)
	r.sender = sender
	r.botID = 1
	r.botUsername = "TestBot"
	reg := newActionsRegistry(dir)
	reg.now = func() int64 { return 1700000000 }
	key := reg.mint("proactive_mute", 1700000000)
	if err := r.handleCallback(context.Background(), callbackUpdate(401, "act:"+key)); err != nil {
		t.Fatalf("handleCallback: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "inbox", "msg-401.json"))
	if err != nil {
		t.Fatalf("proactive_mute button must drop an inbox record: %v", err)
	}
	if !strings.Contains(string(raw), `"[دکمه] proactive_mute"`) {
		t.Fatalf("button record must carry proactive_mute: %s", raw)
	}
}

// A raw unknown callback (old panel, forged tap — NOT minted by
// the runner) still gets the stale treatment: answered, no
// inbox record.
func TestHandleCallbackRawUnknownStaysStale(t *testing.T) {
	dir := fixtureDir(t)
	sender := &recordingSender{}
	r := newTestRunner(dir)
	r.sender = sender
	r.botID = 1
	r.botUsername = "TestBot"
	if err := r.handleCallback(context.Background(), callbackUpdate(402, "bogus:1")); err != nil {
		t.Fatalf("handleCallback: %v", err)
	}
	if sender.count("answerCallbackQuery") != 1 {
		t.Fatalf("answerCallbackQuery calls = %d, want 1", sender.count("answerCallbackQuery"))
	}
	if _, err := os.Stat(filepath.Join(dir, "inbox", "msg-402.json")); !os.IsNotExist(err) {
		t.Fatal("an unknown raw callback must not drop an inbox record")
	}
}

// buildMarkup renders exactly the reply's own buttons (v0.6.29,
// msg 570038871): the flusher no longer appends the generic ✏️
// row — a delivered reply carries only the buttons its answer
// calls for, with the panel footer after them when set.
func TestBuildMarkupKeepsReplyButtons(t *testing.T) {
	dir := fixtureDir(t)
	reg := newActionsRegistry(dir)
	reg.now = func() int64 { return 1700000000 }
	rowsOf := func(m map[string]any) [][]any {
		rows, _ := m["inline_keyboard"].([]any)
		out := make([][]any, 0, len(rows))
		for _, r := range rows {
			row, _ := r.([]any)
			out = append(out, row)
		}
		return out
	}
	cellCB := func(row []any, i int) string {
		cell, _ := row[i].(map[string]any)
		cb, _ := cell["callback_data"].(string)
		return cb
	}

	// Reply with its own action buttons: just the action row.
	doc := OutboxDoc{
		ChatID:  111,
		Text:    "پنل",
		Buttons: [][]bot.ActionButton{{{Text: "اهداف", Action: "goal:list"}}},
	}
	rows := rowsOf(buildMarkup(reg, doc, time.Now().Unix()))
	if len(rows) != 1 {
		t.Fatalf("markup rows = %d, want 1 (action only, no follow-up row)", len(rows))
	}
	if got := cellCB(rows[0], 0); !strings.HasPrefix(got, "act:") {
		t.Fatalf("action row callback = %q, want an act: key", got)
	}

	// Cached panel reply: action row + footer row, nothing else.
	doc = OutboxDoc{
		ChatID:      111,
		Text:        "پنل",
		Buttons:     [][]bot.ActionButton{{{Text: "اهداف", Action: "goal:list"}}},
		PanelFooter: "app",
	}
	rows = rowsOf(buildMarkup(reg, doc, time.Now().Unix()))
	if len(rows) != 2 {
		t.Fatalf("markup rows = %d, want 2 (action + footer)", len(rows))
	}
	if got := cellCB(rows[1], 0); got != "app:menu" {
		t.Fatalf("footer row callback = %q, want app:menu", got)
	}

	// No buttons at all: no markup (a complete reply with no
	// natural follow-up shows no buttons, not a generic ✏️).
	doc = OutboxDoc{ChatID: 111, Text: "جواب کامل"}
	if m := buildMarkup(reg, doc, time.Now().Unix()); m != nil {
		t.Fatalf("markup = %v, want nil", m)
	}
}

// The ⏳ card carries both buttons: ✏️ to add a sentence to the
// running turn, ❌ to cancel it.
func TestPlaceholderKeyboard(t *testing.T) {
	kb := placeholderKeyboard(5000)
	rows, _ := kb["inline_keyboard"].([]any)
	if len(rows) != 2 {
		t.Fatalf("card rows = %d, want 2", len(rows))
	}
	row0, _ := rows[0].([]any)
	row1, _ := rows[1].([]any)
	if len(row0) != 1 || len(row1) != 1 {
		t.Fatalf("card rows = %v, want one button each", rows)
	}
	c0, _ := row0[0].(map[string]any)
	c1, _ := row1[0].(map[string]any)
	if c0["callback_data"] != "followup:5000" || c0["text"] != "✏️ اضافه کردن جمله" {
		t.Fatalf("first button = %v, want the follow-up button", c0)
	}
	if c1["callback_data"] != "cancel:5000" || c1["text"] != "❌ لغو" {
		t.Fatalf("second button = %v, want the cancel button", c1)
	}
}

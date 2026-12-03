package runner

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"musebridge/bot"
	"musebridge/lang"
)

// TestBuildMarkupReplyKeyboard (v0.6.40, msg 570038965): an
// outbox doc carrying a persistent reply keyboard sends exactly
// that markup — the phone's keypad — with no inline keyboard
// attached. One message carries one reply_markup.
func TestBuildMarkupReplyKeyboard(t *testing.T) {
	dir := fixtureDir(t)
	reg := newActionsRegistry(dir)
	reg.now = func() int64 { return 1700000000 }
	doc := OutboxDoc{
		ChatID:  111,
		Text:    "Bridge language set to English",
		ReplyKB: bot.MainReplyKB(lang.EN),
	}
	m := buildMarkup(reg, doc, time.Now().Unix())
	if m == nil {
		t.Fatal("buildMarkup with ReplyKB = nil, want the keypad markup")
	}
	if _, ok := m["inline_keyboard"]; ok {
		t.Fatalf("markup has inline_keyboard alongside the keypad: %v", m)
	}
	rows, _ := m["keyboard"].([][]map[string]any)
	if len(rows) != 2 {
		t.Fatalf("keypad rows = %d, want 2", len(rows))
	}
	if rows[0][0]["text"] != "🏠 Menu" || rows[1][1]["text"] != "❌ Cancel" {
		t.Fatalf("keypad labels = %v, want English menu/cancel", rows)
	}
	if m["is_persistent"] != true || m["resize_keyboard"] != true {
		t.Fatalf("keypad flags = %v, want persistent+resize", m)
	}
	// A panel footer must not corrupt a reply keyboard: the
	// footer row is inline-only.
	doc.PanelFooter = "app"
	m = buildMarkup(reg, doc, time.Now().Unix())
	if _, ok := m["inline_keyboard"]; ok {
		t.Fatalf("footer appended an inline keyboard to the keypad: %v", m)
	}
}

// TestWriteReplyFileCarriesReplyKeyboard (v0.6.40): the engine
// reply → outbox file path keeps the reply_keyboard field, so
// the flusher can send the new keypad with the language switch.
func TestWriteReplyFileCarriesReplyKeyboard(t *testing.T) {
	dir := fixtureDir(t)
	reply := bot.Reply{
		ChatID: 111, Text: "Bridge language set to English",
		ParseMode: "html", ReplyKB: bot.MainReplyKB(lang.EN), NoEdit: true,
	}
	if err := writeReplyFileUID(dir, reply, 570038965, 833); err != nil {
		t.Fatalf("writeReplyFileUID: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "outbox", "reply-570038965.json"))
	if err != nil {
		t.Fatalf("outbox file: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("outbox JSON: %v", err)
	}
	kb, ok := doc["reply_keyboard"].(map[string]any)
	if !ok {
		t.Fatalf("reply_keyboard missing from outbox doc: %v", doc)
	}
	if _, ok := doc["inline_keyboard"]; ok {
		t.Fatalf("inline_keyboard must not ride with reply_keyboard: %v", doc)
	}
	rows, _ := kb["keyboard"].([]any)
	if len(rows) != 2 {
		t.Fatalf("keypad rows in outbox = %d, want 2", len(rows))
	}
}

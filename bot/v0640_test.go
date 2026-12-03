package bot

import (
	"strings"
	"testing"

	"musebridge/lang"
)

// keypadLabels extracts the 4 persistent-keypad labels from a
// ReplyKB map in row order.
func keypadLabels(t *testing.T, kb map[string]any) []string {
	t.Helper()
	rows, _ := kb["keyboard"].([][]map[string]any)
	var out []string
	for _, row := range rows {
		for _, cell := range row {
			if txt, ok := cell["text"].(string); ok {
				out = append(out, txt)
			}
		}
	}
	return out
}

func wantKeypad(t *testing.T, got []string, want ...string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("keypad labels = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("keypad label %d = %q, want %q", i, got[i], want[i])
		}
	}
}

// TestKeypadFollowsLanguage (v0.6.40, msg 570038965): switching
// language re-sends the persistent 4-button keypad in the new
// language. v0.6.39 translated the inline menus but never
// re-sent the keypad, so the phone kept the Persian buttons
// after switching to English.
func TestKeypadFollowsLanguage(t *testing.T) {
	r := langSetReply(1, lang.EN)
	if r.ReplyKB == nil {
		t.Fatal("langSetReply(en): no ReplyKB")
	}
	wantKeypad(t, keypadLabels(t, r.ReplyKB),
		"🏠 Menu", "📊 Status", "📋 Tasks", "❌ Cancel")
	if r.ReplyKB["resize_keyboard"] != true || r.ReplyKB["is_persistent"] != true {
		t.Fatalf("keypad flags = %v, want resize+persistent", r.ReplyKB)
	}
	// One message carries one reply_markup: the keypad reply
	// has no inline keyboard, and it is a fresh message (an
	// edit cannot carry a reply keyboard).
	if len(r.Inline) != 0 {
		t.Fatalf("langSetReply: inline keyboard present alongside ReplyKB: %v", r.Inline)
	}
	if !r.NoEdit {
		t.Fatal("langSetReply: NoEdit must be set (reply keyboard cannot be edited in)")
	}
	if !strings.Contains(r.Text, "English") {
		t.Fatalf("langSetReply(en) text = %q, want the English confirmation", r.Text)
	}

	r = langSetReply(1, lang.FA)
	wantKeypad(t, keypadLabels(t, r.ReplyKB),
		"🏠 منو", "📊 وضعیت", "📋 کارها", "❌ لغو")
}

// TestKeypadEnglishLabelsRoute (v0.6.40): the English keypad
// labels route to the same commands as the Persian ones, so
// the new keypad works the moment it is sent.
func TestKeypadEnglishLabelsRoute(t *testing.T) {
	b := openTestBot(t)
	plain := func(text string) Reply {
		return b.Dispatch(InboxRecord{UpdateID: 1, ChatID: 1, Text: text})
	}
	if r := plain("🏠 Menu"); r.Deferred {
		t.Fatal("🏠 Menu deferred, want the menu panel")
	}
	if r := plain("📊 Status"); r.Deferred {
		t.Fatal("📊 Status deferred, want the status panel")
	}
	if r := plain("📋 Tasks"); r.Deferred {
		t.Fatal("📋 Tasks deferred, want the tasks panel")
	}
	if r := plain("❌ Cancel"); r.Deferred {
		t.Fatal("❌ Cancel deferred, want the cancel reply")
	}
	// The Persian labels still route (a stale keypad on the
	// phone keeps working after the switch).
	if r := plain("🏠 منو"); r.Deferred {
		t.Fatal("🏠 منو deferred, want the menu panel")
	}
}

// TestLangSwitchSendsKeypad (v0.6.40): the real user flow —
// tapping lang:en returns a fresh reply carrying the English
// keypad, so the phone's keypad flips language with the tap.
func TestLangSwitchSendsKeypad(t *testing.T) {
	b := openTestBot(t)
	r := b.Dispatch(InboxRecord{UpdateID: 1, ChatID: 1,
		Text: "[دکمه] lang:en", MessageID: 10})
	if r.Deferred || r.ReplyKB == nil {
		t.Fatalf("lang:en tap: deferred=%v ReplyKB=%v", r.Deferred, r.ReplyKB)
	}
	wantKeypad(t, keypadLabels(t, r.ReplyKB),
		"🏠 Menu", "📊 Status", "📋 Tasks", "❌ Cancel")
	if b.Lang() != lang.EN {
		t.Fatalf("after lang:en, Lang() = %q", b.Lang())
	}
	// Switching back re-sends the Persian keypad.
	r = b.Dispatch(InboxRecord{UpdateID: 2, ChatID: 1,
		Text: "[دکمه] lang:fa", MessageID: 11})
	if r.Deferred || r.ReplyKB == nil {
		t.Fatalf("lang:fa tap: deferred=%v ReplyKB=%v", r.Deferred, r.ReplyKB)
	}
	wantKeypad(t, keypadLabels(t, r.ReplyKB),
		"🏠 منو", "📊 وضعیت", "📋 کارها", "❌ لغو")
}

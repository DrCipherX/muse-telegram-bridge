// Supplementary v0.6.40 tests (msg 570038965): the English
// keypad labels take the instant fast path like the Persian
// ones; ❌ Cancel stays off it, like ❌ لغو (it cancels
// in-flight work, so it keeps the normal path).
package bot

import "testing"

func TestFastReplyEnglishKeypadLabels(t *testing.T) {
	b := openTestBot(t)
	for _, text := range []string{"🏠 Menu", "📊 Status", "📋 Tasks"} {
		reply, ok := b.FastReply(1, "main", text)
		if !ok {
			t.Errorf("FastReply(%q): ok=false, want true", text)
			continue
		}
		if reply.Deferred || reply.Text == "" {
			t.Errorf("FastReply(%q): deferred=%v text=%q", text, reply.Deferred, reply.Text)
		}
	}
	if _, ok := b.FastReply(1, "main", "❌ Cancel"); ok {
		t.Errorf("FastReply(❌ Cancel): ok=true, want false (mutating, like ❌ لغو)")
	}
}

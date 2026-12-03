// Supplementary v0.6.40 test (msg 570038965): a doc that
// carries both an edit id and a reply keyboard goes out as a
// fresh send — editMessageText takes inline keyboards only,
// so the edit path must never receive a ReplyKeyboardMarkup
// (it would 400 and park the doc).
package runner

import (
	"context"
	"strings"
	"testing"
	"time"

	"musebridge/bot"
	"musebridge/lang"
)

func TestDeliverDocReplyKeyboardNeverEdits(t *testing.T) {
	ctx := context.Background()
	reg := newActionsRegistry(t.TempDir())
	reg.now = func() int64 { return 1700000000 }
	s := &recordingSender{}
	doc := OutboxDoc{
		ChatID: 111, Text: "ok", ParseMode: "html",
		EditMessageID: 42, ReplyKB: bot.MainReplyKB(lang.EN),
	}
	if err := deliverDoc(ctx, s, reg, doc, 0, time.Now().Unix(), "", ""); err != nil {
		t.Fatalf("deliver edit+keypad: %v", err)
	}
	sentFresh := false
	for _, c := range s.calls {
		if strings.HasPrefix(c.method, "editMessage") {
			t.Fatalf("edit+keypad took the edit path: %v", s.calls)
		}
		if c.method == "sendMessage" {
			sentFresh = true
			kb, _ := c.kb["keyboard"].([][]map[string]any)
			if len(kb) != 2 || kb[0][0]["text"] != "🏠 Menu" {
				t.Fatalf("fresh send reply_markup = %v, want the EN keypad", c.kb)
			}
		}
	}
	if !sentFresh {
		t.Fatalf("edit+keypad never sent fresh: %v", s.calls)
	}
}

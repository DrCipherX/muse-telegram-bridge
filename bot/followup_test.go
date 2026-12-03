// Follow-up button (v0.6.14, msg 570038688): tapping ✏️ under a
// reply arms the next plain-text message as a sentence for that
// reply; anything else disarms it. Fakes only, temp dirs.
package bot

import (
	"strings"
	"testing"
)

func TestFollowUpTapArms(t *testing.T) {
	b := openTestBot(t)
	r := b.Dispatch(InboxRecord{UpdateID: 100, ChatID: 1, Text: "[دکمه] followup:42"})
	if r.Deferred {
		t.Fatal("follow-up tap deferred to a worker turn")
	}
	if !r.NoEdit || !strings.Contains(r.Text, "جملهٔ اضافه") {
		t.Fatalf("tap reply = %+v, want a fresh confirmation", r)
	}
	fu := b.pendingFollowUp()
	if fu == nil || fu.UpdateID != 42 || fu.ChatID != 1 {
		t.Fatalf("pending follow-up = %+v, want update 42 chat 1", fu)
	}
}

func TestFollowUpTapBadID(t *testing.T) {
	b := openTestBot(t)
	r := b.Dispatch(InboxRecord{UpdateID: 100, ChatID: 1, Text: "[دکمه] followup:xx"})
	if r.Deferred || b.pendingFollowUp() != nil {
		t.Fatalf("bad follow-up tap armed: %+v", r)
	}
}

func TestFollowUpTextConsumed(t *testing.T) {
	b := openTestBot(t)
	b.Dispatch(InboxRecord{UpdateID: 100, ChatID: 1, Text: "[دکمه] followup:42"})
	r := b.Dispatch(InboxRecord{UpdateID: 101, ChatID: 1, Text: "و اینم اضافه کن", Session: "main"})
	if !r.Deferred || r.FollowUpUID != 42 {
		t.Fatalf("follow-up text = %+v, want deferred FollowUpUID 42", r)
	}
	if !strings.HasPrefix(r.RewriteText, "[پیام تکمیلی به جواب قبلی]: و اینم اضافه کن") {
		t.Fatalf("RewriteText = %q", r.RewriteText)
	}
	if b.pendingFollowUp() != nil {
		t.Fatal("follow-up still armed after consumption")
	}
	// The next sentence is a new question again.
	r2 := b.Dispatch(InboxRecord{UpdateID: 102, ChatID: 1, Text: "سؤال تازه", Session: "main"})
	if !r2.Deferred || r2.FollowUpUID != 0 || r2.RewriteText != "" {
		t.Fatalf("second text = %+v, want a plain free-text defer", r2)
	}
}

func TestFollowUpTextWithSnippet(t *testing.T) {
	b := openTestBot(t)
	// The flusher stored this reply's context before the tap.
	if err := b.state.set("followup_ctx", map[string]followUpCtx{
		"42": {MessageID: 9, Snippet: "جواب قبلی دربارهٔ سرعت", TS: 1796133000},
	}); err != nil {
		t.Fatal(err)
	}
	if err := b.SaveState(); err != nil {
		t.Fatal(err)
	}
	b.Dispatch(InboxRecord{UpdateID: 100, ChatID: 1, Text: "[دکمه] followup:42"})
	r := b.Dispatch(InboxRecord{UpdateID: 101, ChatID: 1, Text: "و اینم", Session: "main"})
	if !strings.Contains(r.RewriteText, "[پیام تکمیلی به «جواب قبلی دربارهٔ سرعت»]: و اینم") {
		t.Fatalf("RewriteText = %q", r.RewriteText)
	}
}

func TestFollowUpExpired(t *testing.T) {
	b := openTestBot(t)
	if err := b.state.set("pending_followup", pendingFollowUp{UpdateID: 42, ChatID: 1, TS: 1796133000 - 601}); err != nil {
		t.Fatal(err)
	}
	if err := b.SaveState(); err != nil {
		t.Fatal(err)
	}
	r := b.Dispatch(InboxRecord{UpdateID: 101, ChatID: 1, Text: "و اینم", Session: "main"})
	if !r.Deferred || r.FollowUpUID != 0 || r.RewriteText != "" {
		t.Fatalf("expired follow-up consumed: %+v", r)
	}
	if b.pendingFollowUp() != nil {
		t.Fatal("expired follow-up still armed")
	}
}

func TestFollowUpDisarmedByCommand(t *testing.T) {
	b := openTestBot(t)
	b.Dispatch(InboxRecord{UpdateID: 100, ChatID: 1, Text: "[دکمه] followup:42"})
	r := b.Dispatch(InboxRecord{UpdateID: 101, ChatID: 1, Text: "/menu", Session: "main"})
	if r.Deferred {
		t.Fatalf("menu deferred: %+v", r)
	}
	if b.pendingFollowUp() != nil {
		t.Fatal("command did not disarm the follow-up")
	}
}

func TestFollowUpDisarmedByButton(t *testing.T) {
	b := openTestBot(t)
	b.Dispatch(InboxRecord{UpdateID: 100, ChatID: 1, Text: "[دکمه] followup:42"})
	b.Dispatch(InboxRecord{UpdateID: 101, ChatID: 1, Text: "[دکمه] cat:sys"})
	if b.pendingFollowUp() != nil {
		t.Fatal("button tap did not disarm the follow-up")
	}
}

func TestHelpMentionsFollowUpButton(t *testing.T) {
	if !strings.Contains(HelpPages[0], "اضافه کردن جمله") {
		t.Fatal("HelpPages[0] does not mention the follow-up button")
	}
}

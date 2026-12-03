// Follow-up button (v0.6.14, msg 570038688): the ✏️ «اضافه کردن
// جمله» button on the ⏳ card (and, before v0.6.29, under every
// delivered reply — the flusher no longer attaches it there:
// once an answer is fully delivered the user wants buttons for
// that answer, not a generic add-sentence button). The user taps
// it, then sends the sentence — the sentence must NOT become a
// new queued question: it belongs to the tapped reply. The tap
// arms state.json "pending_followup"; the next plain-text
// Dispatch consumes it (Deferred + RewriteText + FollowUpUID)
// and the runner appends it to that turn's claimed record when
// the turn is still running, or starts a new turn carrying the
// "[پیام تکمیلی …]" context when it already finished. Any other
// input meanwhile (command, button tap, panel answer) disarms
// it silently: the user changed their mind.
package bot

import (
	"strconv"
	"strings"

	"musebridge/shared"
)

// pendingFollowUp is the armed "add a sentence" state (state.json
// "pending_followup"). Session "" means the main DM (the tap
// record carries no session; sameSession treats "" and "main" as
// one). Expires after followUpExpiry seconds, like a pending
// prompt (600 s).
type pendingFollowUp struct {
	UpdateID  int64  `json:"update_id"`
	MessageID int64  `json:"message_id"`
	Snippet   string `json:"snippet"`
	ChatID    int64  `json:"chat_id"`
	Session   string `json:"session"`
	TS        int64  `json:"ts"`
}

// followUpCtx is one reply context (state.json "followup_ctx",
// keyed by update_id): what the ✏️ button under that reply
// points at, so the tap can arm the follow-up with the reply's
// own words. Written by the flusher at flush time, pruned
// after followUpCtxTTL. Since v0.6.29 the flusher stores no
// new entries (delivered replies carry no ✏️ anymore) —
// entries still read here are the ones stored for replies
// delivered before the upgrade, and the ⏳ card's ✏️ arms
// with an empty snippet (the turn has no reply yet).
type followUpCtx struct {
	MessageID int64  `json:"message_id"`
	Snippet   string `json:"snippet"`
	TS        int64  `json:"ts"`
}

const followUpExpiry = 600

// followUpArmReply is the fresh confirmation after the tap.
const followUpArmReply = "✏️ جملهٔ اضافه رو بفرست؛ به همون جواب وصل می‌شه 👇"

// pendingFollowUp reads the armed state, or nil. A cleared arm
// is JSON null: unmarshalling into a *struct leaves the pointer
// nil (unmarshalling into a struct value would succeed silently
// and look armed).
func (b *Bot) pendingFollowUp() *pendingFollowUp {
	var fu *pendingFollowUp
	if !b.state.get("pending_followup", &fu) || fu == nil {
		return nil
	}
	return fu
}

// setPendingFollowUp arms the follow-up and persists it.
func (b *Bot) setPendingFollowUp(fu pendingFollowUp) error {
	if err := b.state.set("pending_followup", fu); err != nil {
		return err
	}
	return b.SaveState()
}

// clearPendingFollowUp disarms the follow-up (nil in state.json).
func (b *Bot) clearPendingFollowUp() error {
	if err := b.state.set("pending_followup", nil); err != nil {
		return err
	}
	return b.SaveState()
}

// followUpCtxFor reads the flusher-stored context of one reply.
func (b *Bot) followUpCtxFor(uid string) (followUpCtx, bool) {
	var ctx map[string]followUpCtx
	if !b.state.get("followup_ctx", &ctx) {
		return followUpCtx{}, false
	}
	c, ok := ctx[uid]
	return c, ok
}

// sameSession treats "" and "main" as the same (main-DM) session:
// tap records carry no session, text records carry "main".
func sameSession(a, b string) bool {
	norm := func(s string) string {
		if s == "" {
			return "main"
		}
		return s
	}
	return norm(a) == norm(b)
}

// isFollowUpCandidate reports whether t could be the sentence a
// pending follow-up is waiting for: plain user prose — not a
// command, control note, reply-keyboard label or shortcut.
func (b *Bot) isFollowUpCandidate(t string) bool {
	if t == "" || strings.HasPrefix(t, "/") || strings.HasPrefix(t, "[") {
		return false
	}
	if _, ok := kbTextCommands[t]; ok {
		return false
	}
	if b.shortcut(t) != "" {
		return false
	}
	return true
}

// armFollowUp handles a "[دکمه] followup:<update_id>" tap: arm the
// next plain-text message as a follow-up to that reply. The
// confirmation is a fresh message (NoEdit): editing the tapped
// reply in place would destroy the answer the button hangs under.
func (b *Bot) armFollowUp(chatID int64, action string) Reply {
	uidStr := strings.TrimPrefix(action, "followup:")
	uid, err := strconv.ParseInt(uidStr, 10, 64)
	if err != nil {
		return textReply(chatID, shared.RLM+"این دکمه قدیمیه؛ جواب تازه رو ببین 👆")
	}
	ctx, _ := b.followUpCtxFor(uidStr)
	fu := pendingFollowUp{
		UpdateID:  uid,
		MessageID: ctx.MessageID,
		Snippet:   ctx.Snippet,
		ChatID:    chatID,
		Session:   "",
		TS:        b.nowUnix(),
	}
	if err := b.setPendingFollowUp(fu); err != nil {
		return textReply(chatID, shared.RLM+"نشد؛ دوباره بزن 👆")
	}
	return Reply{ChatID: chatID, Text: shared.RLM + followUpArmReply, ParseMode: "html", NoEdit: true}
}

// followUpMarker builds the "[پیام تکمیلی …]:" prefix the worker
// sees on the rewritten record, quoting the tapped reply's own
// words when the flusher stored them.
func followUpMarker(snippet, text string) string {
	if snippet != "" {
		return "[پیام تکمیلی به «" + snippet + "»]: " + text
	}
	return "[پیام تکمیلی به جواب قبلی]: " + text
}

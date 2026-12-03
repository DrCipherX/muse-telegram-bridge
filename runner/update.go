// Update handling: classify one getUpdates entry, apply the
// gates, and drop an inbox record (or answer inline).
//
//   - message / edited_message: owner/pairing/group gates, then
//     poll.MessageHandler (inbox record, media downloads);
//   - callback_query: answer at once (clears the spinner), then
//     drop a "[دکمه] <data>" inbox record for the dispatch loop
//     — engine panels answer through outbox, worker actions go
//     to a Muse turn, exactly like a typed "[دکمه]";
//   - my_chat_member: join registers the group and greets it
//     once (Python's handle_my_chat_member); leave disables it.
//   - poll_answer: the owner's vote on a bot-sent poll
//     becomes a "[نظرسنجی] ..." inbox note (Python parity);
//   - inline_query: answered with empty results so the client
//     does not hang.
package runner

import (
	"context"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"musebridge/bot"
	"musebridge/panels"
	"musebridge/poll"
	"musebridge/shared"
	"musebridge/tg"
)

// updateMessage extracts the message/edited_message of an update.
func updateMessage(upd tg.Update) map[string]any {
	if m, ok := upd.Raw["message"].(map[string]any); ok {
		return m
	}
	if m, ok := upd.Raw["edited_message"].(map[string]any); ok {
		return m
	}
	return nil
}

func msgChatID(msg map[string]any) int64 {
	chat, _ := msg["chat"].(map[string]any)
	id, _ := toInt64Any(chat["id"])
	return id
}

func msgThreadID(msg map[string]any) int64 {
	id, _ := toInt64Any(msg["message_thread_id"])
	return id
}

// handleUpdate is the Poller handler.
func (r *Runner) handleUpdate(ctx context.Context, upd tg.Update) error {
	switch upd.Kind() {
	case "message", "edited_message":
		msg := updateMessage(upd)
		if msg == nil {
			return nil
		}
		if !r.messageGate(ctx, msg) {
			return nil
		}
		// Fast path (v0.6.20, proposal 1): a whitelisted simple
		// command is answered right here, with one API call —
		// no inbox record, no dispatch scan, no outbox file,
		// no worker wake. Any failure falls through to the
		// normal inbox path below, so a fast-path miss never
		// loses the message.
		if upd.Kind() == "message" && r.tryFastPath(ctx, upd, msg) {
			mid, _ := toInt64Any(msg["message_id"])
			go r.reactToMessage(msgChatID(msg), mid)
			return nil
		}
		err := r.handler.Handle(ctx, upd)
		// Text and non-media messages get the 👀 acknowledgement
		// once the inbox record is dropped (Python's react() after
		// drop_inbox). Media reacts from the poll handler instead:
		// only after its download finishes, like _handle_media.
		if err == nil && !hasMedia(msg) {
			mid, _ := toInt64Any(msg["message_id"])
			go r.reactToMessage(msgChatID(msg), mid)
		}
		if err == nil {
			r.wakeDispatch() // answer without waiting for the scan tick
		}
		return err
	case "callback_query":
		err := r.handleCallback(ctx, upd)
		if err == nil {
			r.wakeDispatch()
		}
		return err
	case "my_chat_member":
		return r.handleMyChatMember(ctx, upd)
	case "poll_answer":
		// Like message/callback: wake the dispatch scan at once
		// so the "[نظرسنجی]" note is answered without waiting
		// for the 1s ticker (and the gateway's own scan).
		err := r.handlePollAnswer(ctx, upd)
		if err == nil {
			r.wakeDispatch()
		}
		return err
	case "inline_query":
		// Inline search (Python's handle_inline_query): tasks,
		// notes and chat sessions, owner only.
		r.answerInlineQuery(ctx, upd)
		return nil
	case "chosen_inline_result":
		r.logf("runner: inline result chosen: %d", upd.UpdateID)
		return nil
	default:
		r.logf("runner: unknown update kind, ignored: %d", upd.UpdateID)
		return nil
	}
}

// tryFastPath answers a whitelisted simple command directly in
// the update handler (v0.6.20, proposal 1): no inbox record, no
// dispatch scan, no outbox file, no worker wake — the reply is
// sent with one API call and lands in well under a second, even
// when the dispatch queue is stuck behind a slow turn.
//
// It runs only for the owner's own private chat in the main
// session, for plain text, and only when the engine renders a
// non-deferred, file-less reply. Any failure returns false and
// the caller falls through to the normal inbox path, so a
// fast-path miss never loses the message.
func (r *Runner) tryFastPath(ctx context.Context, upd tg.Update, msg map[string]any) bool {
	if r.sender == nil {
		return false
	}
	chat, _ := msg["chat"].(map[string]any)
	if chat["type"] != "private" {
		return false
	}
	chatID := msgChatID(msg)
	if chatID == 0 || chatID != ownerChatID(r.dir) {
		return false
	}
	if _, hasThread := msg["message_thread_id"]; hasThread {
		return false
	}
	if poll.CurrentSession(r.dir) != "main" {
		return false
	}
	text, _ := msg["text"].(string)
	if strings.TrimSpace(text) == "" || hasMedia(msg) {
		return false
	}
	mid, _ := toInt64Any(msg["message_id"])
	engine, err := bot.Open(r.dir, nil)
	if err != nil {
		return false
	}
	engine.Ping = r.ping
	reply, ok := engine.FastReply(chatID, "main", text)
	if !ok || reply.Deferred || reply.File != "" || strings.TrimSpace(reply.Text) == "" {
		return false
	}
	var kb map[string]any
	if len(reply.Inline) > 0 {
		kb = inlineKeyboard(reply.Inline)
	}
	if _, err := r.sender.SendMessageReply(ctx, chatID, reply.Text, reply.ParseMode, kb, 0, mid); err != nil {
		return false
	}
	rec := bot.InboxRecord{UpdateID: upd.UpdateID, ChatID: chatID, Text: text, Session: "main", MessageID: mid}
	r.appendTranscript(rec, reply)
	r.logf("runner: fast-path answered %d (%s)", upd.UpdateID, replySummary(reply))
	return true
}

// hasMedia reports whether the message carries a media part
// (photo/document/voice/video/sticker, Python's check order).
func hasMedia(msg map[string]any) bool {
	for _, kind := range []string{"photo", "document", "voice", "video", "sticker"} {
		if _, ok := msg[kind]; ok {
			return true
		}
	}
	return false
}

// reactToMessage puts the 👀 acknowledgement on the user's
// message (Python's react() after drop_inbox). It runs off the
// poll loop: a hung call on the flaky proxy must not stall the
// next update, and a failure is decoration, never an error.
func (r *Runner) reactToMessage(chatID, messageID int64) {
	if r.sender == nil || messageID == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = r.sender.SetMessageReaction(ctx, chatID, messageID, "👀")
}

// handleCallback answers the tap immediately, then drops the
// "[دکمه] <data>" inbox record for the dispatch loop. Worker
// action buttons arrive minted as "act:<key>": the key is
// resolved here against actions.json (Python's bot.py:6066 did
// the same inline) so the worker sees the real action, not an
// opaque key it cannot interpret.
func (r *Runner) handleCallback(ctx context.Context, upd tg.Update) error {
	cq, _ := upd.Raw["callback_query"].(map[string]any)
	if cq == nil {
		return nil
	}
	id, _ := cq["id"].(string)
	data, _ := cq["data"].(string)
	if data == "" {
		return nil
	}
	msg, _ := cq["message"].(map[string]any)
	if msg == nil {
		// Tap on a deleted/inline message: nothing to drop;
		// say so instead of silently swallowing the tap.
		if id != "" {
			_ = r.sender.AnswerCallback(ctx, id, panels.StaleToast)
		}
		return nil
	}
	chatID := msgChatID(msg)
	owner := ownerChatID(r.dir)
	// Python's gate: a tap counts only from the owner — in a
	// group the tapper must be the owner. A stranger tapping a
	// panel button in a group used to reach the inbox as Muse.
	from, _ := cq["from"].(map[string]any)
	senderID, _ := toInt64Any(from["id"])
	chat, _ := msg["chat"].(map[string]any)
	chatType, _ := chat["type"].(string)
	if owner != 0 && chatID != owner &&
		!(senderID == owner && (chatType == "group" || chatType == "supergroup")) {
		if id != "" {
			_ = r.sender.AnswerCallback(ctx, id, "")
		}
		return nil // a stranger's tap on an old keyboard
	}
	// Resolve worker action buttons minted as act:<key>.
	fromAct := false
	if strings.HasPrefix(data, "act:") {
		reg := newActionsRegistry(r.dir)
		reg.now = r.now // mint and resolve share the Runner's clock
		action := reg.resolve(strings.TrimPrefix(data, "act:"))
		if action == "" {
			if id != "" {
				_ = r.sender.AnswerCallback(ctx, id, panels.ExpiredButtonToast)
			}
			return nil
		}
		data = action
		fromAct = true
	}
	// Unknown or stale callback (an old panel, or a forged tap):
	// toast it instead of waking a worker turn (Python's final
	// else). Engine callbacks (ParseCallback) and worker actions
	// (ParseWorkerAction) are both known; gorewrite: buttons are
	// minted by the worker itself.
	//
	// A resolved act: key is different (v0.6.28, msg 570038870):
	// the runner itself minted that button, so its action is
	// real by construction — even a free-text worker action
	// ("چرخهٔ پیشنهاد فعالانه را بساز") or a new action the
	// parsers do not list yet ("proactive_mute") must reach the
	// engine/worker instead of the stale toast (Python: any
	// button tap becomes a worker turn). Only a raw unknown
	// callback_data toasts stale.
	if !fromAct && !panels.ParseCallback(data).Known && !panels.ParseWorkerAction(data).Known &&
		!strings.HasPrefix(data, "gorewrite:") {
		if id != "" {
			_ = r.sender.AnswerCallback(ctx, id, panels.StaleToast)
		}
		return nil
	}
	if id != "" {
		_ = r.sender.AnswerCallback(ctx, id, "")
	}
	// A resolved act: button becomes a one-shot cancel while the
	// worker runs (Python's editMessageReplyMarkup to _cancel_kb):
	// a double-tap cannot spawn a second worker turn. Pending
	// prompts and relay_main get their own engine reply instead.
	// The swap destroys the message's buttons, so the original
	// keyboard is saved first (v0.6.29): the flusher restores
	// it when the turn ends, instead of leaving a lone ❌ لغو
	// where the reply's contextual buttons used to be.
	if fromAct {
		wa := panels.ParseWorkerAction(data)
		if data != "relay_main" && !wa.Pending {
			msgID, _ := toInt64Any(msg["message_id"])
			if msgID != 0 {
				if mk, ok := msg["reply_markup"].(map[string]any); ok && isCancelOnlyKeyboard(mk) {
					// Already swapped: the turn for this button
					// is running, and this tap is its in-flight
					// double — not a new turn. Drop it silently
					// (the callback was already answered above)
					// instead of dispatching a duplicate turn
					// that would end by restoring a dead ❌.
					return nil
				}
				if mk, ok := msg["reply_markup"].(map[string]any); ok {
					saveKeyboardForTap(r.dir, strconv.FormatInt(upd.UpdateID, 10), chatID, msgID, mk, r.now())
				}
				kb := map[string]any{"inline_keyboard": []any{[]any{
					map[string]any{"text": "❌ لغو", "callback_data": fmt.Sprintf("cancel:%d", upd.UpdateID)},
				}}}
				_ = r.sender.EditMessageReplyMarkup(ctx, chatID, msgID, kb)
			}
		}
	}
	session := ""
	if chat, _ := msg["chat"].(map[string]any); chat != nil {
		if t, _ := chat["type"].(string); t == "group" || t == "supergroup" {
			session = groupSessionFor(chatID, msgThreadID(msg))
		}
	}
	var fromName any
	if from != nil {
		fromName, _ = from["first_name"].(string)
	}
	msgID, _ := toInt64Any(msg["message_id"])
	_, err := poll.DropInboxMsg(r.dir, upd.UpdateID, chatID, "[دکمه] "+data, fromName, session, r.now(), msgID)
	return err
}

// pollRegistry is one polls.json entry (written when the bot
// sends a native poll): the question and options, so a later
// vote can be reported in words.
type pollRegistryEntry struct {
	Question string   `json:"question"`
	Options  []string `json:"options"`
}

// pollRegistryMax is Python's cap (bot.py keeps the last 50).
const pollRegistryMax = 50

// registerPoll records a sent poll in polls.json (called by
// SendPoll on success). Over the cap, one entry is dropped.
func registerPoll(dir, id, question string, options []string) {
	var reg map[string]pollRegistryEntry
	shared.LoadJSON(filepath.Join(dir, "polls.json"), &reg)
	if reg == nil {
		reg = map[string]pollRegistryEntry{}
	}
	reg[id] = pollRegistryEntry{Question: question, Options: options}
	for len(reg) > pollRegistryMax {
		for k := range reg {
			if k != id {
				delete(reg, k)
				break
			}
		}
	}
	_ = shared.SaveJSON(filepath.Join(dir, "polls.json"), reg)
}

// handlePollAnswer mirrors Python's handle_poll_answer: only the
// owner's vote counts, and only for a poll the bot sent (in
// polls.json). The vote becomes a "[نظرسنجی] ..." inbox note
// for the worker — a native poll game answer used to be
// silently dropped.
func (r *Runner) handlePollAnswer(ctx context.Context, upd tg.Update) error {
	pa, _ := upd.Raw["poll_answer"].(map[string]any)
	if pa == nil {
		return nil
	}
	user, _ := pa["user"].(map[string]any)
	userID, _ := toInt64Any(user["id"])
	owner := ownerChatID(r.dir)
	if owner == 0 || userID != owner {
		return nil
	}
	pollID, _ := pa["poll_id"].(string)
	var reg map[string]pollRegistryEntry
	shared.LoadJSON(filepath.Join(r.dir, "polls.json"), &reg)
	info := reg[pollID]
	var chosen []string
	if ids, ok := pa["option_ids"].([]any); ok {
		for _, v := range ids {
			i, _ := toInt64Any(v)
			if i >= 0 && int(i) < len(info.Options) {
				chosen = append(chosen, info.Options[i])
			} else {
				chosen = append(chosen, fmt.Sprintf("گزینه %d", i+1))
			}
		}
	}
	if len(chosen) == 0 {
		return nil
	}
	q := info.Question
	if q == "" {
		q = "?"
	}
	text := fmt.Sprintf("[نظرسنجی] کاربر گزینه «%s» را انتخاب کرد (poll: %s)",
		strings.Join(chosen, "، "), q)
	_, err := poll.DropInbox(r.dir, upd.UpdateID, owner, text, nil, "", r.now())
	return err
}

// handleMyChatMember registers the group and greets it once on
// join (Python's handle_my_chat_member), disables it on leave:
// Telegram reports the bot's own membership here reliably, even
// under group privacy mode. A bare add with no message used to
// leave the group unregistered and unwelcomed — the gate only
// records groups on messages that pass it.
func (r *Runner) handleMyChatMember(ctx context.Context, upd tg.Update) error {
	mcm, _ := upd.Raw["my_chat_member"].(map[string]any)
	if mcm == nil {
		return nil
	}
	chat, _ := mcm["chat"].(map[string]any)
	chatID, _ := toInt64Any(chat["id"])
	title, _ := chat["title"].(string)
	newMember, _ := mcm["new_chat_member"].(map[string]any)
	status, _ := newMember["status"].(string)
	gf := loadGroups(r.dir)
	key := strconv.FormatInt(chatID, 10)
	g := gf.Groups[key]
	switch status {
	case "member", "administrator":
		// Join: register + enable; greet once (welcomed is only
		// set after a successful send, so a failed welcome
		// retries on the next join event).
		if title != "" {
			g.Title = title
		}
		g.Seen = r.now()
		on := true
		g.Enabled = &on
		gf.Groups[key] = g
		saveGroups(r.dir, gf)
		if !g.Welcomed && ownerChatID(r.dir) != 0 && r.sender != nil {
			text := shared.RLM + "سلام 👋 من <b>Muse</b> هستم — دستیار سایفر.\n\n" +
				"توی گروه با <b>منشن</b> یا <b>ریپلای</b> به پیام‌هام جواب می‌دم (پیش‌فرض: فقط سایفر). " +
				"تنظیم تریگر و مخاطب از داخل خود ربات: /groups"
			if _, err := sendText(ctx, r.sender, chatID, text, "html", nil, 0); err == nil {
				g.Welcomed = true
				gf.Groups[key] = g
				saveGroups(r.dir, gf)
			} else {
				r.logf("runner: group welcome failed: %v", err)
			}
		}
	case "left", "kicked":
		// Leave: disable so /groups stops showing a dead group
		// as active; reset welcomed so a later re-add greets
		// the group again (Python parity).
		off := false
		g.Enabled = &off
		g.Welcomed = false
		g.Seen = r.now()
		if g.Title == "" {
			g.Title = title
		}
		gf.Groups[key] = g
		saveGroups(r.dir, gf)
	}
	text := fmt.Sprintf("[my_chat_member] ربات در گروه «%s» وضعیت «%s» گرفت.", title, status)
	_, err := poll.DropInbox(r.dir, upd.UpdateID, chatID, text, nil, groupSessionFor(chatID, 0), r.now())
	return err
}

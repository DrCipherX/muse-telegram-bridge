// Dispatch loop: claim inbox records, answer what the engine
// can answer locally, restore the rest for the Muse hook.
//
// Claim protocol (same as the telegram-inbox hook): atomic
// rename msg-<id>.json → claimed-msg-<id>.json. A failed rename
// means another worker already has it — skip silently.
//
//   - unparsable record: moved to trash/ (a poison file must
//     never be re-claimed every scan forever);
//   - cancelled (state.json "cancelled" holds the update_id):
//     claimed file deleted, id dropped from cancelled, silence;
//   - Deferred: the record is restored to msg-<id>.json for the
//     hook, marked seen (claimed at most once per process
//     lifetime — otherwise this loop would win the race against
//     the hook's 10s poll on every scan), and a static ⏳
//     placeholder is sent when none is showing;
//   - instant answer: the reply is written to
//     outbox/reply-<id>.json (same shape as the shadow engine's
//     would-be replies), the exchange is appended to the
//     session transcript, and the claimed file is deleted.
package runner

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"musebridge/bot"
	"musebridge/gateway"
	"musebridge/poll"
	"musebridge/shared"
	"musebridge/tasks"
)

// dispatchScan processes every unclaimed inbox record once.
func (r *Runner) dispatchScan(ctx context.Context) {
	ents, err := os.ReadDir(filepath.Join(r.dir, "inbox"))
	if err != nil {
		if !os.IsNotExist(err) {
			r.logf("runner: inbox scan: %v", err)
		}
		return
	}
	var ids []int64
	for _, e := range ents {
		if e.IsDir() || !strings.HasPrefix(e.Name(), "msg-") || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		id, err := strconv.ParseInt(strings.TrimSuffix(strings.TrimPrefix(e.Name(), "msg-"), ".json"), 10, 64)
		if err != nil {
			continue
		}
		r.seenMu.Lock()
		seen := r.seen[id]
		r.seenMu.Unlock()
		if seen {
			continue // already deferred once; the hook owns it now
		}
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	for _, id := range ids {
		if ctx.Err() != nil {
			return
		}
		r.dispatchOne(ctx, id)
	}
}

// dispatchOne claims and handles one inbox record.
func (r *Runner) dispatchOne(ctx context.Context, id int64) {
	inboxDir := filepath.Join(r.dir, "inbox")
	name := fmt.Sprintf("msg-%d.json", id)
	claimed := filepath.Join(inboxDir, "claimed-"+name)
	// v0.6.32 claim race (msg 570038901): rename(2) silently
	// REPLACES an existing destination, so when a redelivered
	// update re-created the plain file beside a live claim, the
	// 1s dispatch scan destroyed the worker's claimed record
	// within a second and started a second turn for the same
	// message. Never rename over a held claim; the claim wins
	// and the gateway routes the plain duplicate as
	// skip-claimed. (The plain file is left alone: deleting it
	// would strand the message if the claim's worker is dead --
	// recovery needs the plain file gone first -- see
	// RecoverStaleClaims. The scan retries this id once a
	// second until the claim resolves; that is one stat call.)
	if _, err := os.Stat(claimed); err == nil {
		return // claimed by a worker already; the claim wins
	}
	if err := os.Rename(filepath.Join(inboxDir, name), claimed); err != nil {
		return // another worker claimed it first
	}
	rec, err := readInboxRecord(claimed)
	if err != nil {
		r.logf("runner: inbox %d unparsable: %v", id, err)
		// trash/ may not exist (fresh dir, VM replacement):
		// without it the rename fails, the claimed file stays
		// and is re-claimed, re-logged and re-failed forever.
		_ = os.MkdirAll(filepath.Join(r.dir, "trash"), 0o755)
		_ = os.Rename(claimed, filepath.Join(r.dir, "trash", fmt.Sprintf("unparsable-%s-%d.json", strings.TrimSuffix(name, ".json"), r.now())))
		return
	}
	// Remember what this turn's answer threads onto (v0.6.9):
	// the flusher defaults a reply_to-less outbox reply to
	// this message_id, so worker-written replies land as
	// replies even when the worker forgets "reply_to".
	r.setReplyTo(rec.UpdateID, rec.MessageID)

	// Cancel check (same rule as the hook): a cancelled note is
	// answered with silence.
	if canc := cancelledIDs(r.dir); canc != nil {
		if _, ok := canc[strconv.FormatInt(id, 10)]; ok {
			_ = os.Remove(claimed)
			delete(canc, strconv.FormatInt(id, 10))
			_ = mutateState(r.dir, func(m map[string]json.RawMessage) error {
				return stateSet(m, "cancelled", canc)
			})
			clearInflight(r.dir, strconv.FormatInt(id, 10))
			r.clearPlaceholderFor(ctx, strconv.FormatInt(id, 10))
			r.logf("runner: inbox %d suppressed (cancelled)", id)
			return
		}
	}

	// Engine dispatch holds shared.TasksJSONMu across its
	// load→save (v0.6.33): the engine opens fresh stores per
	// record and its handlers save tasks.json, while the flush
	// and jobs loops do their own load→mutate→save of the same
	// file — without the lock one side's status change was
	// silently lost (a task marked running flipping back to
	// queued, then dispatched twice).
	shared.TasksJSONMu.Lock()
	reply, err := r.cfg.Dispatch(ctx, rec)
	shared.TasksJSONMu.Unlock()
	if err != nil {
		// Engine failure (corrupt store, …): restore the record
		// so the hook can still try it — a runner error must not
		// eat a user message. Mark seen so we don't spin on it.
		r.logf("runner: dispatch %d failed: %v (restored for hook)", id, err)
		r.markSeen(id)
		_ = os.Rename(claimed, filepath.Join(inboxDir, name))
		return
	}
	if reply.Deferred {
		// ✏️ button follow-up (v0.6.14): the sentence belongs
		// to the tapped reply's turn. A finished turn takes
		// the RewriteText path below (new turn, same context)
		// — it is never merged into whatever other turn
		// happens to be running.
		if reply.FollowUpUID != 0 {
			if r.tryAppendFollowUpTo(rec, reply.FollowUpUID) {
				_ = os.Remove(claimed)
				r.logf("runner: inbox %d merged as follow-up to %d (button)", id, reply.FollowUpUID)
				return
			}
		} else if r.tryAppendFollowUp(rec) {
			_ = os.Remove(claimed)
			r.logf("runner: inbox %d merged as follow-up (no separate turn)", id)
			return
		}
		// A pending answer keeps its question context: rewrite
		// the restored record's text before the hook claims it.
		if reply.RewriteText != "" {
			if err := rewriteClaimedText(claimed, reply.RewriteText); err != nil {
				r.logf("runner: dispatch %d: rewrite text: %v", id, err)
			}
		}
		r.markSeen(id)
		_ = os.Rename(claimed, filepath.Join(inboxDir, name))
		// Track the deferred note so the keypad ❌ لغو / /cancel
		// can flag it as cancelled while the worker runs.
		noteInflight(r.dir, id, r.now())
		r.ensurePlaceholder(ctx, rec)
		return
	}

	// Instant answer: write the outbox reply, append the
	// exchange to the transcript, drop the claimed record.
	if err := writeReplyFileUID(r.dir, reply, id, rec.MessageID); err != nil {
		r.logf("runner: reply %d: write outbox: %v (restored for hook)", id, err)
		r.markSeen(id)
		_ = os.Rename(claimed, filepath.Join(inboxDir, name))
		return
	}
	r.wakeFlush() // don't wait for the flush loop's next tick
	r.appendTranscript(rec, reply)
	_ = os.Remove(claimed)
	r.logf("runner: answered %d locally (%s)", id, replySummary(reply))
	// QueueKick (qu:start, qu:queue, pj:qstart, newqueue): the
	// user just turned a queue on — start the next queued task
	// of every idle lane right away instead of waiting for the
	// watchdog's next tick. healIdleLanes loads→marks→saves
	// tasks.json: same lock as the engine dispatch above.
	if reply.QueueKick {
		shared.TasksJSONMu.Lock()
		if store, err := tasks.Open(filepath.Join(r.dir, "tasks.json")); err == nil {
			r.healIdleLanes(store, time.Unix(r.now(), 0))
		} else {
			r.logf("runner: queue kick: open tasks: %v", err)
		}
		shared.TasksJSONMu.Unlock()
	}
}

// readInboxRecord decodes one claimed inbox file.
func readInboxRecord(path string) (bot.InboxRecord, error) {
	var rec bot.InboxRecord
	raw, err := os.ReadFile(path)
	if err != nil {
		return rec, err
	}
	if err := json.Unmarshal(raw, &rec); err != nil {
		return rec, err
	}
	return rec, nil
}

// rewriteClaimedText replaces the "text" of a claimed inbox
// record in place, preserving every other key (decoded as
// RawMessage so no field is lost or re-typed).
func rewriteClaimedText(path, text string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return err
	}
	b, err := json.Marshal(text)
	if err != nil {
		return err
	}
	m["text"] = b
	return shared.SaveJSON(path, m)
}

// writeReplyFileUID writes outbox/reply-<uid>.json in the
// outbox shape (chat_id, text, parse_mode, inline_keyboard,
// buttons, file, task_done when present). replyTo threads a
// fresh reply onto the user's message (reply_to_message_id);
// it is skipped for in-place edits (Edit != 0), which already
// target the tapped message.
func writeReplyFileUID(dir string, reply bot.Reply, uid, replyTo int64) error {
	doc := map[string]any{"chat_id": reply.ChatID, "text": reply.Text}
	if reply.ParseMode != "" {
		doc["parse_mode"] = reply.ParseMode
	}
	if len(reply.Inline) > 0 {
		doc["inline_keyboard"] = reply.Inline
	}
	if len(reply.Actions) > 0 {
		doc["buttons"] = reply.Actions
	}
	if reply.ReplyKB != nil {
		// Persistent reply keyboard (v0.6.40): the phone's
		// keypad — sent as reply_markup by the flusher.
		doc["reply_keyboard"] = reply.ReplyKB
	}
	if reply.File != "" {
		doc["file"] = reply.File
	}
	if reply.Poll != nil {
		doc["poll"] = reply.Poll
	}
	if reply.TaskDone != 0 {
		doc["task_done"] = reply.TaskDone
	}
	if reply.Edit != 0 {
		doc["edit_message_id"] = reply.Edit
	}
	if replyTo != 0 && reply.Edit == 0 {
		doc["reply_to"] = replyTo
	}
	b, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	return shared.WriteFileAtomic(filepath.Join(dir, "outbox", fmt.Sprintf("reply-%d.json", uid)), b, 0o644)
}

// replySummary is a one-line log label for a reply.
func replySummary(reply bot.Reply) string {
	if reply.Text == "" {
		return "empty"
	}
	return shared.Truncate(strings.ReplaceAll(reply.Text, "\n", " "), 60)
}

// markSeen records a Deferred update_id as claimed-once.
func (r *Runner) markSeen(id int64) {
	r.seenMu.Lock()
	r.seen[id] = true
	r.seenMu.Unlock()
}

// appendTranscript appends one exchange to the session
// transcript, in the format the hook worker uses:
// "[YYYY-MM-DD HH:MM Tehran] کاربر (تلگرام): <text>\n[Muse]: <reply>".
func (r *Runner) appendTranscript(rec bot.InboxRecord, reply bot.Reply) {
	name := "transcript.md"
	if rec.Session != "" && rec.Session != "main" {
		name = "transcript-" + rec.Session + ".md"
	}
	ts := shared.TehranStr(r.now(), "%Y-%m-%d %H:%M")
	entry := fmt.Sprintf("\n\n[%s Tehran] کاربر (تلگرام): %s\n[Muse]: %s\n",
		ts, rec.Text, reply.Text)
	f, err := os.OpenFile(filepath.Join(r.dir, name), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		r.logf("runner: transcript append: %v", err)
		return
	}
	defer f.Close()
	if _, err := f.WriteString(entry); err != nil {
		r.logf("runner: transcript append: %v", err)
	}
}

// ---- placeholder (static ⏳) ----------------------------------

// ensurePlaceholder sends the ⏳ message for deferred work
// when none is showing. The first body is already the live
// card's frame 0 (spinner + elapsed clock); jobs.go re-renders
// it from the turn's progress-<uid>.json file as the worker advances (Python's
// _apply_progress). The card carries two real buttons
// (placeholderKeyboard): ✏️ اضافه کردن جمله arms a follow-up
// sentence to the running turn, and ❌ لغو cancels it
// (cancel:<update_id>, Python's _cancel_kb on the ⏳ ack):
// without them a deferred worker turn could not be extended
// or cancelled from Telegram at all. A failure is swallowed:
// the reply still arrives through the outbox.
//
// The card is a REPLY to the user's message (v0.6.8,
// msg 570038677): sendMessageReply threads it onto the question,
// so the user sees at a glance which message the bar belongs
// to — no copy of the user's text in the card (long messages
// were duplicated into the progress section, and the user said
// a reply is better). A record with no message_id (synthetic
// queue dispatches) falls back to a plain send.
//
// When a card is already showing for an earlier turn, the new
// turn does NOT reuse the message: a reused card would stay
// attached (as a reply) to the old message and keep the old
// turn's ❌ لغو button (the old code never even updated
// phUpdateID on reuse, so cancel hit the wrong turn). The old
// card is deleted and a fresh reply-card is sent for the new
// message — still at most one ⏳ in the chat, now attached to
// the right message.
//
// The swap is send-then-delete (v0.6.12): the replacement card
// is sent FIRST, and the old card is dropped only once the new
// one exists. Deleting first left the user with no card at all
// when the replacement send failed — 2026-12-02, msgs 683/686:
// a 429 storm killed 686's card send right after 683's live
// card (mid=558) had been deleted, so the user watched the
// audit's progress bar vanish mid-work and read it as "stuck".
func (r *Runner) ensurePlaceholder(ctx context.Context, rec bot.InboxRecord) {
	if r.sender == nil {
		return
	}
	now := r.now()
	r.phMu.Lock()
	active := r.phMsgID != 0
	sameTurn := active && r.phUpdateID != 0 && r.phUpdateID == rec.UpdateID
	r.phMu.Unlock()
	if sameTurn {
		// Same turn deferring again: keep the message, reset
		// its clock so the animation cap keys off the new start.
		r.phMu.Lock()
		r.phSince = now
		r.phFrame, r.phLastRender, r.phProgTs = 0, 0, 0
		r.phProg, r.phHasProg, r.phText = progressDoc{}, false, ""
		r.phWakeSecs = 0
		r.phMu.Unlock()
		r.persistPlaceholder()
		r.renderProgress(ctx)
		return
	}
	thread := int64(0)
	if t, ok := poll.SessionThread(rec.Session); ok {
		thread = t
	}
	body := renderProgressText(progressDoc{}, 0, now, now)
	kb := placeholderKeyboard(rec.UpdateID)
	mid, err := r.sendPlaceholderCard(ctx, rec, body, kb, thread)
	if err != nil || mid == 0 {
		// No replacement card: the old turn's live card (if
		// any) stays — its worker is still running, and a
		// missing card is better than a deleted one.
		return
	}
	if active {
		// The fresh card exists: now drop the old one.
		r.clearPlaceholder(ctx)
	}
	r.phMu.Lock()
	r.phChatID, r.phMsgID, r.phSince, r.phThread = rec.ChatID, mid, now, thread
	r.phUpdateID = rec.UpdateID
	r.phText = body
	r.phKB = kb
	r.phFrame, r.phLastRender, r.phProgTs, r.phProg, r.phHasProg = 0, now, 0, progressDoc{}, false
	r.phWakeSecs = 0
	r.phMu.Unlock()
	// Persist the card's identity at once: if this process (or
	// the VM) dies mid-turn, the next runner adopts it instead
	// of orphaning it (2026-12-02).
	r.persistPlaceholder()
	// Seed the card's first real progress frame at once (v0.6.10):
	// the worker overwrites this with its own steps when it wakes.
	r.writeInitialProgress(rec, now)
}

// sendPlaceholderCard sends the ⏳ card's first frame: as a reply
// to the user's message when its id is known, else a plain send
// (synthetic queue records carry no message_id).
func (r *Runner) sendPlaceholderCard(ctx context.Context, rec bot.InboxRecord, body string, kb map[string]any, thread int64) (int64, error) {
	if rec.MessageID != 0 {
		return r.sender.SendMessageReply(ctx, rec.ChatID, body, "", kb, thread, rec.MessageID)
	}
	return r.sender.SendMessage(ctx, rec.ChatID, body, "", kb, thread)
}

// clearPlaceholderFor deletes the ⏳ message, but only when it
// belongs to the given update_id (v0.6.8, msg 570038677): any
// reply-<id> delivery used to clear the card, so opening a menu
// while a worker turn was in flight deleted the live progress
// bar the moment the instant menu answer was sent. A card with
// no tracked update_id (adopted legacy file) still clears —
// there is nothing to attribute it to.
func (r *Runner) clearPlaceholderFor(ctx context.Context, uid string) {
	r.phMu.Lock()
	owner := r.phUpdateID
	r.phMu.Unlock()
	if owner != 0 && strconv.FormatInt(owner, 10) != uid {
		return // another turn's card: leave it alone
	}
	r.clearPlaceholder(ctx)
}

// appendMarker separates a follow-up from the original text in
// a claimed record (v0.6.8): the in-flight worker re-reads its
// claimed file before answering and covers the appended part in
// the same reply.
const appendMarker = "\n\n[پیام تکمیلی]: "

// followUpWindow is how fresh a claimed turn must be to accept
// an appended follow-up: the gateway's stale-claim recovery
// window (45s, v0.6.31). An older claim is presumed dead and will be
// recovered as its own message — appending to it would park
// the follow-up until then. Freshness is liveness, not age:
// turnAcceptsFollowUp also accepts a turn whose worker is alive
// (fresh progress-<uid>.json for this turn), however long the
// turn has been running.
const followUpWindow = 45

// turnAcceptsFollowUp reports whether the claimed turn uid may
// still take an appended follow-up sentence (v0.6.33, msg
// 570038902). The old check read only the claimed file's mtime
// — the time the poller dropped the record — so a turn running
// longer than 45s never accepted follow-ups even though its
// worker was alive and re-reads the claimed file before
// replying; the user's added sentence then started a second
// turn instead of joining the first. A turn accepts when its
// claim is fresh (dropped within followUpWindow) or its worker
// is alive (gateway.WorkerAliveForUID: this turn's progress
// file fresh, same signal stale-claim recovery uses).
func (r *Runner) turnAcceptsFollowUp(uid int64, dropped time.Time) bool {
	if r.now()-dropped.Unix() <= followUpWindow {
		return true
	}
	return gateway.WorkerAliveForUID(r.dir, strconv.FormatInt(uid, 10), float64(r.now()))
}

// isPlainUserText reports whether a message is ordinary user
// prose (not a command, button tap, panel note, queue/cron
// dispatch or other "[...]" control note). Only plain prose
// ever appends to (or accepts) a follow-up.
func isPlainUserText(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" {
		return false
	}
	return !strings.HasPrefix(s, "/") && !strings.HasPrefix(s, "[")
}

// tryAppendFollowUp merges a deferred plain-text message into
// an in-flight turn of the same session instead of waking a
// second worker for it (v0.6.8, msg 570038677): the user sends
// a message, then remembers a few more sentences while the
// first turn is still running — those sentences belong to the
// same thought, not to a next message. Only plain user text
// qualifies, and the in-flight turn must accept follow-ups
// (turnAcceptsFollowUp: fresh claim, or a live worker however
// long the turn has run — v0.6.33), same session, same chat. The merge rewrites the claimed
// record atomically (tmp + rename); the caller deletes the
// follow-up's own claimed file, so the gateway never wakes for
// it. The in-flight worker re-reads its claimed file before
// writing its reply (hook prompt rule) and answers the appended
// part in the same reply. Returns true when merged.
//
// Race: the in-flight worker may delete its claimed file
// between the scan and the rewrite — the rewrite then recreates
// a stale claimed file, which the gateway's stale-claim
// recovery reclaims after 45s as its own message. The
// follow-up is delayed, never lost.
func (r *Runner) tryAppendFollowUp(rec bot.InboxRecord) bool {
	if rec.RelayTo != nil || !isPlainUserText(rec.Text) {
		return false
	}
	inboxDir := filepath.Join(r.dir, "inbox")
	ents, err := os.ReadDir(inboxDir)
	if err != nil {
		return false
	}
	var best string
	var bestMtime time.Time
	for _, e := range ents {
		name := e.Name()
		if e.IsDir() || !strings.HasPrefix(name, "claimed-msg-") || !strings.HasSuffix(name, ".json") {
			continue
		}
		uid, err := strconv.ParseInt(strings.TrimSuffix(strings.TrimPrefix(name, "claimed-msg-"), ".json"), 10, 64)
		if err != nil || uid == rec.UpdateID {
			continue
		}
		info, err := e.Info()
		if err != nil || !r.turnAcceptsFollowUp(uid, info.ModTime()) {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(inboxDir, name))
		if err != nil {
			continue
		}
		var target bot.InboxRecord
		if err := json.Unmarshal(raw, &target); err != nil {
			continue
		}
		if target.Session != rec.Session || target.ChatID != rec.ChatID || !isPlainUserText(target.Text) {
			continue
		}
		if info.ModTime().After(bestMtime) {
			best, bestMtime = name, info.ModTime()
		}
	}
	if best == "" {
		return false
	}
	// Re-read under the fresh check: the turn may have finished
	// between the scan and now — only write when the claimed
	// file is still there (its worker deletes it when done).
	path := filepath.Join(inboxDir, best)
	if err := appendFollowUpToFile(path, rec.Text); err != nil {
		return false
	}
	r.logf("runner: follow-up %d appended to in-flight %s", rec.UpdateID, best)
	return true
}

// tryAppendFollowUpTo merges a deferred plain-text message into
// the claimed turn with the given update_id (v0.6.14, the ✏️
// button): the user tapped the button under that turn's reply,
// so the sentence belongs to THAT turn — not merely to the
// newest in-flight one. Same freshness and plain-text rules as
// tryAppendFollowUp. Returns false when the turn is already
// finished (its claimed file is gone): the caller then starts a
// new turn carrying the "[پیام تکمیلی …]" context instead.
func (r *Runner) tryAppendFollowUpTo(rec bot.InboxRecord, uid int64) bool {
	if rec.RelayTo != nil || !isPlainUserText(rec.Text) {
		return false
	}
	path := filepath.Join(r.dir, "inbox", fmt.Sprintf("claimed-msg-%d.json", uid))
	info, err := os.Stat(path)
	if err != nil || !r.turnAcceptsFollowUp(uid, info.ModTime()) {
		return false
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	var target bot.InboxRecord
	if err := json.Unmarshal(raw, &target); err != nil {
		return false
	}
	if target.Session != rec.Session || target.ChatID != rec.ChatID || !isPlainUserText(target.Text) {
		return false
	}
	if err := appendFollowUpToFile(path, rec.Text); err != nil {
		return false
	}
	r.logf("runner: follow-up %d appended to in-flight %d (button)", rec.UpdateID, uid)
	return true
}

// appendFollowUpToFile appends "[پیام تکمیلی]: <text>" to the
// "text" of the claimed record at path, atomically (tmp +
// rename via shared.SaveJSON). The caller must have checked the
// file is still there: a worker that finished between the check
// and this write leaves a stale claimed file behind, which the
// gateway's stale-claim recovery reclaims as its own message —
// the follow-up is delayed, never lost.
func appendFollowUpToFile(path, text string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return err
	}
	var cur string
	if b, ok := m["text"]; ok {
		_ = json.Unmarshal(b, &cur)
	}
	cur += appendMarker + text
	b, err := json.Marshal(cur)
	if err != nil {
		return err
	}
	m["text"] = b
	return shared.SaveJSON(path, m)
}

// clearPlaceholder deletes the ⏳ message (best effort) once a
// reply has been sent, and drops the persisted card so a later
// startup never adopts it. The turn's per-turn progress file
// goes away too (v0.6.38): a finished turn's steps must not
// be re-read as live after a restart.
func (r *Runner) clearPlaceholder(ctx context.Context) {
	r.phMu.Lock()
	chatID, msgID := r.phChatID, r.phMsgID
	uid := r.phUpdateID
	r.phChatID, r.phMsgID, r.phSince, r.phThread, r.phText = 0, 0, 0, 0, ""
	r.phUpdateID = 0
	r.phKB = nil
	r.phFrame, r.phLastRender, r.phProgTs, r.phProg, r.phHasProg = 0, 0, 0, progressDoc{}, false
	r.phWakeSecs = 0
	r.phMu.Unlock()
	r.dropPlaceholderFile()
	dropTurnProgress(r.dir, uid)
	if msgID == 0 || r.sender == nil {
		return
	}
	_ = r.sender.DeleteMessage(ctx, chatID, msgID)
}

// placeholderActive reports whether a ⏳ is showing (tests).
func (r *Runner) placeholderActive() bool {
	r.phMu.Lock()
	defer r.phMu.Unlock()
	return r.phMsgID != 0
}

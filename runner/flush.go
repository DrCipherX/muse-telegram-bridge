// Flush loop: outbox files → Telegram, through
// outbox.Flusher's decisions.
//
// One pass: reload the cancelled map (the hook and the user
// change it), list outbox/*.json, and for each file let the
// flusher decide. On ActionSend the file is decoded and
// delivered; afterwards the loop applies the post-send effects
// Python's flush_outbox applies: thread mapping dropped, panel
// cache mirrored, task_done queue advanced, placeholder
// cleared for reply-* files, dedupe key recorded.
//
// Error taxonomy (see deliver.go):
//   - *RateLimitedError → NoteSendError(rateLimited, retryAfter);
//     the attempt budget is NOT burned.
//   - *AmbiguousError → MarkAmbiguous (probably delivered,
//     never resend) + the same post-send effects as a success.
//   - *PermanentError → park at once (Flusher.ParkNow).
//   - anything else → NoteSendError(generic): backoff, park
//     after MaxAttempts.
//
// Alert gating (Python's quiet-hours deferral, alert_gate):
// an alert file is held while alerts are disabled or inside the
// quiet window (settings.json). A file carrying a future
// not_before is skipped this pass (the worker may still set one).

package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"musebridge/outbox"
	"musebridge/poll"
	"musebridge/shared"
	"musebridge/tasks"
)

// alertSettings is the settings.json slice the alert gate reads
// (Python's load_settings defaults: quiet off 23:00–07:00,
// alerts on).
type alertSettings struct {
	QuietEnabled  bool   `json:"quiet_enabled"`
	QuietStart    string `json:"quiet_start"`
	QuietEnd      string `json:"quiet_end"`
	AlertsEnabled *bool  `json:"alerts_enabled"`
}

func loadAlertSettings(dir string) alertSettings {
	s := alertSettings{QuietStart: "23:00", QuietEnd: "07:00"}
	shared.LoadJSON(filepath.Join(dir, "settings.json"), &s)
	if s.QuietStart == "" {
		s.QuietStart = "23:00"
	}
	if s.QuietEnd == "" {
		s.QuietEnd = "07:00"
	}
	return s
}

// inQuietWindow reports whether epoch now falls inside the
// configured quiet window (Tehran wall clock, overnight
// windows wrap past midnight).
func inQuietWindow(s alertSettings, now int64) bool {
	if !s.QuietEnabled {
		return false
	}
	a, okA := hmToMin(s.QuietStart)
	b, okB := hmToMin(s.QuietEnd)
	if !okA || !okB || a == b {
		return false
	}
	mins := tehranMinutes(now)
	if a < b {
		return a <= mins && mins < b
	}
	return mins >= a || mins < b
}

// quietEndEpoch is the epoch at which the current (or next)
// quiet window ends (Python's quiet_end_epoch): today at
// quiet_end Tehran, tomorrow if that already passed.
func quietEndEpoch(dir string, now int64) int64 {
	s := loadAlertSettings(dir)
	end, ok := hmToMin(s.QuietEnd)
	if !ok {
		return now + 3600
	}
	cand := shared.TehranDayStart(now) + int64(end*60)
	if cand <= now {
		cand += 86400
	}
	return cand
}

// alertGateUntil mirrors Python's alert_gate: 0 when an alert
// may be sent at `now`, otherwise the epoch to retry at
// (quiet-window end, or a 1h re-check while alerts are off).
func alertGateUntil(dir string, now int64) int64 {
	s := loadAlertSettings(dir)
	if (s.AlertsEnabled == nil || *s.AlertsEnabled) && !inQuietWindow(s, now) {
		return 0
	}
	if inQuietWindow(s, now) {
		return quietEndEpoch(dir, now)
	}
	return now + 3600
}

// alertDeferred reports whether an alert must wait: inside the
// quiet-hours window, or while alerts are disabled. settings.json
// absent means quiet off, alerts on (Python's load_settings
// defaults), so nothing changes until the user enables /quiet.
func alertDeferred(dir string, now int64) bool {
	return alertGateUntil(dir, now) != 0
}

func hmToMin(hm string) (int, bool) {
	var h, m int
	if _, err := fmt.Sscanf(hm, "%d:%d", &h, &m); err != nil {
		return 0, false
	}
	if h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, false
	}
	return h*60 + m, true
}

func tehranMinutes(now int64) int {
	t := shared.TehranTime(now)
	return t.Hour()*60 + t.Minute()
}

// flushScan runs one flush pass over the outbox, in creation
// order (v0.6.22, proposal 6 — replies go out in the order they
// were written): files sort by modification time, then name, so
// a later reply can no longer overtake an earlier one just
// because its name sorts first (announce-*/alert-* used to jump
// ahead of an older reply-*). Within one chat the order is also
// FIFO across passes: a file that stays in the outbox (retry
// backoff, deferred alert) holds every later file for that
// chat until it leaves. A 429 stops the pass: Telegram is
// already telling us to slow down, and sending the next file
// anyway would both break the order and prolong the flood limit.
func (r *Runner) flushScan(ctx context.Context) {
	if r.flusher == nil || r.sender == nil {
		return
	}
	// Fresh cancelled map every pass (the hook mutates it).
	r.flusher.Cancelled = cancelledIDs(r.dir)
	ents, err := os.ReadDir(filepath.Join(r.dir, "outbox"))
	if err != nil {
		if !os.IsNotExist(err) {
			r.logf("runner: outbox scan: %v", err)
		}
		return
	}
	type entry struct {
		name string
		mod  time.Time
	}
	names := make([]entry, 0, len(ents))
	for _, e := range ents {
		if e.IsDir() {
			continue
		}
		mod := time.Time{}
		if info, err := e.Info(); err == nil {
			mod = info.ModTime()
		}
		names = append(names, entry{e.Name(), mod})
	}
	sort.Slice(names, func(i, j int) bool {
		if !names[i].mod.Equal(names[j].mod) {
			return names[i].mod.Before(names[j].mod)
		}
		return names[i].name < names[j].name
	})
	// Per-chat FIFO (v0.6.22, proposal 6): once a file for a
	// chat is still in the outbox after its turn — deferred
	// alert, retry backoff, a 429 that stopped the pass — every
	// later file for the SAME chat waits for the next pass
	// instead of overtaking it. Other chats are unaffected: a
	// stuck chat must not wedge the whole outbox. A file is
	// "still there" when it survives flushOne (sent, parked and
	// suppressed files all leave the outbox); an undecodable
	// file has no chat to hold, so flushOne handles it alone.
	held := map[int64]bool{}
	for _, e := range names {
		if ctx.Err() != nil {
			return
		}
		chat := int64(0)
		if doc, err := decodeOutboxDoc(filepath.Join(r.dir, "outbox", e.name)); err == nil {
			chat = doc.ChatID
		}
		if chat != 0 && held[chat] {
			continue
		}
		if r.flushOne(ctx, e.name) {
			return // rate-limited: stop the pass, keep the order
		}
		if chat != 0 {
			if _, err := os.Stat(filepath.Join(r.dir, "outbox", e.name)); err == nil {
				// A file that is only WAITING (deferred alert:
				// not_before in the future, or quiet-hours gate)
				// was never attempted this pass, so it must not
				// hold later files for the same chat behind it
				// (v0.6.32, audit #1: one alert at 23:05 used to
				// block every worker reply in that chat until
				// 07:00). Only a file that was attempted -- sent
				// and failed, or in retry backoff -- holds the
				// chat, so replies keep their order behind it.
				deferred := false
				if doc, err := decodeOutboxDoc(filepath.Join(r.dir, "outbox", e.name)); err == nil {
					deferred = doc.NotBefore > 0 && doc.NotBefore > r.now()
				}
				if !deferred {
					held[chat] = true
				}
			}
		}
	}
}

// flushOne decides and, when due, sends one outbox file. It
// reports whether the pass must stop here (a 429: the next file
// waits for the next pass instead of overtaking this one).
func (r *Runner) flushOne(ctx context.Context, name string) bool {
	// Gate first, dedupe second (Python's order): a deferred
	// alert must wait, not be deduped away. Decode is cheap; an
	// unparsable file falls through to Process, which parks it.
	path := filepath.Join(r.dir, "outbox", name)
	if doc, err := decodeOutboxDoc(path); err == nil {
		if doc.NotBefore > 0 && doc.NotBefore > r.now() {
			return false
		}
		// Quiet-hours deferral (Python's alert_gate, full
		// parity): a gated alert stays in the outbox with
		// not_before stamped to the gate's end, so the wait
		// survives a runner restart; after 12h deferred it
		// is sent anyway, so a forgotten setting can't bury
		// it forever. Replies and reminders are never alerts
		// and never reach this branch.
		if doc.Alert {
			if gate := alertGateUntil(r.dir, r.now()); gate > 0 {
				first := doc.DeferSince
				if first == 0 {
					first = r.now()
				}
				if r.now()-first < 12*3600 {
					doc.NotBefore = gate
					doc.DeferSince = first
					if data, err := json.Marshal(doc); err == nil {
						_ = shared.WriteFileAtomic(path, data, 0o644)
					}
					r.logf("runner: alert deferred until %d: %s", gate, name)
					return false
				}
				// 12h cap reached: fall through and send.
			}
		}
	}
	act, err := r.flusher.Process(name)
	if err != nil {
		r.logf("runner: outbox %s: flusher: %v", name, err)
		return false
	}
	switch act {
	case outbox.ActionSend:
		// fall through to send below
	case outbox.ActionSuppressDuplicate, outbox.ActionSuppressCancelled,
		outbox.ActionParkUnparsable, outbox.ActionDropVanished,
		outbox.ActionDedupeSkip, outbox.ActionParkFailed:
		// Terminal: the file already left the outbox (or was
		// removed) — drop its thread mapping like Python.
		// Its chunk-resume state goes with it (v0.6.33): a
		// parked-then-re-queued reply restarts from chunk 0.
		clearChunkProgress(r.dir, name)
		if act == outbox.ActionSuppressCancelled {
			// Persist the removal: the flusher only drops the
			// uid from its in-memory map, and flushScan reloads
			// cancelled from disk every pass, so the entry
			// would grow forever.
			if uid, ok := outbox.ReplyUID(name); ok {
				removeCancelled(r.dir, uid)
				clearInflight(r.dir, uid)
				// The turn is dead: give the tapped message
				// its buttons back (v0.6.29).
				r.restoreSavedKeyboard(ctx, uid, 0)
			}
		}
		if act == outbox.ActionParkUnparsable {
			// Python logged an alert when parking an
			// unparsable file; the journal line alone hid it.
			// Never alert about an alert file itself: its own
			// send failing would otherwise spawn a fresh alert
			// for every failure (an unparsable file can't be
			// decoded, so that case still alerts, once).
			if d, err := decodeOutboxDoc(path); err != nil || !d.Alert {
				appendAlert(r.dir, fmt.Sprintf("📤 فایل خراب پارک شد: %s", name))
			}
		}
		if uid, ok := outbox.ReplyUID(name); ok {
			dropThread(r.dir, uid)
		}
		return false
	default: // ActionSkip, ActionRetry: nothing to do now
		return false
	}

	doc, err := decodeOutboxDoc(path)
	if err != nil {
		// The flusher already parsed it fine a moment ago;
		// a vanished file just waits for the next pass.
		r.logf("runner: outbox %s: decode: %v", name, err)
		return false
	}
	uid, hasUID := outbox.ReplyUID(name)
	thread := int64(0)
	if hasUID {
		thread, _ = peekThread(r.dir, uid)
	}
	// Reply-to fallback (v0.6.9, msg 570038677): a text reply
	// with no explicit reply_to threads onto the turn's own
	// message anyway — a worker-written reply must not go out
	// as a plain send just because the worker forgot the
	// field. In-place edits never thread (they target the
	// tapped message), and file docs have no reply threading
	// in the sender yet, so both are left alone. An explicit
	// reply_to always wins.
	if hasUID && doc.ReplyTo == 0 && doc.EditMessageID == 0 && doc.File == "" {
		if mid := r.lookupReplyTo(uid); mid != 0 {
			doc.ReplyTo = mid
		}
	}
	// No button is attached here (v0.6.29, msg 570038871): a
	// delivered reply carries only the buttons its own answer
	// calls for, chosen by the worker in the outbox "buttons"
	// field. The generic ✏️ «اضافه کردن جمله» row under every
	// reply is gone — once the answer is fully there the user
	// wants buttons for that answer, not a generic add-sentence
	// button. Adding a sentence mid-turn still works from the
	// ✏️ on the ⏳ card (placeholderKeyboard).
	reg := newActionsRegistry(r.dir)
	reg.now = r.now // mint and resolve must share the Runner's clock
	// Typing flash (v0.6.19, msg 570038761): a waited-for reply
	// shows "typing…" for a beat before it lands, so the user
	// sees the answer coming instead of it popping out of the
	// blue. Best-effort only — a failed action never delays or
	// blocks the delivery.
	r.showTypingBeforeReply(ctx, doc, uid, hasUID)
	err = deliverDoc(ctx, r.sender, reg, doc, thread, r.now(), r.dir, name)
	if err == nil {
		r.afterSend(ctx, name, doc, uid, hasUID)
		return false
	}
	var rl *RateLimitedError
	if errors.As(err, &rl) {
		_, _ = r.flusher.NoteSendError(name, true, rl.RetryAfter)
		r.logf("runner: outbox %s rate-limited, retry in %ds (pass stopped)", name, rl.RetryAfter)
		return true // stop the pass: keep the send order
	}
	var amb *AmbiguousError
	if errors.As(err, &amb) {
		// Probably delivered: never resend, same effects as sent.
		r.logf("runner: outbox %s ambiguous, treating as delivered", name)
		if merr := r.flusher.MarkAmbiguous(name, dedupeKeyFor(doc)); merr == nil {
			clearChunkProgress(r.dir, name)
		}
		r.afterSendEffects(ctx, doc, uid, hasUID)
		return false
	}
	var perm *PermanentError
	if errors.As(err, &perm) {
		r.logf("runner: outbox %s permanent failure, parking: %v", name, perm)
		if perr := r.flusher.ParkNow(name); perr != nil {
			r.logf("runner: outbox %s park failed: %v", name, perr)
		} else {
			clearChunkProgress(r.dir, name)
			r.nightlyBackupParked(name)
		}
		if hasUID {
			dropThread(r.dir, uid)
			// The turn is dead: give the tapped message its
			// buttons back (v0.6.29).
			r.restoreSavedKeyboard(ctx, uid, doc.EditMessageID)
		}
		// An alert file failing must not raise a fresh alert
		// about itself (feedback loop); the alerts.json entry
		// from appendAlert's own log half is the record.
		if !doc.Alert {
			appendAlert(r.dir, fmt.Sprintf("📤 ارسال ناموفق بود: %s", name))
		}
		return false
	}
	// Generic failure: backoff, park after MaxAttempts.
	act2, nerr := r.flusher.NoteSendError(name, false, 0)
	if nerr != nil {
		r.logf("runner: outbox %s: note error: %v", name, nerr)
		return false
	}
	// Generic failure: backoff, park after MaxAttempts. A parked
	// reply used to vanish silently (only a log line); the user
	// is told, like the permanent-failure path above.
	if act2 == outbox.ActionParkFailed {
		if nerr == nil {
			clearChunkProgress(r.dir, name)
		}
		r.nightlyBackupParked(name)
		if !doc.Alert {
			appendAlert(r.dir, fmt.Sprintf("📤 ارسال ناموفق بود: %s", name))
		}
		if hasUID {
			dropThread(r.dir, uid)
			// The turn is dead: give the tapped message its
			// buttons back (v0.6.29).
			r.restoreSavedKeyboard(ctx, uid, doc.EditMessageID)
		}
	}
	r.logf("runner: outbox %s send error: %v", name, err)
	return false
}

// typingFlashDelay is how long the "typing…" indicator shows
// before a waited-for reply lands (v0.6.19, msg 570038761;
// lengthened 1.2s → 2.5s in v0.6.28, msg 570038870): Telegram
// shows typing for ~5s after one sendChatAction, but a message
// sent immediately after would flash it for a few
// milliseconds — invisible. A ~1.2s beat proved too brief to
// notice in practice (the user reported typing never appears),
// so the flash is now 2.5s — clearly visible, at a negligible
// cost next to a 25–30s worker turn. Only the flusher's typing
// path uses this; the standing indicator during a turn stays
// removed (2026-12-02: the user asked it gone because it stayed
// up for whole turns).
const typingFlashDelay = 2500 * time.Millisecond

// showTypingBeforeReply sends a brief typing indicator before a
// text reply that ends a waited-for worker turn, so the user
// sees "در حال نوشتن…" just as the answer is about to arrive.
// It fires only when the reply's uid is still in
// inflight_uids — an instant engine answer (menu tap, button)
// arrives in ~1s anyway and gets no flash and no delay — and
// never for in-place edits or file docs (a file send shows its
// own upload progress). A failed chat action skips the pause
// and the reply goes out at once; nothing here may fail the
// delivery.
func (r *Runner) showTypingBeforeReply(ctx context.Context, doc OutboxDoc, uid string, hasUID bool) {
	if !hasUID || doc.File != "" || doc.EditMessageID != 0 ||
		strings.TrimSpace(doc.Text) == "" || r.sender == nil {
		return
	}
	if !isInflight(r.dir, uid) {
		return
	}
	if err := r.sender.SendChatAction(ctx, doc.ChatID, "typing"); err != nil {
		// Best-effort, but log it (v0.6.28): a silently failing
		// action used to look exactly like a working one.
		r.logf("runner: typing flash for %s failed: %v", uid, err)
		return
	}
	r.sleep(typingFlashDelay)
}

// afterSend records a successful send and applies the
// post-send effects.
func (r *Runner) afterSend(ctx context.Context, name string, doc OutboxDoc, uid string, hasUID bool) {
	// One journal line per sent file (v0.6.22): a successful
	// flush used to log nothing, so a stuck outbox looked
	// exactly like a healthy idle one ("zero journal activity"
	// during the post-restart flush delay) — the send itself is
	// now visible, and its absence is diagnosable.
	r.logf("runner: outbox sent: %s", name)
	if strings.HasPrefix(name, "nightly-backup-") {
		r.nightlyBackupSent(name)
	}
	if err := r.flusher.MarkSent(name, dedupeKeyFor(doc)); err != nil {
		r.logf("runner: outbox %s: mark sent: %v", name, err)
		// Do NOT return: the message WAS sent, so the post-send
		// effects (thread drop, task_done advance, placeholder
		// clear) must still run — a MarkSent error used to
		// wedge the task queue until the watchdog.
		// And do NOT clear the chunk progress: the file is
		// still in the outbox, so the next pass resumes it
		// instead of duplicating its head (v0.6.33).
	} else {
		clearChunkProgress(r.dir, name)
	}
	r.afterSendEffects(ctx, doc, uid, hasUID)
}

// afterSendEffects runs the post-send side effects shared by
// the success and ambiguous paths.
func (r *Runner) afterSendEffects(ctx context.Context, doc OutboxDoc, uid string, hasUID bool) {
	if hasUID {
		dropThread(r.dir, uid)
		// The note is no longer in flight: a later keypad ❌ لغو
		// must not flag a finished uid (harmless, but it would
		// linger in state.json until the hourly prune).
		clearInflight(r.dir, uid)
	}
	if doc.CachePanel != nil {
		if err := mirrorCachePanel(r.dir, doc.CachePanel, r.now()); err != nil {
			r.logf("runner: cache_panel mirror: %v", err)
		}
	}
	if len(doc.TaskDone) > 0 {
		r.advanceTaskQueue(ctx, doc)
	}
	if hasUID {
		// Only the reply of the turn the ⏳ belongs to ends
		// the user's wait: an instant menu answer delivered
		// while a worker turn is in flight must NOT clear
		// that turn's live card (v0.6.8, msg 570038677).
		r.clearPlaceholderFor(ctx, uid)
		// The turn is answered: its threading is no longer
		// needed (v0.6.9).
		r.dropReplyTo(uid)
		// The turn is over: give the tapped message its
		// buttons back (v0.6.29) — unless this reply edited
		// that same message, in which case the edit's own
		// keyboard is authoritative.
		r.restoreSavedKeyboard(ctx, uid, doc.EditMessageID)
	}
}

// setReplyTo remembers the message_id a turn's answer
// threads onto (v0.6.9). Called at claim time in dispatchOne.
func (r *Runner) setReplyTo(updateID, messageID int64) {
	if messageID == 0 {
		return
	}
	r.replyMu.Lock()
	r.replyTo[updateID] = messageID
	r.replyMu.Unlock()
}

// lookupReplyTo resolves the message_id a reply-<uid>.json
// threads onto: the in-memory claim record first, then the
// claimed inbox file (a runner restart mid-turn loses the
// map, but the worker still holds the claim). Zero when
// nothing is known — the reply goes out as a plain send.
// (v0.6.9, msg 570038677.)
func (r *Runner) lookupReplyTo(uid string) int64 {
	id, err := strconv.ParseInt(uid, 10, 64)
	if err != nil {
		return 0
	}
	r.replyMu.Lock()
	mid := r.replyTo[id]
	r.replyMu.Unlock()
	if mid != 0 {
		return mid
	}
	raw, err := os.ReadFile(filepath.Join(r.dir, "inbox", fmt.Sprintf("claimed-msg-%d.json", id)))
	if err != nil {
		return 0
	}
	var rec struct {
		MessageID int64 `json:"message_id"`
	}
	if err := json.Unmarshal(raw, &rec); err != nil {
		return 0
	}
	return rec.MessageID
}

// dropReplyTo forgets a turn's threading once its reply has
// left the outbox (success or ambiguous send). update_ids
// are never reused, so a leftover entry could only ever
// apply to the same uid's file, which is gone — but there
// is no reason to keep it.
func (r *Runner) dropReplyTo(uid string) {
	id, err := strconv.ParseInt(uid, 10, 64)
	if err != nil {
		return
	}
	r.replyMu.Lock()
	delete(r.replyTo, id)
	r.replyMu.Unlock()
}

// peekThread reads the group_threads.json mapping for an
// update_id (0 when there is none).
func peekThread(dir, uid string) (int64, error) {
	b, err := os.ReadFile(filepath.Join(dir, "group_threads.json"))
	if err != nil {
		return 0, nil
	}
	var m map[string]int64
	if err := json.Unmarshal(b, &m); err != nil {
		return 0, nil
	}
	return m[uid], nil
}

// dropThread removes an update_id's thread mapping (called once
// its reply leaves the outbox, never on a retryable failure).
func dropThread(dir, uid string) {
	path := filepath.Join(dir, "group_threads.json")
	b, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var m map[string]int64
	if err := json.Unmarshal(b, &m); err != nil {
		return
	}
	if _, ok := m[uid]; !ok {
		return
	}
	delete(m, uid)
	if data, err := json.Marshal(m); err == nil {
		_ = shared.WriteFileAtomic(path, data, 0o644)
	}
}

// mirrorCachePanel writes a cache_panel entry into
// state.json panel_cache (other keys preserved verbatim).
func mirrorCachePanel(dir string, cp *CachePanelDoc, now int64) error {
	if cp == nil || !cacheablePanels[cp.Kind] {
		return nil
	}
	return mutateState(dir, func(m map[string]json.RawMessage) error {
		var cache map[string]any
		if b, ok := m["panel_cache"]; ok {
			_ = json.Unmarshal(b, &cache)
		}
		if cache == nil {
			cache = map[string]any{}
		}
		cache[cp.Kind] = map[string]any{
			"text":    cp.Text,
			"buttons": cp.Buttons,
			"ts":      now,
		}
		return stateSet(m, "panel_cache", cache)
	})
}

// advanceTaskQueue mirrors Python's _queue_task_done for a sent
// reply carrying task_done: complete the task, dispatch the
// next queued task of ITS project (dropping a "[صف کار]" inbox
// record for the hook to run), and announce when a queue runs
// dry. All errors are logged, never fatal to the flush.
func (r *Runner) advanceTaskQueue(ctx context.Context, doc OutboxDoc) {
	// TasksJSONMu (v0.6.33): TaskDone loads→completes→dispatches
	// the next task→saves; the dispatch and jobs loops do the
	// same of this file, so an overlapping sequence used to lose
	// one side's status change (double dispatch of one task).
	shared.TasksJSONMu.Lock()
	defer shared.TasksJSONMu.Unlock()
	var tid int
	if err := json.Unmarshal(doc.TaskDone, &tid); err != nil || tid == 0 {
		return
	}
	store, err := tasks.Open(filepath.Join(r.dir, "tasks.json"))
	if err != nil {
		r.logf("runner: task_done %d: open tasks: %v", tid, err)
		return
	}
	// A paused queue must not advance: completing a task while
	// the master switch or the lane's project switch is off
	// completes it without dispatching the next one (Python's
	// _queue_task_done returns early in that case). TaskDone
	// would mark the next task running with nobody to run it.
	if t := store.Get(tid); t != nil && !r.projectQueueOn(t.ProjectID) {
		if _, err := store.Complete(tid, time.Now()); err != nil {
			r.logf("runner: task_done %d: %v", tid, err)
		}
		return
	}
	next, err := store.TaskDone(tid, time.Now())
	if err != nil {
		r.logf("runner: task_done %d: %v", tid, err)
		return
	}
	chatID := doc.ChatID
	if chatID == 0 {
		chatID = ownerChatID(r.dir)
	}
	if next != nil {
		// Dispatch the next task of the same lane. The
		// update_id is synthetic (millis, like Python) — the
		// record is a normal inbox file the hook will claim
		// and run. The id is disambiguated with queueSeq like
		// dispatchQueueTask: two task_done in one millisecond
		// used to collide and DropInbox skipped the second.
		seq := atomic.AddInt64(&r.queueSeq, 1)
		uid := time.Now().UnixMilli()*1000 + seq%1000
		text := fmt.Sprintf("[صف کار — تسک #%d] %s", next.ID, next.Text)
		if _, err := poll.DropInbox(r.dir, uid, chatID, text, nil, "", r.now()); err != nil {
			r.logf("runner: task_done %d: dispatch next: %v", tid, err)
		} else {
			r.wakeDispatch()
		}
		return
	}
	// Lane empty: announce only when the master queue is on.
	// The lane is the finished task's project ("" = no project).
	lane := ""
	if t := store.Get(tid); t != nil {
		lane = t.ProjectID
	}
	raw, err := loadStateRaw(r.dir)
	if err != nil {
		return
	}
	var queueActive bool
	if b, ok := raw["queue_active"]; ok {
		_ = json.Unmarshal(b, &queueActive)
	}
	if !queueActive {
		return
	}
	anyLeft := false
	for _, t := range store.All() {
		if t.Status == tasks.StatusQueued || t.Status == tasks.StatusRunning {
			anyLeft = true
			break
		}
	}
	note := ""
	if !anyLeft {
		note = shared.RLM + "✅ <b>صف کار تموم شد</b> 🎉"
		_ = mutateState(r.dir, func(m map[string]json.RawMessage) error {
			return stateSet(m, "queue_active", false)
		})
	} else {
		note = shared.RLM + "✅ <b>صف کارهای این پروژه تموم شد</b> 🎉"
	}
	if note != "" && chatID != 0 {
		ann := OutboxDoc{ChatID: chatID, Text: note, ParseMode: "html", Force: true}
		b, err := json.Marshal(ann)
		if err == nil {
			// Lane + milliseconds in the name: two lanes
			// emptying in one pass used to overwrite each
			// other and lose one announcement.
			name := fmt.Sprintf("announce-queue-%s-%d.json", lane, time.Now().UnixMilli())
			_ = shared.WriteFileAtomic(filepath.Join(r.dir, "outbox", name), b, 0o644)
		}
	}
}

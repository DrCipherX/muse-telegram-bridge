// Background jobs: the 1s work Python's _bg_loop does besides
// flushing — due reminders, live progress rendering — plus the
// 60s queue watchdog and the hourly auto-backup and transcript
// rotation.
//
// (The typing indicator used to live here too; removed
// 2026-12-02 at the user's request: typing… showed for whole
// worker turns. The live progress card is the activity signal.
// v0.6.19 brings it back in a narrow form only — a brief flash
// right before a waited-for reply lands (flush.go
// showTypingBeforeReply) — never during the turn.)
//
// Stores are opened fresh on every pass (cheap file reads), so a
// Muse worker editing tasks.json concurrently is never
// overwritten from a stale in-memory copy.
package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"musebridge/poll"
	"musebridge/proactive"
	"musebridge/projects"
	"musebridge/reminders"
	"musebridge/shared"
	"musebridge/tasks"
	"musebridge/tg"
)

const (
	watchdogInterval = 60 * time.Second
	hourlyInterval   = 3600 * time.Second
	// progressAnimMax bounds the card animation: a placeholder
	// that is never cleared (worker died, reply parked) stops
	// re-rendering after an hour instead of editing forever.
	progressAnimMax = 3600 // seconds
	// progressRenderInterval is the minimum seconds between two
	// ⏳ card edits (v0.6.17; was 1, then 5): a 1s spinner+clock
	// edit stream flooded Telegram and the bot got 429s with
	// retry_after 900-1550s three times on 2026-12-02, parking
	// ready replies in the outbox for 10-26 min. At 5s the card
	// still visibly animates and edit volume drops 5x, well
	// under Telegram's ~1 edit/sec per-chat flood line. The
	// user asked for 3s on 2026-12-02 (msg 570038720): still
	// 3x fewer edits than 1s, but closer to the flood line —
	// if 429s return, move back to 5s.
	progressRenderInterval = 3 // seconds
	transcriptMax          = 200 * 1024
	transcriptKeep         = 1200
	archiveMax             = 1024 * 1024
)

// jobsLoop runs the 1s background jobs until ctx ends.
func (r *Runner) jobsLoop(ctx context.Context) {
	t := time.NewTicker(r.cfg.ScanInterval)
	defer t.Stop()
	lastWatchdog := int64(0)
	lastHourly := int64(0)
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			now := r.now()
			r.fireReminders(ctx)
			r.renderProgress(ctx)
			if now-lastWatchdog >= int64(watchdogInterval/time.Second) {
				lastWatchdog = now
				r.queueWatchdog(ctx)
				r.proactiveTick()
				r.ramWatchdog()
				r.diskWatchdog()
				r.retryFailedQueue()
			}
			if now-lastHourly >= int64(hourlyInterval/time.Second) {
				lastHourly = now
				r.autoBackup()
				r.nightlyBackupSend()
				r.eveningDigestSend()
				r.rotateTranscripts()
				r.monthlyBackupTest()
				pruneProgressFiles(r.dir, now)
			}
		}
	}
}

// snoozeLabels are the three snooze buttons on a fired reminder
// (Python's _snooze_kb), in SnoozeMinutes order.
var snoozeLabels = []string{"⏰ +۱۰ دقیقه", "⏰ +۱ ساعت", "⏰ +۱ روز"}

// fireReminders sends due reminders (repeating ones roll
// forward inside the store, like Python's fire_due_reminders):
// the exact "⏰ <b>یادآوری</b>" text plus the snooze keyboard,
// and a focus-end reminder completes the pending focus session
// (the store's Focus field is wired for that).
func (r *Runner) fireReminders(ctx context.Context) {
	owner := ownerChatID(r.dir)
	if owner == 0 {
		return
	}
	// Reminders fire even during quiet hours (Python parity):
	// the /quiet text and the settings panel both promise
	// "جواب‌ها و یادآوری‌ها هیچ‌وقت عقب نمی‌افتن" — only alerts
	// are deferred. v0.6.12 silenced reminders here by mistake;
	// a due reminder stays due only on send failure, never on
	// the quiet window.
	store := &reminders.Store{
		Path:  filepath.Join(r.dir, "reminders.json"),
		Focus: &reminders.FocusStore{Path: filepath.Join(r.dir, "focus.json")},
	}
	snooze := &reminders.SnoozeRegistry{Path: filepath.Join(r.dir, "snooze.json"), Now: r.now}
	out, err := store.FireDue(r.now(), func(rem reminders.Reminder) error {
		var kb map[string]any
		if key, err := snooze.Put(rem.Text); err == nil {
			cbs := reminders.SnoozeCallbacks(key)
			row := make([]any, 0, len(cbs))
			for i, cb := range cbs {
				label := ""
				if i < len(snoozeLabels) {
					label = snoozeLabels[i]
				}
				row = append(row, map[string]any{"text": label, "callback_data": cb})
			}
			kb = map[string]any{"inline_keyboard": []any{row}}
		} else {
			r.logf("runner: snooze registry: %v (sending without snooze buttons)", err)
		}
		_, err := sendText(ctx, r.sender, owner,
			"⏰ <b>یادآوری</b>\n"+shared.Esc(rem.Text), "html", kb, 0)
		if err != nil && IsAmbiguous(err) {
			return reminders.ErrAmbiguous
		}
		return err
	})
	// Dropped reminders used to vanish: FireDue's Alerts were
	// discarded here (Python _log_alert'ed them). Log + push
	// them, so a reminder dropped after 3 failed tries is seen.
	for _, a := range out.Alerts {
		appendAlert(r.dir, a)
	}
	if err != nil {
		r.logf("runner: fire reminders: %v", err)
	}
}

// progressDoc is the live progress shape the hook writes:
// v1 {"text","ts"} or v2 {"text","steps","started","ts"}.
// v0.6.7 adds optional "update_id": the claimed record's
// update_id, so the card only renders progress from its own
// turn when several messages are in flight at once.
// progressStep is one checklist row of the live progress card.
type progressStep struct {
	T string `json:"t"`
	S string `json:"s"`
}

type progressDoc struct {
	Text     string `json:"text"`
	Ts       int64  `json:"ts"`
	Started  int64  `json:"started"`
	UpdateID int64  `json:"update_id,omitempty"`
	// UpdateIDs lists every claim the writing worker holds —
	// legacy only (v0.6.32 multi-claim fix, msg 570038901).
	// Since v0.6.38 each turn writes its own
	// progress-<uid>.json file, so a worker holding several
	// claims needs no list; the field is still honoured when
	// reading the legacy shared progress.json fallback.
	UpdateIDs []int64        `json:"update_ids,omitempty"`
	Steps     []progressStep `json:"steps"`
}

// spinFrames and stepIcon mirror Python's _SPIN_FRAMES and
// _STEP_ICONS (bot.py): the spinner cycles every render, a step
// in progress shows 🔄 (not ⏳).
var spinFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧"}

func stepIcon(s string) string {
	switch s {
	case "done":
		return "✅"
	case "doing":
		return "🔄"
	default:
		return "⬜"
	}
}

// fmtElapsed mirrors Python's _fmt_elapsed: "m:ss".
func fmtElapsed(secs int64) string {
	if secs < 0 {
		secs = 0
	}
	return fmt.Sprintf("%d:%02d", secs/60, secs%60)
}

// progressBar renders an 8-block step bar ("▓▓▓░░░░░"): filled
// blocks are round(done/total * 8). Zero steps is an empty bar;
// the caller only appends it when steps exist.
func progressBar(done, total int) string {
	if total <= 0 {
		return strings.Repeat("░", 8)
	}
	if done < 0 {
		done = 0
	}
	if done > total {
		done = total
	}
	filled := (done*8 + total/2) / total
	return strings.Repeat("▓", filled) + strings.Repeat("░", 8-filled)
}

func truncateRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

// containsInt64 reports whether v is in list (v0.6.32: the
// update_ids membership check in renderProgress).
func containsInt64(list []int64, v int64) bool {
	for _, n := range list {
		if n == v {
			return true
		}
	}
	return false
}

// renderProgressText renders the Hermes-style live card
// (Python's _render_progress_body): spinner frame + current step
// + elapsed clock + step progress bar on line 1, then one line
// per step (the whole message capped at 9 lines). The clock
// always runs from the card's creation (the message's receipt)
// — the total time the user has waited (v0.6.35). It used to
// run from the worker's "started" when present, so the clock
// JUMPED BACKWARD (e.g. 2:10 -> 0:05) the moment a worker woke
// after a slow platform wake, and the user read the reset as
// the card breaking. The bar (8 blocks, done/total) is the
// "نوار پیشرفت" itself: 2026-12-02 the user asked for a faster,
// more advanced progress bar, so the card shows how far along
// the checklist is, not just which step is current.
//
// The card names NO message text (v0.6.8): the ⏳ message is
// itself a reply to the user's message (reply_to_message_id),
// so the attachment says which message is being worked on —
// copying the user's text into the card was the wrong way to do
// it (long messages, duplicated text), and the user said so
// (msg 570038677).
func renderProgressText(p progressDoc, frame int, now, since int64) string {
	text := strings.TrimSpace(p.Text)
	if text == "" {
		text = "دارم روش کار می‌کنم…"
	}
	// v0.6.35: total elapsed since the card was created. The
	// worker's Started is deliberately ignored here: it made
	// the clock jump backward on wake (see above).
	started := since
	if started == 0 {
		started = now
	}
	var b strings.Builder
	b.WriteString(spinFrames[frame%len(spinFrames)])
	b.WriteString(" ")
	b.WriteString(truncateRunes(text, 200))
	b.WriteString(" ⏱ ")
	b.WriteString(fmtElapsed(now - started))
	if total := len(p.Steps); total > 0 {
		done := 0
		for _, st := range p.Steps {
			if st.S == "done" {
				done++
			}
		}
		b.WriteString(" ")
		b.WriteString(progressBar(done, total))
		b.WriteString(fmt.Sprintf(" %d/%d", done, total))
	}
	lines := 1
	for _, st := range p.Steps {
		if lines >= 9 {
			break
		}
		label := strings.TrimSpace(st.T)
		if label == "" {
			continue
		}
		b.WriteString("\n")
		b.WriteString(stepIcon(st.S))
		b.WriteString(" ")
		b.WriteString(truncateRunes(label, 80))
		lines++
	}
	return b.String()
}

// withWakeStep prepends the finished wake as a done step to a
// worker's progress (v0.6.35, msg 570038920): the card shows
// "بیدار شدن Muse ✅" — with the duration ("47ث") when the
// wake was slow (>= 10s) — so the user sees what the wait was.
// Pure, so tests can call it directly; renderProgress applies
// it only to real worker progress, never to the seed frame.
func withWakeStep(p progressDoc, wakeSecs int64) progressDoc {
	label := "بیدار شدن Muse"
	if wakeSecs >= 10 {
		label = fmt.Sprintf("بیدار شدن Muse (%dث)", wakeSecs)
	}
	steps := make([]progressStep, 0, len(p.Steps)+1)
	steps = append(steps, progressStep{T: label, S: "done"})
	steps = append(steps, p.Steps...)
	out := p
	out.Steps = steps
	return out
}

// renderProgress edits the showing ⏳ placeholder with the live
// progress card (Python's _apply_progress): fresh progress
// renders at once, otherwise the spinner and the elapsed clock
// re-render every progressRenderInterval (3s) so they visibly
// advance, for the placeholder's first hour. (1s, not 2s, since
// 2026-12-02: the user asked for a faster progress bar — but
// that 1s edit stream flooded Telegram and the bot got 429s
// with retry_after 900-1550s three times that day, parking
// ready replies for 10-26 min; v0.6.16 moved the cadence to
// 5s, v0.6.17 to 3s at the user's request (msg 570038720).
//
// The card NEVER freezes on stale progress: it keeps animating
// with the last known text and a ticking clock, because a
// worker in a long step (a big test run, a slow tool call) may
// not rewrite its per-turn progress file for minutes — and the old code
// stopped rendering entirely 180s after the last write, on the
// premise that "escalation text" owned the placeholder, which
// no code ever wrote. A frozen spinner + frozen clock was the
// "card gets stuck" bug (2026-12-02). A deleted placeholder
// message ("message to edit not found") forgets its state so
// the next deferred turn sends a fresh card instead of failing
// every re-render forever; a 429 pauses edits until Telegram's
// retry_after passes instead of retrying every tick (v0.6.16);
// other edit failures stay silent and retry on the next tick,
// as before.
func (r *Runner) renderProgress(ctx context.Context) {
	r.phMu.Lock()
	mid, chatID, since := r.phMsgID, r.phChatID, r.phSince
	cardUID := r.phUpdateID
	frame, lastRender, progTs := r.phFrame, r.phLastRender, r.phProgTs
	blockedUntil := r.phEditBlockedUntil
	prog, hasProg := r.phProg, r.phHasProg
	kb := r.phKB
	r.phMu.Unlock()
	if mid == 0 {
		return
	}
	if blockedUntil != 0 && r.now() < blockedUntil {
		return // Telegram 429'd an edit: wait out retry_after
	}
	// A cancelled turn's card goes away at once (v0.6.13):
	// tapping ❌ لغو flags state.cancelled, but nothing deleted
	// the placeholder — the worker only drops its per-turn
	// progress file, so the card kept animating stale progress
	// for up to an hour.
	if cardUID != 0 {
		if canc := cancelledIDs(r.dir); canc != nil {
			if _, ok := canc[strconv.FormatInt(cardUID, 10)]; ok {
				r.clearPlaceholder(ctx)
				return
			}
		}
	}
	now := r.now()
	// v0.6.35: measure the wake once, from the claim file's
	// ctime (the mv moment = when the worker actually started):
	// the card then shows "بیدار شدن Muse ✅ 47ث" as a done
	// step, so the user sees what the wait was instead of
	// watching a bare clock climb. Recorded once per card; a
	// restart re-measures from the same ctime, which survives.
	if cardUID != 0 {
		r.phMu.Lock()
		needWake := r.phWakeSecs == 0
		r.phMu.Unlock()
		if needWake {
			if ct, ok := claimTime(r.dir, cardUID); ok && ct >= since {
				r.phMu.Lock()
				if r.phWakeSecs == 0 {
					r.phWakeSecs = ct - since
				}
				r.phMu.Unlock()
			}
		}
	}
	fresh := false
	// v0.6.38: each turn has its own progress-<uid>.json, so
	// the card reads only its own file — no attribution check
	// is needed (a file named for this uid IS this turn's).
	if cardUID != 0 {
		if raw, err := os.ReadFile(turnProgressPath(r.dir, cardUID)); err == nil {
			var p progressDoc
			if err := json.Unmarshal(raw, &p); err == nil {
				if strings.TrimSpace(p.Text) != "" && p.Ts > progTs && p.Ts >= since {
					prog, hasProg, progTs = p, true, p.Ts
					fresh = true
					r.phMu.Lock()
					r.phProg, r.phHasProg, r.phProgTs = prog, hasProg, progTs
					r.phMu.Unlock()
				}
			}
		}
	}
	if !fresh {
		// Legacy fallback: the shared progress.json, written
		// by workers still on the pre-0.6.38 hook prompt.
		// Attribution (v0.6.7, "کدوم پیام؟") still applies
		// here: a progress file tagged with another turn's
		// update_id belongs to a different ⏳ card — ignore
		// it and keep animating this card's own last-known
		// progress. Untagged progress (old workers) and a
		// card with no update_id are accepted as before.
		// v0.6.32: a multi-claim worker lists every claim
		// in update_ids, so a card whose uid is in the list
		// is the writer's own card too.
		if raw, err := os.ReadFile(filepath.Join(r.dir, "progress.json")); err == nil {
			var p progressDoc
			if err := json.Unmarshal(raw, &p); err == nil {
				if p.UpdateID != 0 && cardUID != 0 && p.UpdateID != cardUID && !containsInt64(p.UpdateIDs, cardUID) {
					// foreign turn: not fresh, keep own progress
				} else if strings.TrimSpace(p.Text) != "" && p.Ts > progTs && p.Ts >= since {
					prog, hasProg, progTs = p, true, p.Ts
					fresh = true
					r.phMu.Lock()
					r.phProg, r.phHasProg, r.phProgTs = prog, hasProg, progTs
					r.phMu.Unlock()
				}
			}
		}
	}
	if hasProg && prog.Ts < since {
		prog, hasProg = progressDoc{}, false // left over from a previous placeholder
	}
	if !fresh {
		if now-lastRender < progressRenderInterval {
			return // animation cadence: one re-render per ~3s (v0.6.17)
		}
		if now-since > progressAnimMax {
			return // animate only the placeholder's first hour
		}
	}
	if now-lastRender < progressRenderInterval {
		return // Telegram edit rate limit guard (was 1s; v0.6.16: 5s; v0.6.17: 3s)
	}
	frame++
	disp := prog
	r.phMu.Lock()
	wakeSecs := r.phWakeSecs
	r.phMu.Unlock()
	if wakeSecs > 0 && hasProg && strings.TrimSpace(prog.Text) != "" &&
		strings.TrimSpace(prog.Text) != seedProgressText {
		// Worker progress is showing: the wake is done, say so
		// (with its duration when it was slow) instead of
		// leaving the seed's "doing" step behind. Skipped for
		// the seed frame itself, which already carries that
		// step as in-progress.
		disp = withWakeStep(prog, wakeSecs)
	}
	rendered := renderProgressText(disp, frame, now, since)
	r.phMu.Lock()
	current := r.phText
	r.phMu.Unlock()
	if rendered == current {
		return
	}
	// The cancel keyboard is re-sent on every re-render: an edit
	// without reply_markup would leave the ⏳ buttonless on
	// clients that drop markup on edit.
	err := r.sender.EditMessageText(ctx, chatID, mid, rendered, "", kb)
	if err == nil {
		// Commit only if this card is still showing: a render
		// started against the OLD card can finish after a swap
		// installed a new one, and its commit would overwrite
		// the new card's frame/clock (v0.6.32, audit #4).
		r.commitRenderIf(mid, frame, now, rendered)
		return
	}
	var apiErr *tg.APIError
	if errors.As(err, &apiErr) && apiErr.StatusCode == 429 {
		// Telegram flood-limited the card edits: pause them
		// until retry_after passes instead of hammering the
		// closed door every tick (which prolongs the limit).
		// The card goes briefly stale; the replies keep flowing.
		wait := int64(apiErr.RetryAfter)
		if wait <= 0 {
			wait = 60
		}
		if wait > 300 {
			wait = 300
		}
		// Only black out this card's edits when it is still
		// showing: a stale render must not silence a new card
		// installed after the edit started (v0.6.32, audit #4).
		r.setEditBlockedIf(mid, now+wait)
		r.logf("runner: progress edits paused %ds after 429", wait)
		return
	}
	if errors.As(err, &apiErr) && apiErr.StatusCode == 400 {
		if strings.Contains(apiErr.Description, "message is not modified") {
			// Already showing this text: record it as
			// rendered so we don't retry it every tick.
			r.commitRenderIf(mid, frame, now, rendered)
			return
		}
		if strings.Contains(apiErr.Description, "message to edit not found") {
			// The user (or Telegram) deleted the card: forget
			// it, so the next deferred turn sends a fresh one
			// instead of failing every re-render forever --
			// but only when THIS card is still the showing
			// one: a stale render must not kill a new card
			// installed after the edit started (v0.6.32,
			// audit #4).
			if r.dropPlaceholderStateIf(mid) {
				r.logf("runner: progress placeholder gone, dropping it: %v", err)
			}
			return
		}
	}
	// Any other edit failure (network blip): silent, the
	// next tick retries — a stale card beats no card.
}

// commitRenderIf records a successful ⏳ render -- but only when
// mid is still the showing card (v0.6.32, audit #4): a render
// started against the OLD card can finish after a swap installed
// a new one, and an unconditional commit would overwrite the new
// card's frame/clock. The check and the write hold phMu together,
// so a swap cannot slip between them.
func (r *Runner) commitRenderIf(mid int64, frame int, now int64, rendered string) {
	r.phMu.Lock()
	defer r.phMu.Unlock()
	if r.phMsgID != mid {
		return
	}
	r.phFrame, r.phLastRender, r.phText = frame, now, rendered
}

// setEditBlockedIf pauses ⏳ edits until until -- but only when
// mid is still the showing card (v0.6.32, audit #4): a stale
// render must not silence a new card installed after the edit
// started.
func (r *Runner) setEditBlockedIf(mid int64, until int64) {
	r.phMu.Lock()
	defer r.phMu.Unlock()
	if r.phMsgID != mid {
		return
	}
	r.phEditBlockedUntil = until
}

// dropPlaceholderStateIf forgets the showing ⏳ -- but only when
// mid is still the showing card (v0.6.32, audit #4): a stale
// render must not kill a new card installed after the edit
// started. It reports whether the state was dropped, so the
// caller logs only a real drop.
func (r *Runner) dropPlaceholderStateIf(mid int64) bool {
	r.phMu.Lock()
	if r.phMsgID != mid {
		r.phMu.Unlock()
		return false
	}
	r.phChatID, r.phMsgID, r.phSince, r.phThread, r.phText = 0, 0, 0, 0, ""
	r.phUpdateID = 0
	r.phKB = nil
	r.phFrame, r.phLastRender, r.phProgTs, r.phProg, r.phHasProg = 0, 0, 0, progressDoc{}, false
	r.phWakeSecs = 0
	r.phMu.Unlock()
	r.dropPlaceholderFile()
	return true
}

// dropPlaceholderState forgets the showing ⏳ without deleting
// it (the message is already gone) and drops the persisted
// card: otherwise a later startup would adopt a dead message
// and re-render into "message to edit not found" forever.
func (r *Runner) dropPlaceholderState() {
	r.phMu.Lock()
	r.phChatID, r.phMsgID, r.phSince, r.phThread, r.phText = 0, 0, 0, 0, ""
	r.phUpdateID = 0
	r.phKB = nil
	r.phFrame, r.phLastRender, r.phProgTs, r.phProg, r.phHasProg = 0, 0, 0, progressDoc{}, false
	r.phWakeSecs = 0
	r.phMu.Unlock()
	r.dropPlaceholderFile()
}

// queueActive reports the master queue switch.
func (r *Runner) queueActive() bool {
	m, err := loadStateRaw(r.dir)
	if err != nil {
		return false
	}
	var on bool
	return stateGet(m, "queue_active", &on) && on
}

// projectQueueOn mirrors Python's _project_queue_on: the master
// switch AND the project's own flag (default on); unassigned
// tasks need only the master switch.
func (r *Runner) projectQueueOn(lane string) bool {
	if !r.queueActive() {
		return false
	}
	if lane == "" {
		return true
	}
	pid, err := strconv.Atoi(lane)
	if err != nil {
		return true
	}
	store, err := projects.Open(filepath.Join(r.dir, "projects.json"))
	if err != nil {
		return true
	}
	p, err := store.ByID(pid)
	if err != nil || p == nil {
		return true
	}
	return p.QueueActive
}

// dispatchQueueTask drops the "[صف کار — تسک #N]" inbox note
// that wakes Muse for one queued task.
func (r *Runner) dispatchQueueTask(t *tasks.Task) {
	owner := ownerChatID(r.dir)
	if owner == 0 {
		return
	}
	// queueSeq is bumped from two goroutines (jobs watchdog and
	// flush loop): plain ++ could hand out the same synthetic
	// update_id twice and DropInbox would skip the second task.
	seq := atomic.AddInt64(&r.queueSeq, 1)
	uid := time.Now().UnixMilli()*1000 + seq%1000
	_, err := poll.DropInbox(r.dir, uid, owner,
		fmt.Sprintf("[صف کار — تسک #%d] %s", t.ID, t.Text), nil, "", r.now())
	if err != nil {
		r.logf("runner: queue dispatch %d: %v", t.ID, err)
		return
	}
	r.wakeDispatch()
	r.logf("runner: queue dispatched task %d (project %s)", t.ID, t.ProjectID)
}

// proactiveTick fires one due suggestion slot (v0.6.27): when a
// slot is due it drops a "[چرخه پیشنهاد فعالانه]" inbox record,
// which wakes a Muse worker turn through the normal gateway path
// to compose — or quietly skip — the suggestion. The runner is
// only the clock: it never writes suggestion text, and it marks
// the slot fired when the wake is dropped, so a worker that
// skips still consumes the slot (one wake per slot per day).
// Muted or disabled means no wake at all.
func (r *Runner) proactiveTick() {
	cfg, _ := proactive.Load(r.dir)
	slot := proactive.DueSlot(cfg, r.now())
	if slot == "" {
		return
	}
	owner := ownerChatID(r.dir)
	if owner == 0 {
		return
	}
	// Same synthetic update_id shape as dispatchQueueTask
	// (millis * 1000 + a sequence): unique per wake, so the
	// gateway never dedups two slots into one.
	seq := atomic.AddInt64(&r.queueSeq, 1)
	uid := time.Now().UnixMilli()*1000 + seq%1000
	ok, err := poll.DropInbox(r.dir, uid, owner, proactive.TriggerText, nil, "", r.now())
	if err != nil {
		r.logf("runner: proactive slot %s: %v", slot, err)
		return
	}
	if !ok {
		return // redelivered update: already queued
	}
	proactive.MarkFired(cfg, slot, r.now())
	if err := proactive.Save(r.dir, cfg); err != nil {
		r.logf("runner: proactive slot %s: save: %v", slot, err)
	}
	r.wakeDispatch()
	r.logf("runner: proactive slot %s woke a turn (uid %d)", slot, uid)
}

// queueWatchdog re-dispatches stuck running tasks (30 min, once
// — the store marks them re-dispatched) and heals idle lanes: a
// lane with queued work and nothing running gets its next task,
// so a restart mid-queue cannot wedge the queue forever.
func (r *Runner) queueWatchdog(ctx context.Context) {
	// TasksJSONMu (v0.6.33): Stuck/NextQueued load→mutate→save
	// tasks.json; the flush loop's TaskDone and the dispatch
	// loop's engine do the same, so an overlapping sequence
	// used to lose one side's status change (double dispatch).
	shared.TasksJSONMu.Lock()
	defer shared.TasksJSONMu.Unlock()
	if !r.queueActive() {
		return
	}
	store, err := tasks.Open(filepath.Join(r.dir, "tasks.json"))
	if err != nil {
		r.logf("runner: queue watchdog: open tasks: %v", err)
		return
	}
	now := time.Unix(r.now(), 0)
	stuck, err := store.Stuck(now)
	if err != nil {
		r.logf("runner: queue watchdog: %v", err)
		return
	}
	for _, t := range stuck {
		r.dispatchQueueTask(t)
		appendAlert(r.dir, fmt.Sprintf("📋 تسک #%d از صف کار ۳۰ دقیقه بی‌جواب موند؛ دوباره به Muse فرستاده شد.", t.ID))
		r.logf("runner: queue watchdog re-dispatched task %d", t.ID)
	}
	r.healIdleLanes(store, now)
}

// healIdleLanes starts the next queued task of every lane that
// has queued work and nothing running (shared by the watchdog
// and by instant QueueKick replies, e.g. qu:start).
func (r *Runner) healIdleLanes(store *tasks.Store, now time.Time) {
	running := map[string]bool{}
	for _, t := range store.All() {
		if t.Status == tasks.StatusRunning {
			running[t.ProjectID] = true
		}
	}
	for _, lane := range store.Lanes() {
		if running[lane] || !r.projectQueueOn(lane) {
			continue
		}
		next, err := store.NextQueued(lane, now)
		if err != nil {
			r.logf("runner: queue heal dispatch %q: %v", lane, err)
			continue
		}
		if next != nil {
			r.dispatchQueueTask(next)
		}
	}
}

// backupKeep mirrors Python's BACKUP_KEEP, tightened to 3 in
// v0.6.20 (proposal 3): only the newest 3 auto archives are
// kept — one a day, so ~3 days of restore points. The manual
// /backup series (telegram-bridge-*) keeps its own count of 7:
// those are deliberate operator checkpoints, including the
// pre-cutover rollback archive, and deleting them to save a
// few MB on a 144 GB-free disk would be a bad trade.
const backupKeep = 3

// autoBackup keeps a fresh restore point: when the newest backup
// is older than a day, tar the bridge dir (excluding its own
// backup/ and __pycache__), like Python's hourly check.
func (r *Runner) autoBackup() {
	backupDir := filepath.Join(r.dir, "backup")
	ents, err := os.ReadDir(backupDir)
	if err == nil {
		var newest time.Time
		for _, e := range ents {
			if info, err := e.Info(); err == nil && info.ModTime().After(newest) {
				newest = info.ModTime()
			}
		}
		if !newest.IsZero() && time.Since(newest) < 24*time.Hour {
			return
		}
	}
	name := fmt.Sprintf("muse-bridge-go-%s.tar.gz", time.Now().Format("20060102-150405"))
	dest := filepath.Join(backupDir, name)
	if err := os.MkdirAll(backupDir, 0o755); err != nil {
		r.logf("runner: auto-backup failed: %v", err)
		return
	}
	// Python's manual backup tars only the brain (named state
	// files + transcripts) and never user media or transient
	// queues; the old auto-backup tarred "." wholesale, so each
	// archive carried files/ (media), inbox/, outbox/, sent/,
	// failed/ and trash/ — ballooning archives with junk that
	// restore-bridge.sh never needs.
	cmd := exec.Command("tar", "-czf", dest,
		"--exclude=backup", "--exclude=__pycache__",
		"--exclude=files", "--exclude=inbox", "--exclude=outbox",
		"--exclude=sent", "--exclude=failed", "--exclude=trash",
		"-C", r.dir, ".")
	if err := cmd.Run(); err != nil {
		r.logf("runner: auto-backup failed: %v", err)
		return
	}
	_ = os.Chmod(dest, 0o600)
	r.logf("runner: auto-backup written: %s", name)
	pruneBackups(backupDir)
}

// pruneBackups deletes all but the newest backupKeep Go bridge
// archives (Python's _make_bridge_backup_locked pruning).
func pruneBackups(backupDir string) {
	ents, err := os.ReadDir(backupDir)
	if err != nil {
		return
	}
	type arch struct {
		name string
		mod  time.Time
	}
	var all []arch
	for _, e := range ents {
		if e.IsDir() || !strings.HasPrefix(e.Name(), "muse-bridge-go-") ||
			!strings.HasSuffix(e.Name(), ".tar.gz") {
			continue
		}
		if info, err := e.Info(); err == nil {
			all = append(all, arch{e.Name(), info.ModTime()})
		}
	}
	if len(all) <= backupKeep {
		return
	}
	sort.Slice(all, func(i, j int) bool { return all[i].mod.Before(all[j].mod) })
	for _, a := range all[:len(all)-backupKeep] {
		_ = os.Remove(filepath.Join(backupDir, a.name))
	}
}

// rotateTranscripts caps transcript files at 200 KB, moving the
// head to transcript-archive.md (itself capped at 1 MB).
func (r *Runner) rotateTranscripts() {
	ents, err := os.ReadDir(r.dir)
	if err != nil {
		return
	}
	for _, e := range ents {
		name := e.Name()
		if name != "transcript.md" && (!strings.HasPrefix(name, "transcript-") ||
			!strings.HasSuffix(name, ".md") || strings.HasPrefix(name, "transcript-archive")) {
			continue
		}
		r.rotateOneTranscript(filepath.Join(r.dir, name))
	}
}

func (r *Runner) rotateOneTranscript(path string) {
	info, err := os.Stat(path)
	if err != nil || info.Size() <= transcriptMax {
		return
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return
	}
	lines := strings.Split(string(raw), "\n")
	if len(lines) <= transcriptKeep {
		return
	}
	head := lines[:len(lines)-transcriptKeep]
	keep := lines[len(lines)-transcriptKeep:]
	archive := filepath.Join(r.dir, "transcript-archive.md")
	if old, err := os.ReadFile(archive); err == nil {
		head = append(strings.Split(string(old), "\n"), head...)
	}
	for len(strings.Join(head, "\n")) > archiveMax && len(head) > 1 {
		head = head[1:]
	}
	_ = shared.WriteFileAtomic(archive, []byte(strings.Join(head, "\n")), 0o644)
	_ = shared.WriteFileAtomic(path, []byte(strings.Join(keep, "\n")), 0o644)
	r.logf("runner: transcript rotated: %s", filepath.Base(path))
}

// Placeholder persistence: the ⏳ card's identity on disk.
//
// The card's state (chat_id/message_id/since) used to live in
// runner memory only, so a process/VM restart orphaned the card:
// the fresh runner knew nothing about it and could neither keep
// rendering it nor delete it (2026-12-02: two orphaned cards
// after the 03:27 and 03:36 UTC VM replacements). Python solved
// this with placeholder.json (bot.py _persist_placeholder /
// _recover_placeholder); this is the same contract in Go:
//
//   - ensurePlaceholder writes placeholder.json atomically on
//     card creation (and rewrites it when a later turn reuses
//     the card with a reset clock);
//   - clearPlaceholder / dropPlaceholderState delete the file
//     when the card goes away;
//   - recoverPlaceholder runs once at startup: a fresh file
//     (age <= 120s) is adopted so rendering resumes, a stale one
//     is deleted via the API — unless its turn is still in
//     flight (claim held, or fresh per-turn progress file), in which
//     case it is adopted regardless of age (v0.6.6); a corrupt
//     one is dropped silently.
package runner

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"musebridge/bot"
	"musebridge/shared"
)

// placeholderFreshMax is how old a persisted placeholder may be
// and still be adopted at startup (Python's 120s).
const placeholderFreshMax = 120

// progressFreshMax is how old a turn's progress file may be
// and still count as a live worker: workers refresh it at
// least every 30s, and the gateway's stale-claim recovery
// window is 45s (v0.6.31), so a ts within this generous window
// means a turn is in flight. This is only the
// placeholder-adoption bound — the gateway itself uses 45s.
const progressFreshMax = 300

// placeholderDoc is the placeholder.json shape (Python's
// {"mid","chat_id","since"} plus the forum thread and the
// update_id the card's ❌ لغو button cancels, so an adopted card
// keeps a working cancel button).
type placeholderDoc struct {
	Mid      int64 `json:"mid"`
	ChatID   int64 `json:"chat_id"`
	Since    int64 `json:"since"`
	Thread   int64 `json:"thread_id,omitempty"`
	UpdateID int64 `json:"update_id,omitempty"`
}

func placeholderPath(dir string) string {
	return filepath.Join(dir, "placeholder.json")
}

// turnProgressPath is the per-turn progress file (v0.6.38,
// msg 570038945): each turn owns progress-<uid>.json, so two
// concurrent turns never overwrite each other's liveness or
// card steps. Workers write it; the runner seeds it (below)
// and renders the ⏳ card from it.
func turnProgressPath(dir string, uid int64) string {
	return filepath.Join(dir, fmt.Sprintf("progress-%d.json", uid))
}

// dropTurnProgress removes a turn's progress file (best
// effort): called when its ⏳ card goes away, so a later
// restart never reads a finished turn's steps as live. A
// still-running worker recreates the file on its next write,
// so deleting it can never strand a live claim (the gateway
// treats a missing file as "no fast recovery", the 920 safety
// net).
func dropTurnProgress(dir string, uid int64) {
	if uid == 0 {
		return
	}
	_ = os.Remove(turnProgressPath(dir, uid))
}

// pruneProgressFiles deletes per-turn progress files (and the
// legacy shared progress.json) older than a day: finished
// turns leave their files behind when the card was swapped
// for a newer turn, and a day-old file can never be live (the
// gateway's liveness window is 45s, the card animates at most
// an hour). Called from the hourly jobs pass.
func pruneProgressFiles(dir string, now int64) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range ents {
		name := e.Name()
		perTurn := strings.HasPrefix(name, "progress-") && strings.HasSuffix(name, ".json")
		if !perTurn && name != "progress.json" {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		if now-info.ModTime().Unix() > 86400 {
			_ = os.Remove(filepath.Join(dir, name))
		}
	}
}

// seedProgressText is the runner's first progress frame for a
// fresh ⏳ card (v0.6.10): "message received, waking Muse". The
// worker overwrites it with its own steps when it wakes; the
// renderer tells seed from worker progress by this text, so the
// "بیدار شدن Muse ✅" wake step is only prepended to real worker
// progress (the seed already carries that step as "doing").
const seedProgressText = "پیام رسید — دارم بیدار می‌شم…"

// claimTime returns the unix time a turn's claim file was created
// (ctime = the mv moment, v0.6.35): mv preserves mtime, so only
// ctime tells when the worker actually claimed. The gateway uses
// the same signal for stale-claim recovery.
func claimTime(dir string, uid int64) (int64, bool) {
	var st syscall.Stat_t
	if err := syscall.Stat(filepath.Join(dir, "inbox",
		fmt.Sprintf("claimed-msg-%d.json", uid)), &st); err != nil {
		return 0, false
	}
	return st.Ctim.Sec, true
}

// msg 570038870): ✏️ اضافه کردن جمله arms the next plain-text
// message as a follow-up to the running turn (same followup:
// tap as under a reply — the tap arms before any reply
// exists, so the sentence joins the claimed record while the
// turn runs), and ❌ لغو cancels it (cancel:<update_id>,
// Python's _cancel_kb on the ⏳ ack). Before this the card
// carried only ❌ لغو, so the user could not add a sentence
// while waiting — the button they asked for was only under the
// finished reply.
func placeholderKeyboard(updateID int64) map[string]any {
	return map[string]any{"inline_keyboard": []any{
		[]any{
			map[string]any{"text": "✏️ اضافه کردن جمله", "callback_data": fmt.Sprintf("followup:%d", updateID)},
		},
		[]any{
			map[string]any{"text": "❌ لغو", "callback_data": fmt.Sprintf("cancel:%d", updateID)},
		},
	}}
}

// persistPlaceholder writes the showing ⏳ card's identity to
// disk (atomic). Best-effort: a failure here must never break
// the send flow, so errors are only logged.
func (r *Runner) persistPlaceholder() {
	r.phMu.Lock()
	doc := placeholderDoc{
		Mid:      r.phMsgID,
		ChatID:   r.phChatID,
		Since:    r.phSince,
		Thread:   r.phThread,
		UpdateID: r.phUpdateID,
	}
	r.phMu.Unlock()
	if doc.Mid == 0 {
		return
	}
	if err := shared.SaveJSON(placeholderPath(r.dir), doc); err != nil {
		r.logf("runner: persist placeholder: %v", err)
	}
}

// writeInitialProgress seeds the turn's own progress file
// the moment a fresh ⏳ card is created (v0.6.10, msg
// 570038678): before this, the card's first frame was an empty
// spinner ("دارم روش کار می‌کنم…") until the worker woke and
// wrote its own progress — 13s on a good day, minutes when the
// platform wake queue was clogged — so the user watched a bare
// spinner and read the delay as "the progress bar comes up
// late". The runner owns the receive leg (card at +0s,
// measured), so it also owns the first progress frame:
// "message received, waking Muse". The worker overwrites it
// with its real steps when it starts (same file, so
// renderProgress picks it up on the next tick). Skipped when a
// fresh progress doc for this same turn already exists, so a
// fast worker's first write is never clobbered.
//
// (v0.6.38: the seed goes to progress-<uid>.json, the turn's
// own file — the old shared progress.json seed had to merge
// other live turns' uids into update_ids so seeding a second
// card did not recover the first turn's claim; with one file
// per turn there is nothing to merge and nothing to clobber.)
//
// Side effects checked: the gateway treats a fresh per-turn
// progress file as "worker alive" for 45s (stale-claim
// recovery), but recovery only fires for claims older than
// 45s, so the seed can never block it; placeholderTurnAlive
// likewise only adopts a card whose turn is genuinely still
// pending.
func (r *Runner) writeInitialProgress(rec bot.InboxRecord, now int64) {
	path := turnProgressPath(r.dir, rec.UpdateID)
	if raw, err := os.ReadFile(path); err == nil {
		var p progressDoc
		if err := json.Unmarshal(raw, &p); err == nil {
			if p.UpdateID == rec.UpdateID && p.Ts != 0 &&
				now-p.Ts <= 30 && strings.TrimSpace(p.Text) != "" {
				return // a fast worker already reported for this turn
			}
		}
	}
	doc := progressDoc{
		Text:     seedProgressText,
		Ts:       now,
		Started:  now,
		UpdateID: rec.UpdateID,
		Steps: []progressStep{
			{T: "دریافت پیام", S: "done"},
			{T: "بیدار شدن Muse", S: "doing"},
		},
	}
	b, err := json.Marshal(doc)
	if err != nil {
		return
	}
	if err := shared.WriteFileAtomic(path, b, 0o644); err != nil {
		r.logf("runner: initial progress: %v", err)
	}
}

// dropPlaceholderFile removes placeholder.json (best effort).
// Called whenever the card goes away for good, so a later
// startup never adopts a dead card.
func (r *Runner) dropPlaceholderFile() {
	_ = os.Remove(placeholderPath(r.dir))
}

// placeholderTurnAlive reports whether the turn a persisted
// placeholder belongs to is still running. A restart mid-turn
// must not delete the live card as "stale" (2026-12-02, v0.6.6):
// the worker still holds the claim, or is still refreshing
// its own progress-<uid>.json, so the card comes back instead
// of vanishing. Signals, strongest first: the turn's claimed
// inbox file is still present; the turn's progress file was
// refreshed recently (a live worker refreshes it at least
// every ~2 min). Legacy fallback: the shared progress.json
// counts only when it names this turn (or is untagged, or the
// card has no update_id) — a fresh frame for another turn
// must not rescue a dead card.
func (r *Runner) placeholderTurnAlive(doc placeholderDoc) bool {
	if doc.UpdateID != 0 {
		claim := filepath.Join(r.dir, "inbox",
			fmt.Sprintf("claimed-msg-%d.json", doc.UpdateID))
		if _, err := os.Stat(claim); err == nil {
			return true
		}
		if raw, err := os.ReadFile(turnProgressPath(r.dir, doc.UpdateID)); err == nil {
			var prog struct {
				Ts int64 `json:"ts"`
			}
			if err := json.Unmarshal(raw, &prog); err == nil && prog.Ts != 0 &&
				r.now()-prog.Ts <= progressFreshMax {
				return true
			}
		}
	}
	raw, err := os.ReadFile(filepath.Join(r.dir, "progress.json"))
	if err != nil {
		return false
	}
	var prog struct {
		Ts        int64   `json:"ts"`
		UpdateID  int64   `json:"update_id,omitempty"`
		UpdateIDs []int64 `json:"update_ids,omitempty"`
	}
	if err := json.Unmarshal(raw, &prog); err != nil || prog.Ts == 0 {
		return false
	}
	if r.now()-prog.Ts > progressFreshMax {
		return false
	}
	if doc.UpdateID == 0 || (prog.UpdateID == 0 && len(prog.UpdateIDs) == 0) {
		return true
	}
	return prog.UpdateID == doc.UpdateID || containsInt64(prog.UpdateIDs, doc.UpdateID)
}

// recoverPlaceholder adopts or deletes the placeholder a
// previous process persisted, at startup. No file: nothing to
// do. Corrupt file (unparsable, or mid/since missing): dropped
// silently. Missing chat_id: falls back to state.json's
// owner_chat_id (Python's behaviour); still unknown: dropped.
// Stale (age > 120s) with a dead turn: that work cycle is over
// — the orphaned card is deleted via the API. Stale with a turn
// still in flight (claim held, or fresh per-turn progress
// file): adopted regardless of age, so a restart mid-turn
// never loses the card. Fresh: adopted — the jobs loop resumes
// rendering it from the turn's progress file and the normal
// reply flush deletes it.
func (r *Runner) recoverPlaceholder(ctx context.Context) {
	if r.sender == nil {
		return
	}
	raw, err := os.ReadFile(placeholderPath(r.dir))
	if err != nil {
		return // no persisted placeholder
	}
	var doc placeholderDoc
	if err := json.Unmarshal(raw, &doc); err != nil || doc.Mid == 0 || doc.Since == 0 {
		r.dropPlaceholderFile()
		r.logf("runner: placeholder recovered: dropped corrupt file")
		return
	}
	chatID := doc.ChatID
	if chatID == 0 {
		chatID = ownerChatID(r.dir)
	}
	if chatID == 0 {
		r.dropPlaceholderFile()
		r.logf("runner: placeholder recovered: dropped (no chat id)")
		return
	}
	now := r.now()
	if now-doc.Since > placeholderFreshMax && !r.placeholderTurnAlive(doc) {
		_ = r.sender.DeleteMessage(ctx, chatID, doc.Mid)
		r.dropPlaceholderFile()
		r.logf("runner: placeholder recovered: deleted stale mid=%d", doc.Mid)
		return
	}
	if now-doc.Since > placeholderFreshMax {
		r.logf("runner: placeholder recovered: adopted stale but in-flight mid=%d update_id=%d", doc.Mid, doc.UpdateID)
	}
	r.phMu.Lock()
	r.phChatID, r.phMsgID, r.phSince, r.phThread, r.phUpdateID = chatID, doc.Mid, doc.Since, doc.Thread, doc.UpdateID
	r.phText = ""
	if doc.UpdateID != 0 {
		r.phKB = placeholderKeyboard(doc.UpdateID)
	}
	r.phFrame, r.phLastRender, r.phProgTs, r.phProg, r.phHasProg = 0, 0, 0, progressDoc{}, false
	r.phWakeSecs = 0 // re-measured from the claim's ctime, which survives restarts
	r.phMu.Unlock()
	r.logf("runner: placeholder adopted mid=%d", doc.Mid)
}

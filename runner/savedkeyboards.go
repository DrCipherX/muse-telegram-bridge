// Saved keyboards (v0.6.29, msg 570038871): the one-shot
// cancel swap in handleCallback replaces a tapped message's
// whole inline keyboard with a lone ❌ لغو button, so a
// double-tap cannot spawn a second worker turn — but nothing
// ever put the original buttons back. Tapping one button under
// a reply destroyed its siblings permanently: the user could
// never tap the other contextual buttons on that message
// again. The swap now saves the message's keyboard first
// (state.json "saved_keyboards", keyed by the dispatched
// turn's update_id) and the flusher restores it when the turn
// ends — on delivery, on cancellation, or on park — unless
// the turn's own reply edited that same message, in which
// case the edit's keyboard is authoritative. Entries are
// pruned after an hour, so a turn that never ends (crashed
// worker, lost reply) cannot leak state forever.
package runner

import (
	"context"
	"encoding/json"
	"strings"
)

// savedKeyboardTTL is how long a saved keyboard stays
// restorable: a turn longer than this is dead by every other
// measure (stale-claim recovery is 45s), and the entry is
// only a nicety for the normal minutes-long turn.
const savedKeyboardTTL = 3600

// savedKeyboard is one swapped message's original keyboard
// (state.json "saved_keyboards", keyed by update_id string).
type savedKeyboard struct {
	ChatID    int64          `json:"chat_id"`
	MessageID int64          `json:"message_id"`
	Markup    map[string]any `json:"markup"`
	TS        int64          `json:"ts"`
}

// isCancelOnlyKeyboard reports whether a markup is just the lone ❌
// لغو button the one-shot swap leaves behind: there is no original
// keyboard to restore from it, so saving it would later put a dead
// cancel button back over the real buttons (a double-tap's second
// callback carries the already-swapped markup).
func isCancelOnlyKeyboard(markup map[string]any) bool {
	rows, ok := markup["inline_keyboard"].([]any)
	if !ok || len(rows) != 1 {
		return false
	}
	cells, ok := rows[0].([]any)
	if !ok || len(cells) != 1 {
		return false
	}
	cell, ok := cells[0].(map[string]any)
	if !ok {
		return false
	}
	cb, _ := cell["callback_data"].(string)
	return strings.HasPrefix(cb, "cancel:")
}

// saveKeyboardForTap records a message's current inline
// keyboard before the one-shot cancel swap replaces it. A
// message with no keyboard (or an unparsable one) records
// nothing: there is nothing to restore. A lone-❌ keyboard
// records nothing either: it is the swap's own leftover, not
// an original worth restoring.
func saveKeyboardForTap(dir, uid string, chatID, messageID int64, markup map[string]any, now int64) {
	if markup == nil || len(markup) == 0 || messageID == 0 {
		return
	}
	if isCancelOnlyKeyboard(markup) {
		return
	}
	_ = mutateState(dir, func(m map[string]json.RawMessage) error {
		var saved map[string]savedKeyboard
		_ = stateGet(m, "saved_keyboards", &saved)
		if saved == nil {
			saved = map[string]savedKeyboard{}
		}
		for k, v := range saved {
			if now-v.TS > savedKeyboardTTL {
				delete(saved, k)
			}
		}
		saved[uid] = savedKeyboard{
			ChatID:    chatID,
			MessageID: messageID,
			Markup:    markup,
			TS:        now,
		}
		return stateSet(m, "saved_keyboards", saved)
	})
}

// takeSavedKeyboard loads and deletes one saved keyboard
// (one-shot: a restore is attempted at most once).
func takeSavedKeyboard(dir, uid string) (savedKeyboard, bool) {
	var kb savedKeyboard
	found := false
	_ = mutateState(dir, func(m map[string]json.RawMessage) error {
		var saved map[string]savedKeyboard
		if !stateGet(m, "saved_keyboards", &saved) || saved == nil {
			return nil
		}
		var ok bool
		kb, ok = saved[uid]
		if !ok {
			return nil
		}
		found = true
		delete(saved, uid)
		return stateSet(m, "saved_keyboards", saved)
	})
	return kb, found
}

// restoreSavedKeyboard puts a tapped message's original
// keyboard back once its turn is over. editMessageID is the
// message the turn's reply edited, if any: when the reply
// edited the tapped message itself, that edit already set
// the keyboard the user should see, so nothing is restored.
// Best-effort throughout: a deleted message (or a "message is
// not modified" 400) is not a delivery failure, and the
// saved entry is already gone by then.
func (r *Runner) restoreSavedKeyboard(ctx context.Context, uid string, editMessageID int64) {
	if r.sender == nil {
		// No sender: drop the entry anyway so it cannot
		// outlive the turn it belongs to.
		_, _ = takeSavedKeyboard(r.dir, uid)
		return
	}
	kb, ok := takeSavedKeyboard(r.dir, uid)
	if !ok {
		return
	}
	if kb.MessageID == 0 || kb.Markup == nil {
		return
	}
	if editMessageID != 0 && editMessageID == kb.MessageID {
		return // the reply's own edit owns this keyboard now
	}
	if err := r.sender.EditMessageReplyMarkup(ctx, kb.ChatID, kb.MessageID, kb.Markup); err != nil {
		r.logf("runner: restore keyboard %s: %v", uid, err)
	}
}

// Package outbox is the decision core of the bridge's outbox
// flush: which reply files may be sent, which must be suppressed,
// and what happens to the ones that fail.
//
// Design (clean Go, not a line-by-line port): three layers with
// one job each —
//   - identity (uid.go): reply file names and dedupe keys;
//   - registry (registry.go): the sent-registry window;
//   - flusher (flusher.go): the per-file decision + file moves.
//
// The transport is deliberately not here: Process returns
// ActionSend and the caller performs the send, then calls
// MarkSent / NoteSendError. That keeps every rule testable
// without a Telegram server.
//
// Observable behaviour preserved: the same constants (dedupe
// window 600s, 6 generic attempts, ~30 parse attempts ≈ 60s),
// one reply per update_id, cancelled replies never land (except
// task_done replies), identical non-reply text sent once per
// window, broken JSON parked in failed/ after ~60s, 429s never
// burn the attempt budget.
//
// Two deliberate breaks from the step-1 port:
//   - ReplyUID no longer reproduces the Python slicing quirk
//     ("reply-12.txt" -> "1"): only ".json" names are ever
//     processed, so the quirk was unreachable input, and a
//     strict parser is the honest Go behaviour.
//   - Errors that used to vanish are now explicit: a corrupt
//     registry file is a LoadRegistry error (with an empty
//     registry to proceed with), and every unparsable outbox
//     file is reported through Flusher.Log instead of looping
//     silently — the v7.6 lesson was that a silent retry loop
//     on bad input is worse than a crash.
package outbox

// Action is what the caller must do with an outbox file.
type Action int

const (
	ActionSkip              Action = iota // not a .json file, or not due for retry yet
	ActionSend                            // ready to send (transport is the caller's job)
	ActionSuppressDuplicate               // a reply for this update_id is already in sent/
	ActionSuppressCancelled               // owner cancelled this note; reply must not land
	ActionRetry                           // transient problem; retry in 2s (parse/vanish)
	ActionParkUnparsable                  // broken JSON after ~60s; moved to failed/
	ActionDropVanished                    // file gone for ~60s; stop retrying
	ActionDedupeSkip                      // identical non-reply text sent recently; moved to sent/
	ActionParkFailed                      // send failed too often; moved to failed/
)

func (a Action) String() string {
	switch a {
	case ActionSkip:
		return "skip"
	case ActionSend:
		return "send"
	case ActionSuppressDuplicate:
		return "suppress-duplicate"
	case ActionSuppressCancelled:
		return "suppress-cancelled"
	case ActionRetry:
		return "retry"
	case ActionParkUnparsable:
		return "park-unparsable"
	case ActionDropVanished:
		return "drop-vanished"
	case ActionDedupeSkip:
		return "dedupe-skip"
	case ActionParkFailed:
		return "park-failed"
	}
	return "unknown"
}

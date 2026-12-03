// Package shadow is the step-5 shadow engine: it wires every
// step-1–4 module together into one runnable program that runs
// ALONGSIDE the live Python bridge, read-only, and compares its own
// decisions against Python's live behavior.
//
// Safety rules (non-negotiable, enforced here and in tests):
//   - No getUpdates against the live Bot API stream: the engine
//     never constructs a tg.Client and never reads token.txt.
//     (Snapshot's allowlist excludes token.txt and pairing_code.txt.)
//   - No sends to Telegram: nothing in this package calls
//     sendMessage, answerCallback or setMyCommands. Would-be replies
//     are written as files under the shadow root only.
//   - No writes to live files: every write goes under the shadow
//     root (a run directory). The live bridge directory is only
//     ever read, and Snapshot refuses a destination inside it.
//
// One run (Run):
//  1. snapshots the live bridge dir (allowlisted files only) into
//     <root>/<runID>/snapshot/;
//  2. routes every unclaimed inbox record through gateway routing
//     and bot.Dispatch on the snapshot (mutations land in the
//     snapshot, never live);
//  3. writes the would-be replies to <root>/<runID>/outbox/;
//  4. compares them with Python's sent/ replies (copied in the
//     snapshot) and logs every outcome to diffs.jsonl + shadow.log
//     and a summary.json.
//
// Deferred records (free text, media, worker panels, queue tasks,
// games with Muse) are counted, never compared: a worker's wording
// is not deterministic, so comparing it would be noise. Only the
// deterministic slice — bot-local commands and panels — is compared
// text-for-text (after HTML/whitespace normalization).
package shadow

import (
	"fmt"
	"time"
)

// Options configures one shadow pass.
type Options struct {
	// LiveDir is the live Python bridge directory (read-only).
	LiveDir string
	// Root is where run directories are created.
	Root string
	// RunID names the run directory; default is time-based.
	RunID string
	// Limit caps the inbox records processed (0 = all).
	Limit int
	// Now overrides the clock (unix seconds; 0 = time.Now).
	Now int64
	// PendingMaxAge is how long a would-be reply waits for Python's
	// reply before it is reported as go-answered-python-silent
	// (0 = 24h).
	PendingMaxAge time.Duration
	// Logf receives human-readable progress lines; nil discards.
	Logf func(format string, args ...any)
}

func (o Options) now() int64 {
	if o.Now != 0 {
		return o.Now
	}
	return time.Now().Unix()
}

func (o Options) runID() string {
	if o.RunID != "" {
		return o.RunID
	}
	return time.Now().Format("20060102-150405")
}

func (o Options) pendingMaxAge() time.Duration {
	if o.PendingMaxAge != 0 {
		return o.PendingMaxAge
	}
	return 24 * time.Hour
}

func (o Options) logf(format string, args ...any) {
	if o.Logf != nil {
		o.Logf(format, args...)
	}
}

// DiffKind classifies one record's comparison outcome.
type DiffKind string

const (
	// KindMatch: Go's would-be reply matches Python's sent reply
	// (normalized text + button actions).
	KindMatch DiffKind = "match"
	// KindMismatch: both answered, texts or buttons differ.
	KindMismatch DiffKind = "mismatch"
	// KindGoDeferred: Go deferred to a worker turn; not comparable.
	KindGoDeferred DiffKind = "go-deferred"
	// KindGoAnsweredPythonSilent: Go answered but Python has no
	// sent reply (yet) for this update — Python may still be
	// working, or may have answered via an edit instead of a send.
	KindGoAnsweredPythonSilent DiffKind = "go-answered-python-silent"
	// KindAwaitingPython: Go answered; the would-be reply is stored
	// in <root>/pending/ until Python's reply appears (or the entry
	// expires). Not a verdict — a later pass resolves it.
	KindAwaitingPython DiffKind = "awaiting-python"
	// KindGoSkippedPythonAnswered: the gateway would have skipped
	// this record, but Python answered it — a routing divergence.
	KindGoSkippedPythonAnswered DiffKind = "go-skipped-python-answered"
	// KindUnparsable: the inbox record is not valid JSON.
	KindUnparsable DiffKind = "unparsable"
)

// DiffEntry is one JSONL comparison record.
type DiffEntry struct {
	UpdateID string   `json:"update_id"`
	Kind     DiffKind `json:"kind"`
	Decision string   `json:"decision,omitempty"` // gateway action: wake | skip-*
	GoReason string   `json:"go_reason,omitempty"`
	GoText   string   `json:"go_text,omitempty"` // first 200 runes
	PyText   string   `json:"python_text,omitempty"`
	Detail   string   `json:"detail,omitempty"`
}

// Summary is the run's counts, written to summary.json.
type Summary struct {
	RunID                   string         `json:"run_id"`
	Started                 int64          `json:"started_unix"`
	Finished                int64          `json:"finished_unix"`
	Records                 int            `json:"records"`
	ClaimedSkipped          int            `json:"claimed_skipped"`
	Decisions               map[string]int `json:"decisions"`
	Matched                 int            `json:"matched"`
	Mismatched              int            `json:"mismatched"`
	Deferred                int            `json:"deferred"`
	Awaiting                int            `json:"awaiting"`
	GoAnsweredPythonSilent  int            `json:"go_answered_python_silent"`
	GoSkippedPythonAnswered int            `json:"go_skipped_python_answered"`
	Unparsable              int            `json:"unparsable"`
	RunDir                  string         `json:"run_dir"`
}

func (s *Summary) note(d DiffEntry) {
	switch d.Kind {
	case KindMatch:
		s.Matched++
	case KindMismatch:
		s.Mismatched++
	case KindGoDeferred:
		s.Deferred++
	case KindAwaitingPython:
		s.Awaiting++
	case KindGoAnsweredPythonSilent:
		s.GoAnsweredPythonSilent++
	case KindGoSkippedPythonAnswered:
		s.GoSkippedPythonAnswered++
	case KindUnparsable:
		s.Unparsable++
	}
}

func truncateRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

func errf(format string, args ...any) error {
	return fmt.Errorf(format, args...)
}

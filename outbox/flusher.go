package outbox

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// outboxFile is the subset of outbox JSON fields the decision
// engine needs. TaskDone is kept raw: only its presence matters
// (a task_done reply is exempt from cancel suppression).
type outboxFile struct {
	ChatID   int64           `json:"chat_id"`
	Text     string          `json:"text"`
	File     string          `json:"file"`
	Force    bool            `json:"force"`
	TaskDone json.RawMessage `json:"task_done"`
}

type retryState struct {
	next     int64
	attempts int
}

// Flusher holds the directories and the in-memory retry/parse
// counters. Cancelled maps update_id -> unix ts, mirroring
// state.json "cancelled"; the caller persists it. Now is the
// clock, injectable for tests. Log receives explicit reports of
// the failures that used to be silent (unparsable files, parks,
// drops); nil means silent.
type Flusher struct {
	Outbox    string
	Sent      string
	Failed    string
	Trash     string
	Registry  *Registry
	Cancelled map[string]int64
	Now       func() int64
	Log       func(format string, args ...any)

	// retry/parse are in-memory counters, Cancelled the live
	// cancel set. mu guards them: today only flushLoop calls
	// in, but the maps must never be touched from two goroutines
	// (the Registry in this package already has its own mutex).
	mu sync.Mutex

	retry map[string]retryState
	parse map[string]int
}

// NewFlusher builds a Flusher for the given bridge directories.
func NewFlusher(outbox, sent, failed, trash string, reg *Registry, cancelled map[string]int64) *Flusher {
	// A fresh bridge dir (VM replacement) has none of these:
	// without them the first successful send fails MarkSent and
	// the reply is re-sent every second forever.
	for _, d := range []string{outbox, sent, failed, trash} {
		_ = os.MkdirAll(d, 0o755)
	}
	if cancelled == nil {
		cancelled = map[string]int64{}
	}
	return &Flusher{
		Outbox:    outbox,
		Sent:      sent,
		Failed:    failed,
		Trash:     trash,
		Registry:  reg,
		Cancelled: cancelled,
		Now:       func() int64 { return time.Now().Unix() },
		retry:     map[string]retryState{},
		parse:     map[string]int{},
	}
}

func (f *Flusher) now() int64 {
	if f.Now != nil {
		return f.Now()
	}
	return time.Now().Unix()
}

func (f *Flusher) logf(format string, args ...any) {
	if f.Log != nil {
		f.Log(format, args...)
	}
}

// Process decides what to do with one outbox file and performs
// the file moves for every outcome except ActionSend (the caller
// sends, then calls MarkSent / NoteSendError).
func (f *Flusher) Process(name string) (Action, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !strings.HasSuffix(name, ".json") {
		return ActionSkip, nil
	}
	now := f.now()
	if st, ok := f.retry[name]; ok && now < st.next {
		return ActionSkip, nil
	}
	path := filepath.Join(f.Outbox, name)
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) || os.IsPermission(err) {
			// Torn read / vanished file: retry in 2s without
			// burning the attempt budget; give up after ~60s.
			// (A file that is still being written looks exactly
			// like this on the first pass, so the budget — not
			// an error — is what absorbs half-written files.)
			tries := f.parse[name] + 1
			f.parse[name] = tries
			if tries >= MaxParseAttempts {
				delete(f.parse, name)
				if os.IsPermission(err) {
					// Still on disk but unreadable: retry
					// in an hour, not every second.
					f.retry[name] = retryState{next: now + 3600}
				} else {
					delete(f.retry, name)
				}
				f.logf("outbox vanished: %s gave up after %d tries", name, tries)
				return ActionDropVanished, nil
			}
			f.retry[name] = retryState{next: now + 2}
			return ActionRetry, nil
		}
		return ActionSkip, err
	}
	var out outboxFile
	if err := json.Unmarshal(raw, &out); err != nil {
		// Broken JSON: retry in 2s; park in failed/ after ~60s.
		// The failure is logged on the first sighting, not
		// swallowed — a silent retry loop on bad input hid a
		// stuck reply for minutes in v7.6.
		tries := f.parse[name] + 1
		f.parse[name] = tries
		if tries == 1 {
			f.logf("outbox unparsable: %s: %v", name, err)
		}
		if tries >= MaxParseAttempts {
			delete(f.parse, name)
			if err := f.park(name); err != nil {
				// Still in outbox/: back off an hour
				// instead of restarting the cycle.
				f.retry[name] = retryState{next: now + 3600}
				return ActionParkUnparsable, err
			}
			delete(f.retry, name)
			f.logf("outbox unparsable: %s parked in failed/ after %d tries", name, tries)
			return ActionParkUnparsable, nil
		}
		f.retry[name] = retryState{next: now + 2}
		return ActionRetry, nil
	}
	delete(f.parse, name)

	uid, hasUID := ReplyUID(name)
	if hasUID && out.TaskDone == nil {
		// Owner cancelled this note after the reply was written:
		// the reply must not land. (task_done replies are exempt.)
		if _, ok := f.Cancelled[uid]; ok {
			_ = os.Remove(path)
			delete(f.retry, name)
			delete(f.Cancelled, uid)
			return ActionSuppressCancelled, nil
		}
	}
	if hasUID {
		// One reply per update_id: sent/reply-<uid>.json proves
		// this update_id was already answered.
		if _, err := os.Stat(filepath.Join(f.Sent, name)); err == nil {
			if err := os.MkdirAll(f.Trash, 0o755); err == nil {
				dup := filepath.Join(f.Trash, fmt.Sprintf("dup-%s-%d.json", strings.TrimSuffix(name, ".json"), now))
				if err := os.Rename(path, dup); err != nil {
					_ = os.Remove(path)
				}
			} else {
				_ = os.Remove(path)
			}
			delete(f.retry, name)
			return ActionSuppressDuplicate, nil
		}
	}
	// Text dedup for non-reply files only (a worker's reply-*
	// file is deliberate; suppressing an identical repeat would
	// eat a real answer).
	if out.Text != "" && out.File == "" {
		dkey := DedupeKey(out.ChatID, out.Text)
		if f.Registry != nil && f.Registry.RecentlySent(dkey, now) && !out.Force && !strings.HasPrefix(name, "reply-") {
			if err := os.Rename(path, filepath.Join(f.Sent, name)); err != nil {
				return ActionDedupeSkip, err
			}
			delete(f.retry, name)
			return ActionDedupeSkip, nil
		}
	}
	return ActionSend, nil
}

// MarkSent moves a sent file to sent/ and records its dedupe key.
// dkey may be "".
func (f *Flusher) MarkSent(name, dkey string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	// sent/ may not exist on a fresh dir: a bare Rename would
	// fail, afterSend would bail, and the file would re-send
	// every second with no budget burned.
	_ = os.MkdirAll(f.Sent, 0o755)
	if err := os.Rename(filepath.Join(f.Outbox, name), filepath.Join(f.Sent, name)); err != nil {
		return err
	}
	delete(f.retry, name)
	if f.Registry != nil {
		return f.Registry.Record(dkey, f.now())
	}
	return nil
}

// MarkAmbiguous mirrors the ambiguous-send path: probably
// delivered, never resend — move to sent/ and record the key.
func (f *Flusher) MarkAmbiguous(name, dkey string) error {
	return f.MarkSent(name, dkey)
}

// ParkNow moves a file to failed/ at once: the failure is
// permanent (missing or oversize attachment) and retrying can
// never succeed, so the attempt budget is not burned — the
// Python bridge parks such files immediately too.
func (f *Flusher) ParkNow(name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.retry, name)
	delete(f.parse, name)
	if err := f.park(name); err != nil {
		return err
	}
	f.logf("outbox failed: %s parked at once (permanent failure)", name)
	return nil
}

// NoteSendError handles the generic-failure and 429 paths. For a
// 429, retryAfter is Telegram's retry_after (+2 already applied by
// the caller, defaulting to 60 when absent); the attempt budget
// is NOT burned. For other errors the budget burns and the file
// is parked after MaxAttempts.
func (f *Flusher) NoteSendError(name string, rateLimited bool, retryAfter int) (Action, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	now := f.now()
	st := f.retry[name]
	if rateLimited {
		delay := 60
		if retryAfter > 0 {
			delay = retryAfter
		}
		f.retry[name] = retryState{next: now + int64(delay), attempts: st.attempts}
		return ActionRetry, nil
	}
	attempts := st.attempts + 1
	if attempts >= MaxAttempts {
		delete(f.retry, name)
		if err := f.park(name); err != nil {
			return ActionParkFailed, err
		}
		f.logf("outbox failed: %s parked in failed/ after %d attempts", name, attempts)
		return ActionParkFailed, nil
	}
	f.retry[name] = retryState{next: now + int64(RetryDelay(attempts)), attempts: attempts}
	return ActionRetry, nil
}

func (f *Flusher) park(name string) error {
	if err := os.MkdirAll(f.Failed, 0o755); err != nil {
		return err
	}
	return os.Rename(filepath.Join(f.Outbox, name), filepath.Join(f.Failed, name))
}

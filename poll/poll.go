// Package poll is the receive side of the bridge: one getUpdates
// long-poll cycle at a time, plus the inbox records it drops.
//
// Design (clean Go, not a line-by-line port): three layers with
// one job each —
//   - transport (package tg): the HTTP client, nothing else;
//   - cycle (this file): offset discipline and backoff policy;
//   - records (inbox.go, media.go): what an update becomes on disk.
//
// The cycle's one hard rule is the offset: it is committed BEFORE
// any update is handled, so a crash mid-batch never redelivers an
// update (no duplicate inbox files, placeholders or replies). A
// handler error is isolated per update and never stops the batch.
//
// It never polls the live token while the Python bot is alive: two
// long-polls on one token race on the getUpdates offset. Live use
// starts at the shadow step (step 4).
package poll

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"musebridge/tg"
)

// Backoff policy for one poll cycle (unchanged observable values).
const (
	ConflictBackoff = 20 * time.Second // getUpdates 409: another instance polling
	NetworkBackoff  = 2 * time.Second
	NotOKBackoff    = 3 * time.Second
)

// UpdatesAPI is the one Telegram operation the poll cycle needs.
// *tg.Client is the live implementation; tests use a fake, so no
// poll test needs a network connection at all. The transport
// stays behind this interface — the cycle never sees HTTP.
type UpdatesAPI interface {
	GetUpdates(ctx context.Context, offset int64) ([]tg.Update, bool, error)
}

// Handler receives one classified update. A returned error is
// logged and the poll continues: the offset is already saved, so a
// failing update is never redelivered.
type Handler func(ctx context.Context, u tg.Update) error

// PollResult is one PollOnce cycle's outcome.
type PollResult struct {
	Updates int           // updates dispatched this cycle
	Backoff time.Duration // how long the caller should sleep before polling again (0 = poll at once)
	Err     error         // the error that caused the backoff, if any
}

// Poller runs one getUpdates cycle at a time. PollOKPath is
// poll_ok.txt (the bridge-guard's deaf-bot signal); empty means
// "do not stamp".
type Poller struct {
	Client     UpdatesAPI
	Store      OffsetStore
	Handler    Handler
	PollOKPath string
	// Now is the clock, injectable for tests.
	Now func() int64
	// Log receives the same lines the Python bridge's log() prints.
	// Nil means silent: a poller must never fail because nobody
	// is listening.
	Log func(...any)
}

func (p *Poller) now() int64 {
	if p.Now != nil {
		return p.Now()
	}
	return time.Now().Unix()
}

func (p *Poller) log(a ...any) {
	if p.Log != nil {
		p.Log(a...)
	}
}

// PollOnce runs one iteration of the long-poll loop: load the
// offset, long-poll, commit the offset BEFORE handling, then stamp
// poll_ok, then dispatch each update with per-update error
// isolation. It never blocks longer than the getUpdates call
// itself; the caller owns the sleep between cycles (PollResult.Backoff).
func (p *Poller) PollOnce(ctx context.Context) PollResult {
	offset, err := p.Store.LoadOffset()
	if err != nil {
		p.log("state error:", err)
		return PollResult{Backoff: NetworkBackoff, Err: err}
	}
	updates, ok, err := p.Client.GetUpdates(ctx, offset)
	if err != nil {
		var apiErr *tg.APIError
		if errors.As(err, &apiErr) && apiErr.StatusCode == 409 {
			// Another process is polling this token: back off
			// long and say so plainly instead of spinning.
			p.log("getUpdates 409: another instance is polling")
			return PollResult{Backoff: ConflictBackoff, Err: err}
		}
		if errors.As(err, &apiErr) && apiErr.StatusCode == 429 {
			// Honour retry_after instead of hammering the
			// closed door every 2s (which prolongs the limit).
			delay := NetworkBackoff
			if apiErr.RetryAfter > 0 {
				delay = time.Duration(apiErr.RetryAfter) * time.Second
				if delay > 60*time.Second {
					delay = 60 * time.Second
				}
			}
			p.log("getUpdates 429: backing off", delay)
			return PollResult{Backoff: delay, Err: err}
		}
		p.log("network error:", err)
		return PollResult{Backoff: NetworkBackoff, Err: err}
	}
	if !ok {
		// HTTP 200 but Telegram says no: do NOT stamp poll_ok —
		// the guard's deaf-bot detector trusts it.
		p.log("getUpdates not ok")
		return PollResult{Backoff: NotOKBackoff, Err: errors.New("getUpdates not ok")}
	}
	if len(updates) > 0 {
		next := updates[len(updates)-1].UpdateID + 1
		// Never move the offset backwards: a regressed offset
		// redelivers history as duplicate Muse turns.
		if next > offset {
			if err := p.Store.SaveOffset(next); err != nil {
				p.log("state save error:", err)
				return PollResult{Backoff: NetworkBackoff, Err: err}
			}
		}
	}
	// Stamp poll_ok only AFTER the offset is committed: stamping
	// first told the guard "bot is alive" for a batch that was
	// never processed.
	p.stampPollOK()
	dispatched := 0
	for _, upd := range updates {
		dispatched++
		if p.Handler != nil {
			if err := p.Handler(ctx, upd); err != nil {
				p.log("update error (offset already saved):", upd.UpdateID, err)
			}
		}
	}
	return PollResult{Updates: dispatched}
}

func (p *Poller) stampPollOK() {
	if p.PollOKPath == "" {
		return
	}
	// Plain unix seconds, like the Python bridge's _stamp_poll_ok.
	_ = os.WriteFile(p.PollOKPath, []byte(fmt.Sprintf("%d", p.now())), 0o644)
}

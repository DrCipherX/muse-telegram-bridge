package gateway

import (
	"path/filepath"
	"time"
)

// WakeMessage is one entry of the wake-decision payload.
//
// v0.6.34 (msg 570038904): the payload carries NO message text.
// The text used to ride along (truncated to 2000 runes), which
// let a worker work a turn WITHOUT ever claiming its inbox file:
// it read the text straight from the wake payload and wrote
// its per-turn progress file while another worker held the
// claim (msg 570038903). v0.6.32's three claim-race layers only
// bite when the worker ATTEMPTS mv-claim; a worker that skips
// step bypassed all three. With no text in the payload, the only
// way to learn what the user said is to claim the inbox file
// first and read the record — the claim gates all work.
type WakeMessage struct {
	File    string `json:"file"`
	ChatID  any    `json:"chat_id"`
	From    any    `json:"from"`
	Session string `json:"session"`
}

// WakePayload is {"messages": [...]}.
type WakePayload struct {
	Messages []WakeMessage `json:"messages"`
}

// WakeConfig injects the clock, sleep and dry-run flag so tests
// can compress time. Defaults: real time, time.Sleep, not dry.
type WakeConfig struct {
	Now   func() float64 // fake epoch; defaults to time.Now
	Clock func() float64 // drives the coalescing watch; defaults to Now
	Sleep func(time.Duration)
	Dry   bool
	MaxN  int
}

func (c *WakeConfig) now() float64 {
	if c.Now != nil {
		return c.Now()
	}
	return float64(time.Now().UnixNano()) / 1e9
}

func (c *WakeConfig) clock() float64 {
	if c.Clock != nil {
		return c.Clock()
	}
	return c.now()
}

func (c *WakeConfig) sleep(d time.Duration) {
	if c.Sleep != nil {
		c.Sleep(d)
		return
	}
	time.Sleep(d)
}

// coalesce watches the inbox until it has been quiet for
// SettleSecs or CapSecs have passed, then reports whether any
// new arrivals showed up. It is a timer-driven watch, not a
// blind sleep loop: every iteration re-reads the signature and
// re-checks the deadline.
//
// Safety net (the step-2 flake): if the clock does not advance
// across sleeps — a frozen test clock, or a clock that jumped
// backwards — the loop breaks after a few stalled iterations
// instead of trusting time alone to terminate it. In production
// the clock always advances, so this path never triggers there.
func coalesce(inboxDir string, cfg *WakeConfig) {
	t0 := cfg.clock()
	lastSig := InboxSignature(inboxDir)
	quietFrom := t0
	stalled := 0
	for iter := 0; iter < int(CapSecs)+2; iter++ {
		if cfg.clock()-t0 >= CapSecs {
			return
		}
		before := cfg.clock()
		cfg.sleep(time.Second)
		after := cfg.clock()
		if after <= before {
			stalled++
			if stalled >= 3 {
				return
			}
		} else {
			stalled = 0
		}
		cur := InboxSignature(inboxDir)
		if !sigEqual(cur, lastSig) {
			lastSig = cur
			quietFrom = cfg.clock()
		} else if cfg.clock()-quietFrom >= SettleSecs {
			return
		}
	}
}

// WakeDecision computes the wake payload for one pass.
// Fast-path: a single wakeable message with no other recent inbox
// activity wakes immediately. Otherwise the burst-coalescing
// watch runs (Settle quiet, Cap hard cap) and all wakeable
// messages are returned together. Stale claims are recovered
// first (unless dry). On dry runs nothing sleeps and nothing is
// persisted.
func WakeDecision(base string, cfg *WakeConfig) WakePayload {
	if cfg == nil {
		cfg = &WakeConfig{}
	}
	maxN := cfg.MaxN
	if maxN <= 0 {
		maxN = MaxWakePerPass
	}
	now := cfg.now()
	statePath := filepath.Join(base, "gateway", "wake-state.json")
	state := LoadState(statePath)
	if !cfg.Dry {
		RecoverStaleClaims(base, now)
	}
	ReconcileSeen(base, state)
	decisions, _ := ScanShadow(base, state, now)
	var candidates []Decision
	for _, d := range decisions {
		if d.Action == "wake" {
			candidates = append(candidates, d)
		}
	}
	state.LastPassTS = &now
	if len(candidates) == 0 {
		if !cfg.Dry {
			_ = state.Save(statePath)
		}
		return WakePayload{Messages: []WakeMessage{}}
	}

	NoteFirstSeen(base, state, candidates)
	var returned []Decision
	if len(candidates) == 1 && !RecentOtherActivity(base, candidates[0].UpdateID, now) {
		// FAST-PATH: lone message, quiet inbox — wake at once.
		returned = candidates
	} else {
		// COALESCE: let the burst settle, then re-scan. Skipped
		// on dry runs (no waiting, no state writes there).
		if !cfg.Dry {
			coalesce(filepath.Join(base, "inbox"), cfg)
			now = cfg.now()
			state.LastPassTS = &now
			decisions, _ = ScanShadow(base, state, now)
			candidates = nil
			for _, d := range decisions {
				if d.Action == "wake" {
					candidates = append(candidates, d)
				}
			}
			NoteFirstSeen(base, state, candidates)
		}
		returned = candidates
	}

	msgs := []WakeMessage{}
	for _, d := range returned {
		if len(msgs) >= maxN {
			break
		}
		msgs = append(msgs, WakeMessage{
			File:    filepath.Join(base, "inbox", "msg-"+d.UpdateID+".json"),
			ChatID:  d.ChatID,
			From:    d.From,
			Session: d.Session,
		})
	}
	if !cfg.Dry {
		if len(msgs) > 0 {
			// Mark seen ONLY the messages actually returned.
			RecordWake(state, returned[:len(msgs)], now)
			state.LastPassTS = &now
		}
		PruneSeen(base, state, now)
		_ = state.Save(statePath)
	}
	if msgs == nil {
		msgs = []WakeMessage{}
	}
	return WakePayload{Messages: msgs}
}

// RouteFile routes a single inbox file (debugging / hook-mode
// helper).
func RouteFile(base, path string) Decision {
	statePath := filepath.Join(base, "gateway", "wake-state.json")
	state := LoadState(statePath)
	name := filepath.Base(path)
	m := msgRe.FindStringSubmatch(name)
	claimed := false
	if m == nil {
		m = clmRe.FindStringSubmatch(name)
		claimed = true
	}
	if m == nil {
		return Decision{Action: "skip-malformed", Reason: "filename is not msg-<id>.json"}
	}
	uid := m[1]
	if claimed {
		return Decision{UpdateID: uid, Action: "skip-claimed", Reason: "claimed by another worker"}
	}
	rec, err := decodeRecord(path)
	if err != nil {
		return Decision{UpdateID: uid, Action: "skip-malformed", Reason: "unreadable or invalid JSON"}
	}
	return RouteMessage(base, uid, rec, state, float64(time.Now().UnixNano())/1e9)
}

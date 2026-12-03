package gateway

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"

	"musebridge/shared"
)

// Decision is one routing outcome.
type Decision struct {
	UpdateID string `json:"update_id"`
	Action   string `json:"action"` // wake | skip-duplicate | skip-answered | skip-claimed | skip-malformed
	Session  string `json:"session"`
	ChatID   any    `json:"chat_id,omitempty"`
	Text     string `json:"text,omitempty"`
	From     any    `json:"from,omitempty"`
	Date     any    `json:"date,omitempty"`
	Rewake   bool   `json:"rewake,omitempty"`
	Reason   string `json:"reason"`
}

// RouteMessage routes one decoded inbox record. rec must be a
// JSON object; nil or a non-object means malformed. Pure apart
// from the Answered filesystem check; does not mutate state.
func RouteMessage(base, uid string, rec any, state *WakeState, now float64) Decision {
	recMap, ok := rec.(map[string]any)
	session := "main"
	if ok {
		if s, _ := recMap["session"].(string); s != "" {
			session = s
		}
	}
	if !ok {
		return Decision{UpdateID: uid, Action: "skip-malformed", Session: session,
			Reason: "record is not a JSON object"}
	}
	if Answered(base, uid) {
		return Decision{UpdateID: uid, Action: "skip-answered", Session: session,
			Reason: "reply already in sent/ or outbox/"}
	}
	var seen *SeenEntry
	if state != nil {
		seen = state.Seen[uid]
	}
	if seen != nil && seen.Answered {
		return Decision{UpdateID: uid, Action: "skip-answered", Session: session,
			Reason: "registry reconciled: reply already delivered"}
	}
	var seenTS *float64
	rewakes := 0
	if seen != nil {
		seenTS = seen.TS
		rewakes = seen.Rewakes
	}
	// The quiet period before the next re-wake grows after the
	// first one: once quickly (30s), then only after a long
	// backoff (1800s). The budget caps the total.
	threshold := RewakeAfterSecs
	if rewakes != 0 {
		threshold = RewakeBackoffSecs
	}
	if seenTS != nil && now-*seenTS < threshold {
		return Decision{UpdateID: uid, Action: "skip-duplicate", Session: session,
			Reason: "update_id already routed by this gateway"}
	}
	text, _ := recMap["text"].(string)
	text = shared.Truncate(text, 2000) // Python truncates to 2000 code points
	if seenTS != nil {
		if rewakes >= RewakeMax {
			return Decision{UpdateID: uid, Action: "skip-duplicate", Session: session,
				Reason: fmt.Sprintf("rewake budget exhausted (%d); backup cron covers unclaimed files", rewakes)}
		}
		return Decision{UpdateID: uid, Action: "wake", Session: session,
			ChatID: recMap["chat_id"], Text: text, From: recMap["from"], Date: recMap["date"],
			Rewake: true,
			Reason: fmt.Sprintf("seen %.0fs ago but still unclaimed/unanswered; re-waking (rewake %d)",
				now-*seenTS, rewakes+1)}
	}
	return Decision{UpdateID: uid, Action: "wake", Session: session,
		ChatID: recMap["chat_id"], Text: text, From: recMap["from"], Date: recMap["date"],
		Reason: "fresh unclaimed unanswered message"}
}

// decodeRecord parses an inbox file with numbers preserved
// (json.Number), so chat_id/date survive as integers.
func decodeRecord(path string) (any, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	return v, nil
}

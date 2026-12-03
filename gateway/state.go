package gateway

import (
	"encoding/json"
	"os"
	"path/filepath"

	"musebridge/shared"
)

// SeenEntry is one entry of wake-state.json "seen": when the
// gateway first observed the message, when it last issued a wake
// for it, and how many re-wakes it has spent. Pointer fields stay
// absent from the JSON when unset, matching the Python dict
// (missing key == None). TS is a pointer on purpose: an entry
// without "ts" must route as a fresh wake, not as a re-wake from
// epoch 0.
type SeenEntry struct {
	TS         *float64 `json:"ts,omitempty"`
	Session    string   `json:"session,omitempty"`
	WakeIssued *float64 `json:"wake_issued,omitempty"`
	FirstSeen  *float64 `json:"first_seen,omitempty"`
	Rewakes    int      `json:"rewakes,omitempty"`
	Answered   bool     `json:"answered,omitempty"`
	Claimed    bool     `json:"claimed,omitempty"`
}

// SessionRec is one entry of wake-state.json "sessions".
type SessionRec struct {
	LastUpdateID string  `json:"last_update_id,omitempty"`
	LastTS       float64 `json:"last_ts,omitempty"`
}

// WakeState is gateway/wake-state.json. It is plain data: all
// mutation lives in scan.go / wake.go, all persistence here.
type WakeState struct {
	Seen       map[string]*SeenEntry  `json:"seen"`
	Sessions   map[string]*SessionRec `json:"sessions"`
	LastPassTS *float64               `json:"last_pass_ts,omitempty"`
	// Extra holds keys LoadState did not recognise, round-tripped
	// verbatim on Save: Python keeps the whole dict, Go used to
	// drop unknown keys on its first Save.
	Extra map[string]json.RawMessage `json:"-"`
}

// MarshalJSON merges Extra back in (known keys win over a stale
// extra entry of the same name).
func (s *WakeState) MarshalJSON() ([]byte, error) {
	m := make(map[string]json.RawMessage, len(s.Extra)+3)
	for k, v := range s.Extra {
		m[k] = v
	}
	seen, err := json.Marshal(s.Seen)
	if err != nil {
		return nil, err
	}
	m["seen"] = seen
	sessions, err := json.Marshal(s.Sessions)
	if err != nil {
		return nil, err
	}
	m["sessions"] = sessions
	if s.LastPassTS != nil {
		ts, err := json.Marshal(s.LastPassTS)
		if err != nil {
			return nil, err
		}
		m["last_pass_ts"] = ts
	}
	return json.Marshal(m)
}

// LoadState reads a wake-state file; a missing or corrupt file
// starts empty (mirrors the Python loader). Corrupt state is
// treated as empty here on purpose: the registry is advisory
// (a lost registry only costs one extra wake per message), unlike
// the poll offset, where a silent reset would redeliver history.
func LoadState(path string) *WakeState {
	st := &WakeState{Seen: map[string]*SeenEntry{}, Sessions: map[string]*SessionRec{}}
	b, err := os.ReadFile(path)
	if err != nil || len(b) == 0 {
		return st
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(b, &raw); err != nil {
		return st
	}
	if v, ok := raw["seen"]; ok {
		_ = json.Unmarshal(v, &st.Seen)
	}
	if v, ok := raw["sessions"]; ok {
		_ = json.Unmarshal(v, &st.Sessions)
	}
	if v, ok := raw["last_pass_ts"]; ok {
		_ = json.Unmarshal(v, &st.LastPassTS)
	}
	if st.Seen == nil {
		st.Seen = map[string]*SeenEntry{}
	}
	if st.Sessions == nil {
		st.Sessions = map[string]*SessionRec{}
	}
	for k, v := range raw {
		if k == "seen" || k == "sessions" || k == "last_pass_ts" {
			continue
		}
		if st.Extra == nil {
			st.Extra = map[string]json.RawMessage{}
		}
		st.Extra[k] = v
	}
	return st
}

// Save writes the state atomically (tmp + fsync + rename).
// encoding/json sorts map keys, as Python's sort_keys=True does.
func (s *WakeState) Save(path string) error {
	if s.Seen == nil {
		s.Seen = map[string]*SeenEntry{}
	}
	if s.Sessions == nil {
		s.Sessions = map[string]*SessionRec{}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return shared.WriteFileAtomic(path, b, 0o644)
}

// Answered reports whether a reply-<uid>.json exists in sent/
// (delivered) or outbox/ (about to be flushed).
func Answered(base, uid string) bool {
	if _, err := os.Stat(filepath.Join(base, "sent", "reply-"+uid+".json")); err == nil {
		return true
	}
	_, err := os.Stat(filepath.Join(base, "outbox", "reply-"+uid+".json"))
	return err == nil
}

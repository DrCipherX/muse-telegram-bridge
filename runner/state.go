package runner

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"musebridge/outbox"
	"musebridge/shared"
)

// loadStateRaw reads state.json as a raw key map; missing or empty
// file means an empty map, a corrupt file is an error.
func loadStateRaw(dir string) (map[string]json.RawMessage, error) {
	raw, err := os.ReadFile(filepath.Join(dir, "state.json"))
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]json.RawMessage{}, nil
		}
		return nil, err
	}
	if len(raw) == 0 {
		return map[string]json.RawMessage{}, nil
	}
	m := map[string]json.RawMessage{}
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, err
	}
	// A literal "null" unmarshals to a nil map; stateSet on it
	// would panic in mutateState. Treat it as empty.
	if m == nil {
		m = map[string]json.RawMessage{}
	}
	return m, nil
}

// saveStateRaw writes state.json atomically, preserving keys the
// caller did not touch.
func saveStateRaw(dir string, m map[string]json.RawMessage) error {
	return shared.SaveJSON(filepath.Join(dir, "state.json"), m)
}

// stateGet decodes one key into v; false when absent/unparsable.
func stateGet(m map[string]json.RawMessage, key string, v any) bool {
	b, ok := m[key]
	if !ok {
		return false
	}
	return json.Unmarshal(b, v) == nil
}

// stateSet encodes one key into m.
func stateSet(m map[string]json.RawMessage, key string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	m[key] = b
	return nil
}

// mutateState runs fn against a fresh state.json read and saves the
// result, all under the process-wide state lock (shared.StateJSONMu:
// poll's SaveOffset and the bot engine's SaveState take the same
// lock, so no writer can clobber another's keys).
func mutateState(dir string, fn func(m map[string]json.RawMessage) error) error {
	shared.StateJSONMu.Lock()
	defer shared.StateJSONMu.Unlock()
	m, err := loadStateRaw(dir)
	if err != nil {
		return err
	}
	if err := fn(m); err != nil {
		return err
	}
	return saveStateRaw(dir, m)
}

// ownerChatID reads state.json's owner_chat_id (0 when unbound).
func ownerChatID(dir string) int64 {
	m, err := loadStateRaw(dir)
	if err != nil {
		return 0
	}
	var owner int64
	if !stateGet(m, "owner_chat_id", &owner) {
		return 0
	}
	return owner
}

// cancelledIDs reads state.json's cancelled map (update_id -> ts).
func cancelledIDs(dir string) map[string]int64 {
	m, err := loadStateRaw(dir)
	if err != nil {
		return map[string]int64{}
	}
	var c map[string]int64
	if !stateGet(m, "cancelled", &c) || c == nil {
		return map[string]int64{}
	}
	return c
}

// noteInflight records a deferred update_id in state.json's
// inflight_uids (Python's PLACEHOLDER['uids']): the keypad ❌ لغو
// and /cancel flag every in-flight note as cancelled, so a worker
// already running stays silent instead of landing its reply.
func noteInflight(dir string, uid, now int64) {
	_ = mutateState(dir, func(m map[string]json.RawMessage) error {
		var infl map[string]int64
		_ = stateGet(m, "inflight_uids", &infl)
		if infl == nil {
			infl = map[string]int64{}
		}
		infl[strconv.FormatInt(uid, 10)] = now
		return stateSet(m, "inflight_uids", infl)
	})
}

// clearInflight drops one update_id from inflight_uids (its reply
// was sent, suppressed, or the note was cancelled).
func clearInflight(dir, uid string) {
	_ = mutateState(dir, func(m map[string]json.RawMessage) error {
		var infl map[string]int64
		if !stateGet(m, "inflight_uids", &infl) || infl == nil {
			return nil
		}
		if _, ok := infl[uid]; !ok {
			return nil
		}
		delete(infl, uid)
		return stateSet(m, "inflight_uids", infl)
	})
}

// isInflight reports whether uid is a deferred turn still
// waiting for its reply (v0.6.19): the typing flash fires only
// for such replies, never for instant engine answers.
func isInflight(dir, uid string) bool {
	m, err := loadStateRaw(dir)
	if err != nil {
		return false
	}
	var infl map[string]int64
	if !stateGet(m, "inflight_uids", &infl) || infl == nil {
		return false
	}
	_, ok := infl[uid]
	return ok
}

// and persists it (the flusher only drops it from its in-memory
// map; flushScan reloads from disk every pass).
func removeCancelled(dir, uid string) {
	_ = mutateState(dir, func(m map[string]json.RawMessage) error {
		var canc map[string]int64
		if !stateGet(m, "cancelled", &canc) || canc == nil {
			return nil
		}
		if _, ok := canc[uid]; !ok {
			return nil
		}
		delete(canc, uid)
		return stateSet(m, "cancelled", canc)
	})
}

// appendAlert appends one short alert to alerts.json (capped at 50,
// like the Python bridge's _log_alert) AND pushes it to the owner
// as an outbox file with "alert": true, so it actually reaches
// Telegram — through the quiet-hours gate in flush.go (held in
// quiet hours / while alerts are off, sent afterwards; Python
// parity: the alert log was fed by outbox "alert": true files).
// Until now the Go side only logged: the gate existed but no
// alert ever flowed through it (the only "alert": true writer
// was OpenBot's dead restore.sh). The file name is the dedupe
// key of (owner, text), so repeat firings of the same alert
// collapse to one file instead of queuing duplicates; an
// already-deferred file keeps its not_before/defer_since stamps.
// Owner unknown (0) means log only. Push failures are silent:
// alerts.json is the durable record.
func appendAlert(dir, text string) {
	path := filepath.Join(dir, "alerts.json")
	var alerts []map[string]any
	shared.LoadJSON(path, &alerts)
	// Truncate on rune boundaries: text[:300] cut bytes and
	// could split a multi-byte Persian rune (json.Marshal then
	// replaced it with U+FFFD).
	if r := []rune(text); len(r) > 300 {
		text = string(r[:300])
	}
	alerts = append(alerts, map[string]any{
		"ts":   nowUnix(),
		"text": text,
	})
	if len(alerts) > 50 {
		alerts = alerts[len(alerts)-50:]
	}
	_ = shared.SaveJSON(path, alerts)
	pushAlert(dir, text)
}

// pushAlert writes one outbox alert file for appendAlert.
func pushAlert(dir, text string) {
	if text == "" {
		return
	}
	owner := ownerChatID(dir)
	if owner == 0 {
		return
	}
	outDir := filepath.Join(dir, "outbox")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return
	}
	name := "alert-" + outbox.DedupeKey(owner, text)[:12] + ".json"
	fpath := filepath.Join(outDir, name)
	doc := OutboxDoc{ChatID: owner, Text: text, Alert: true}
	if old, err := decodeOutboxDoc(fpath); err == nil {
		doc.NotBefore = old.NotBefore
		doc.DeferSince = old.DeferSince
	}
	data, err := json.Marshal(doc)
	if err != nil {
		return
	}
	_ = shared.WriteFileAtomic(fpath, data, 0o644)
}

func nowUnix() int64 {
	return time.Now().Unix()
}

package reminders

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"strconv"
	"strings"

	"musebridge/shared"
)

// Snooze registry (snooze.json): when a reminder fires, its text is
// kept briefly so the snooze buttons (+10 min / +1 hour / +1 day)
// can recreate it — callback_data is far too small to carry the
// text itself.
//
// SnoozeMinutes lists the three snooze options in minutes, in the
// order the buttons appear.
var SnoozeMinutes = []int{10, 60, 1440}

// SnoozeEntry is one snooze.json value.
// UnmarshalJSON decodes ts as a flexible number (Python-written
// floats must not reject the registry).
func (e *SnoozeEntry) UnmarshalJSON(b []byte) error {
	var aux struct {
		Text string           `json:"text"`
		TS   shared.FlexInt64 `json:"ts"`
	}
	if err := json.Unmarshal(b, &aux); err != nil {
		return err
	}
	*e = SnoozeEntry{Text: aux.Text, TS: int64(aux.TS)}
	return nil
}

type SnoozeEntry struct {
	Text string `json:"text"`
	TS   int64  `json:"ts"`
}

// SnoozeRegistry is a snooze.json file. Entries are kept in
// insertion order so the "last 10" cap drops the oldest, as the
// Python dict does; Now is the clock, injectable for tests.
type SnoozeRegistry struct {
	Path string
	Now  func() int64

	loaded bool
	keys   []string
	byKey  map[string]SnoozeEntry
}

func (r *SnoozeRegistry) now() int64 {
	if r.Now != nil {
		return r.Now()
	}
	return nowUnix()
}

// load reads the registry, preserving key order. A missing or corrupt
// file starts empty.
func (r *SnoozeRegistry) load() error {
	if r.loaded {
		return nil
	}
	r.loaded = true
	r.keys = nil
	r.byKey = map[string]SnoozeEntry{}
	b, err := os.ReadFile(r.Path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if len(b) == 0 {
		return nil
	}
	// Quarantine a corrupt file before returning empty: the next
	// Put would otherwise overwrite (destroy) the old content.
	if !json.Valid(b) {
		shared.QuarantineCorrupt(r.Path, b)
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	tok, err := dec.Token()
	if err != nil || tok != json.Delim('{') {
		return nil // corrupt: start empty, like the Python loader
	}
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return nil
		}
		key, ok := keyTok.(string)
		if !ok {
			return nil
		}
		var ent SnoozeEntry
		if err := dec.Decode(&ent); err != nil {
			return nil
		}
		if _, seen := r.byKey[key]; !seen {
			r.keys = append(r.keys, key)
		}
		r.byKey[key] = ent
	}
	return nil
}

// save writes the registry in insertion order, atomically.
func (r *SnoozeRegistry) save() error {
	var buf bytes.Buffer
	buf.WriteByte('{')
	for i, k := range r.keys {
		if i > 0 {
			buf.WriteByte(',')
		}
		kb, _ := json.Marshal(k)
		vb, err := json.Marshal(r.byKey[k])
		if err != nil {
			return err
		}
		buf.Write(kb)
		buf.WriteByte(':')
		buf.Write(vb)
	}
	buf.WriteByte('}')
	return saveJSONAtomicBytes(r.Path, buf.Bytes())
}

func saveJSONAtomicBytes(path string, b []byte) error {
	// Unique temp name per call: a fixed "<path>.tmp" let
	// concurrent writers of the same file interleave and
	// publish corrupt JSON (shared.WriteFileAtomic).
	return shared.WriteFileAtomic(path, b, 0o644)
}

// Put stores text and returns its 8-hex-char key. Entries older than
// a day are pruned first, and only the last SnoozeCap entries are kept.
func (r *SnoozeRegistry) Put(text string) (string, error) {
	if err := r.load(); err != nil {
		return "", err
	}
	now := r.now()
	kept := r.keys[:0:0]
	for _, k := range r.keys {
		if now-r.byKey[k].TS < SnoozeTTL {
			kept = append(kept, k)
		} else {
			delete(r.byKey, k)
		}
	}
	r.keys = kept
	var raw [4]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	key := hex.EncodeToString(raw[:])
	r.keys = append(r.keys, key)
	r.byKey[key] = SnoozeEntry{Text: text, TS: now}
	if len(r.keys) > SnoozeCap {
		for _, k := range r.keys[:len(r.keys)-SnoozeCap] {
			delete(r.byKey, k)
		}
		r.keys = r.keys[len(r.keys)-SnoozeCap:]
	}
	if err := r.save(); err != nil {
		return "", err
	}
	return key, nil
}

// Get returns the entry for a key.
func (r *SnoozeRegistry) Get(key string) (SnoozeEntry, bool, error) {
	if err := r.load(); err != nil {
		return SnoozeEntry{}, false, err
	}
	ent, ok := r.byKey[key]
	return ent, ok, nil
}

// Len reports how many entries are stored.
func (r *SnoozeRegistry) Len() (int, error) {
	if err := r.load(); err != nil {
		return 0, err
	}
	return len(r.keys), nil
}

// SnoozeCallbacks returns the three snooze button callbacks for a key:
// +10 minutes, +1 hour, +1 day.
func SnoozeCallbacks(key string) []string {
	out := make([]string, 0, len(SnoozeMinutes))
	for _, m := range SnoozeMinutes {
		out = append(out, "rem:snz:"+key+":"+strconv.Itoa(m))
	}
	return out
}

// ParseSnoozeCallback parses a "rem:snz:<key>:<mins>" callback. A
// missing or non-numeric minute part defaults to 10 minutes, as in
// the Python callback handler.
func ParseSnoozeCallback(data string) (key string, mins int, ok bool) {
	if !strings.HasPrefix(data, "rem:snz:") {
		return "", 0, false
	}
	parts := strings.Split(data, ":")
	if len(parts) > 2 {
		key = parts[2]
	}
	mins = 10
	if len(parts) > 3 {
		if n, err := strconv.Atoi(parts[3]); err == nil && n > 0 {
			mins = n
		}
	}
	return key, mins, true
}

// Snooze recreates the reminder behind a snooze callback at
// now+mins minutes, returning its new id. ok=false when the entry
// has expired (its metadata was pruned).
func Snooze(rem *Store, reg *SnoozeRegistry, data string, now int64) (int, bool, error) {
	key, mins, ok := ParseSnoozeCallback(data)
	if !ok {
		return 0, false, nil
	}
	ent, found, err := reg.Get(key)
	if err != nil {
		return 0, false, err
	}
	if !found {
		return 0, false, nil
	}
	rid, err := rem.Add(ent.Text, now+int64(mins)*60, 0, "")
	if err != nil {
		return 0, false, err
	}
	return rid, true, nil
}

package poll

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"strconv"

	"musebridge/shared"
)

// OffsetStore persists the getUpdates offset. The file-backed
// implementation keeps every other state.json key untouched.
type OffsetStore interface {
	LoadOffset() (int64, error)
	SaveOffset(int64) error
}

// StateFile is an OffsetStore over the bridge's state.json.
//
// Other keys are kept as json.RawMessage, not decoded to
// float64: state.json holds values a float64 cannot represent
// exactly (owner_chat_id is 10 digits; 2^53+1 would silently
// become 2^53 on a decode/re-encode round trip). Only "offset"
// itself is ever interpreted.
type StateFile struct {
	Path string
}

func (s *StateFile) loadMap() (map[string]json.RawMessage, error) {
	m := map[string]json.RawMessage{}
	b, err := os.ReadFile(s.Path)
	if err != nil {
		if os.IsNotExist(err) {
			return m, nil
		}
		return nil, err
	}
	if len(b) == 0 {
		return m, nil
	}
	// A corrupt state file is an error now, not a silent reset
	// to offset 0: resetting would redeliver every update since
	// the beginning of time. The caller (PollOnce) backs off and
	// the operator can see the failure instead of wondering why
	// old messages reappeared.
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	if err := dec.Decode(&m); err != nil {
		return nil, fmt.Errorf("state file %s: corrupt JSON: %w", s.Path, err)
	}
	if m == nil {
		m = map[string]json.RawMessage{}
	}
	return m, nil
}

// LoadOffset reads the stored offset; missing file or missing key
// means 0. A corrupt file is an error (see loadMap).
func (s *StateFile) LoadOffset() (int64, error) {
	m, err := s.loadMap()
	if err != nil {
		return 0, err
	}
	raw, ok := m["offset"]
	if !ok || len(raw) == 0 {
		return 0, nil
	}
	var n json.Number
	if err := json.Unmarshal(raw, &n); err != nil {
		return 0, fmt.Errorf("state file %s: offset is not a number: %w", s.Path, err)
	}
	// Accept an integral float too (123.0): a float offset used
	// to fail every poll cycle forever until a manual fix.
	if v, err := n.Int64(); err == nil {
		return v, nil
	}
	f, err := n.Float64()
	if err != nil || f != math.Trunc(f) {
		return 0, fmt.Errorf("state file %s: offset is not an integer: %v", s.Path, n.String())
	}
	return int64(f), nil
}

// SaveOffset writes the offset atomically, preserving other keys
// byte-for-byte. It takes the process-wide state lock: the runner's
// mutateState and the bot engine's SaveState write the same file,
// and an unlocked load-modify-save here could silently overwrite
// their keys (or lose the offset to theirs).
func (s *StateFile) SaveOffset(offset int64) error {
	shared.StateJSONMu.Lock()
	defer shared.StateJSONMu.Unlock()
	m, err := s.loadMap()
	if err != nil {
		return err
	}
	m["offset"] = json.RawMessage(strconv.FormatInt(offset, 10))
	data, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return shared.WriteFileAtomic(s.Path, data, 0o644)
}

package outbox

import (
	"encoding/json"
	"fmt"
	"os"
	"sync"

	"musebridge/shared"
)

// Registry is the sent registry (sent_registry.json): dedupe key
// -> unix ts. Entries older than DedupeWindow are pruned on record.
// Timestamps are float64: Python writes time.time() floats, Go
// writes whole seconds — both must load (a float in the file used
// to make LoadRegistry fail and drop the whole dedup history).
// It is safe for concurrent use.
type Registry struct {
	mu      sync.Mutex
	path    string
	entries map[string]float64
}

// LoadRegistry reads the registry file. A missing or empty file
// starts empty. A corrupt file is an error now — it returns an
// empty registry AND the error, so the caller can decide whether
// to proceed (losing dedup history for one window is survivable)
// instead of silently discarding history it never knew about.
func LoadRegistry(path string) (*Registry, error) {
	r := &Registry{path: path, entries: map[string]float64{}}
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return r, nil
		}
		return r, err
	}
	if len(b) == 0 {
		return r, nil
	}
	if err := json.Unmarshal(b, &r.entries); err != nil {
		r.entries = map[string]float64{}
		return r, fmt.Errorf("registry %s: corrupt JSON: %w", path, err)
	}
	if r.entries == nil {
		r.entries = map[string]float64{}
	}
	return r, nil
}

// RecentlySent reports whether key was recorded within
// DedupeWindow seconds of now.
func (r *Registry) RecentlySent(key string, now int64) bool {
	if key == "" {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	ts, ok := r.entries[key]
	if !ok {
		return false
	}
	return float64(now)-ts < DedupeWindow
}

// Record prunes stale entries, sets key=now, and saves.
func (r *Registry) Record(key string, now int64) error {
	if key == "" {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for k, v := range r.entries {
		if float64(now)-v >= DedupeWindow {
			delete(r.entries, k)
		}
	}
	r.entries[key] = float64(now)
	return r.saveLocked()
}

func (r *Registry) saveLocked() error {
	b, err := json.Marshal(r.entries)
	if err != nil {
		return err
	}
	return shared.WriteFileAtomic(r.path, b, 0o644)
}

package shared

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

// Concurrent writers of the same path must never publish a torn
// file: a fixed "<path>.tmp" let the poll, dispatch and flush
// loops interleave and corrupt state.json (which bricks polling).
func TestWriteFileAtomicConcurrentWriters(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")
	const writers = 16
	const rounds = 20
	var wg sync.WaitGroup
	for w := 0; w < writers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < rounds; i++ {
				data, _ := json.Marshal(map[string]int{"w": w, "i": i})
				if err := WriteFileAtomic(path, data, 0o644); err != nil {
					t.Errorf("write: %v", err)
					return
				}
			}
		}(w)
	}
	wg.Wait()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read final: %v", err)
	}
	var m map[string]int
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("final file is torn JSON: %v (%s)", err, raw)
	}
	if m["w"] < 0 || m["w"] >= writers || m["i"] < 0 || m["i"] >= rounds {
		t.Fatalf("final file is not one of the written values: %s", raw)
	}
}

// SaveJSON delegates to the same unique-temp mechanism.
func TestSaveJSONConcurrentWriters(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "s.json")
	var wg sync.WaitGroup
	for w := 0; w < 8; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < 10; i++ {
				if err := SaveJSON(path, map[string]int{"w": w, "i": i}); err != nil {
					t.Errorf("save: %v", err)
					return
				}
			}
		}(w)
	}
	wg.Wait()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read final: %v", err)
	}
	var m map[string]int
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("final file is torn JSON: %v (%s)", err, raw)
	}
}

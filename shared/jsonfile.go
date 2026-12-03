package shared

import (
	"encoding/json"
	"fmt"
	"os"
	"sync"
	"time"
)

// StateJSONMu serializes every in-process read-modify-write of the
// bridge's state.json. Three writers share the file: runner's
// mutateState, poll's SaveOffset, and the bot engine's SaveState —
// each used to lock (or not lock) on its own, so a concurrent offset
// save could silently overwrite a cancelled entry or a queue toggle
// (and vice versa). Atomic renames prevent torn JSON, not lost
// updates. Cross-process writers (Muse worker turns) are out of
// scope here — see RUNNER.md H1.
var StateJSONMu sync.Mutex

// TasksJSONMu serializes every in-process read-modify-write of
// tasks.json (v0.6.33, msg 570038902): the runner's flush loop
// (advanceTaskQueue → TaskDone), jobs loop (queueWatchdog →
// Stuck/NextQueued) and dispatch loop (engine.Dispatch, which
// opens a fresh engine per record and saves from its handlers)
// each open their own tasks.Store — a fresh load, a mutate, an
// atomic save — with no coordination between them. Two of those
// sequences overlapping silently lost one side's status change:
// a task the watchdog had just marked running could flip back
// to queued by an engine save, and be dispatched twice — two
// workers, two replies for one task. Atomic renames prevent
// torn JSON, not lost updates. Hold this across a whole
// load→mutate→save sequence, never across network I/O.
// Cross-process writers (Muse worker turns editing tasks.json
// from the shell) are out of scope here, like StateJSONMu.
var TasksJSONMu sync.Mutex

// LoadJSON reads a JSON file into v. A missing or corrupt file leaves
// v untouched and returns false, mirroring the Python bridge's
// load_json(path, default) behaviour.
func LoadJSON(path string, v any) bool {
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	return json.Unmarshal(data, v) == nil
}

// QuarantineCorrupt moves path aside (timestamp suffix) when data
// is not valid JSON, so a later save cannot destroy the previous
// content. A missing, empty or valid file is left alone. Loaders
// that read corrupt files as empty must call this first, or the
// first save after a corrupt read silently destroys the old data.
func QuarantineCorrupt(path string, data []byte) {
	if len(data) == 0 || json.Valid(data) {
		return
	}
	dst := fmt.Sprintf("%s.corrupt-%d", path, time.Now().Unix())
	_ = os.Rename(path, dst)
}

// SaveJSON writes v as JSON atomically (temp file + rename), like the
// Python bridge's save_json. The temp file is unique per call
// (WriteFileAtomic): a fixed "<path>.tmp" let concurrent writers
// of the same file interleave and publish corrupt JSON.
func SaveJSON(path string, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return WriteFileAtomic(path, data, 0o644)
}

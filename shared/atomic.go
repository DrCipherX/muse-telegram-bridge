// Atomic file writes shared by the bridge packages.
//
// Every bridge file is a small piece of on-disk state (offset,
// wake-state, sent registry, inbox records). A torn write — the
// process dying mid-write — used to leave a half-written JSON file
// that the next pass had to treat as corrupt. Writing to a temp
// file in the same directory, fsyncing, then renaming makes the
// update atomic: readers only ever see the old file or the new
// one, never a half-written one.
package shared

import (
	"os"
	"path/filepath"
)

// WriteFileAtomic writes data to path atomically (temp file +
// fsync + rename). A stray ".tmp" file may survive a crash; it is
// never read as state. The temp name is unique per call
// (os.CreateTemp): a fixed "<path>.tmp" let concurrent writers
// of the same file (poll loop, dispatch loop, flush loop all
// writing state.json) interleave and publish corrupt JSON.
func WriteFileAtomic(path string, data []byte, perm os.FileMode) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	// CreateTemp always makes 0600: honour the caller's mode.
	if err := f.Chmod(perm); err != nil {
		f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	// Best effort: fsync the directory so the rename itself is
	// durable. A failure here is not fatal — the file is already
	// in place — so it is ignored.
	if d, err := os.Open(filepath.Dir(path)); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}

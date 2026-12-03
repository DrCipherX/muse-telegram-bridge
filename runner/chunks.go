// Chunked-send resume state (v0.6.33, msg 570038902 — "بگرد بیشتر").
//
// Known duplicate path, fixed here: sendChunks used to restart a
// multi-chunk reply from chunk 0 on every flusher retry, so a
// transient failure on chunk k re-sent chunks 0..k-1 a second
// time (Telegram has no idempotency). The progress of one outbox
// file now survives across flush passes in a sidecar file
// (<dir>/chunk-progress/<outbox-name>.json): after each chunk is
// delivered, the count of sent chunks is recorded with a hash of
// the rendered text, and the next attempt resumes after the last
// delivered chunk instead of from the top.
//
// The sidecar is keyed by the outbox filename (unique per turn)
// and validated against the rendered text's hash, so a changed
// doc never resumes into the wrong message. It is deleted when
// the doc leaves the outbox (sent, parked, suppressed) — a
// parked-then-re-queued reply restarts from chunk 0 on purpose:
// hours later the user wants the whole message again, not a
// continuation mid-text. Stale sidecars (orphaned by a crash
// between the move and the delete) are pruned by the 60s
// watchdog tick.
package runner

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"time"

	"musebridge/shared"
)

type chunkProgress struct {
	Sent int    `json:"sent"`
	Hash string `json:"hash"`
}

func chunkProgressDir(dir string) string {
	return filepath.Join(dir, "chunk-progress")
}

func chunkProgressPath(dir, name string) string {
	// Names come from an outbox ReadDir, but never trust a
	// caller-supplied name to escape the directory. The sidecar
	// keeps the outbox filename as-is (reply-<uid>.json).
	return filepath.Join(chunkProgressDir(dir), filepath.Base(name))
}

func chunkTextHash(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

// loadChunkProgress returns how many chunks of this exact
// rendered text were already delivered (0 when there is no
// sidecar, it is unreadable, or the text changed since).
func loadChunkProgress(dir, name, text string) int {
	if dir == "" || name == "" {
		return 0
	}
	var p chunkProgress
	if !shared.LoadJSON(chunkProgressPath(dir, name), &p) {
		return 0
	}
	if p.Sent <= 0 || p.Hash == "" || p.Hash != chunkTextHash(text) {
		return 0
	}
	return p.Sent
}

// saveChunkProgress records that sent chunks of this text were
// delivered. Best effort: a failed write only costs a possible
// duplicate head on the next retry, never the delivery itself.
func saveChunkProgress(dir, name, text string, sent int) {
	if dir == "" || name == "" || sent <= 0 {
		return
	}
	_ = os.MkdirAll(chunkProgressDir(dir), 0o755)
	_ = shared.SaveJSON(chunkProgressPath(dir, name),
		chunkProgress{Sent: sent, Hash: chunkTextHash(text)})
}

// clearChunkProgress drops the resume state for one outbox file
// (its doc left the outbox: sent, parked or suppressed).
func clearChunkProgress(dir, name string) {
	if dir == "" || name == "" {
		return
	}
	_ = os.Remove(chunkProgressPath(dir, name))
}

// pruneChunkProgress removes orphaned sidecars: no matching
// outbox file anymore and older than an hour (the grace covers
// the milliseconds between a doc's move out of the outbox and
// its sidecar delete, and any crash in between).
func pruneChunkProgress(dir string) []string {
	cdir := chunkProgressDir(dir)
	ents, err := os.ReadDir(cdir)
	if err != nil {
		return nil
	}
	var pruned []string
	now := time.Now().Unix()
	for _, e := range ents {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".json") {
			continue
		}
		docName := name // the sidecar keeps the outbox filename
		if _, err := os.Stat(filepath.Join(dir, "outbox", docName)); err == nil {
			continue
		}
		info, err := e.Info()
		if err != nil || now-info.ModTime().Unix() < 3600 {
			continue
		}
		if err := os.Remove(filepath.Join(cdir, name)); err == nil {
			pruned = append(pruned, name)
		}
	}
	return pruned
}

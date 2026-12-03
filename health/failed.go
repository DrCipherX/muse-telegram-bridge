package health

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"musebridge/shared"
)

// Failed retry queue (v0.6.15): files the flusher parked in
// failed/ after too many send failures used to sit there forever
// — a reply lost in a 429 storm never came back. The runner's
// per-minute watchdog re-queues them with backoff and a cap, so a
// transient outage heals itself.
//
//   - Backoff between rounds: 10m, then 1h, then 6h.
//   - MaxFailedRounds (3) re-queues; after that the file stays
//     parked and the runner stops touching it.
//   - A file that can never send is never re-queued: broken JSON,
//     a missing attachment, or an attachment over the Bot API's
//     ~50MB limit. Re-queueing those would burn 6 fresh attempts
//     every round for nothing.
//
// The round bookkeeping lives in <bridge>/failed-retry.json
// (name -> rounds + last try); a missing or corrupt file means
// "no rounds yet", never a fatal error.

const (
	// MaxFailedRounds caps the re-queue rounds per parked file.
	MaxFailedRounds = 3
	// maxAttachmentMB is the Bot API sendDocument ceiling the
	// flusher treats as permanent (ParkNow); above it, retrying
	// can never succeed.
	maxAttachmentMB = 50
	// FailedStaleAge is how old a parked file must be before the
	// auto-prune (v0.6.20) moves it to trash/: a week. The retry
	// backoff tops out at 6h, so a week-old file has had every
	// round it will ever get — keeping it longer only grows
	// failed/ with replies nobody will ever see.
	FailedStaleAge = 7 * 24 * time.Hour
)

// failedRetryBackoff is the wait before round n (0-based).
var failedRetryBackoff = []time.Duration{
	10 * time.Minute,
	time.Hour,
	6 * time.Hour,
}

type failedRetryEntry struct {
	Rounds  int   `json:"rounds"`
	LastTry int64 `json:"last_try"`
}

type failedRetryState struct {
	Retries map[string]failedRetryEntry `json:"retries"`
}

func failedRetryPath(dir string) string {
	return filepath.Join(dir, "failed-retry.json")
}

func loadFailedRetry(dir string) failedRetryState {
	var st failedRetryState
	shared.LoadJSON(failedRetryPath(dir), &st)
	if st.Retries == nil {
		st.Retries = map[string]failedRetryEntry{}
	}
	return st
}

func saveFailedRetry(dir string, st failedRetryState) {
	_ = shared.SaveJSON(failedRetryPath(dir), st)
}

// failedFile is the subset of an outbox doc the retry decision needs.
type failedFile struct {
	File string `json:"file"`
}

// RetryFailed re-queues due parked files into outbox/ and returns
// the names it moved. It never deletes a parked file: a file that
// is not due, not retryable, or past its round cap simply stays.
func RetryFailed(dir string, now int64) []string {
	failedDir := filepath.Join(dir, "failed")
	outboxDir := filepath.Join(dir, "outbox")
	ents, err := os.ReadDir(failedDir)
	if err != nil {
		return nil
	}
	st := loadFailedRetry(dir)
	var retried []string
	changed := false
	for _, e := range ents {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".json") {
			continue
		}
		entry := st.Retries[name]
		if entry.Rounds >= MaxFailedRounds {
			continue
		}
		// The backoff clock starts at the park time: a file
		// parked with no entry yet (Rounds 0, LastTry 0) used
		// to re-queue on the next watchdog tick, so the
		// documented 10m first backoff never applied (v0.6.33,
		// msg 570038902: actual waits were 0, 1h, 6h instead
		// of 10m, 1h, 6h). The file's mtime is its park time.
		lastTry := entry.LastTry
		if lastTry == 0 {
			if info, err := e.Info(); err == nil {
				lastTry = info.ModTime().Unix()
			}
		}
		if lastTry > 0 && now-lastTry < int64(failedRetryBackoff[entry.Rounds]/time.Second) {
			continue
		}
		if !retryableFailedFile(filepath.Join(failedDir, name)) {
			continue
		}
		if err := os.MkdirAll(outboxDir, 0o755); err != nil {
			continue
		}
		if err := os.Rename(filepath.Join(failedDir, name), filepath.Join(outboxDir, name)); err != nil {
			continue
		}
		entry.Rounds++
		entry.LastTry = now
		st.Retries[name] = entry
		changed = true
		retried = append(retried, name)
	}
	if changed {
		saveFailedRetry(dir, st)
	}
	return retried
}

// retryableFailedFile reports whether a parked file could ever
// send: it must parse as JSON, and a file attachment must exist
// and fit under the Bot API limit.
func retryableFailedFile(path string) bool {
	raw, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	var f failedFile
	if err := json.Unmarshal(raw, &f); err != nil {
		return false
	}
	if f.File == "" {
		return true
	}
	info, err := os.Stat(f.File)
	if err != nil {
		return false
	}
	return info.Size() <= maxAttachmentMB*1024*1024
}

// PruneStaleFailed moves parked files that will never send
// again out of failed/ into trash/ (recoverable, like the
// unparsable-file handling) and returns the names it moved. A
// file qualifies only when it is older than FailedStaleAge AND
// has no retry left: either it exhausted MaxFailedRounds or it
// can never send (broken JSON, missing/oversize attachment).
// A young file, or one with rounds left, stays — the retry
// sweeper still owns it.
func PruneStaleFailed(dir string, now int64) []string {
	failedDir := filepath.Join(dir, "failed")
	trashDir := filepath.Join(dir, "trash")
	ents, err := os.ReadDir(failedDir)
	if err != nil {
		return nil
	}
	st := loadFailedRetry(dir)
	var pruned []string
	changed := false
	for _, e := range ents {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".json") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		if now-info.ModTime().Unix() < int64(FailedStaleAge/time.Second) {
			continue
		}
		entry := st.Retries[name]
		if entry.Rounds < MaxFailedRounds && retryableFailedFile(filepath.Join(failedDir, name)) {
			continue // still has a retry coming; not stale yet
		}
		if err := os.MkdirAll(trashDir, 0o755); err != nil {
			continue
		}
		dest := filepath.Join(trashDir, fmt.Sprintf("stale-failed-%s-%d.json", strings.TrimSuffix(name, ".json"), now))
		if err := os.Rename(filepath.Join(failedDir, name), dest); err != nil {
			continue
		}
		delete(st.Retries, name)
		changed = true
		pruned = append(pruned, name)
	}
	if changed {
		saveFailedRetry(dir, st)
	}
	return pruned
}

// FailedEntry is one parked file for the /failed status view.
type FailedEntry struct {
	Name      string
	Rounds    int
	LastTry   int64
	NextTry   int64 // 0 when no further round is scheduled
	Retryable bool
}

// FailedStatus lists the parked files with their retry state,
// oldest first by file name (park order is not recorded, so the
// list is alphabetical — stable, not misleading).
func FailedStatus(dir string) []FailedEntry {
	ents, err := os.ReadDir(filepath.Join(dir, "failed"))
	if err != nil {
		return nil
	}
	st := loadFailedRetry(dir)
	var out []FailedEntry
	for _, e := range ents {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		entry := st.Retries[e.Name()]
		fe := FailedEntry{
			Name: e.Name(), Rounds: entry.Rounds, LastTry: entry.LastTry,
			Retryable: retryableFailedFile(filepath.Join(dir, "failed", e.Name())),
		}
		if entry.Rounds < MaxFailedRounds && fe.Retryable {
			backoff := failedRetryBackoff[entry.Rounds]
			if entry.LastTry > 0 {
				fe.NextTry = entry.LastTry + int64(backoff/time.Second)
			}
		}
		out = append(out, fe)
	}
	return out
}

// FailedStatusText renders the /failed reply (short Persian).
func FailedStatusText(dir string, now int64) string {
	ents := FailedStatus(dir)
	if len(ents) == 0 {
		return shared.RLM + "📤 صف ناموفق خالی است — همهٔ جواب‌ها رسیدند. ✅"
	}
	var b strings.Builder
	b.WriteString(fmt.Sprintf("%s📤 <b>صف ناموفق: %d فایل</b>\n\n", shared.RLM, len(ents)))
	for _, e := range ents {
		mark := "🔄"
		if !e.Retryable {
			mark = "⛔"
		} else if e.Rounds >= MaxFailedRounds {
			mark = "🛑"
		}
		line := fmt.Sprintf("%s <code>%s</code> — تلاش %d/%d", mark, shared.Esc(e.Name), e.Rounds, MaxFailedRounds)
		if !e.Retryable {
			line += " (قابل تلاش نیست)"
		} else if e.Rounds >= MaxFailedRounds {
			line += " (سقف تلاش)"
		} else if e.NextTry > 0 {
			if e.NextTry <= now {
				line += " (نوبت تلاش رسیده)"
			} else {
				line += fmt.Sprintf(" — تلاش بعد: %s", AgeStr(e.NextTry-now))
			}
		}
		b.WriteString(line + "\n")
	}
	b.WriteString("\nتلاش مجدد خودکار است؛ فایل‌های ⛔ هیچ‌وقت دوباره فرستاده نمی‌شوند.")
	return b.String()
}

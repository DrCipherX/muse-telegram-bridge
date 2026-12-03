package shadow

import (
	"io"
	"os"
	"path/filepath"
	"strings"
)

// snapshotFiles is the allowlist of live bridge files a shadow run
// may copy. Anything not listed is never copied — in particular
// token.txt and pairing_code.txt (secrets) and the live outbox/,
// progress.json and gateway code (write paths / executables).
var snapshotFiles = []string{
	"state.json",
	"tasks.json",
	"reminders.json",
	"focus.json",
	"snooze.json",
	"habits.json",
	"projects.json",
	"archive.json",
	"notes.json",
	"reads.json",
	"shortcuts.json",
	"groups.json",
	"sessions.json",
	"games.json",
	"claude_games.json",
	"sent_registry.json",
	"transcript.md",
	"gateway/wake-state.json",
}

// Snapshot copies the allowlisted live bridge files plus unclaimed
// inbox records (msg-*.json) and Python's sent replies
// (sent/reply-*.json) from liveDir into dest.
//
// Safety: dest must not be the live directory or inside it, and
// liveDir must not be inside dest. Claimed inbox files are skipped:
// a live worker owns them. Missing files are skipped silently —
// the Python bot creates most state files lazily.
func Snapshot(liveDir, dest string) error {
	liveAbs, err := filepath.Abs(liveDir)
	if err != nil {
		return err
	}
	destAbs, err := filepath.Abs(dest)
	if err != nil {
		return err
	}
	if destAbs == liveAbs {
		return errf("shadow: snapshot destination %s is the live bridge directory", dest)
	}
	if rel, err := filepath.Rel(liveAbs, destAbs); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return errf("shadow: snapshot destination %s is inside the live bridge directory", dest)
	}
	if rel, err := filepath.Rel(destAbs, liveAbs); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return errf("shadow: live bridge directory %s is inside the snapshot destination", liveDir)
	}

	copied := 0
	for _, name := range snapshotFiles {
		if err := copyFile(filepath.Join(liveAbs, name), filepath.Join(destAbs, name)); err == nil {
			copied++
		} else if !os.IsNotExist(err) {
			return err
		}
	}
	// Unclaimed inbox records only.
	ents, err := os.ReadDir(filepath.Join(liveAbs, "inbox"))
	if err == nil {
		for _, e := range ents {
			if e.IsDir() || !strings.HasPrefix(e.Name(), "msg-") || !strings.HasSuffix(e.Name(), ".json") {
				continue
			}
			if err := copyFile(filepath.Join(liveAbs, "inbox", e.Name()), filepath.Join(destAbs, "inbox", e.Name())); err == nil {
				copied++
			} else if !os.IsNotExist(err) {
				return err
			}
		}
	}
	// Python's sent replies, for comparison.
	ents, err = os.ReadDir(filepath.Join(liveAbs, "sent"))
	if err == nil {
		for _, e := range ents {
			if e.IsDir() || !strings.HasPrefix(e.Name(), "reply-") || !strings.HasSuffix(e.Name(), ".json") {
				continue
			}
			if err := copyFile(filepath.Join(liveAbs, "sent", e.Name()), filepath.Join(destAbs, "sent", e.Name())); err == nil {
				copied++
			} else if !os.IsNotExist(err) {
				return err
			}
		}
	}
	// Transcript archives, for /search context.
	ents, err = os.ReadDir(liveAbs)
	if err == nil {
		for _, e := range ents {
			if e.IsDir() || !strings.HasPrefix(e.Name(), "transcript-") || !strings.HasSuffix(e.Name(), ".md") {
				continue
			}
			if err := copyFile(filepath.Join(liveAbs, e.Name()), filepath.Join(destAbs, e.Name())); err == nil {
				copied++
			} else if !os.IsNotExist(err) {
				return err
			}
		}
	}
	_ = copied
	return nil
}

// copyFile copies src to dst (creating parent dirs). A missing src
// is reported with os.IsNotExist so callers can skip it.
func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// CountClaimed counts claimed-* inbox files in the live dir (for
// the summary: records the shadow pass deliberately skipped).
func CountClaimed(liveDir string) int {
	ents, err := os.ReadDir(filepath.Join(liveDir, "inbox"))
	if err != nil {
		return 0
	}
	n := 0
	for _, e := range ents {
		if !e.IsDir() && strings.HasPrefix(e.Name(), "claimed-") {
			n++
		}
	}
	return n
}

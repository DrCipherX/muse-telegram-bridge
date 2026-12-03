package runner

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Progress attribution (v0.6.7, "کدوم پیام؟"; v0.6.38: each
// turn owns progress-<uid>.json): when two messages are in
// flight, each worker writes its own file. The card reads only
// its own file — another turn's file is never even opened — so
// cross-turn clobbering is impossible by construction. The
// legacy shared progress.json is still honoured as a fallback
// for workers on the pre-0.6.38 prompt, with the old
// attribution rules.
func TestRenderProgressReadsOwnPerTurnFile(t *testing.T) {
	dir := fixtureDir(t)
	sender := &recordingSender{}
	now := int64(1700000000)
	r := New(Config{
		LiveDir:      dir,
		Now:          func() int64 { return now },
		PythonActive: func() bool { return false },
	})
	r.sender = sender
	r.phMu.Lock()
	r.phChatID, r.phMsgID, r.phSince, r.phUpdateID, r.phText = 111, 55, 1700000000, 101, ""
	r.phMu.Unlock()
	// Another turn's per-turn file exists too: it must not leak
	// into this card.
	writeJSONFile(t, filepath.Join(dir, "progress-202.json"), map[string]any{
		"text": "کار نوبت دیگر", "ts": 1700000010, "started": 1700000000, "update_id": 202,
	})
	writeJSONFile(t, filepath.Join(dir, "progress-101.json"), map[string]any{
		"text": "کار نوبت خودم", "ts": 1700000010, "started": 1700000000, "update_id": 101,
	})
	r.renderProgress(context.Background())
	edits := sender.texts("editMessageText")
	if len(edits) != 1 || !strings.Contains(edits[0], "کار نوبت خودم") {
		t.Fatalf("own per-turn progress edits = %v, want own text", edits)
	}
	if strings.Contains(edits[0], "کار نوبت دیگر") {
		t.Fatalf("other turn's per-turn progress leaked: %v", edits)
	}
}

// A per-turn file for another turn is ignored: the card keeps
// its default text, and the ignored write must not poison
// progTs — a matching per-turn write with an older timestamp
// is still accepted afterwards.
func TestRenderProgressIgnoresForeignPerTurnFile(t *testing.T) {
	dir := fixtureDir(t)
	sender := &recordingSender{}
	now := int64(1700000000)
	r := New(Config{
		LiveDir:      dir,
		Now:          func() int64 { return now },
		PythonActive: func() bool { return false },
	})
	r.sender = sender
	r.phMu.Lock()
	r.phChatID, r.phMsgID, r.phSince, r.phUpdateID, r.phText = 111, 55, 1700000000, 101, ""
	r.phMu.Unlock()
	writeJSONFile(t, filepath.Join(dir, "progress-202.json"), map[string]any{
		"text": "کار نوبت دیگر", "ts": 1700000010, "started": 1700000000, "update_id": 202,
	})
	r.renderProgress(context.Background())
	edits := sender.texts("editMessageText")
	if len(edits) != 1 || strings.Contains(edits[0], "کار نوبت دیگر") {
		t.Fatalf("foreign progress rendered = %v, want default card text", edits)
	}
	if !strings.Contains(edits[0], "دارم روش کار می‌کنم") {
		t.Fatalf("card without own progress = %v, want default text", edits)
	}
	now = 1700000011
	writeJSONFile(t, filepath.Join(dir, "progress-101.json"), map[string]any{
		"text": "کار نوبت خودم", "ts": 1700000005, "started": 1700000000, "update_id": 101,
	})
	r.renderProgress(context.Background())
	edits = sender.texts("editMessageText")
	if len(edits) != 2 || !strings.Contains(edits[1], "کار نوبت خودم") {
		t.Fatalf("matching progress edits = %v, want own text", edits)
	}
}

// Untagged legacy progress (shared progress.json written by a
// worker on the old protocol) is still accepted by a tagged
// card when no per-turn file exists.
func TestRenderProgressAcceptsUntaggedProgress(t *testing.T) {
	dir := fixtureDir(t)
	sender := &recordingSender{}
	now := int64(1700000000)
	r := New(Config{
		LiveDir:      dir,
		Now:          func() int64 { return now },
		PythonActive: func() bool { return false },
	})
	r.sender = sender
	r.phMu.Lock()
	r.phChatID, r.phMsgID, r.phSince, r.phUpdateID, r.phText = 111, 55, 1700000000, 101, ""
	r.phMu.Unlock()
	writeJSONFile(t, filepath.Join(dir, "progress.json"), map[string]any{
		"text": "کار بدون برچسب", "ts": 1700000000, "started": 1700000000,
	})
	r.renderProgress(context.Background())
	edits := sender.texts("editMessageText")
	if len(edits) != 1 || !strings.Contains(edits[0], "کار بدون برچسب") {
		t.Fatalf("untagged progress edits = %v, want the text", edits)
	}
}

// Legacy fallback, v0.6.32 multi-claim list: a shared
// progress.json whose update_ids lists this card's uid (even
// though its primary update_id names another turn) still
// renders — pre-0.6.38 workers write one shared file for all
// their claims.
func TestRenderProgressAcceptsUpdateIDsMember(t *testing.T) {
	dir := fixtureDir(t)
	sender := &recordingSender{}
	now := int64(1700000000)
	r := New(Config{
		LiveDir:      dir,
		Now:          func() int64 { return now },
		PythonActive: func() bool { return false },
	})
	r.sender = sender
	r.phMu.Lock()
	r.phChatID, r.phMsgID, r.phSince, r.phUpdateID, r.phText = 111, 55, 1700000000, 202, ""
	r.phMu.Unlock()
	writeJSONFile(t, filepath.Join(dir, "progress.json"), map[string]any{
		"text": "کار نوبت دوم", "ts": 1700000000, "started": 1700000000,
		"update_id": 101, "update_ids": []int64{101, 202},
	})
	r.renderProgress(context.Background())
	edits := sender.texts("editMessageText")
	if len(edits) != 1 || !strings.Contains(edits[0], "کار نوبت دوم") {
		t.Fatalf("update_ids member progress edits = %v, want the text", edits)
	}
}

// Legacy fallback, foreign tag: a shared progress.json tagged
// with another turn's update_id (and no update_ids list) is
// ignored by this card.
func TestRenderProgressIgnoresForeignLegacyProgress(t *testing.T) {
	dir := fixtureDir(t)
	sender := &recordingSender{}
	now := int64(1700000000)
	r := New(Config{
		LiveDir:      dir,
		Now:          func() int64 { return now },
		PythonActive: func() bool { return false },
	})
	r.sender = sender
	r.phMu.Lock()
	r.phChatID, r.phMsgID, r.phSince, r.phUpdateID, r.phText = 111, 55, 1700000000, 101, ""
	r.phMu.Unlock()
	writeJSONFile(t, filepath.Join(dir, "progress.json"), map[string]any{
		"text": "کار نوبت دیگر", "ts": 1700000010, "started": 1700000000, "update_id": 202,
	})
	r.renderProgress(context.Background())
	edits := sender.texts("editMessageText")
	if len(edits) != 1 || strings.Contains(edits[0], "کار نوبت دیگر") {
		t.Fatalf("foreign legacy progress rendered = %v, want default card text", edits)
	}
}

// A card with no update_id (adopted from a placeholder file
// that predates tagging) accepts tagged progress: attribution
// only applies when both sides carry an id.
func TestRenderProgressUntaggedCardAcceptsTaggedProgress(t *testing.T) {
	dir := fixtureDir(t)
	sender := &recordingSender{}
	now := int64(1700000000)
	r := New(Config{
		LiveDir:      dir,
		Now:          func() int64 { return now },
		PythonActive: func() bool { return false },
	})
	r.sender = sender
	r.phMu.Lock()
	r.phChatID, r.phMsgID, r.phSince, r.phText = 111, 55, 1700000000, ""
	r.phMu.Unlock()
	writeJSONFile(t, filepath.Join(dir, "progress.json"), map[string]any{
		"text": "کار برچسب‌دار", "ts": 1700000000, "started": 1700000000, "update_id": 202,
	})
	r.renderProgress(context.Background())
	edits := sender.texts("editMessageText")
	if len(edits) != 1 || !strings.Contains(edits[0], "کار برچسب‌دار") {
		t.Fatalf("tagged progress on untagged card edits = %v, want the text", edits)
	}
}

// Clearing the ⏳ card drops the turn's own progress file, so
// a later restart never re-reads a finished turn's steps as
// live — and a second turn's file is untouched.
func TestClearPlaceholderDropsOwnProgressFile(t *testing.T) {
	dir := fixtureDir(t)
	sender := &recordingSender{}
	r := newTestRunner(dir)
	r.sender = sender
	r.phMu.Lock()
	r.phChatID, r.phMsgID, r.phSince, r.phUpdateID = 111, 55, 1700000000, 101
	r.phMu.Unlock()
	writeJSONFile(t, filepath.Join(dir, "progress-101.json"), map[string]any{
		"text": "کار نوبت خودم", "ts": 1700000000,
	})
	writeJSONFile(t, filepath.Join(dir, "progress-202.json"), map[string]any{
		"text": "کار نوبت دیگر", "ts": 1700000000,
	})
	r.clearPlaceholder(context.Background())
	if _, err := os.Stat(filepath.Join(dir, "progress-101.json")); !os.IsNotExist(err) {
		t.Fatal("own per-turn progress file not dropped with the card")
	}
	if _, err := os.Stat(filepath.Join(dir, "progress-202.json")); err != nil {
		t.Fatal("other turn's progress file dropped with the card")
	}
}

// The hourly prune removes day-old per-turn files (and a stale
// legacy shared file) and keeps fresh ones.
func TestPruneProgressFiles(t *testing.T) {
	dir := fixtureDir(t)
	writeJSONFile(t, filepath.Join(dir, "progress-101.json"), map[string]any{"text": "old"})
	writeJSONFile(t, filepath.Join(dir, "progress-202.json"), map[string]any{"text": "fresh"})
	writeJSONFile(t, filepath.Join(dir, "progress.json"), map[string]any{"text": "old legacy"})
	old := int64(1700000000 - 90000)
	fresh := int64(1700000000)
	_ = os.Chtimes(filepath.Join(dir, "progress-101.json"), time.Unix(old, 0), time.Unix(old, 0))
	_ = os.Chtimes(filepath.Join(dir, "progress.json"), time.Unix(old, 0), time.Unix(old, 0))
	_ = os.Chtimes(filepath.Join(dir, "progress-202.json"), time.Unix(fresh, 0), time.Unix(fresh, 0))
	pruneProgressFiles(dir, 1700000000)
	if _, err := os.Stat(filepath.Join(dir, "progress-101.json")); !os.IsNotExist(err) {
		t.Fatal("day-old per-turn file not pruned")
	}
	if _, err := os.Stat(filepath.Join(dir, "progress.json")); !os.IsNotExist(err) {
		t.Fatal("day-old legacy progress file not pruned")
	}
	if _, err := os.Stat(filepath.Join(dir, "progress-202.json")); err != nil {
		t.Fatal("fresh per-turn file pruned")
	}
}

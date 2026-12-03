// v0.6.33 tests (msg 570038902 — "بگرد بیشتر"): chunked-send
// resume, the failed-retry first backoff, and the evening
// digest stamp order.
package runner

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"musebridge/health"
	"musebridge/shared"
)

// flakyChunkSender fails exactly one SendMessage call (failOn,
// 1-based) so a multi-chunk send can die mid-doc.
type flakyChunkSender struct {
	texts   []string
	calls   int
	failOn  int
	failErr error
}

func (s *flakyChunkSender) SendMessage(ctx context.Context, chatID int64, text, parseMode string, kb map[string]any, threadID int64) (int64, error) {
	s.calls++
	if s.failOn > 0 && s.calls == s.failOn {
		return 0, s.failErr
	}
	s.texts = append(s.texts, text)
	return int64(s.calls), nil
}

func (s *flakyChunkSender) SendMessageReply(ctx context.Context, chatID int64, text, parseMode string, kb map[string]any, threadID, replyTo int64) (int64, error) {
	return s.SendMessage(ctx, chatID, text, parseMode, kb, threadID)
}
func (s *flakyChunkSender) SendDocument(ctx context.Context, chatID int64, path, caption string, threadID int64) error {
	return nil
}
func (s *flakyChunkSender) SendPoll(ctx context.Context, chatID int64, question string, options []string, multi bool, threadID int64) error {
	return nil
}
func (s *flakyChunkSender) AnswerCallback(ctx context.Context, id, text string) error { return nil }
func (s *flakyChunkSender) EditMessageText(ctx context.Context, chatID, messageID int64, text, parseMode string, kb map[string]any) error {
	return nil
}
func (s *flakyChunkSender) EditMessageReplyMarkup(ctx context.Context, chatID, messageID int64, kb map[string]any) error {
	return nil
}
func (s *flakyChunkSender) DeleteMessage(ctx context.Context, chatID, messageID int64) error {
	return nil
}
func (s *flakyChunkSender) SendChatAction(ctx context.Context, chatID int64, action string) error {
	return nil
}
func (s *flakyChunkSender) SetMessageReaction(ctx context.Context, chatID, messageID int64, emoji string) error {
	return nil
}

// A transient failure on chunk 1 must not re-send chunk 0 on
// retry: the second attempt resumes after the delivered chunk.
func TestChunkResumeSkipsSentChunks(t *testing.T) {
	dir := t.TempDir()
	text := strings.Repeat("x", 9000) // 3 chunks: 4000/4000/1000
	if got := len(chunkText(text, 4000)); got != 3 {
		t.Fatalf("chunks = %d, want 3", got)
	}
	s := &flakyChunkSender{failOn: 2, failErr: errors.New("boom")}
	ctx := t.Context()
	if err := sendChunks(ctx, s, 7, text, "", nil, 0, 0, dir, "reply-1.json"); err == nil {
		t.Fatalf("first attempt must fail on chunk 1")
	}
	if len(s.texts) != 1 || len([]rune(s.texts[0])) != 4000 {
		t.Fatalf("after failure texts = %d chunks, want exactly chunk 0", len(s.texts))
	}
	// The sidecar records one delivered chunk.
	if got := loadChunkProgress(dir, "reply-1.json", text); got != 1 {
		t.Fatalf("progress sent = %d, want 1", got)
	}
	s.failOn = 0
	if err := sendChunks(ctx, s, 7, text, "", nil, 0, 0, dir, "reply-1.json"); err != nil {
		t.Fatalf("retry: %v", err)
	}
	if len(s.texts) != 3 {
		t.Fatalf("total sends = %d, want 3 (chunk 0 exactly once)", len(s.texts))
	}
	if len([]rune(s.texts[1])) != 4000 || len([]rune(s.texts[2])) != 1000 {
		t.Fatalf("resumed chunks have wrong sizes: %d, %d", len([]rune(s.texts[1])), len([]rune(s.texts[2])))
	}
	if _, err := os.Stat(chunkProgressPath(dir, "reply-1.json")); !os.IsNotExist(err) {
		t.Fatalf("sidecar must be cleared after a full send")
	}
}

// A sidecar whose hash does not match the text restarts from 0.
func TestChunkResumeHashMismatch(t *testing.T) {
	dir := t.TempDir()
	text := strings.Repeat("y", 9000)
	saveChunkProgress(dir, "reply-2.json", "different text", 2)
	s := &flakyChunkSender{}
	if err := sendChunks(t.Context(), s, 7, text, "", nil, 0, 0, dir, "reply-2.json"); err != nil {
		t.Fatalf("sendChunks: %v", err)
	}
	if len(s.texts) != 3 {
		t.Fatalf("sends = %d, want 3 (hash mismatch restarts)", len(s.texts))
	}
}

// Orphaned sidecars are pruned; a live doc's sidecar is kept.
func TestChunkProgressPrune(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "outbox"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Orphan: no outbox file, older than an hour.
	saveChunkProgress(dir, "orphan.json", "abc", 1)
	old := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(chunkProgressPath(dir, "orphan.json"), old, old); err != nil {
		t.Fatal(err)
	}
	// Live: outbox file exists.
	if err := os.WriteFile(filepath.Join(dir, "outbox", "live.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	saveChunkProgress(dir, "live.json", "abc", 1)
	if err := os.Chtimes(chunkProgressPath(dir, "live.json"), old, old); err != nil {
		t.Fatal(err)
	}
	pruned := pruneChunkProgress(dir)
	if len(pruned) != 1 || pruned[0] != "orphan.json" {
		t.Fatalf("pruned = %v, want [orphan.json]", pruned)
	}
	if _, err := os.Stat(chunkProgressPath(dir, "live.json")); err != nil {
		t.Fatalf("live sidecar must be kept: %v", err)
	}
}

// The failed-retry first backoff is 10m from the park time: a
// freshly parked file must NOT re-queue on the next tick, and
// must re-queue once the 10m have passed.
func TestRetryFailedFirstBackoff(t *testing.T) {
	dir := t.TempDir()
	for _, d := range []string{"failed", "outbox"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now().Unix()
	parked := filepath.Join(dir, "failed", "reply-9.json")
	if err := os.WriteFile(parked, []byte(`{"chat_id":111,"text":"سلام"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := health.RetryFailed(dir, now); len(got) != 0 {
		t.Fatalf("freshly parked file re-queued at once: %v", got)
	}
	if got := health.RetryFailed(dir, now+11*60); len(got) != 1 || got[0] != "reply-9.json" {
		t.Fatalf("re-queue after 11m = %v, want [reply-9.json]", got)
	}
	// Second round waits 1h from the last try.
	if err := os.Rename(filepath.Join(dir, "outbox", "reply-9.json"), parked); err != nil {
		t.Fatal(err)
	}
	if got := health.RetryFailed(dir, now+11*60+30*60); len(got) != 0 {
		t.Fatalf("second round re-queued after only 30m: %v", got)
	}
	if got := health.RetryFailed(dir, now+11*60+61*60); len(got) != 1 {
		t.Fatalf("second round after 61m = %v, want [reply-9.json]", got)
	}
}

// A failed evening-digest queue must not stamp the night as
// sent: the digest is retried on the next hourly tick instead
// of being silently lost.
func TestEveningDigestNotStampedOnQueueFailure(t *testing.T) {
	dir := fixtureDir(t)
	// Break the outbox: a regular file where the directory
	// should be, so the queue write fails.
	outbox := filepath.Join(dir, "outbox")
	if err := os.RemoveAll(outbox); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outbox, []byte("not a dir"), 0o644); err != nil {
		t.Fatal(err)
	}
	// 2026-12-03 23:15 Tehran == 19:45 UTC.
	at23 := time.Date(2026, time.December, 3, 19, 45, 0, 0, time.UTC).Unix()
	r := New(Config{LiveDir: dir, Now: func() int64 { return at23 }})
	r.eveningDigestSend()
	st := health.LoadState(dir)
	if st.LastDigest23Day != "" {
		t.Fatalf("LastDigest23Day = %q, want empty after a failed queue", st.LastDigest23Day)
	}
	// With a working outbox the same tick queues and stamps.
	if err := os.Remove(outbox); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outbox, 0o755); err != nil {
		t.Fatal(err)
	}
	r.eveningDigestSend()
	st = health.LoadState(dir)
	if st.LastDigest23Day != "2026-12-03" {
		t.Fatalf("LastDigest23Day = %q, want 2026-12-03 after a good queue", st.LastDigest23Day)
	}
	if _, err := os.Stat(filepath.Join(outbox, "digest23-2026-12-03.json")); err != nil {
		t.Fatalf("digest file missing from outbox: %v", err)
	}
}

// queueRunnerMessage reports a write failure instead of
// swallowing it (the digest stamp depends on it).
func TestQueueRunnerMessageReportsError(t *testing.T) {
	dir := t.TempDir()
	// No outbox dir at all under a read-only parent is awkward
	// to arrange portably; instead point at a dir whose outbox
	// path is a file.
	if err := os.WriteFile(filepath.Join(dir, "outbox"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := shared.SaveJSON(filepath.Join(dir, "state.json"), map[string]any{"owner_chat_id": 111}); err != nil {
		t.Fatal(err)
	}
	r := New(Config{LiveDir: dir})
	if err := r.queueRunnerMessage("m1", "سلام", false); err == nil {
		t.Fatalf("queue into a file-outbox must fail")
	}
}

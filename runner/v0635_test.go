// v0.6.35 tests (msg 570038920 — "wake takes 2-5 min, card
// glitches"): the ⏳ clock runs from the card's creation and
// never jumps backward on wake, and the card shows the wake
// duration as a done step once worker progress arrives.
package runner

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestRenderProgressTextClockFromCardCreation: the clock is the
// total time since the message (card creation), NOT the worker's
// Started — a worker that wakes 55s after the message must not
// reset the clock from 1:00 back to 0:05 (the "card broke"
// glitch the user reported, msg 570038920).
func TestRenderProgressTextClockFromCardCreation(t *testing.T) {
	p := progressDoc{Text: "نوشتن جواب", Started: 1699999995,
		Steps: []progressStep{{T: "نوشتن جواب", S: "doing"}}}
	// now=1700000000, card created 60s ago, worker started 5s ago.
	got := renderProgressText(p, 0, 1700000000, 1699999940)
	if !strings.Contains(got, "⏱ 1:00") {
		t.Fatalf("clock should read total elapsed 1:00, got %q", got)
	}
	if strings.Contains(got, "⏱ 0:05") {
		t.Fatalf("clock jumped back to worker start: %q", got)
	}
	// No Started at all: same clock, from the card's creation.
	got = renderProgressText(progressDoc{Text: "کار"}, 0, 1700000000, 1699999940)
	if !strings.Contains(got, "⏱ 1:00") {
		t.Fatalf("clock without Started should read 1:00, got %q", got)
	}
}

// TestWithWakeStep: the wake is prepended as a done step, with
// its duration when the wake was slow, and the worker's own
// steps (and their order) are untouched.
func TestWithWakeStep(t *testing.T) {
	p := progressDoc{Text: "نوشتن جواب", Steps: []progressStep{
		{T: "خواندن پیام", S: "done"},
		{T: "نوشتن جواب", S: "doing"},
	}}
	out := withWakeStep(p, 47)
	if len(out.Steps) != 3 {
		t.Fatalf("wake step not prepended: %+v", out.Steps)
	}
	if out.Steps[0].T != "بیدار شدن Muse (47ث)" || out.Steps[0].S != "done" {
		t.Fatalf("wake step = %+v, want done \"بیدار شدن Muse (47ث)\"", out.Steps[0])
	}
	if out.Steps[1].T != "خواندن پیام" || out.Steps[2].T != "نوشتن جواب" {
		t.Fatalf("worker steps moved: %+v", out.Steps)
	}
	if len(p.Steps) != 2 {
		t.Fatalf("withWakeStep mutated the input: %+v", p.Steps)
	}
	// A fast wake (<10s) shows no duration.
	out = withWakeStep(p, 4)
	if out.Steps[0].T != "بیدار شدن Muse" {
		t.Fatalf("fast wake step = %q, want plain label", out.Steps[0].T)
	}
	// The rendered card counts the wake step in its bar.
	got := renderProgressText(withWakeStep(p, 47), 0, 100, 100)
	if !strings.Contains(got, "▓▓▓▓▓░░░ 2/3") {
		t.Fatalf("bar should count the wake step as done: %q", got)
	}
	if !strings.Contains(got, "✅ بیدار شدن Muse (47ث)") {
		t.Fatalf("wake step line missing: %q", got)
	}
}

// TestClaimTime: the claim file's ctime is the claim moment —
// the wake duration the card shows — and a missing claim
// reports false instead of a bogus time.
func TestClaimTime(t *testing.T) {
	dir := t.TempDir()
	if _, ok := claimTime(dir, 123); ok {
		t.Fatal("claimTime on a missing claim should report false")
	}
	if err := os.MkdirAll(filepath.Join(dir, "inbox"), 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "inbox", "claimed-msg-123.json")
	if err := os.WriteFile(path, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	ct, ok := claimTime(dir, 123)
	if !ok {
		t.Fatal("claimTime should find the claim file")
	}
	now := time.Now().Unix()
	if ct < now-5 || ct > now+5 {
		t.Fatalf("claim ctime %d, want within 5s of now %d", ct, now)
	}
}

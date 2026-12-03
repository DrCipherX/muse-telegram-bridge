// Tests for the proactive suggestion cycle's runner tick (v0.6.27).
package runner

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"musebridge/proactive"
)

// tehranEpoch is the same wall-clock helper as the proactive
// package's tests: Tehran is a fixed +3:30 from UTC.
func tehranEpochV0627(y int, mo time.Month, d, h, mi int) int64 {
	return time.Date(y, mo, d, h, mi, 0, 0, time.UTC).Unix() - 12600
}

func writeProactiveCfg(t *testing.T, dir string, cfg *proactive.Config) {
	t.Helper()
	data, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "proactive.json"), data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestProactiveTickDropsWake(t *testing.T) {
	dir := fixtureDir(t)
	cfg := proactive.Defaults()
	writeProactiveCfg(t, dir, cfg)
	now := tehranEpochV0627(2026, time.December, 3, 9, 1)
	r := New(Config{LiveDir: dir, Now: func() int64 { return now }})
	r.proactiveTick()
	ents, err := os.ReadDir(filepath.Join(dir, "inbox"))
	if err != nil {
		t.Fatal(err)
	}
	var wake string
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), "msg-") {
			wake = e.Name()
		}
	}
	if wake == "" {
		t.Fatal("due slot dropped no inbox wake")
	}
	raw, err := os.ReadFile(filepath.Join(dir, "inbox", wake))
	if err != nil {
		t.Fatal(err)
	}
	var rec struct {
		Text   string `json:"text"`
		ChatID int64  `json:"chat_id"`
	}
	if err := json.Unmarshal(raw, &rec); err != nil {
		t.Fatalf("wake record: %v", err)
	}
	if rec.Text != proactive.TriggerText {
		t.Fatalf("wake text = %q, want %q", rec.Text, proactive.TriggerText)
	}
	if rec.ChatID != 111 {
		t.Fatalf("wake chat_id = %d, want owner 111", rec.ChatID)
	}
	// The slot is consumed: a second tick in the same slot
	// must not drop a second wake.
	r.proactiveTick()
	ents, _ = os.ReadDir(filepath.Join(dir, "inbox"))
	n := 0
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), "msg-") {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("second tick in slot dropped %d wakes, want 1", n)
	}
}

func TestProactiveTickSkipsWhenMutedOrOffSlot(t *testing.T) {
	dir := fixtureDir(t)
	cfg := proactive.Defaults()
	cfg.Muted = true
	writeProactiveCfg(t, dir, cfg)
	now := tehranEpochV0627(2026, time.December, 3, 9, 1)
	r := New(Config{LiveDir: dir, Now: func() int64 { return now }})
	r.proactiveTick()
	ents, _ := os.ReadDir(filepath.Join(dir, "inbox"))
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), "msg-") {
			t.Fatal("muted cycle must not wake")
		}
	}

	// Unmuted but off-slot: no wake either.
	cfg.Muted = false
	writeProactiveCfg(t, dir, cfg)
	r2 := New(Config{LiveDir: dir, Now: func() int64 { return tehranEpochV0627(2026, time.December, 3, 10, 30) }})
	r2.proactiveTick()
	ents, _ = os.ReadDir(filepath.Join(dir, "inbox"))
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), "msg-") {
			t.Fatal("off-slot tick must not wake")
		}
	}
}

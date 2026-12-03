// Tests for the proactive suggestion cycle (v0.6.27).
package proactive

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// tehranEpoch builds a unix time for a Tehran wall clock: UTC
// epoch minus the fixed +3:30 offset (shared.TehranOffset).
func tehranEpoch(y int, mo time.Month, d, h, mi int) int64 {
	return time.Date(y, mo, d, h, mi, 0, 0, time.UTC).Unix() - 12600
}

func TestDueSlot(t *testing.T) {
	cfg := Defaults()
	day := tehranEpoch(2026, time.December, 3, 9, 0)
	cases := []struct {
		name string
		now  int64
		want string
	}{
		{"at slot", day, "09:00"},
		{"inside grace", tehranEpoch(2026, time.December, 3, 9, 9), "09:00"},
		{"grace expired", tehranEpoch(2026, time.December, 3, 9, 10), ""},
		{"before slot", tehranEpoch(2026, time.December, 3, 8, 59), ""},
		{"midday slot", tehranEpoch(2026, time.December, 3, 13, 0), "13:00"},
		{"evening slot", tehranEpoch(2026, time.December, 3, 21, 5), "21:00"},
		{"after last slot", tehranEpoch(2026, time.December, 3, 22, 0), ""},
	}
	for _, c := range cases {
		if got := DueSlot(cfg, c.now); got != c.want {
			t.Errorf("%s: DueSlot = %q, want %q", c.name, got, c.want)
		}
	}
}

func TestDueSlotOncePerDay(t *testing.T) {
	cfg := Defaults()
	now := tehranEpoch(2026, time.December, 3, 9, 2)
	if got := DueSlot(cfg, now); got != "09:00" {
		t.Fatalf("first fire: got %q, want 09:00", got)
	}
	MarkFired(cfg, "09:00", now)
	if got := DueSlot(cfg, now+60); got != "" {
		t.Fatalf("second fire same slot: got %q, want none", got)
	}
	// Next day the same slot fires again.
	next := tehranEpoch(2026, time.December, 4, 9, 0)
	if got := DueSlot(cfg, next); got != "09:00" {
		t.Fatalf("next day: got %q, want 09:00", got)
	}
}

func TestDueSlotMutedDisabled(t *testing.T) {
	now := tehranEpoch(2026, time.December, 3, 9, 0)
	muted := Defaults()
	muted.Muted = true
	if got := DueSlot(muted, now); got != "" {
		t.Errorf("muted: got %q, want none", got)
	}
	off := Defaults()
	off.Enabled = false
	if got := DueSlot(off, now); got != "" {
		t.Errorf("disabled: got %q, want none", got)
	}
	if got := DueSlot(nil, now); got != "" {
		t.Errorf("nil cfg: got %q, want none", got)
	}
}

func TestLoadDefaultsAndRoundTrip(t *testing.T) {
	dir := t.TempDir()
	cfg, ok := Load(dir)
	if ok {
		t.Fatal("missing file must report ok=false")
	}
	if !cfg.Enabled || cfg.Muted || len(cfg.Slots) != 4 {
		t.Fatalf("defaults: %+v", cfg)
	}
	cfg.SentTotal = 2
	cfg.LastTopic = "تسک‌های عقب‌افتاده"
	MarkFired(cfg, "13:00", tehranEpoch(2026, time.December, 3, 13, 0))
	if err := Save(dir, cfg); err != nil {
		t.Fatalf("save: %v", err)
	}
	back, ok := Load(dir)
	if !ok {
		t.Fatal("saved file must load with ok=true")
	}
	if back.SentTotal != 2 || back.LastTopic != "تسک‌های عقب‌افتاده" ||
		back.LastSlot != "2026-12-03 13:00" {
		t.Fatalf("round trip lost fields: %+v", back)
	}
	// The live file the trial run wrote (null last_sent_at,
	// no last_slot) must load without error.
	raw := `{"enabled": true, "muted": false, "slots": ["09:00","13:00","17:00","21:00"], "timezone": "Asia/Tehran", "created": "2026-12-03", "created_by_msg": 570038868, "last_run": 1796271752, "last_sent_at": null, "sent_total": 0, "skipped_total": 1, "last_topic": null, "recent_topics": [], "muted_topics": [], "last_skip_reason": "x"}`
	if err := os.WriteFile(filepath.Join(dir, FileName), []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	legacy, ok := Load(dir)
	if !ok || legacy.SkippedTotal != 1 || legacy.LastSentAt != nil {
		t.Fatalf("legacy file: ok=%v cfg=%+v", ok, legacy)
	}
	if got := DueSlot(legacy, tehranEpoch(2026, time.December, 3, 13, 0)); got != "13:00" {
		t.Fatalf("legacy file due slot: got %q, want 13:00", got)
	}
}

func TestNextSlot(t *testing.T) {
	cfg := Defaults()
	if slot, when := NextSlot(cfg, tehranEpoch(2026, time.December, 3, 8, 0)); slot != "09:00" || when != "امروز" {
		t.Errorf("morning: got %q %q", slot, when)
	}
	if slot, when := NextSlot(cfg, tehranEpoch(2026, time.December, 3, 14, 0)); slot != "17:00" || when != "امروز" {
		t.Errorf("afternoon: got %q %q", slot, when)
	}
	if slot, when := NextSlot(cfg, tehranEpoch(2026, time.December, 3, 22, 0)); slot != "09:00" || when != "فردا" {
		t.Errorf("night: got %q %q", slot, when)
	}
}

func TestRecordSentAndMutedTopic(t *testing.T) {
	cfg := Defaults()
	now := tehranEpoch(2026, time.December, 3, 9, 0)
	cfg.RecordSent("تسک‌های عقب‌افتاده", now)
	cfg.RecordSent("تسک‌های عقب‌افتاده", now+60)
	if cfg.SentTotal != 2 || len(cfg.RecentTopics) != 1 {
		t.Fatalf("repeat topic must not duplicate: %+v", cfg)
	}
	cfg.MutedTopics = []string{"ورزش"}
	if !cfg.MutedTopic("ورزش") || cfg.MutedTopic("کتاب") {
		t.Errorf("MutedTopic mismatch: %+v", cfg.MutedTopics)
	}
	cfg.RecordSkipped("چیزی تازه نیست")
	if cfg.SkippedTotal != 1 || cfg.LastSkipReason != "چیزی تازه نیست" {
		t.Fatalf("skip not recorded: %+v", cfg)
	}
}

func TestStatusText(t *testing.T) {
	cfg := Defaults()
	text := StatusText(cfg, tehranEpoch(2026, time.December, 3, 8, 0))
	for _, want := range []string{"فعال", "09:00", "13:00", "17:00", "21:00", "اسلات بعدی"} {
		if !strings.Contains(text, want) {
			t.Errorf("status missing %q:\n%s", want, text)
		}
	}
	cfg.Muted = true
	if !strings.Contains(StatusText(cfg, tehranEpoch(2026, time.December, 3, 8, 0)), "بی‌صدا") {
		t.Error("muted status must say بی‌صدا")
	}
}

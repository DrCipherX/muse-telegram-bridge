package tasks

import (
	"testing"
	"time"
)

// 2026-12-01 13:35 UTC == 17:05 Tehran; Tehran day start is
// 2026-12-01 00:00 Tehran == 2026-11-30 20:30 UTC.
func TestParseDueTokenWords(t *testing.T) {
	now := time.Date(2026, 12, 1, 13, 35, 0, 0, time.UTC).Unix()
	dayStart := int64(1796070600) // 2026-11-30 20:30 UTC
	if got := endOfTehranDay(now, 0); got != dayStart+86400-1 {
		t.Fatalf("endOfTehranDay(0) = %d, want %d", got, dayStart+86400-1)
	}
	cases := []struct {
		in   string
		want int64
		kind DueToken
	}{
		{"امروز", dayStart + 86400 - 1, DueDate},
		{"فردا", dayStart + 2*86400 - 1, DueDate},
		{"پس‌فردا", dayStart + 3*86400 - 1, DueDate},
		{"پس فردا", dayStart + 3*86400 - 1, DueDate},
		{"3d", dayStart + 4*86400 - 1, DueDate},
		{"۳ روز", dayStart + 4*86400 - 1, DueDate}, // Persian digits
		{"0d", dayStart + 86400 - 1, DueDate},
	}
	for _, c := range cases {
		got, kind := ParseDueToken(c.in, now)
		if kind != c.kind || got != c.want {
			t.Errorf("ParseDueToken(%q) = (%d, %v), want (%d, %v)",
				c.in, got, kind, c.want, c.kind)
		}
	}
}

func TestParseDueTokenDate(t *testing.T) {
	now := time.Date(2026, 12, 1, 13, 35, 0, 0, time.UTC).Unix()
	// 2026-12-05 23:59 Tehran == 2026-12-05 20:29 UTC.
	want := time.Date(2026, 12, 5, 20, 29, 0, 0, time.UTC).Unix()
	got, kind := ParseDueToken("2026-12-05", now)
	if kind != DueDate || got != want {
		t.Errorf("ParseDueToken(date) = (%d, %v), want (%d, %v)", got, kind, want, DueDate)
	}
	for _, bad := range []string{
		"2026-13-01", "2026-02-30", "2026-12-32", "366d", "400 روز",
		"دیروز", "هفتهٔ بعد", "", "12/05",
	} {
		if _, kind := ParseDueToken(bad, now); kind != DueNone {
			t.Errorf("ParseDueToken(%q) = %v, want DueNone", bad, kind)
		}
	}
}

func TestParseDueTokenClear(t *testing.T) {
	now := time.Date(2026, 12, 1, 13, 35, 0, 0, time.UTC).Unix()
	for _, s := range []string{"حذف", "بدون", "clear", "none", "-"} {
		if _, kind := ParseDueToken(s, now); kind != DueClear {
			t.Errorf("ParseDueToken(%q) = %v, want DueClear", s, kind)
		}
	}
}

func TestParseRepeatToken(t *testing.T) {
	cases := map[string]string{
		"daily": "daily", "روزانه": "daily", "هرروز": "daily", "هر روز": "daily",
		"weekly": "weekly", "هفتگی": "weekly",
		"monthly": "monthly", "ماهانه": "monthly",
		"off": "clear", "خاموش": "clear", "حذف": "clear",
		"سالانه": "", "": "",
	}
	for in, want := range cases {
		if got := ParseRepeatToken(in); got != want {
			t.Errorf("ParseRepeatToken(%q) = %q, want %q", in, got, want)
		}
	}
}

// English day words: the task-detail panel buttons send
// tk:due:<id>:today|tomorrow|after — they used to parse as DueNone
// and wake a worker turn instead of setting the due date.
func TestParseDueTokenEnglishWords(t *testing.T) {
	now := time.Date(2026, 12, 1, 13, 35, 0, 0, time.UTC).Unix()
	dayStart := int64(1796070600)
	cases := []struct {
		in   string
		want int64
	}{
		{"today", dayStart + 86400 - 1},
		{"tomorrow", dayStart + 2*86400 - 1},
		{"after", dayStart + 3*86400 - 1},
	}
	for _, c := range cases {
		got, kind := ParseDueToken(c.in, now)
		if kind != DueDate || got != c.want {
			t.Errorf("ParseDueToken(%q) = (%d, %v), want (%d, %v)",
				c.in, got, kind, c.want, DueDate)
		}
	}
}

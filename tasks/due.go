// Due-token and repeat-token parsing for tasks.
//
// Design (clean Go, not a port of bot.py): two tiny pure parsers
// whose only contract is the user-facing one — the same words the
// user types after /due, /repeat or /projectnew map to the same
// dates and repeat kinds the Python bridge produces. Nothing here
// touches disk or the clock beyond the caller-supplied now.
package tasks

import (
	"regexp"
	"strconv"
	"strings"
	"time"

	"musebridge/shared"
)

// DueToken is the outcome of ParseDueToken.
type DueToken int

const (
	// DueNone means the token is not a due date at all.
	DueNone DueToken = iota
	// DueClear means "remove the due date" (حذف / بدون / clear …).
	DueClear
	// DueDate means Due holds an end-of-day Tehran epoch.
	DueDate
)

// DueWords maps Persian relative-day words to day offsets.
var DueWords = map[string]int{
	"امروز":   0,
	"فردا":    1,
	"پس‌فردا": 2,
	"پس فردا": 2,
}

var (
	dueDaysRe = regexp.MustCompile(`^(\d+)\s*(d|روز)$`)
	dueDateRe = regexp.MustCompile(`^(\d{4})-(\d{1,2})-(\d{1,2})$`)
)

// ParseDueToken parses 'امروز' / 'فردا' / 'پس‌فردا' / '3d' / '3 روز' /
// '2026-12-05' into an end-of-day Tehran epoch, 'clear' words into
// DueClear, and anything else into DueNone. now is the caller's
// clock (unix seconds); dates are computed on the Tehran wall clock.
func ParseDueToken(s string, now int64) (int64, DueToken) {
	s = strings.TrimSpace(shared.TranslateFaDigits(s))
	low := strings.ToLower(s)
	switch low {
	case "حذف", "بدون", "clear", "none", "-":
		return 0, DueClear
	// English day words: the task-detail panel buttons send
	// tk:due:<id>:today|tomorrow|after — they used to parse as
	// DueNone and wake a worker turn instead of setting the due.
	case "today":
		return endOfTehranDay(now, 0), DueDate
	case "tomorrow":
		return endOfTehranDay(now, 1), DueDate
	case "after":
		return endOfTehranDay(now, 2), DueDate
	}
	if days, ok := DueWords[s]; ok {
		return endOfTehranDay(now, days), DueDate
	}
	if m := dueDaysRe.FindStringSubmatch(low); m != nil {
		days, err := strconv.Atoi(m[1])
		if err != nil || days > 365 {
			return 0, DueNone
		}
		return endOfTehranDay(now, days), DueDate
	}
	if m := dueDateRe.FindStringSubmatch(s); m != nil {
		y, _ := strconv.Atoi(m[1])
		mo, _ := strconv.Atoi(m[2])
		d, _ := strconv.Atoi(m[3])
		if mo < 1 || mo > 12 || d < 1 || d > daysInMonth(y, mo) {
			return 0, DueNone
		}
		// 23:59 Tehran on that Gregorian date.
		end := time.Date(y, time.Month(mo), d, 23, 59, 0, 0, time.UTC).Unix() - TehranOffset
		return end, DueDate
	}
	return 0, DueNone
}

// endOfTehranDay returns the last second of the Tehran day that is
// days after the Tehran day containing now.
func endOfTehranDay(now int64, days int) int64 {
	shifted := now + TehranOffset
	start := shifted - shifted%86400 - TehranOffset
	return start + int64(days+1)*86400 - 1
}

// ParseRepeatToken maps 'daily' / 'روزانه' / … to a repeat kind,
// 'off' / 'خاموش' / … to "clear", and anything else to "".
func ParseRepeatToken(s string) string {
	low := strings.TrimSpace(strings.ToLower(s))
	switch low {
	case "daily", "روزانه", "هرروز", "هر روز":
		return RepeatDaily
	case "weekly", "هفتگی", "هرهفته", "هر هفته":
		return RepeatWeekly
	case "monthly", "ماهانه", "هرماه", "هر ماه":
		return RepeatMonthly
	case "off", "خاموش", "حذف", "بدون", "clear", "none", "-":
		return "clear"
	default:
		return ""
	}
}

// RepeatLabel is the Persian name of a repeat kind.
func RepeatLabel(repeat string) string {
	switch repeat {
	case RepeatDaily:
		return "روزانه"
	case RepeatWeekly:
		return "هفتگی"
	case RepeatMonthly:
		return "ماهانه"
	default:
		return ""
	}
}

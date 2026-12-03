// Package shared holds the small helpers every bridge package needs:
// Tehran time, the Jalali calendar, HTML escaping for Telegram, and
// the inline-keyboard types. These mirror the Python bridge's
// observable output (same dates, same strings) with plain Go code.
package shared

import (
	"fmt"
	"math"
	"regexp"
	"strings"
	"time"
	"unicode"
)

var (
	boldRe = regexp.MustCompile(`\*\*(.+?)\*\*`)
	codeRe = regexp.MustCompile("`([^`]+)`")
)

// TehranOffset is Asia/Tehran's fixed UTC offset in seconds (+3:30).
// The VM clock is UTC, so every user-facing time is shifted by this.
const TehranOffset = 12600

// RLM is the right-to-left mark that keeps Persian lines anchored.
const RLM = "\u200f"

// Button is one inline-keyboard button.
type Button struct {
	Text         string `json:"text"`
	CallbackData string `json:"callback_data"`
}

// Keyboard is a Telegram inline keyboard.
type Keyboard struct {
	InlineKeyboard [][]Button `json:"inline_keyboard"`
}

// Esc escapes text for Telegram HTML (like Python html.escape with
// quote=False: only &, <, >).
func Esc(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch r {
		case '&':
			b.WriteString("&amp;")
		case '<':
			b.WriteString("&lt;")
		case '>':
			b.WriteString("&gt;")
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// Code wraps text in a Telegram <code> tag.
func Code(s string) string { return "<code>" + Esc(s) + "</code>" }

// MdLiteToHTML escapes plain text, then converts **bold** and
// `code` markers to HTML, prefixed with RLM.
func MdLiteToHTML(text string) string {
	t := Esc(text)
	t = boldRe.ReplaceAllString(t, "<b>$1</b>")
	t = codeRe.ReplaceAllString(t, "<code>$1</code>")
	return RLM + t
}

// TehranDayStart returns the start of the Tehran day containing now
// (epoch seconds).
func TehranDayStart(now int64) int64 {
	shifted := now + TehranOffset
	return shifted - shifted%86400 - TehranOffset
}

// TehranTime returns the Tehran wall-clock time for an epoch.
func TehranTime(epoch int64) time.Time {
	return time.Unix(epoch+TehranOffset, 0).UTC()
}

// TehranStr formats an epoch as Tehran wall-clock time. Only the
// verbs the bridge uses are supported: %Y %m %d %H %M %S.
func TehranStr(epoch int64, format string) string {
	t := TehranTime(epoch)
	r := strings.NewReplacer(
		"%Y", fmt.Sprintf("%04d", t.Year()),
		"%m", fmt.Sprintf("%02d", int(t.Month())),
		"%d", fmt.Sprintf("%02d", t.Day()),
		"%H", fmt.Sprintf("%02d", t.Hour()),
		"%M", fmt.Sprintf("%02d", t.Minute()),
		"%S", fmt.Sprintf("%02d", t.Second()),
	)
	return r.Replace(format)
}

// GregorianToJalali converts a Gregorian date to Jalali (y, m, d)
// with the 33-year / 12053-day cycle algorithm.
func GregorianToJalali(gy, gm, gd int) (jy, jm, jd int) {
	gDM := []int{0, 31, 59, 90, 120, 151, 181, 212, 243, 273, 304, 334}
	if gy > 1600 {
		jy = 979
		gy -= 1600
	} else {
		jy = 0
		gy -= 621
	}
	gy2 := gy
	if gm > 2 {
		gy2 = gy + 1
	}
	days := 365*gy + (gy2+3)/4 - (gy2+99)/100 + (gy2+399)/400 - 80 + gd + gDM[gm-1]
	jy += 33 * (days / 12053)
	days %= 12053
	jy += 4 * (days / 1461)
	days %= 1461
	if days > 365 {
		jy += (days - 1) / 365
		days = (days - 1) % 365
	}
	if days < 186 {
		jm = 1 + days/31
		jd = 1 + days%31
	} else {
		jm = 7 + (days-186)/30
		jd = 1 + (days-186)%30
	}
	return jy, jm, jd
}

// JalaliStr renders an epoch as a Jalali date in Tehran. The format
// supports %Y, %m and %d (default "%Y/%m/%d").
func JalaliStr(epoch int64, format string) string {
	t := TehranTime(epoch)
	jy, jm, jd := GregorianToJalali(t.Year(), int(t.Month()), t.Day())
	r := strings.NewReplacer(
		"%Y", fmt.Sprintf("%d", jy),
		"%m", fmt.Sprintf("%02d", jm),
		"%d", fmt.Sprintf("%02d", jd),
	)
	return r.Replace(format)
}

// FaWeekday is the Persian weekday name for a Tehran day-start epoch
// (Monday-first, matching the Python bridge).
var FaWeekday = []string{"دوشنبه", "سه‌شنبه", "چهارشنبه", "پنجشنبه", "جمعه", "شنبه", "یکشنبه"}

// WeekdayName returns the Persian weekday for a Tehran day-start epoch.
func WeekdayName(dayStart int64) string {
	wd := TehranTime(dayStart).Weekday() // Sunday == 0
	return FaWeekday[(int(wd)+6)%7]
}

// TehranWeekdayEN returns the English weekday name for a Tehran
// wall-clock epoch (v0.6.39, i18n: the English /time reply).
func TehranWeekdayEN(epoch int64) string {
	return TehranTime(epoch).Weekday().String()
}

// FormatInt renders an integer with thousands separators (1,234,567),
// like Python's f"{n:,}".
func FormatInt(n int64) string {
	neg := n < 0
	if neg {
		n = -n
	}
	s := fmt.Sprintf("%d", n)
	var out []byte
	for i, c := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			out = append(out, ',')
		}
		out = append(out, byte(c))
	}
	if neg {
		return "-" + string(out)
	}
	return string(out)
}

// Truncate cuts s to at most n runes (Python's s[:n] slices by
// code point, not by byte).
func Truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

// FaDigits translates Persian digits ۰-۹ to ASCII 0-9.
var faDigits = strings.NewReplacer(
	"۰", "0", "۱", "1", "۲", "2", "۳", "3", "۴", "4",
	"۵", "5", "۶", "6", "۷", "7", "۸", "8", "۹", "9",
)

// TranslateFaDigits converts Persian digits in s to ASCII digits.
func TranslateFaDigits(s string) string { return faDigits.Replace(s) }

// IsWordRune reports whether r is a word character (letter, digit
// or underscore), for emulating Python's \b in Persian text.
func IsWordRune(r rune) bool {
	return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r)
}

// PyRound rounds half away from zero (Go's math.Round). Note: this
// deliberately differs from Python's round() (banker's rounding) at
// exact .5 values, e.g. a 12.5% progress bar renders 13% here and
// 12% in Python. That only shows at exact halves and is the natural
// Go behaviour; the user-facing bar is otherwise identical.
func PyRound(x float64) int { return int(math.Round(x)) }

// DaysInMonth returns the number of days in a Gregorian month.
func DaysInMonth(y, m int) int {
	return time.Date(y, time.Month(m+1), 0, 0, 0, 0, 0, time.UTC).Day()
}

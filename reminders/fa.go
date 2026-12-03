package reminders

import (
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Persian natural-language reminder times.
//
// Understands '۱۰ دقیقه دیگه ...', 'نیم ساعت دیگه ...',
// 'یک ساعت و نیم دیگه ...', '۲ ساعت دیگه ...', '۳ روز دیگه ...',
// 'ساعت ۲۰:۳۰ ...', 'ساعت ۹ صبح/شب ...', 'فردا ساعت ۹ صبح ...',
// 'پس‌فردا ساعت ۱۸ ...', 'امشب ساعت ۹ ...' and a bare day word
// ('فردا ...' defaults to 09:00, 'امشب ...' to 21:00).
//
// The patterns are written for Go's RE2 engine: keywords must be
// followed by whitespace (or end of input) before the rest text, so
// 'فردایی ...' or '۱۰ دقیقه دیگه‌ای ...' do not parse — the same
// outcome as the Python parser's word boundaries, without emulating
// them. Two glued forms the Python regexes accept are normalised
// up front instead (v0.6.12): a time glued to its meridiem
// ('ساعت 9صبح ...' — the meridiem separator is `\s*` now) and a
// rest glued to 'دیگه' with a zero-width non-joiner
// ('دیگه‌تماس' → 'دیگه تماس', like Python's `\b` after دیگه).

// translateDigits converts Persian (۰-۹) and Arabic-Indic (٠-٩)
// digits to ASCII. The Python bridge translates Persian digits up
// front and its int() accepts the Arabic-Indic ones, so both are
// handled here for the same observable behaviour.
var digitReplacer = strings.NewReplacer(
	"۰", "0", "۱", "1", "۲", "2", "۳", "3", "۴", "4",
	"۵", "5", "۶", "6", "۷", "7", "۸", "8", "۹", "9",
	"٠", "0", "١", "1", "٢", "2", "٣", "3", "٤", "4",
	"٥", "5", "٦", "6", "٧", "7", "٨", "8", "٩", "9",
)

func translateDigits(s string) string { return digitReplacer.Replace(s) }

// remindClockRe is the HH:MM shape used by ParseRemindDelay.
var remindClockRe = regexp.MustCompile(`^(\d{1,2}):(\d{2})$`)

var faNumWords = map[string]float64{
	"یک": 1, "دو": 2, "سه": 3, "چهار": 4, "پنج": 5,
	"شش": 6, "هفت": 7, "هشت": 8, "نه": 9, "ده": 10,
	"نیم": 0.5, "ربع": 0.25,
}

var faUnits = map[string]int64{"دقیقه": 60, "ساعت": 3600, "روز": 86400}

var faDayOff = map[string]int{"امروز": 0, "فردا": 1, "پس‌فردا": 2, "امشب": 0}

var (
	// 1. relative: '<amount> <unit> [و نیم/ربع] دیگه|دیگر|بعد <text>'
	faRelativeRe = regexp.MustCompile(`^(نیم|ربع|یک|دو|سه|چهار|پنج|شش|هفت|هشت|نه|ده|\d+)\s+(دقیقه|ساعت|روز)(?:\s+و\s+(نیم|ربع))?\s+(?:دیگه|دیگر|بعد)(?:\s+(.*))?$`)
	// 2. absolute with a day word: 'فردا ساعت ۹ صبح <text>'
	// (the meridiem may be glued: 'ساعت 9صبح').
	faDayTimeRe = regexp.MustCompile(`^(امروز|فردا|پس‌فردا|امشب)\s+ساعت\s+(\d{1,2})(?::(\d{2}))?(?:\s*(صبح|ظهر|عصر|شب))?(?:\s+(.*))?$`)
	// 3. absolute bare: 'ساعت ۹ شب <text>' / 'ساعت ۲۰:۳۰ <text>'
	faBareTimeRe = regexp.MustCompile(`^ساعت\s+(\d{1,2})(?::(\d{2}))?(?:\s*(صبح|ظهر|عصر|شب))?(?:\s+(.*))?$`)
	// 4. bare day word: 'فردا <text>' -> tomorrow 09:00, 'امشب <text>' -> 21:00.
	faBareDayRe = regexp.MustCompile(`^(فردا|پس‌فردا|امشب)(?:\s+(.*))?$`)
)

// faHour applies a Persian meridiem word to an hour: '۹ صبح' -> 9,
// '۹ شب' / '۳ عصر' -> 21 / 15, '۱۲ شب' -> 0, '۱۲ ظهر' -> 12.
func faHour(hh int, meridiem string) int {
	switch meridiem {
	case "صبح":
		if hh == 12 {
			return 0
		}
		return hh
	case "ظهر", "عصر", "شب":
		if hh == 12 {
			if meridiem == "شب" {
				return 0
			}
			return 12
		}
		if hh < 12 {
			return hh + 12
		}
		return hh
	default:
		return hh
	}
}

// faAbsoluteTarget is the epoch for dayOff days from today at
// hh:mm Tehran, rolling to the next day when that time already
// passed — so 'امروز ساعت ۹' at 10:00 means tomorrow 09:00.
func faAbsoluteTarget(dayOff, hh, mm int, meridiem string, now int64) int64 {
	t := time.Unix(now, 0).In(tehranLoc)
	target := time.Date(t.Year(), t.Month(), t.Day()+dayOff,
		faHour(hh, meridiem), mm, 0, 0, tehranLoc).Unix()
	if target <= now {
		target += 86400
	}
	return target
}

// sentenceReminderVerbs are the imperative reminder verbs that
// turn a plain sentence into a reminder request (v0.6.20): the
// bare noun "یادآوری" alone does NOT count — "این یادآوری خوبی
// بود" is a comment, not a request — only "یادآوری کن / یادم
// بنداز / یادم بیار" (and their polite "به من/بهم" forms) do.
var sentenceReminderVerbs = []string{
	"به من یادآوری کن",
	"بهم یادآوری کن",
	"به‌م یادآوری کن",
	"یادآوری کن",
	"یادآوری بکن",
	"یادم بنداز",
	"یادم بیار",
}

// ParseSentenceReminder parses a plain sentence that asks for a
// reminder ("فردا ساعت ۹ بهم یادآوری کن که زنگ بزنم",
// "یادم بنداز ۱۰ دقیقه دیگه آب رو خاموش کنم"): the imperative
// verb is stripped, a leftover leading "که" is trimmed, and the
// rest must start with a time phrase ParseFaRemindTime
// understands. It returns (seconds from now, reminder text).
// ok=false when there is no imperative verb, no parseable time,
// or no reminder text left — the caller then lets the worker
// handle the sentence as free text instead of guessing.
func ParseSentenceReminder(body string, now int64) (int64, string, bool) {
	s := strings.TrimSpace(translateDigits(body))
	s = strings.ReplaceAll(s, "پس فردا", "پس‌فردا")
	found := false
	for _, v := range sentenceReminderVerbs {
		if strings.Contains(s, v) {
			s = strings.Replace(s, v, " ", 1)
			found = true
			break
		}
	}
	if !found {
		return 0, "", false
	}
	s = strings.TrimSpace(s)
	for _, p := range []string{"لطفاً", "لطفا"} {
		s = strings.TrimSpace(strings.TrimPrefix(s, p))
		s = strings.TrimSpace(strings.TrimSuffix(s, p))
	}
	// The verb often leaves a dangling "که" before the rest
	// ("۱۰ دقیقه دیگه یادم بنداز که ..."): drop a leading one
	// so the reminder text starts clean.
	s = strings.TrimSpace(strings.TrimPrefix(s, "که "))
	s = strings.TrimSpace(strings.TrimPrefix(s, "که‌"))
	if s == "" {
		return 0, "", false
	}
	secs, rest, ok := ParseFaRemindTime(s, now)
	if !ok {
		return 0, "", false
	}
	// The time phrase often leaves a dangling "که" at the
	// start of the rest ("فردا ساعت ۹ ... که زنگ بزنم"):
	// the reminder text starts clean without it.
	rest = strings.TrimSpace(strings.TrimPrefix(rest, "که "))
	rest = strings.TrimSpace(strings.TrimPrefix(rest, "که‌"))
	if rest == "" {
		return 0, "", false
	}
	return secs, rest, true
}

// (seconds from now, rest text). It returns ok=false when the text
// starts with no time phrase or the rest is empty — the caller then
// shows the usage hint. The old 30m/08:30 parser runs first; this is
// only its fallback, so existing formats behave exactly as before.
func ParseFaRemindTime(body string, now int64) (int64, string, bool) {
	s := strings.TrimSpace(translateDigits(body))
	s = strings.ReplaceAll(s, "پس فردا", "پس‌فردا")
	// A rest glued to دیگه/دیگر/بعد with a ZWNJ ('دیگه‌تماس'):
	// Python's `\b` matches between ه and the ZWNJ, so the rest
	// follows the keyword; give RE2 the space it needs.
	for _, kw := range []string{"دیگه", "دیگر", "بعد"} {
		s = strings.ReplaceAll(s, kw+"‌", kw+" ")
	}
	if s == "" {
		return 0, "", false
	}
	// 1. relative: '<amount> <unit> [و نیم/ربع] دیگه|دیگر|بعد <text>'
	if m := faRelativeRe.FindStringSubmatch(s); m != nil {
		amount, ok := faNumWords[m[1]]
		if !ok {
			n, err := strconv.Atoi(m[1])
			if err != nil {
				return 0, "", false
			}
			amount = float64(n)
		}
		unit := faUnits[m[2]]
		rest := strings.TrimSpace(m[4])
		if rest == "" {
			return 0, "", false
		}
		secs := amount * float64(unit)
		if m[3] != "" {
			secs += faNumWords[m[3]] * float64(unit)
		}
		if secs <= 0 || secs > MaxDelaySecs {
			return 0, "", false
		}
		return int64(secs), rest, true
	}
	// 2. absolute with a day word: 'فردا ساعت ۹ صبح <text>'
	if m := faDayTimeRe.FindStringSubmatch(s); m != nil {
		hh, _ := strconv.Atoi(m[2])
		mm := 0
		if m[3] != "" {
			mm, _ = strconv.Atoi(m[3])
		}
		rest := strings.TrimSpace(m[5])
		if hh > 23 || mm > 59 || rest == "" {
			return 0, "", false
		}
		if m[1] == "امشب" && m[4] == "" && hh < 12 {
			hh += 12 // 'امشب ساعت ۹' means tonight 21:00, not 09:00
		}
		target := faAbsoluteTarget(faDayOff[m[1]], hh, mm, m[4], now)
		return target - now, rest, true
	}
	// 3. absolute bare: 'ساعت ۹ شب <text>' / 'ساعت ۲۰:۳۰ <text>'
	if m := faBareTimeRe.FindStringSubmatch(s); m != nil {
		hh, _ := strconv.Atoi(m[1])
		mm := 0
		if m[2] != "" {
			mm, _ = strconv.Atoi(m[2])
		}
		rest := strings.TrimSpace(m[4])
		if hh > 23 || mm > 59 || rest == "" {
			return 0, "", false
		}
		return faAbsoluteTarget(0, hh, mm, m[3], now) - now, rest, true
	}
	// 4. bare day word: 'فردا <text>' -> tomorrow 09:00,
	// 'امشب <text>' -> tonight 21:00.
	if m := faBareDayRe.FindStringSubmatch(s); m != nil {
		rest := strings.TrimSpace(m[2])
		if rest == "" {
			return 0, "", false
		}
		hh := 9
		if m[1] == "امشب" {
			hh = 21
		}
		return faAbsoluteTarget(faDayOff[m[1]], hh, 0, "", now) - now, rest, true
	}
	return 0, "", false
}

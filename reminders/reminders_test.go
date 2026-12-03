package reminders

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// nowFixture is Tue 2026-12-01 10:00 Tehran (06:30 UTC).
const nowFixture = 1796106600

var tehran = time.FixedZone("Asia/Tehran", TehranOffset)

// tehranEpoch is the Unix time of a Tehran wall-clock time, computed
// independently of the package code (time.Date, not the package's
// own absolute-target math).
func tehranEpoch(y, mo, d, h, mi int) int64 {
	return time.Date(y, time.Month(mo), d, h, mi, 0, 0, tehran).Unix()
}

func TestFaHour(t *testing.T) {
	cases := []struct {
		hh, want int
		mer      string
	}{
		{9, 9, ""}, {9, 9, "صبح"}, {12, 0, "صبح"},
		{12, 12, "ظهر"}, {3, 15, "ظهر"}, {3, 15, "عصر"},
		{12, 12, "عصر"}, {9, 21, "شب"}, {3, 15, "شب"},
		{12, 0, "شب"}, {21, 21, "شب"}, {18, 18, "عصر"},
	}
	for _, c := range cases {
		if got := faHour(c.hh, c.mer); got != c.want {
			t.Errorf("faHour(%d, %q) = %d, want %d", c.hh, c.mer, got, c.want)
		}
	}
}

func TestParseFaRemindTime(t *testing.T) {
	now := int64(nowFixture)
	cases := []struct {
		body     string
		wantSecs int64
		wantText string
		wantOK   bool
	}{
		// Relative forms — the phrases from the Python docstring/tests.
		{"۱۰ دقیقه دیگه آب خوردن", 600, "آب خوردن", true},
		{"نیم ساعت دیگه استراحت", 1800, "استراحت", true},
		{"ربع ساعت دیگه چای", 900, "چای", true},
		{"یک ساعت و نیم دیگه تماس", 5400, "تماس", true},
		{"۲ ساعت دیگه جلسه", 7200, "جلسه", true},
		{"۳ روز دیگه سفر", 259200, "سفر", true},
		{"دو روز و نیم دیگه مرخصی", 216000, "مرخصی", true},
		{"نیم دقیقه دیگه نفس عمیق", 30, "نفس عمیق", true},
		{"۱ ساعت دیگر جلسه", 3600, "جلسه", true},
		{"۱۰ دقیقه بعد آب", 600, "آب", true},
		{"۲۵ ساعت دیگه x", 90000, "x", true},
		// Absolute with a day word.
		{"فردا ساعت ۹ صبح تماس با علی", tehranEpoch(2026, 12, 2, 9, 0) - now, "تماس با علی", true},
		{"امشب ساعت ۹ شام", tehranEpoch(2026, 12, 1, 21, 0) - now, "شام", true},
		{"امشب ساعت ۲۱ شام", tehranEpoch(2026, 12, 1, 21, 0) - now, "شام", true},
		{"پس‌فردا ساعت ۱۸ جلسه", tehranEpoch(2026, 12, 3, 18, 0) - now, "جلسه", true},
		{"پس فردا ساعت ۱۸ جلسه", tehranEpoch(2026, 12, 3, 18, 0) - now, "جلسه", true},
		{"امروز ساعت ۹ صبح تماس", tehranEpoch(2026, 12, 2, 9, 0) - now, "تماس", true}, // 09:00 passed -> tomorrow
		{"ساعت ۹ صبح تماس", tehranEpoch(2026, 12, 2, 9, 0) - now, "تماس", true},       // same roll
		// Absolute bare.
		{"ساعت ۲۰:۳۰ شام", tehranEpoch(2026, 12, 1, 20, 30) - now, "شام", true},
		{"ساعت ۹ شب فیلم", tehranEpoch(2026, 12, 1, 21, 0) - now, "فیلم", true},
		{"ساعت ۱۲ شب خواب", tehranEpoch(2026, 12, 2, 0, 0) - now, "خواب", true},
		{"ساعت ۱۲ ظهر ناهار", tehranEpoch(2026, 12, 1, 12, 0) - now, "ناهار", true},
		{"ساعت 9 صبحانه خوردن", tehranEpoch(2026, 12, 2, 9, 0) - now, "صبحانه خوردن", true}, // meridiem backtracks: no meridiem
		// Bare day word.
		{"فردا جلسه", tehranEpoch(2026, 12, 2, 9, 0) - now, "جلسه", true},
		{"امشب شام", tehranEpoch(2026, 12, 1, 21, 0) - now, "شام", true},
		{"پس‌فردا سفر", tehranEpoch(2026, 12, 3, 9, 0) - now, "سفر", true},
		// Glued forms (v0.6.12 — Python parity): meridiem glued to
		// the hour, and a rest glued to دیگه with a ZWNJ.
		{"ساعت 9صبح تماس", tehranEpoch(2026, 12, 2, 9, 0) - now, "تماس", true},
		{"فردا ساعت 9صبح تماس", tehranEpoch(2026, 12, 2, 9, 0) - now, "تماس", true},
		{"۱۰ دقیقه دیگه‌تماس", 600, "تماس", true},
		{"۱۰ دقیقه دیگه‌ای تماس", 600, "ای تماس", true},
		// Rejections.
		{"", 0, "", false},
		{"   ", 0, "", false},
		{"سلام", 0, "", false},
		{"۱۰ دقیقه دیگه", 0, "", false},   // no rest text
		{"فردا ساعت ۹ صبح", 0, "", false}, // no rest text
		{"فردا", 0, "", false},
		{"فردا ساعت ۲۵ جلسه", 0, "", false}, // hh > 23
		{"ساعت ۲۵:۰۰ x", 0, "", false},
		{"۴۰۰ روز دیگه سفر", 0, "", false}, // > 366 days
		{"فردایی شدن", 0, "", false},       // day word glued to rest
	}
	for _, c := range cases {
		secs, text, ok := ParseFaRemindTime(c.body, now)
		if ok != c.wantOK {
			t.Errorf("ParseFaRemindTime(%q) ok=%v, want %v", c.body, ok, c.wantOK)
			continue
		}
		if !c.wantOK {
			continue
		}
		if secs != c.wantSecs {
			t.Errorf("ParseFaRemindTime(%q) secs=%d, want %d", c.body, secs, c.wantSecs)
		}
		if text != c.wantText {
			t.Errorf("ParseFaRemindTime(%q) text=%q, want %q", c.body, text, c.wantText)
		}
	}
}

func TestParseSentenceReminder(t *testing.T) {
	now := int64(nowFixture)
	cases := []struct {
		body     string
		wantSecs int64
		wantText string
		wantOK   bool
	}{
		// Verb after the time phrase, with a dangling "که".
		{"فردا ساعت ۹ بهم یادآوری کن که زنگ بزنم", tehranEpoch(2026, 12, 2, 9, 0) - now, "زنگ بزنم", true},
		{"۱۰ دقیقه دیگه یادم بنداز که آب رو خاموش کنم", 600, "آب رو خاموش کنم", true},
		{"ساعت ۹ شب یادم بیار فیلم ببینم", tehranEpoch(2026, 12, 1, 21, 0) - now, "فیلم ببینم", true},
		// Verb first, then the time phrase.
		{"یادم بنداز ۱۰ دقیقه دیگه تماس بگیرم", 600, "تماس بگیرم", true},
		{"یادآوری کن فردا ساعت ۹ صبح جلسه", tehranEpoch(2026, 12, 2, 9, 0) - now, "جلسه", true},
		{"به من یادآوری کن فردا تماس بگیرم", tehranEpoch(2026, 12, 2, 9, 0) - now, "تماس بگیرم", true},
		{"لطفاً یادم بنداز فردا تماس بگیرم", tehranEpoch(2026, 12, 2, 9, 0) - now, "تماس بگیرم", true},
		// Rejections: no imperative verb, no time, no rest.
		{"این یادآوری خوبی بود", 0, "", false},
		{"یادآوری دیروز رو دیدم", 0, "", false},
		{"یادم بنداز تماس بگیرم", 0, "", false}, // verb but no time
		{"یادآوری کن فردا", 0, "", false},       // verb + time but no rest
		{"فردا ساعت ۹ جلسه", 0, "", false},      // time but no verb
		{"سلام یادآوری کن", 0, "", false},
	}
	for _, c := range cases {
		secs, text, ok := ParseSentenceReminder(c.body, now)
		if ok != c.wantOK {
			t.Errorf("ParseSentenceReminder(%q) ok=%v, want %v", c.body, ok, c.wantOK)
			continue
		}
		if !c.wantOK {
			continue
		}
		if secs != c.wantSecs {
			t.Errorf("ParseSentenceReminder(%q) secs=%d, want %d", c.body, secs, c.wantSecs)
		}
		if text != c.wantText {
			t.Errorf("ParseSentenceReminder(%q) text=%q, want %q", c.body, text, c.wantText)
		}
	}
}

func TestParseRemindDelay(t *testing.T) {
	now := int64(nowFixture)
	cases := []struct {
		in       string
		wantSecs int64
		wantOK   bool
	}{
		{"30m", 1800, true},
		{"2h", 7200, true},
		{"1d", 86400, true},
		{"45", 2700, true}, // bare number = minutes
		{"۹۰m", 5400, true},
		{"0m", 0, false},
		{"08:30", tehranEpoch(2026, 12, 2, 8, 30) - now, true}, // passed today -> tomorrow
		{"20:30", tehranEpoch(2026, 12, 1, 20, 30) - now, true},
		{"25:00", 0, false},
		{"08:60", 0, false},
		{"abc", 0, false},
		{"", 0, false},
	}
	for _, c := range cases {
		secs, ok := ParseRemindDelay(c.in, now)
		if ok != c.wantOK || (ok && secs != c.wantSecs) {
			t.Errorf("ParseRemindDelay(%q) = (%d, %v), want (%d, %v)", c.in, secs, ok, c.wantSecs, c.wantOK)
		}
	}
}

func TestParseDuration(t *testing.T) {
	cases := []struct {
		in       string
		wantSecs int64
		wantOK   bool
	}{
		{"30m", 1800, true}, {"2h", 7200, true}, {"1d", 86400, true},
		{"45", 2700, true}, {"0m", 0, false}, {"-5m", 0, false},
		{"400d", 0, false}, {"366d", 366 * 86400, true},
		{"  10M ", 600, true}, {"٣٠m", 1800, true}, // Arabic-Indic digits
	}
	for _, c := range cases {
		secs, ok := ParseDuration(c.in)
		if ok != c.wantOK || (ok && secs != c.wantSecs) {
			t.Errorf("ParseDuration(%q) = (%d, %v), want (%d, %v)", c.in, secs, ok, c.wantSecs, c.wantOK)
		}
	}
}

func TestParseRepeatPrefix(t *testing.T) {
	cases := []struct {
		body      string
		wantEvery int64
		wantRest  string
	}{
		{"daily 08:30 x", 86400, "08:30 x"},
		{"DAILY 08:30 x", 86400, "08:30 x"},
		{"هرروز 30m x", 86400, "30m x"},
		{"روزانه 30m x", 86400, "30m x"},
		{"weekly 08:30 x", 7 * 86400, "08:30 x"},
		{"هفتگی x", 7 * 86400, "x"},
		{"هرهفته x", 7 * 86400, "x"},
		{"foo bar", 0, "foo bar"},
		{"daily", 86400, ""},
		{"", 0, ""},
	}
	for _, c := range cases {
		every, rest := ParseRepeatPrefix(c.body)
		if every != c.wantEvery || rest != c.wantRest {
			t.Errorf("ParseRepeatPrefix(%q) = (%d, %q), want (%d, %q)", c.body, every, rest, c.wantEvery, c.wantRest)
		}
	}
}

func TestRepeatLabel(t *testing.T) {
	if got := RepeatLabel(0); got != "" {
		t.Errorf("RepeatLabel(0) = %q", got)
	}
	if got := RepeatLabel(86400); got != "روزانه" {
		t.Errorf("RepeatLabel(86400) = %q", got)
	}
	if got := RepeatLabel(7 * 86400); got != "هفتگی" {
		t.Errorf("RepeatLabel(604800) = %q", got)
	}
	if got := RepeatLabel(3 * 86400); got != "هر 3 روز" {
		t.Errorf("RepeatLabel(3d) = %q", got)
	}
	if got := RepeatLabel(3600); got != "هر 0 روز" {
		t.Errorf("RepeatLabel(3600) = %q (sub-day quirk)", got)
	}
}

func TestTehranDayStart(t *testing.T) {
	if got := TehranDayStart(nowFixture); got != tehranEpoch(2026, 12, 1, 0, 0) {
		t.Errorf("TehranDayStart = %d, want %d", got, tehranEpoch(2026, 12, 1, 0, 0))
	}
}

func newTestStore(t *testing.T) *Store {
	t.Helper()
	return &Store{Path: filepath.Join(t.TempDir(), "reminders.json")}
}

func TestStoreAddLoadRoundTrip(t *testing.T) {
	s := newTestStore(t)
	id1, err := s.Add("one", nowFixture+60, 0, "")
	if err != nil || id1 != 1 {
		t.Fatalf("Add = (%d, %v), want (1, nil)", id1, err)
	}
	id2, err := s.Add("daily", nowFixture+120, 86400, "")
	if err != nil || id2 != 2 {
		t.Fatalf("Add = (%d, %v), want (2, nil)", id2, err)
	}
	items, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 || items[0].Text != "one" || items[1].Every != 86400 {
		t.Fatalf("Load = %+v", items)
	}
	// Ids come from max(existing id)+1, as in the Python add_reminder:
	// deleting #2 means the next add reuses id 2 — but next_id in
	// the file never goes backwards (it stays 3).
	if ok, err := s.Delete(2); err != nil || !ok {
		t.Fatalf("Delete(2) = (%v, %v)", ok, err)
	}
	id3, err := s.Add("three", nowFixture+180, 0, "")
	if err != nil || id3 != 2 {
		t.Fatalf("Add after delete = (%d, %v), want (2, nil)", id3, err)
	}
	raw, err := os.ReadFile(s.Path)
	if err != nil {
		t.Fatal(err)
	}
	var f remindersFile
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	if f.NextID != 3 {
		t.Errorf("file next_id = %d, want 3 (never goes backwards)", f.NextID)
	}
	// Missing file loads as empty; corrupt file loads as empty.
	empty := &Store{Path: filepath.Join(t.TempDir(), "nope.json")}
	if items, err := empty.Load(); err != nil || len(items) != 0 {
		t.Errorf("missing file Load = (%v, %v)", items, err)
	}
}

func TestDue(t *testing.T) {
	items := []Reminder{
		{ID: 1, At: nowFixture - 10},
		{ID: 2, At: nowFixture},
		{ID: 3, At: nowFixture + 10},
	}
	due := Due(items, nowFixture)
	if len(due) != 2 || due[0].ID != 1 || due[1].ID != 2 {
		t.Errorf("Due = %v, want ids 1,2", due)
	}
}

func TestRollRecurring(t *testing.T) {
	// Stale by ~28h with every=60s: arithmetic jump, ends just past now.
	r := Reminder{At: nowFixture - 100000, Every: 60}
	RollRecurring(&r, nowFixture)
	if r.At <= nowFixture || r.At > nowFixture+60 {
		t.Errorf("rolled at=%d, want in (now, now+60]", r.At)
	}
	// A month stale with every=1s: one arithmetic step, no loop.
	r = Reminder{At: nowFixture - 30*86400, Every: 1}
	RollRecurring(&r, nowFixture)
	if r.At != nowFixture+1 {
		t.Errorf("rolled at=%d, want now+1", r.At)
	}
	// Non-recurring parks 1s ahead.
	r = Reminder{At: nowFixture - 5}
	RollRecurring(&r, nowFixture)
	if r.At != nowFixture+1 || r.LastTry != 0 || r.Fails != 0 {
		t.Errorf("rolled one-off = %+v", r)
	}
	// Fail bookkeeping is cleared.
	r = Reminder{At: nowFixture - 5, Every: 3600, LastTry: nowFixture - 10, Fails: 2}
	RollRecurring(&r, nowFixture)
	if r.LastTry != 0 || r.Fails != 0 {
		t.Errorf("roll did not clear bookkeeping: %+v", r)
	}
}

func TestFireDueSuccessAndRecurring(t *testing.T) {
	s := newTestStore(t)
	if _, err := s.Add("one-off", nowFixture-10, 0, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Add("daily", nowFixture-10, 86400, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Add("future", nowFixture+3600, 0, ""); err != nil {
		t.Fatal(err)
	}
	var sent []int
	out, err := s.FireDue(nowFixture, func(r Reminder) error {
		sent = append(sent, r.ID)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !out.Changed || len(out.Fired) != 2 || len(sent) != 2 {
		t.Errorf("outcome = %+v sent=%v", out, sent)
	}
	items, _ := s.Load()
	if len(items) != 2 {
		t.Fatalf("after fire: %d items, want 2 (recurring + future)", len(items))
	}
	for _, r := range items {
		if r.Text == "daily" && (r.At <= nowFixture || r.At > nowFixture+86400) {
			t.Errorf("recurring rolled to %d", r.At)
		}
		if r.Text == "one-off" {
			t.Errorf("one-off was not dropped")
		}
	}
	// Nothing due anymore: no rewrite, no sends.
	out, err = s.FireDue(nowFixture, func(r Reminder) error {
		t.Error("sender called with nothing due")
		return nil
	})
	if err != nil || out.Changed {
		t.Errorf("second fire = (%+v, %v), want no change", out, err)
	}
}

func TestFireDueFailures(t *testing.T) {
	s := newTestStore(t)
	if _, err := s.Add("flaky", nowFixture-10, 0, ""); err != nil {
		t.Fatal(err)
	}
	boom := errors.New("send failed")
	calls := 0
	send := func(r Reminder) error { calls++; return boom }

	// Fail 1: kept with fails=1, last_try=now.
	out, err := s.FireDue(nowFixture, send)
	if err != nil || !out.Changed || len(out.Dropped) != 0 {
		t.Fatalf("fail 1: out=%+v err=%v", out, err)
	}
	items, _ := s.Load()
	if len(items) != 1 || items[0].Fails != 1 || items[0].LastTry != nowFixture {
		t.Fatalf("after fail 1: %+v", items)
	}
	// Retry inside the 60s window: sender must not be called.
	calls = 0
	if _, err := s.FireDue(nowFixture+30, send); err != nil {
		t.Fatal(err)
	}
	if calls != 0 {
		t.Errorf("retried inside 60s window (%d calls)", calls)
	}
	// Fail 2, then fail 3 -> dropped with an alert.
	if _, err := s.FireDue(nowFixture+61, send); err != nil {
		t.Fatal(err)
	}
	out, err = s.FireDue(nowFixture+122, send)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Dropped) != 1 || len(out.Alerts) != 1 {
		t.Fatalf("fail 3: out=%+v", out)
	}
	if !strings.Contains(out.Alerts[0], "#1") || !strings.Contains(out.Alerts[0], "۳ تلاش") {
		t.Errorf("alert = %q", out.Alerts[0])
	}
	items, _ = s.Load()
	if len(items) != 0 {
		t.Errorf("dropped reminder still stored: %+v", items)
	}
}

func TestFireDueAmbiguousCountsAsFired(t *testing.T) {
	s := newTestStore(t)
	if _, err := s.Add("maybe-sent", nowFixture-10, 0, ""); err != nil {
		t.Fatal(err)
	}
	out, err := s.FireDue(nowFixture, func(r Reminder) error { return ErrAmbiguous })
	if err != nil || len(out.Fired) != 1 {
		t.Fatalf("ambiguous: out=%+v err=%v", out, err)
	}
	items, _ := s.Load()
	if len(items) != 0 {
		t.Errorf("ambiguous reminder was kept: %+v", items)
	}
}

func TestFocusStartCancelAndComplete(t *testing.T) {
	dir := t.TempDir()
	rem := &Store{Path: filepath.Join(dir, "reminders.json")}
	foc := &FocusStore{Path: filepath.Join(dir, "focus.json")}
	rem.Focus = foc

	rid1, rid2, err := FocusStart(rem, foc, 25, nowFixture)
	if err != nil || rid1 != 1 || rid2 != 2 {
		t.Fatalf("FocusStart = (%d, %d, %v)", rid1, rid2, err)
	}
	items, _ := rem.Load()
	if len(items) != 2 {
		t.Fatalf("reminders after start: %+v", items)
	}
	if items[0].Text != FocusEndText || items[0].At != nowFixture+25*60 || items[0].Kind != "focus" {
		t.Errorf("end reminder = %+v", items[0])
	}
	if items[1].Text != FocusBreakText || items[1].At != nowFixture+30*60 || items[1].Kind != "focus" {
		t.Errorf("break reminder = %+v", items[1])
	}
	sessions, _ := foc.Load()
	if len(sessions) != 1 || sessions[0].Minutes != 25 || sessions[0].Done {
		t.Fatalf("sessions after start: %+v", sessions)
	}
	// Firing the focus-end reminder completes the session.
	out, err := rem.FireDue(nowFixture+25*60, func(r Reminder) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Fired) != 1 {
		t.Fatalf("fire at focus end: %+v", out)
	}
	sessions, _ = foc.Load()
	if !sessions[0].Done {
		t.Errorf("focus session not completed on fire: %+v", sessions)
	}
	if mins, err := foc.MinutesWeek(nowFixture + 25*60); err != nil || mins != 25 {
		t.Errorf("MinutesWeek = (%d, %v), want 25", mins, err)
	}

	// A second session, then /focus off removes its future reminders.
	if _, _, err := FocusStart(rem, foc, 30, nowFixture+3600); err != nil {
		t.Fatal(err)
	}
	// A past focus reminder (already fired) must not be cancelled.
	if _, err := rem.Add("old focus", nowFixture-5, 0, "focus"); err != nil {
		t.Fatal(err)
	}
	n, err := FocusCancel(rem, foc, nowFixture+3600)
	if err != nil || n != 2 {
		t.Fatalf("FocusCancel = (%d, %v), want 2", n, err)
	}
	items, _ = rem.Load()
	for _, r := range items {
		if r.Kind == "focus" && r.At > nowFixture+3600 {
			t.Errorf("future focus reminder survived cancel: %+v", r)
		}
	}
	sessions, _ = foc.Load()
	for _, s := range sessions {
		if !s.Done {
			t.Errorf("pending session survived cancel: %+v", s)
		}
	}
}

func TestFocusMinutesWeekWindow(t *testing.T) {
	foc := &FocusStore{Path: filepath.Join(t.TempDir(), "focus.json")}
	// 8 days ago: outside the 7-day window even when done.
	if err := foc.LogStart(60, nowFixture-8*86400); err != nil {
		t.Fatal(err)
	}
	if _, _, err := foc.CompleteSession(); err != nil {
		t.Fatal(err)
	}
	// 3 days ago, done: counted. Today, pending: not counted.
	if err := foc.LogStart(40, nowFixture-3*86400); err != nil {
		t.Fatal(err)
	}
	if _, _, err := foc.CompleteSession(); err != nil {
		t.Fatal(err)
	}
	if err := foc.LogStart(25, nowFixture); err != nil {
		t.Fatal(err)
	}
	if mins, err := foc.MinutesWeek(nowFixture); err != nil || mins != 40 {
		t.Errorf("MinutesWeek = (%d, %v), want 40", mins, err)
	}
	// CompleteSession marks the OLDEST pending session.
	done, ok, err := foc.CompleteSession()
	if err != nil || !ok || done.Minutes != 25 {
		t.Fatalf("CompleteSession = (%+v, %v, %v), want the 25-min one", done, ok, err)
	}
	if _, ok, _ := foc.CompleteSession(); ok {
		t.Errorf("CompleteSession with nothing pending returned ok")
	}
}

func TestSnoozeRegistry(t *testing.T) {
	dir := t.TempDir()
	now := nowFixture
	reg := &SnoozeRegistry{Path: filepath.Join(dir, "snooze.json"), Now: func() int64 { return int64(now) }}
	rem := &Store{Path: filepath.Join(dir, "reminders.json")}

	key, err := reg.Put("call Ali")
	if err != nil {
		t.Fatal(err)
	}
	if len(key) != 8 {
		t.Errorf("snooze key = %q, want 8 hex chars", key)
	}
	ent, found, err := reg.Get(key)
	if err != nil || !found || ent.Text != "call Ali" || ent.TS != int64(now) {
		t.Fatalf("Get = (%+v, %v, %v)", ent, found, err)
	}
	// Snooze callbacks carry the three minute options.
	cbs := SnoozeCallbacks(key)
	if len(cbs) != 3 || cbs[0] != "rem:snz:"+key+":10" || cbs[1] != "rem:snz:"+key+":60" || cbs[2] != "rem:snz:"+key+":1440" {
		t.Errorf("callbacks = %v", cbs)
	}
	// Snoozing recreates the reminder 10 minutes out.
	rid, ok, err := Snooze(rem, reg, cbs[0], int64(now))
	if err != nil || !ok || rid != 1 {
		t.Fatalf("Snooze = (%d, %v, %v)", rid, ok, err)
	}
	items, _ := rem.Load()
	if len(items) != 1 || items[0].At != int64(now)+600 || items[0].Text != "call Ali" {
		t.Errorf("snoozed reminder = %+v", items)
	}
	// Unknown key / bad callback: no reminder.
	if _, ok, _ := Snooze(rem, reg, "rem:snz:deadbeef:10", int64(now)); ok {
		t.Errorf("snooze with unknown key succeeded")
	}
	if _, _, ok := ParseSnoozeCallback("menu"); ok {
		t.Errorf("non-snooze callback parsed as snooze")
	}
	// Non-numeric minutes default to 10.
	if _, mins, ok := ParseSnoozeCallback("rem:snz:" + key + ":xx"); !ok || mins != 10 {
		t.Errorf("ParseSnoozeCallback(xx) = (%d, %v)", mins, ok)
	}

	// Cap: 11 puts keep only the last 10.
	first := key
	for i := 0; i < 11; i++ {
		if _, err := reg.Put("text"); err != nil {
			t.Fatal(err)
		}
	}
	n, err := reg.Len()
	if err != nil || n != 10 {
		t.Fatalf("Len after 12 puts = (%d, %v), want 10", n, err)
	}
	if _, found, _ := reg.Get(first); found {
		t.Errorf("oldest snooze entry survived the cap")
	}

	// TTL: an entry older than a day is pruned on the next put.
	reg2 := &SnoozeRegistry{Path: filepath.Join(dir, "snooze2.json"), Now: func() int64 { return int64(now) }}
	oldKey, err := reg2.Put("old")
	if err != nil {
		t.Fatal(err)
	}
	now += 90000 // > 86400s later
	if _, err := reg2.Put("new"); err != nil {
		t.Fatal(err)
	}
	if _, found, _ := reg2.Get(oldKey); found {
		t.Errorf("entry older than a day survived pruning")
	}
}

// Python-written float timestamps (1796106600.0) must load, not
// reject the whole file (and the next Save must not wipe it).
func TestFloatTimestampsLoad(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "reminders.json")
	raw := `{"next_id": 3.0, "items": [
		{"id": 1, "text": "float", "at": 1796106600.0, "every": 86400.0, "last_try": 1796106500.0, "fails": 0},
		{"id": 2, "text": "plain", "at": 1796106700}
	]}`
	if err := os.WriteFile(p, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	s := &Store{Path: p}
	items, err := s.Load()
	if err != nil {
		t.Fatalf("float file must load: %v", err)
	}
	if len(items) != 2 || items[0].At != 1796106600 || items[0].Every != 86400 || items[0].LastTry != 1796106500 {
		t.Fatalf("float fields wrong: %+v", items)
	}
	// Focus sessions and snooze entries share the tolerance.
	fp := filepath.Join(dir, "focus.json")
	if err := os.WriteFile(fp, []byte(`{"sessions": [{"started": 1796106600.0, "minutes": 25.0, "done": false}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	sess, err := (&FocusStore{Path: fp}).Load()
	if err != nil || len(sess) != 1 || sess[0].Started != 1796106600 || sess[0].Minutes != 25 {
		t.Fatalf("focus float: %+v %v", sess, err)
	}
	sp := filepath.Join(dir, "snooze.json")
	if err := os.WriteFile(sp, []byte(`{"k1": {"text": "x", "ts": 1796106600.0}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	reg := &SnoozeRegistry{Path: sp}
	ent, ok, err := reg.Get("k1")
	if err != nil || !ok || ent.TS != 1796106600 {
		t.Fatalf("snooze float: %+v %v %v", ent, ok, err)
	}
}

// A corrupt reminders file loads as empty AND is quarantined aside,
// so the next Save cannot destroy the evidence.
func TestCorruptFileQuarantined(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "reminders.json")
	if err := os.WriteFile(p, []byte(`{"items": [{"id": 1, "text": "keep me"`), 0o600); err != nil {
		t.Fatal(err)
	}
	s := &Store{Path: p}
	items, err := s.Load()
	if err != nil || len(items) != 0 {
		t.Fatalf("corrupt Load = (%v, %v), want empty", items, err)
	}
	ents, _ := os.ReadDir(dir)
	found := false
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), "reminders.json.corrupt-") {
			found = true
		}
	}
	if !found {
		t.Fatalf("corrupt file not quarantined aside (dir=%v)", ents)
	}
}

// A negative/zero snooze delay defaults to 10 minutes (Python's
// isdigit() rejects "-5"); it must never schedule in the past.
func TestParseSnoozeCallbackNonPositiveMinutes(t *testing.T) {
	for _, data := range []string{"rem:snz:k:-5", "rem:snz:k:0", "rem:snz:k:abc"} {
		_, mins, ok := ParseSnoozeCallback(data)
		if !ok || mins != 10 {
			t.Fatalf("ParseSnoozeCallback(%q) = (%d, %v), want (10, true)", data, mins, ok)
		}
	}
	if _, mins, _ := ParseSnoozeCallback("rem:snz:k:15"); mins != 15 {
		t.Fatalf("ParseSnoozeCallback(15) = %d, want 15", mins)
	}
}

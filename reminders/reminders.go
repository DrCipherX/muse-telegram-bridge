// Package reminders implements the reminders subsystem of the Muse
// Bridge (Telegram bridge), step 3 of the phased Go rewrite.
//
// Scope: the reminders.json model, the old 30m/08:30 delay parser,
// repeat prefixes, due firing with the recurring roll, the snooze
// registry (snooze.json), and the focus timer (focus.json). The
// Persian natural-language parser lives in fa.go; focus sessions in
// focus.go; snooze in snooze.go.
//
// Design note (user directive, msg 570038570): this package is clean
// Go, not a line-by-line port of bot.py — only user-facing behavior
// is preserved: the same reminder phrases parse to the same times,
// reminders.json / snooze.json / focus.json keep the same on-disk
// shapes (so the Python bridge can still read them during the
// transition), focus reminders carry the same texts, and firing
// follows the same rules (60s retry window, drop after 3 failures,
// recurring reminders roll forward arithmetically).
//
// The actual Telegram transport (send_text) is not here: FireDue takes
// a Sender callback and the caller performs the send, mirroring how
// outbox.Process returns ActionSend. Nothing here polls Telegram or
// touches the live bridge files; stores open only paths the caller
// supplies, and tests use temp dirs.
package reminders

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"musebridge/shared"
)

// TehranOffset is Asia/Tehran, UTC+3:30; the VM clock is UTC.
const TehranOffset = 12600

// tehranLoc is the fixed Tehran zone used for absolute-time math.
var tehranLoc = time.FixedZone("Asia/Tehran", TehranOffset)

const (
	// MaxDelaySecs is the >1-year guard shared by the delay parsers:
	// 366 * 86400.
	MaxDelaySecs = 366 * 86400
	// RetryWaitSecs is the fire loop's "failed recently" window: a
	// reminder whose send failed is not retried for 60s.
	RetryWaitSecs = 60
	// MaxFails is the fire loop's give-up point: after 3 failed sends
	// the reminder is dropped and an alert is raised.
	MaxFails = 3
	// SnoozeTTL is how long a fired reminder's text is kept for its
	// snooze buttons: one day.
	SnoozeTTL = 86400
	// SnoozeCap is how many snooze entries are kept: the last 10.
	SnoozeCap = 10
)

// Reminder is one entry of reminders.json. JSON field names match the
// Python bridge exactly ("every" and "kind" are omitted when empty,
// "last_try"/"fails" only appear after a failed send) so the two
// implementations can share the file during the transition.
type Reminder struct {
	ID      int    `json:"id"`
	Text    string `json:"text"`
	At      int64  `json:"at"`
	Every   int64  `json:"every,omitempty"`
	Kind    string `json:"kind,omitempty"`
	LastTry int64  `json:"last_try,omitempty"`
	Fails   int    `json:"fails,omitempty"`
}

// UnmarshalJSON decodes timestamps as flexible numbers: Python's
// json.dump writes some timestamps as floats (1796106600.0), and a
// strict int64 field rejected the whole file (then the next Save
// silently wiped it — the quarantine above only fires on a
// top-level syntax error, not a type error).
func (r *Reminder) UnmarshalJSON(b []byte) error {
	var aux struct {
		ID      shared.FlexInt64 `json:"id"`
		Text    string           `json:"text"`
		At      shared.FlexInt64 `json:"at"`
		Every   shared.FlexInt64 `json:"every"`
		Kind    string           `json:"kind"`
		LastTry shared.FlexInt64 `json:"last_try"`
		Fails   shared.FlexInt64 `json:"fails"`
	}
	if err := json.Unmarshal(b, &aux); err != nil {
		return err
	}
	*r = Reminder{
		ID:      int(aux.ID),
		Text:    aux.Text,
		At:      int64(aux.At),
		Every:   int64(aux.Every),
		Kind:    aux.Kind,
		LastTry: int64(aux.LastTry),
		Fails:   int(aux.Fails),
	}
	return nil
}

// UnmarshalJSON tolerates a float next_id (Python-written).
func (f *remindersFile) UnmarshalJSON(b []byte) error {
	var aux struct {
		NextID shared.FlexInt64 `json:"next_id"`
		Items  []Reminder       `json:"items"`
	}
	if err := json.Unmarshal(b, &aux); err != nil {
		return err
	}
	f.NextID = int(aux.NextID)
	f.Items = aux.Items
	return nil
}

// remindersFile is the on-disk shape of reminders.json.
type remindersFile struct {
	NextID int        `json:"next_id"`
	Items  []Reminder `json:"items"`
}

// Store is a reminders.json file. Focus, when set, is the focus
// store completed when a "تمرکز تموم شد" reminder fires; leave it nil
// to skip focus bookkeeping.
type Store struct {
	Path  string
	Focus *FocusStore
}

// Load reads the reminders; a missing or corrupt file reads as empty,
// matching the Python loader's default.
func (s *Store) Load() ([]Reminder, error) {
	f, err := s.loadFile()
	if err != nil {
		return nil, err
	}
	if f.Items == nil {
		return []Reminder{}, nil
	}
	return f.Items, nil
}

func (s *Store) loadFile() (remindersFile, error) {
	def := remindersFile{NextID: 1, Items: []Reminder{}}
	b, err := os.ReadFile(s.Path)
	if err != nil {
		if os.IsNotExist(err) {
			return def, nil
		}
		return def, err
	}
	if len(b) == 0 {
		return def, nil
	}
	var f remindersFile
	if err := json.Unmarshal(b, &f); err != nil {
		// Quarantine first: returning empty here and saving
		// later would otherwise destroy the old content.
		shared.QuarantineCorrupt(s.Path, b)
		return def, nil
	}
	if f.Items == nil {
		f.Items = []Reminder{}
	}
	return f, nil
}

// Save writes items, preserving next_id: it never goes backwards and
// always stays above the largest id in items. Writes are atomic
// (temp file + rename), as in the Python saver.
func (s *Store) Save(items []Reminder) error {
	cur, err := s.loadFile()
	if err != nil {
		return err
	}
	nxt := cur.NextID
	for _, r := range items {
		if r.ID+1 > nxt {
			nxt = r.ID + 1
		}
	}
	if nxt < 1 {
		nxt = 1
	}
	return saveJSONAtomic(s.Path, remindersFile{NextID: nxt, Items: items})
}

// Add appends a reminder and returns its id (max existing id + 1).
func (s *Store) Add(text string, at int64, every int64, kind string) (int, error) {
	items, err := s.Load()
	if err != nil {
		return 0, err
	}
	rid := 1
	for _, r := range items {
		if r.ID >= rid {
			rid = r.ID + 1
		}
	}
	item := Reminder{ID: rid, Text: text, At: at}
	if every != 0 {
		item.Every = every
	}
	if kind != "" {
		item.Kind = kind
	}
	items = append(items, item)
	if err := s.Save(items); err != nil {
		return 0, err
	}
	return rid, nil
}

// Delete removes a reminder by id, reporting whether one existed.
func (s *Store) Delete(id int) (bool, error) {
	items, err := s.Load()
	if err != nil {
		return false, err
	}
	kept := items[:0:0]
	found := false
	for _, r := range items {
		if r.ID == id {
			found = true
			continue
		}
		kept = append(kept, r)
	}
	if !found {
		return false, nil
	}
	return true, s.Save(kept)
}

// Due returns the reminders whose fire time has arrived (at <= now).
func Due(items []Reminder, now int64) []Reminder {
	var due []Reminder
	for _, r := range items {
		if r.At <= now {
			due = append(due, r)
		}
	}
	return due
}

// nowUnix is time.Now().Unix, split out so tests can inject a clock
// through the stores' Now funcs instead.
func nowUnix() int64 { return time.Now().Unix() }

// TehranDayStart returns midnight Tehran at the start of now's day.
func TehranDayStart(now int64) int64 {
	t := time.Unix(now, 0).In(tehranLoc)
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, tehranLoc).Unix()
}

// ParseDuration parses '30m' | '2h' | '1d' | '45' (bare = minutes)
// into seconds. Zero/negative and >1-year delays are rejected: a
// zero delay would fire instantly, >1 year is certainly a typo.
// Persian (۰-۹) and Arabic-Indic (٠-٩) digits are accepted, matching
// Python's int() on the same input.
func ParseDuration(s string) (int64, bool) {
	s = strings.ToLower(strings.TrimSpace(translateDigits(s)))
	mult := int64(60)
	switch {
	case strings.HasSuffix(s, "m"):
		s = s[:len(s)-1]
	case strings.HasSuffix(s, "h"):
		mult, s = 3600, s[:len(s)-1]
	case strings.HasSuffix(s, "d"):
		mult, s = 86400, s[:len(s)-1]
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0, false
	}
	secs := int64(n) * mult
	if secs <= 0 || secs > MaxDelaySecs {
		return 0, false
	}
	return secs, true
}

// ParseRemindDelay parses a relative delay ('30m'/'2h'/'1d') or an
// absolute Tehran time ('08:30', next occurrence — tomorrow when
// today's time already passed). Returns seconds from now.
func ParseRemindDelay(s string, now int64) (int64, bool) {
	s = strings.TrimSpace(translateDigits(s))
	if m := remindClockRe.FindStringSubmatch(s); m != nil {
		hh, _ := strconv.Atoi(m[1])
		mm, _ := strconv.Atoi(m[2])
		if hh > 23 || mm > 59 {
			return 0, false
		}
		t := time.Unix(now, 0).In(tehranLoc)
		target := time.Date(t.Year(), t.Month(), t.Day(), hh, mm, 0, 0, tehranLoc).Unix()
		if target <= now {
			target += 86400
		}
		return target - now, true
	}
	return ParseDuration(s)
}

// RepeatWords maps the /remind repeat prefixes to their interval in
// seconds, as in the Python bridge.
var RepeatWords = map[string]int64{
	"daily": 86400, "روزانه": 86400, "هرروز": 86400,
	"weekly": 7 * 86400, "هفتگی": 7 * 86400, "هرهفته": 7 * 86400,
}

// ParseRepeatPrefix splits '/remind daily 08:30 ...' into its repeat
// interval and the rest; without a prefix the interval is 0.
func ParseRepeatPrefix(body string) (int64, string) {
	trimmed := strings.TrimSpace(body)
	i := strings.IndexFunc(trimmed, func(r rune) bool {
		return r == ' ' || r == '\t' || r == '\n' || r == '\r'
	})
	first, rest := trimmed, ""
	if i >= 0 {
		first, rest = trimmed[:i], strings.TrimSpace(trimmed[i:])
	}
	if every, ok := RepeatWords[strings.ToLower(first)]; ok {
		return every, rest
	}
	return 0, body
}

// RepeatLabel renders the repeat badge for the reminders list:
// daily -> "روزانه", weekly -> "هفتگی", otherwise "هر N روز".
// Note the Python original's quirk is kept: an interval under a day
// renders as "هر 0 روز".
func RepeatLabel(every int64) string {
	switch every {
	case 0:
		return ""
	case 86400:
		return "روزانه"
	case 7 * 86400:
		return "هفتگی"
	default:
		return "هر " + strconv.FormatInt(every/86400, 10) + " روز"
	}
}

// RollRecurring advances a fired recurring reminder to its next
// occurrence, jumping straight past now so a stale 'at' (bot down
// for days) never loops — arithmetic, not a while loop. A
// non-recurring reminder is parked 1s in the future (the Python
// behaviour for every<=0, kept for parity).
func RollRecurring(r *Reminder, now int64) {
	if r.Every <= 0 {
		r.At = now + 1
	} else {
		steps := floorDiv(now-r.At, r.Every) + 1
		r.At = r.At + steps*r.Every
	}
	r.LastTry = 0
	r.Fails = 0
}

// floorDiv is Go's truncated division corrected to Python's //
// floor semantics, so a stale 'at' rolls correctly.
func floorDiv(a, b int64) int64 {
	q := a / b
	if (a%b != 0) && ((a < 0) != (b < 0)) {
		q--
	}
	return q
}

// ErrAmbiguous mirrors AmbiguousSendError: the send probably landed,
// so the reminder counts as fired and is never resent.
var ErrAmbiguous = errors.New("ambiguous send: treated as fired")

// Sender sends a due reminder; it is the caller's Telegram transport.
type Sender func(r Reminder) error

// FireOutcome reports what FireDue did.
type FireOutcome struct {
	Fired   []Reminder // reminders whose send counted as fired
	Dropped []Reminder // dropped after MaxFails failed sends
	Alerts  []string   // alert lines for dropped reminders
	Changed bool       // whether the store was rewritten
}

// FireDue fires every due reminder via send, mirroring the Python
// fire loop: sends are attempted once per minute at most
// (last_try), a failed send is kept with fails+1, after 3 failures
// the reminder is dropped with an alert, an ambiguous send counts
// as fired, and a recurring reminder rolls to its next occurrence
// instead of being deleted. A fired focus-end reminder completes
// the pending focus session (when Store.Focus is set). The store is
// rewritten only when something changed.
func (s *Store) FireDue(now int64, send Sender) (FireOutcome, error) {
	var out FireOutcome
	items, err := s.Load()
	if err != nil {
		return out, err
	}
	if len(Due(items, now)) == 0 {
		return out, nil
	}
	keep := make([]Reminder, 0, len(items))
	for _, r := range items {
		if r.At > now {
			keep = append(keep, r)
			continue
		}
		if now-r.LastTry < RetryWaitSecs {
			keep = append(keep, r) // failed recently; wait before retrying
			continue
		}
		err := send(r)
		if err == nil || errors.Is(err, ErrAmbiguous) {
			out.Changed = true
			out.Fired = append(out.Fired, r)
			if r.Kind == "focus" && strings.HasPrefix(r.Text, FocusEndText) && s.Focus != nil {
				_, _, _ = s.Focus.CompleteSession()
			}
			if r.Every != 0 {
				RollRecurring(&r, now)
				keep = append(keep, r)
			}
			continue
		}
		// Never silently drop a reminder whose send failed: retry at
		// most once a minute, give up after 3 tries.
		r.LastTry = now
		r.Fails++
		out.Changed = true
		if r.Fails >= MaxFails {
			out.Dropped = append(out.Dropped, r)
			out.Alerts = append(out.Alerts, "⏰ یادآوری #"+strconv.Itoa(r.ID)+
				" بعد از ۳ تلاش ناموفق حذف شد: "+truncateRunes(r.Text, 80))
		} else {
			keep = append(keep, r)
		}
	}
	if out.Changed {
		if err := s.Save(keep); err != nil {
			return out, err
		}
	}
	return out, nil
}

func truncateRunes(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n])
	}
	return s
}

// saveJSONAtomic writes JSON via a temp file + rename, as the Python
// saver does (os.replace).
func saveJSONAtomic(path string, v interface{}) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	// Unique temp name per call: a fixed "<path>.tmp" let
	// concurrent writers of the same file interleave and
	// publish corrupt JSON (shared.WriteFileAtomic).
	return shared.WriteFileAtomic(path, b, 0o644)
}

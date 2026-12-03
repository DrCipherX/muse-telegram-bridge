package reminders

import (
	"encoding/json"
	"os"

	"musebridge/shared"
)

// Focus sessions (focus.json): a session is logged at /focus start
// and marked done when its "تمرکز تموم شد" reminder fires.

// FocusEndText and FocusBreakText are the exact texts of the two
// kind="focus" reminders a focus session creates.
const (
	FocusEndText   = "🎯 تمرکز تموم شد — ۵ دقیقه استراحت کن"
	FocusBreakText = "☕ استراحت تموم شد — آماده‌ای برای دور بعد؟"
	// FocusBreakSecs is the break between the two reminders: 5 minutes.
	FocusBreakSecs = 5 * 60
	// FocusMinMinutes / FocusMaxMinutes are the /focus bounds: 5–180.
	FocusMinMinutes = 5
	FocusMaxMinutes = 180
)

// FocusSession is one entry of focus.json's "sessions".
type FocusSession struct {
	Started int64 `json:"started"`
	Minutes int   `json:"minutes"`
	Done    bool  `json:"done"`
}

// UnmarshalJSON decodes timestamps/minutes as flexible numbers
// (Python-written floats like 1796106600.0 must not reject the file).
func (s *FocusSession) UnmarshalJSON(b []byte) error {
	var aux struct {
		Started shared.FlexInt64 `json:"started"`
		Minutes shared.FlexInt64 `json:"minutes"`
		Done    bool             `json:"done"`
	}
	if err := json.Unmarshal(b, &aux); err != nil {
		return err
	}
	*s = FocusSession{
		Started: int64(aux.Started),
		Minutes: int(aux.Minutes),
		Done:    aux.Done,
	}
	return nil
}

type focusFile struct {
	Sessions []FocusSession `json:"sessions"`
}

// FocusStore is a focus.json file.
type FocusStore struct {
	Path string
}

// Load reads the sessions; a missing or corrupt file reads as empty.
func (f *FocusStore) Load() ([]FocusSession, error) {
	b, err := os.ReadFile(f.Path)
	if err != nil {
		if os.IsNotExist(err) {
			return []FocusSession{}, nil
		}
		return nil, err
	}
	if len(b) == 0 {
		return []FocusSession{}, nil
	}
	var d focusFile
	if err := json.Unmarshal(b, &d); err != nil {
		// Quarantine first: returning empty here and saving
		// later would otherwise destroy the old content.
		shared.QuarantineCorrupt(f.Path, b)
		return []FocusSession{}, nil
	}
	if d.Sessions == nil {
		return []FocusSession{}, nil
	}
	return d.Sessions, nil
}

func (f *FocusStore) save(sessions []FocusSession) error {
	if sessions == nil {
		sessions = []FocusSession{}
	}
	return saveJSONAtomic(f.Path, focusFile{Sessions: sessions})
}

// LogStart records a focus session as pending (done=false).
func (f *FocusStore) LogStart(minutes int, now int64) error {
	sessions, err := f.Load()
	if err != nil {
		return err
	}
	sessions = append(sessions, FocusSession{Started: now, Minutes: minutes})
	return f.save(sessions)
}

// CompleteSession marks the oldest pending session done — called when
// its "تمرکز تموم شد" reminder fires. It returns the session, or
// ok=false when none is pending.
func (f *FocusStore) CompleteSession() (FocusSession, bool, error) {
	sessions, err := f.Load()
	if err != nil {
		return FocusSession{}, false, err
	}
	for i := range sessions {
		if !sessions[i].Done {
			sessions[i].Done = true
			if err := f.save(sessions); err != nil {
				return FocusSession{}, false, err
			}
			return sessions[i], true, nil
		}
	}
	return FocusSession{}, false, nil
}

// DropPending deletes pending sessions, keeping done ones — the
// /focus off path.
func (f *FocusStore) DropPending() (bool, error) {
	sessions, err := f.Load()
	if err != nil {
		return false, err
	}
	kept := make([]FocusSession, 0, len(sessions))
	for _, s := range sessions {
		if s.Done {
			kept = append(kept, s)
		}
	}
	if len(kept) == len(sessions) {
		return false, nil
	}
	return true, f.save(kept)
}

// MinutesWeek sums the minutes of done sessions started in the last
// 7 Tehran days (today + the 6 days before it).
func (f *FocusStore) MinutesWeek(now int64) (int, error) {
	sessions, err := f.Load()
	if err != nil {
		return 0, err
	}
	start := TehranDayStart(now) - 6*86400
	total := 0
	for _, s := range sessions {
		if s.Done && s.Started >= start {
			total += s.Minutes
		}
	}
	return total, nil
}

// FocusStart starts a focus timer: it logs the session and adds the
// two kind="focus" reminders — focus end, then break end 5 minutes
// later. It returns (endReminderID, breakReminderID).
func FocusStart(rem *Store, foc *FocusStore, minutes int, now int64) (int, int, error) {
	if err := foc.LogStart(minutes, now); err != nil {
		return 0, 0, err
	}
	rid1, err := rem.Add(FocusEndText, now+int64(minutes)*60, 0, "focus")
	if err != nil {
		return 0, 0, err
	}
	rid2, err := rem.Add(FocusBreakText, now+int64(minutes+5)*60, 0, "focus")
	if err != nil {
		return rid1, 0, err
	}
	return rid1, rid2, nil
}

// FocusCancel cancels a running focus timer: it removes future
// kind="focus" reminders and drops pending sessions, returning how
// many reminders were removed.
func FocusCancel(rem *Store, foc *FocusStore, now int64) (int, error) {
	items, err := rem.Load()
	if err != nil {
		return 0, err
	}
	kept := make([]Reminder, 0, len(items))
	gone := 0
	for _, r := range items {
		if r.Kind == "focus" && r.At > now {
			gone++
			continue
		}
		kept = append(kept, r)
	}
	if gone > 0 {
		if err := rem.Save(kept); err != nil {
			return 0, err
		}
	}
	if _, err := foc.DropPending(); err != nil {
		return 0, err
	}
	return gone, nil
}

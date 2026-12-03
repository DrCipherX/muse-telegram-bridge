// Package habits is the Go habits store for Muse Bridge.
//
// Design (clean Go, not a port of bot.py): a small file-backed
// store plus the pure panel renderer. The on-disk shape is the
// same {"next_id": N, "items": [...]} envelope the Python bridge
// writes, so the two implementations can share habits.json during
// the transition. A habit's done_days are Tehran day-start epochs.
//
// Observable behaviour preserved:
//   - /habit <name> creates a habit (name truncated to 60 runes)
//   - tapping a habit toggles today: done today, or not any more
//   - streak counts consecutive done days ending today, or
//     yesterday when today is not done yet
//   - the /habits panel lists habits by id with ✅/⬜ marks,
//     streak flames, per-habit toggle/delete buttons and a
//     "new habit" button; the empty panel explains /habit.
package habits

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"musebridge/panels"
	"musebridge/shared"
)

// MaxNameRunes is the /habit name truncation (Python: body[:60]).
const MaxNameRunes = 60

// Habit is one habit. DoneDays are Tehran day-start epochs.
type Habit struct {
	ID       int     `json:"id"`
	Name     string  `json:"name"`
	Created  int64   `json:"created"`
	DoneDays []int64 `json:"done_days"`
}

type habitsFile struct {
	NextID int     `json:"next_id"`
	Items  []Habit `json:"items"`
}

// Store is a mutex-free, file-backed habits store. Callers that
// mutate from several goroutines should serialise externally;
// the bridge runs one writer at a time.
type Store struct {
	path string
}

// Open loads (or creates) the store at path. A missing file reads
// as empty; a corrupt file is an error, never a silent reset.
func Open(path string) (*Store, error) {
	s := &Store{path: path}
	if _, err := s.load(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Store) load() (habitsFile, error) {
	def := habitsFile{NextID: 1, Items: []Habit{}}
	b, err := os.ReadFile(s.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return def, nil
		}
		return def, err
	}
	if len(b) == 0 {
		return def, nil
	}
	var f habitsFile
	if err := json.Unmarshal(b, &f); err != nil {
		return def, fmt.Errorf("habits: corrupt %s: %w", s.path, err)
	}
	if f.NextID < 1 {
		f.NextID = 1
	}
	if f.Items == nil {
		f.Items = []Habit{}
	}
	return f, nil
}

func (s *Store) save(f habitsFile) error {
	// next_id never goes backwards and stays above the largest id.
	cur, err := s.load()
	if err != nil {
		return err
	}
	nxt := cur.NextID
	for _, h := range f.Items {
		if h.ID+1 > nxt {
			nxt = h.ID + 1
		}
	}
	if nxt < 1 {
		nxt = 1
	}
	f.NextID = nxt
	b, err := json.Marshal(f)
	if err != nil {
		return err
	}
	dir := filepath.Dir(s.path)
	tmp, err := os.CreateTemp(dir, ".habits-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return err
	}
	return os.Rename(tmpName, s.path)
}

// Items returns all habits sorted by id.
func (s *Store) Items() ([]Habit, error) {
	f, err := s.load()
	if err != nil {
		return nil, err
	}
	out := make([]Habit, len(f.Items))
	copy(out, f.Items)
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// Add creates a habit (name truncated to 60 runes) and returns it.
func (s *Store) Add(name string, now int64) (Habit, error) {
	f, err := s.load()
	if err != nil {
		return Habit{}, err
	}
	hid := f.NextID
	for _, h := range f.Items {
		if h.ID >= hid {
			hid = h.ID + 1
		}
	}
	h := Habit{ID: hid, Name: shared.Truncate(name, MaxNameRunes), Created: now, DoneDays: []int64{}}
	f.Items = append(f.Items, h)
	if err := s.save(f); err != nil {
		return Habit{}, err
	}
	return h, nil
}

// Delete removes a habit by id, reporting whether one existed.
func (s *Store) Delete(id int) (bool, error) {
	f, err := s.load()
	if err != nil {
		return false, err
	}
	kept := f.Items[:0:0]
	found := false
	for _, h := range f.Items {
		if h.ID == id {
			found = true
			continue
		}
		kept = append(kept, h)
	}
	if !found {
		return false, nil
	}
	f.Items = kept
	return true, s.save(f)
}

// Toggle flips today's tick for a habit: done today becomes
// not-done, and vice versa. It returns (doneNow, found, err).
func (s *Store) Toggle(id int, now int64) (bool, bool, error) {
	f, err := s.load()
	if err != nil {
		return false, false, err
	}
	today := shared.TehranDayStart(now)
	for i := range f.Items {
		if f.Items[i].ID != id {
			continue
		}
		days := f.Items[i].DoneDays
		for j, d := range days {
			if d == today {
				f.Items[i].DoneDays = append(days[:j], days[j+1:]...)
				return false, true, s.save(f)
			}
		}
		f.Items[i].DoneDays = append(days, today)
		return true, true, s.save(f)
	}
	return false, false, nil
}

// Streak counts consecutive done days ending today, or yesterday
// when today is not done yet. doneDays are Tehran day-start epochs.
func Streak(doneDays []int64, now int64) int {
	if len(doneDays) == 0 {
		return 0
	}
	set := make(map[int64]bool, len(doneDays))
	for _, d := range doneDays {
		set[d] = true
	}
	cursor := shared.TehranDayStart(now)
	if !set[cursor] {
		cursor -= 86400
	}
	n := 0
	for set[cursor] {
		n++
		cursor -= 86400
	}
	return n
}

// Panel renders the 🔁 عادت‌ها panel for items (sorted by id),
// exactly as the user sees it.
func Panel(items []Habit, now int64) panels.Panel {
	sorted := make([]Habit, len(items))
	copy(sorted, items)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].ID < sorted[j].ID })
	today := shared.TehranDayStart(now)
	if len(sorted) == 0 {
		return panels.Panel{
			Text: shared.RLM + "<b>🔁 عادت‌ها</b>\nعادتی نیست. با " +
				shared.Code("/habit نام") + " بساز؛ مثلاً " + shared.Code("/habit ورزش") + ".",
			Keyboard: panels.Foot(panels.Keyboard{InlineKeyboard: [][]panels.Button{
				{{Text: "➕ عادت جدید", CallbackData: "hb:new"}},
			}}, "cat:work:daily"),
		}
	}
	lines := []string{fmt.Sprintf("%s<b>🔁 عادت‌ها (%d)</b>", shared.RLM, len(sorted))}
	kb := [][]panels.Button{}
	for _, h := range sorted {
		done := false
		for _, d := range h.DoneDays {
			if d == today {
				done = true
				break
			}
		}
		streak := Streak(h.DoneDays, now)
		mark := "⬜"
		btn := fmt.Sprintf("⬜ امروز انجامش بده #%d", h.ID)
		if done {
			mark = "✅"
			btn = fmt.Sprintf("✅ انجام شد #%d", h.ID)
		}
		fire := ""
		if streak > 0 {
			fire = fmt.Sprintf(" 🔥 %d روز", streak)
		}
		lines = append(lines, fmt.Sprintf("%s <b>#%d</b> %s%s", mark, h.ID, shared.Esc(h.Name), fire))
		kb = append(kb, []panels.Button{
			{Text: btn, CallbackData: fmt.Sprintf("hb:done:%d", h.ID)},
			{Text: fmt.Sprintf("🗑 #%d", h.ID), CallbackData: fmt.Sprintf("hb:del:%d", h.ID)},
		})
	}
	kb = append(kb, []panels.Button{{Text: "➕ عادت جدید", CallbackData: "hb:new"}})
	return panels.Panel{
		Text:     joinLines(lines),
		Keyboard: panels.Foot(panels.Keyboard{InlineKeyboard: kb}, "cat:work:daily"),
	}
}

func joinLines(lines []string) string {
	out := ""
	for i, l := range lines {
		if i > 0 {
			out += "\n"
		}
		out += l
	}
	return out
}

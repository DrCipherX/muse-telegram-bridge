// Package projects is the Go projects store for Muse Bridge.
//
// Design (clean Go, not a port of bot.py): a small file-backed
// store plus the pure panel renderers. The on-disk shape is the
// same {"next_id": N, "projects": [...], "active_id": …} envelope
// the Python bridge writes, so the two implementations can share
// projects.json during the transition. Progress is always computed
// live from tasks, never stored — it cannot go stale.
//
// Observable behaviour preserved:
//   - project names are unique, 1..40 runes; the first project
//     ever created becomes the active one
//   - statuses active / paused / done / archived with the Persian
//     labels فعال / متوقف / تمام‌شده / بایگانی‌شده
//   - progress is (done, total, subs done, subs total, pct) with
//     pct rounded half-to-even, like Python's round()
//   - the projects list shows ⭐ on the active project, the 10-wide
//     ▰/▱ bar and running/queued counts; archived projects get
//     their own section with restore buttons
//   - the detail panel shows status, progress, milestones, the
//     last 3 notes, the per-project queue state and the open tasks
//     (v0.6.26: project budget, project expenses and the project
//     due date are gone entirely — no field, command or button)
package projects

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"musebridge/panels"
	"musebridge/shared"
)

// MaxNameRunes is the project-name truncation (Python: 40).
const MaxNameRunes = 40

// MaxDescRunes is the project-description truncation (Python: 300).
const MaxDescRunes = 300

// Statuses.
const (
	StatusActive   = "active"
	StatusPaused   = "paused"
	StatusDone     = "done"
	StatusArchived = "archived"
)

// StatusLabels are the Persian status names.
var StatusLabels = map[string]string{
	StatusActive:   "فعال",
	StatusPaused:   "متوقف",
	StatusDone:     "تمام‌شده",
	StatusArchived: "بایگانی‌شده",
}

// Milestone is one project milestone.
type Milestone struct {
	ID      int    `json:"id"`
	Text    string `json:"text"`
	Due     *int64 `json:"due,omitempty"`
	Done    bool   `json:"done"`
	Created int64  `json:"created"`
}

// Note is one project note.
type Note struct {
	ID      int    `json:"id"`
	Text    string `json:"text"`
	Created int64  `json:"created"`
}

// Project is one real project.
type Project struct {
	ID          int         `json:"id"`
	Name        string      `json:"name"`
	Desc        string      `json:"desc,omitempty"`
	Status      string      `json:"status"`
	Created     int64       `json:"created"`
	Order       int         `json:"order"`
	QueueActive bool        `json:"queue_active"`
	Milestones  []Milestone `json:"milestones"`
	Notes       []Note      `json:"notes"`
}

type projectsFile struct {
	NextID   int       `json:"next_id"`
	Projects []Project `json:"projects"`
	ActiveID *int      `json:"active_id"`
}

// Store is a file-backed projects store.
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

func (s *Store) load() (projectsFile, error) {
	def := projectsFile{NextID: 1, Projects: []Project{}, ActiveID: nil}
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
	var f projectsFile
	if err := json.Unmarshal(b, &f); err != nil {
		return def, fmt.Errorf("projects: corrupt %s: %w", s.path, err)
	}
	if f.NextID < 1 {
		f.NextID = 1
	}
	if f.Projects == nil {
		f.Projects = []Project{}
	}
	return f, nil
}

func (s *Store) save(f projectsFile) error {
	cur, err := s.load()
	if err != nil {
		return err
	}
	nxt := cur.NextID
	for _, p := range f.Projects {
		if p.ID+1 > nxt {
			nxt = p.ID + 1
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
	tmp, err := os.CreateTemp(dir, ".projects-*.tmp")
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

// Data returns the whole file.
func (s *Store) Data() (projectsFile, error) { return s.load() }

// Projects returns all projects sorted by (order, id),
// archived excluded unless includeArchived.
func (s *Store) Projects(includeArchived bool) ([]Project, error) {
	f, err := s.load()
	if err != nil {
		return nil, err
	}
	return Sorted(f.Projects, includeArchived), nil
}

// Sorted orders projects by (order, id), dropping archived ones
// unless includeArchived.
func Sorted(ps []Project, includeArchived bool) []Project {
	out := make([]Project, 0, len(ps))
	for _, p := range ps {
		if !includeArchived && p.Status == StatusArchived {
			continue
		}
		out = append(out, p)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Order != out[j].Order {
			return out[i].Order < out[j].Order
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// ByID returns a project by id (nil when absent).
func (s *Store) ByID(id int) (*Project, error) {
	f, err := s.load()
	if err != nil {
		return nil, err
	}
	for i := range f.Projects {
		if f.Projects[i].ID == id {
			p := f.Projects[i]
			return &p, nil
		}
	}
	return nil, nil
}

// ActiveID returns the active project id, or 0 when there is none
// (or it no longer exists).
func (s *Store) ActiveID() (int, error) {
	f, err := s.load()
	if err != nil {
		return 0, err
	}
	if f.ActiveID == nil {
		return 0, nil
	}
	for _, p := range f.Projects {
		if p.ID == *f.ActiveID {
			return p.ID, nil
		}
	}
	return 0, nil
}

// Create adds a project. The name must be unique and non-empty
// (truncated to 40 runes); the first project ever created becomes
// the active one. It returns (id, errorText): errorText is "" on
// success and a Persian message otherwise.
func (s *Store) Create(name, desc string, now int64) (int, string) {
	name = strings.TrimSpace(shared.Truncate(name, MaxNameRunes))
	if name == "" {
		return 0, "اسم پروژه خالیه."
	}
	f, err := s.load()
	if err != nil {
		return 0, "خطا در خواندن پروژه‌ها."
	}
	for _, p := range f.Projects {
		if p.Name == name {
			return 0, fmt.Sprintf("پروژه‌ای به اسم «%s» هست.", name)
		}
	}
	pid := f.NextID
	for _, p := range f.Projects {
		if p.ID >= pid {
			pid = p.ID + 1
		}
	}
	p := Project{ID: pid, Name: name, Desc: shared.Truncate(desc, MaxDescRunes),
		Status: StatusActive, Created: now, Order: pid, QueueActive: true,
		Milestones: []Milestone{}, Notes: []Note{}}
	f.Projects = append(f.Projects, p)
	if f.ActiveID == nil {
		f.ActiveID = &pid
	}
	if err := s.save(f); err != nil {
		return 0, "خطا در ذخیرهٔ پروژه."
	}
	return pid, ""
}

// SetActive makes pid the active project (no-op when unknown).
func (s *Store) SetActive(pid int) (bool, error) {
	f, err := s.load()
	if err != nil {
		return false, err
	}
	found := false
	for _, p := range f.Projects {
		if p.ID == pid {
			found = true
		}
	}
	if !found {
		return false, nil
	}
	f.ActiveID = &pid
	return true, s.save(f)
}

// SetStatus changes a project's status.
func (s *Store) SetStatus(pid int, status string) (bool, error) {
	f, err := s.load()
	if err != nil {
		return false, err
	}
	for i := range f.Projects {
		if f.Projects[i].ID == pid {
			f.Projects[i].Status = status
			return true, s.save(f)
		}
	}
	return false, nil
}

// SetQueueActive flips a project's own queue switch.
func (s *Store) SetQueueActive(pid int, on bool) (bool, error) {
	f, err := s.load()
	if err != nil {
		return false, err
	}
	for i := range f.Projects {
		if f.Projects[i].ID == pid {
			f.Projects[i].QueueActive = on
			return true, s.save(f)
		}
	}
	return false, nil
}

// AddMilestoneDue appends a milestone with an optional due epoch
// (0 = none) and returns its id; AddMilestone is the no-due form.
func (s *Store) AddMilestoneDue(pid int, text string, due, now int64) (int, bool, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return 0, false, nil
	}
	f, err := s.load()
	if err != nil {
		return 0, false, err
	}
	for i := range f.Projects {
		if f.Projects[i].ID == pid {
			next := 1
			for _, m := range f.Projects[i].Milestones {
				if m.ID >= next {
					next = m.ID + 1
				}
			}
			ms := Milestone{ID: next, Text: text, Created: now}
			if due != 0 {
				d := due
				ms.Due = &d
			}
			f.Projects[i].Milestones = append(f.Projects[i].Milestones, ms)
			return next, true, s.save(f)
		}
	}
	return 0, false, nil
}

// AddMilestone appends a milestone to a project (id = max+1).
func (s *Store) AddMilestone(pid int, text string, now int64) (bool, error) {
	_, ok, err := s.AddMilestoneDue(pid, text, 0, now)
	return ok, err
}

// AddNote appends a note to a project (id = max+1).
func (s *Store) AddNote(pid int, text string, now int64) (bool, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return false, nil
	}
	f, err := s.load()
	if err != nil {
		return false, err
	}
	for i := range f.Projects {
		if f.Projects[i].ID == pid {
			next := 1
			for _, n := range f.Projects[i].Notes {
				if n.ID >= next {
					next = n.ID + 1
				}
			}
			f.Projects[i].Notes = append(f.Projects[i].Notes,
				Note{ID: next, Text: text, Created: now})
			return true, s.save(f)
		}
	}
	return false, nil
}

// SetName renames a project (name rules as in Create: unique,
// 1..40 runes). An empty or duplicate name is rejected with an
// error message, like Create.
func (s *Store) SetName(pid int, name string) (bool, string) {
	name = strings.TrimSpace(name)
	if name == "" {
		return false, "نام پروژه خالیه."
	}
	if len([]rune(name)) > MaxNameRunes {
		return false, "نام پروژه باید حداکثر ۴۰ حرف باشه."
	}
	f, err := s.load()
	if err != nil {
		return false, err.Error()
	}
	for _, p := range f.Projects {
		if p.ID != pid && strings.EqualFold(p.Name, name) {
			return false, "پروژه‌ای با این نام هست."
		}
	}
	for i := range f.Projects {
		if f.Projects[i].ID == pid {
			f.Projects[i].Name = name
			if err := s.save(f); err != nil {
				return false, err.Error()
			}
			return true, ""
		}
	}
	return false, ""
}

// SetDesc replaces a project's description (300 runes max).
func (s *Store) SetDesc(pid int, desc string) (bool, error) {
	f, err := s.load()
	if err != nil {
		return false, err
	}
	for i := range f.Projects {
		if f.Projects[i].ID == pid {
			f.Projects[i].Desc = strings.Join(strings.Fields(strings.TrimSpace(desc)), " ")
			if len([]rune(f.Projects[i].Desc)) > MaxDescRunes {
				f.Projects[i].Desc = string([]rune(f.Projects[i].Desc)[:MaxDescRunes])
			}
			return true, s.save(f)
		}
	}
	return false, nil
}

// ToggleMilestone flips one milestone's done flag.
func (s *Store) ToggleMilestone(pid, mid int) (bool, error) {
	f, err := s.load()
	if err != nil {
		return false, err
	}
	for i := range f.Projects {
		if f.Projects[i].ID == pid {
			for j := range f.Projects[i].Milestones {
				if f.Projects[i].Milestones[j].ID == mid {
					f.Projects[i].Milestones[j].Done = !f.Projects[i].Milestones[j].Done
					return true, s.save(f)
				}
			}
			return false, nil
		}
	}
	return false, nil
}

// DeleteMilestone removes one milestone from a project.
func (s *Store) DeleteMilestone(pid, mid int) (bool, error) {
	f, err := s.load()
	if err != nil {
		return false, err
	}
	for i := range f.Projects {
		if f.Projects[i].ID == pid {
			ms := f.Projects[i].Milestones
			for j := range ms {
				if ms[j].ID == mid {
					f.Projects[i].Milestones = append(ms[:j], ms[j+1:]...)
					return true, s.save(f)
				}
			}
			return false, nil
		}
	}
	return false, nil
}

// DeleteNote removes one note from a project.
func (s *Store) DeleteNote(pid, nid int) (bool, error) {
	f, err := s.load()
	if err != nil {
		return false, err
	}
	for i := range f.Projects {
		if f.Projects[i].ID == pid {
			ns := f.Projects[i].Notes
			for j := range ns {
				if ns[j].ID == nid {
					f.Projects[i].Notes = append(ns[:j], ns[j+1:]...)
					return true, s.save(f)
				}
			}
			return false, nil
		}
	}
	return false, nil
}

// Delete removes a project permanently. When it was the active
// project the active id is cleared (the first remaining project
// becomes active on the next read, like Create's rule).
func (s *Store) Delete(pid int) (bool, error) {
	f, err := s.load()
	if err != nil {
		return false, err
	}
	for i := range f.Projects {
		if f.Projects[i].ID == pid {
			f.Projects = append(f.Projects[:i], f.Projects[i+1:]...)
			if f.ActiveID != nil && *f.ActiveID == pid {
				f.ActiveID = nil
			}
			return true, s.save(f)
		}
	}
	return false, nil
}

// Move swaps a project's order with its neighbour above (-1) or
// below (+1) in the active sort order (Python's move_project:
// archived projects are not neighbours). At either end, or for
// an unknown id, it is a no-op returning false.
func (s *Store) Move(pid, direction int) (bool, error) {
	f, err := s.load()
	if err != nil {
		return false, err
	}
	sorted := Sorted(f.Projects, false)
	idx := -1
	for i, p := range sorted {
		if p.ID == pid {
			idx = i
			break
		}
	}
	if idx < 0 {
		return false, nil
	}
	j := idx + direction
	if j < 0 || j >= len(sorted) {
		return false, nil
	}
	a, b := sorted[idx].Order, sorted[j].Order
	for i := range f.Projects {
		switch f.Projects[i].ID {
		case sorted[idx].ID:
			f.Projects[i].Order = b
		case sorted[j].ID:
			f.Projects[i].Order = a
		}
	}
	return true, s.save(f)
}

// SuggestNext returns the next project to work on: the
// earliest-ordered active project (other than exclude) that still
// has open tasks; it falls back to the earliest active project.
// tasks are TaskRefs; open means status open/queued/running.
func SuggestNext(ps []Project, tasks []TaskRef, exclude int) *Project {
	cands := Sorted(ps, false)
	var filtered []Project
	for _, p := range cands {
		if p.Status == StatusActive && p.ID != exclude {
			filtered = append(filtered, p)
		}
	}
	if len(filtered) == 0 {
		return nil
	}
	for _, p := range filtered {
		if len(OpenTasks(p.ID, tasks)) > 0 {
			cp := p
			return &cp
		}
	}
	cp := filtered[0]
	return &cp
}

// ---------------------------------------------------------------- tasks

// TaskRef is the slice of a task the project math needs. ProjectID
// 0 means unassigned.
type TaskRef struct {
	ID        int
	Text      string
	Status    string // open, queued, running, done
	Priority  string // high, normal, low
	Due       int64
	ProjectID int
	DoneAt    int64
	SubDone   int
	SubTotal  int
	QPos      int
	Pinned    bool
}

// Progress computes (done, total, subsDone, subsTotal, pct) live
// from tasks. pct rounds half-to-even, like Python's round().
func Progress(pid int, tasks []TaskRef) (done, total, subDone, subTotal, pct int) {
	for _, t := range tasks {
		if t.ProjectID != pid {
			continue
		}
		total++
		if t.Status == "done" {
			done++
		}
		subDone += t.SubDone
		subTotal += t.SubTotal
	}
	if total > 0 {
		pct = int(math.RoundToEven(100 * float64(done) / float64(total)))
	}
	return done, total, subDone, subTotal, pct
}

// ProgressBar renders the 10-wide ▰/▱ bar (half-to-even rounding,
// like Python's round()).
func ProgressBar(pct int) string {
	return ProgressBarWidth(pct, 10)
}

// ProgressBarWidth renders the bar with the given width.
func ProgressBarWidth(pct, width int) string {
	full := int(math.RoundToEven(float64(pct) / 100 * float64(width)))
	if full < 0 {
		full = 0
	}
	if full > width {
		full = width
	}
	return strings.Repeat("▰", full) + strings.Repeat("▱", width-full)
}

// OpenTasks returns a project's open/queued/running tasks, sorted
// by (priority rank, due or +inf, id).
func OpenTasks(pid int, tasks []TaskRef) []TaskRef {
	var out []TaskRef
	for _, t := range tasks {
		if t.ProjectID == pid && (t.Status == "open" || t.Status == "queued" || t.Status == "running") {
			out = append(out, t)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		ri, rj := priorityRank(out[i].Priority), priorityRank(out[j].Priority)
		if ri != rj {
			return ri < rj
		}
		di, dj := out[i].Due, out[j].Due
		if di == 0 {
			di = 1e18
		}
		if dj == 0 {
			dj = 1e18
		}
		if di != dj {
			return di < dj
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// RunningTasks returns a project's running tasks by id.
func RunningTasks(pid int, tasks []TaskRef) []TaskRef {
	var out []TaskRef
	for _, t := range tasks {
		if t.ProjectID == pid && t.Status == "running" {
			out = append(out, t)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// QueuedTasks returns a project's queued tasks in dispatch order
// (qpos, id).
func QueuedTasks(pid int, tasks []TaskRef) []TaskRef {
	var out []TaskRef
	for _, t := range tasks {
		if t.ProjectID == pid && t.Status == "queued" {
			out = append(out, t)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].QPos != out[j].QPos {
			return out[i].QPos < out[j].QPos
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func priorityRank(p string) int {
	switch p {
	case "high":
		return 0
	case "low":
		return 2
	default:
		return 1
	}
}

// PriorityEmoji is the priority mark shown before a task line.
func PriorityEmoji(p string) string {
	switch p {
	case "high":
		return "🔴"
	case "low":
		return "🔵"
	default:
		return ""
	}
}

// DueLabel renders the due-date suffix (" 📅 امروز", " 📅 فردا",
// " 📅 ⏰ موعد گذشته", " 📅 1405/09/08", or "" when there is no
// due date), on the Tehran wall clock.
func DueLabel(due int64, now int64) string {
	if due == 0 {
		return ""
	}
	start := shared.TehranDayStart(now)
	if due < start {
		return " 📅 ⏰ موعد گذشته"
	}
	switch day := (due - start) / 86400; day {
	case 0:
		return " 📅 امروز"
	case 1:
		return " 📅 فردا"
	default:
		return " 📅 " + shared.JalaliStr(due, "%Y/%m/%d")
	}
}

// DisplayName renders a project name, or "پروژهٔ #N" for an
// unknown id and "بدون پروژه" for pid 0.
func DisplayName(ps []Project, pid int) string {
	if pid == 0 {
		return "بدون پروژه"
	}
	for _, p := range ps {
		if p.ID == pid {
			return p.Name
		}
	}
	return fmt.Sprintf("پروژهٔ #%d", pid)
}

// ---------------------------------------------------------------- panels

// ProgressMap is per-project progress, keyed by project id.
type ProgressMap map[int][5]int

// Panel renders the 🗂 پروژه‌ها list. running/queued count the
// running/queued tasks per project id; prog holds Progress results.
func Panel(ps []Project, activeID int, prog ProgressMap, running, queued map[int]int, now int64) panels.Panel {
	sorted := Sorted(ps, false)
	var archived []Project
	for _, p := range ps {
		if p.Status == StatusArchived {
			archived = append(archived, p)
		}
	}
	if len(sorted) == 0 && len(archived) == 0 {
		return panels.Panel{
			Text: shared.RLM + "<b>🗂 پروژه‌ها</b>\nهنوز پروژه‌ای نیست.\nبا " +
				shared.Code("/projectnew نام") + " بساز؛ مثلاً " + shared.Code("/projectnew وب‌سایت") + ".",
			Keyboard: panels.Foot(panels.Keyboard{InlineKeyboard: [][]panels.Button{
				{{Text: "➕ پروژه جدید", CallbackData: "pj:new"}},
			}}, "cat:work:tasks"),
		}
	}
	lines := []string{
		fmt.Sprintf("%s<b>🗂 پروژه‌ها (%d)</b>", shared.RLM, len(sorted)),
		"هر پروژه صف جدا داره و صف‌ها هم‌زمان جلو می‌رن.",
	}
	kb := [][]panels.Button{}
	for _, p := range sorted {
		pr := prog[p.ID]
		done, total, _, _, pct := pr[0], pr[1], pr[2], pr[3], pr[4]
		star := ""
		if p.ID == activeID {
			star = "⭐ "
		}
		line := fmt.Sprintf("%s<b>#%d</b> %s — %s · %s %d٪ (%d/%d)",
			star, p.ID, shared.Esc(p.Name), shared.Esc(StatusLabels[p.Status]),
			ProgressBar(pct), pct, done, total)
		if rn := running[p.ID]; rn > 0 {
			line += fmt.Sprintf(" · 🏃 %d در حال اجرا", rn)
		}
		if qn := queued[p.ID]; qn > 0 {
			line += fmt.Sprintf(" · 📋 %d توی صف", qn)
		}
		lines = append(lines, line)
		kb = append(kb, []panels.Button{{Text: fmt.Sprintf("%s🗂 %s — %d٪", star, shared.Truncate(p.Name, 30), pct), CallbackData: fmt.Sprintf("pj:show:%d", p.ID)}})
	}
	if len(archived) > 0 {
		lines = append(lines, fmt.Sprintf("\n<b>🗂 بایگانی‌شده (%d)</b>", len(archived)))
		for _, p := range archived {
			lines = append(lines, fmt.Sprintf("• <s>%s</s>", shared.Esc(p.Name)))
			kb = append(kb, []panels.Button{{Text: fmt.Sprintf("↩️ بازگردانی «%s»", shared.Truncate(p.Name, 25)), CallbackData: fmt.Sprintf("pj:unarch:%d", p.ID)}})
		}
	}
	kb = append(kb, []panels.Button{
		{Text: "➕ پروژه جدید", CallbackData: "pj:new"},
		{Text: "📋 تسک‌ها", CallbackData: "tk:list"},
	})
	return panels.Panel{
		Text:     strings.Join(lines, "\n"),
		Keyboard: panels.Foot(panels.Keyboard{InlineKeyboard: kb}, "cat:work:tasks"),
	}
}

// DetailInput is everything DetailPanel needs.
type DetailInput struct {
	Project  Project
	ActiveID int
	Tasks    []TaskRef // all tasks (filtered inside)
	QueueOn  bool      // master queue AND this project's switch
	Next     *Project  // suggested next project, when 100% done
	Now      int64
}

// DetailPanel renders the detail panel for one project.
func DetailPanel(in DetailInput) panels.Panel {
	p := in.Project
	done, total, sd, st, pct := Progress(p.ID, in.Tasks)
	open := OpenTasks(p.ID, in.Tasks)
	lines := []string{
		fmt.Sprintf("%s<b>🗂 پروژهٔ «%s»</b>", shared.RLM, shared.Esc(p.Name)),
		fmt.Sprintf("وضعیت: <b>%s</b>%s", shared.Esc(StatusLabels[p.Status]),
			map[bool]string{true: " ⭐ <b>پروژهٔ فعال</b>", false: ""}[p.ID == in.ActiveID]),
	}
	if p.Desc != "" {
		lines = append(lines, fmt.Sprintf("📝 %s", shared.Esc(p.Desc)))
	}
	prog := fmt.Sprintf("پیشرفت: %s <b>%d٪</b> (%d از %d تسک", ProgressBar(pct), pct, done, total)
	if st > 0 {
		prog += fmt.Sprintf(" · زیروظیفه %d/%d", sd, st)
	}
	prog += ")"
	lines = append(lines, prog)
	if len(p.Milestones) > 0 {
		mdone := 0
		for _, m := range p.Milestones {
			if m.Done {
				mdone++
			}
		}
		lines = append(lines, fmt.Sprintf("\n<b>🎯 مایل‌استون‌ها (%d/%d)</b>", mdone, len(p.Milestones)))
		for _, m := range p.Milestones {
			mark := "⬜"
			if m.Done {
				mark = "✅"
			}
			due := ""
			if m.Due != nil {
				due = DueLabel(*m.Due, in.Now)
			}
			lines = append(lines, fmt.Sprintf("%s %s%s", mark, shared.Esc(shared.Truncate(m.Text, 70)), due))
		}
	}
	if len(p.Notes) > 0 {
		lines = append(lines, fmt.Sprintf("\n<b>📝 یادداشت‌ها (%d)</b>", len(p.Notes)))
		for _, n := range p.Notes[max(0, len(p.Notes)-3):] {
			lines = append(lines, fmt.Sprintf("• %s", shared.Esc(shared.Truncate(n.Text, 80))))
		}
	}
	rn := RunningTasks(p.ID, in.Tasks)
	qn := QueuedTasks(p.ID, in.Tasks)
	qline := "\n<b>📋 صف پروژه:</b> " + map[bool]string{true: "▶️ فعال", false: "⏸ متوقف"}[in.QueueOn]
	if len(rn) > 0 {
		qline += fmt.Sprintf(" — 🏃 #%d در حال اجرا", rn[0].ID)
	}
	if len(qn) > 0 {
		qline += fmt.Sprintf(" · %d توی صف", len(qn))
	}
	lines = append(lines, qline)
	if len(open) > 0 {
		lines = append(lines, fmt.Sprintf("\n<b>📋 تسک‌های باز (%d)</b>", len(open)))
		for _, t := range open[:min(len(open), 6)] {
			lines = append(lines, fmt.Sprintf("• <b>#%d</b> %s%s — %s",
				t.ID, PriorityEmoji(t.Priority), DueLabel(t.Due, in.Now), shared.Esc(shared.Truncate(t.Text, 60))))
		}
		if len(open) > 6 {
			lines = append(lines, fmt.Sprintf("<i>…و %d تای دیگه</i>", len(open)-6))
		}
	} else {
		lines = append(lines, "\n<i>تسک بازی نداره.</i>")
	}
	if pct == 100 && total > 0 && p.Status == StatusActive {
		suffix := ""
		if in.Next != nil {
			suffix = fmt.Sprintf(" پروژهٔ بعدی: «%s»", shared.Esc(in.Next.Name))
		}
		lines = append(lines, "\n🎉 <b>همهٔ تسک‌های این پروژه تموم شد!</b>"+suffix)
	}
	kb := [][]panels.Button{
		{
			{Text: "⭐ پروژهٔ فعال" + map[bool]string{true: " ✅", false: ""}[p.ID == in.ActiveID], CallbackData: fmt.Sprintf("pj:act:%d", p.ID)},
			{Text: "✏️ تغییر نام", CallbackData: fmt.Sprintf("pj:ren:%d", p.ID)},
			{Text: "📝 توضیح", CallbackData: fmt.Sprintf("pj:desc:%d", p.ID)},
		},
		{
			{Text: "🎯 مایل‌استون جدید", CallbackData: fmt.Sprintf("pj:ms:%d", p.ID)},
			{Text: "📝 یادداشت", CallbackData: fmt.Sprintf("pj:note:%d", p.ID)},
		},
	}
	for _, m := range p.Milestones[:min(len(p.Milestones), 5)] {
		mark := "⬜"
		if m.Done {
			mark = "✅"
		}
		kb = append(kb, []panels.Button{
			{Text: fmt.Sprintf("%s %s", mark, shared.Truncate(m.Text, 28)), CallbackData: fmt.Sprintf("pj:msdone:%d:%d", p.ID, m.ID)},
			{Text: "🗑", CallbackData: fmt.Sprintf("pj:msdel:%d:%d", p.ID, m.ID)},
		})
	}
	for _, n := range p.Notes[max(0, len(p.Notes)-3):] {
		kb = append(kb, []panels.Button{{Text: fmt.Sprintf("🗑 یادداشت «%s»", shared.Truncate(n.Text, 25)), CallbackData: fmt.Sprintf("pj:ndel:%d:%d", p.ID, n.ID)}})
	}
	qbtn := []panels.Button{{Text: "⏸ توقف صف", CallbackData: fmt.Sprintf("pj:qpause:%d", p.ID)}}
	if !in.QueueOn {
		qbtn = []panels.Button{{Text: "▶️ شروع صف پروژه", CallbackData: fmt.Sprintf("pj:qstart:%d", p.ID)}}
	}
	qbtn = append(qbtn, panels.Button{Text: "📋 تسک‌های پروژه", CallbackData: fmt.Sprintf("tk:proj:%s", p.Name)})
	kb = append(kb, qbtn)
	kb = append(kb, []panels.Button{
		{Text: "⏸ متوقف" + map[bool]string{true: " ✅", false: ""}[p.Status == StatusPaused], CallbackData: fmt.Sprintf("pj:st:%d:paused", p.ID)},
		{Text: "✅ تمام‌شده" + map[bool]string{true: " ✅", false: ""}[p.Status == StatusDone], CallbackData: fmt.Sprintf("pj:st:%d:done", p.ID)},
		{Text: "▶️ فعال" + map[bool]string{true: " ✅", false: ""}[p.Status == StatusActive], CallbackData: fmt.Sprintf("pj:st:%d:active", p.ID)},
	})
	kb = append(kb, []panels.Button{
		{Text: "⬆️ بالاتر", CallbackData: fmt.Sprintf("pj:up:%d", p.ID)},
		{Text: "⬇️ پایین‌تر", CallbackData: fmt.Sprintf("pj:down:%d", p.ID)},
	})
	if in.Next != nil && pct == 100 && total > 0 && p.Status == StatusActive {
		kb = append(kb, []panels.Button{{Text: fmt.Sprintf("➡️ برو سراغ «%s»", shared.Truncate(in.Next.Name, 25)), CallbackData: fmt.Sprintf("pj:act:%d", in.Next.ID)}})
	}
	if p.Status == StatusArchived {
		kb = append(kb, []panels.Button{{Text: "↩️ بازگردانی پروژه", CallbackData: fmt.Sprintf("pj:unarch:%d", p.ID)}})
	} else {
		kb = append(kb, []panels.Button{
			{Text: "🗂 آرشیو پروژه", CallbackData: fmt.Sprintf("pj:arch:%d", p.ID)},
			{Text: "🗑 حذف پروژه", CallbackData: fmt.Sprintf("pj:del:%d", p.ID)},
		})
	}
	return panels.Panel{
		Text:     strings.Join(lines, "\n"),
		Keyboard: panels.Foot(panels.Keyboard{InlineKeyboard: kb}, "pj:list"),
	}
}

// ---------------------------------------------------------------- project
// lines for /today, /week and /review

// TodayLines renders the 🗂 پروژه‌ها section of /today: the active
// project and running tasks in other projects. It returns nil
// when there is nothing to show.
func TodayLines(ps []Project, activeID int, tasks []TaskRef, now int64) []string {
	sorted := Sorted(ps, false)
	if len(sorted) == 0 {
		return nil
	}
	lines := []string{"\n<b>🗂 پروژه‌ها</b>"}
	shown := map[int]bool{}
	if activeID != 0 {
		for _, p := range sorted {
			if p.ID == activeID {
				_, total, _, _, pct := Progress(activeID, tasks)
				openN := len(OpenTasks(activeID, tasks))
				lines = append(lines, fmt.Sprintf("⭐ «%s» — %s %d٪ · %d باز",
					shared.Esc(p.Name), ProgressBar(pct), pct, openN))
				shown[activeID] = true
				_ = total
			}
		}
	}
	for _, t := range tasks {
		if t.Status != "running" || t.ProjectID == 0 || shown[t.ProjectID] {
			continue
		}
		for _, p := range sorted {
			if p.ID == t.ProjectID {
				lines = append(lines, fmt.Sprintf("🏃 «%s» — تسک #%d در حال اجراست",
					shared.Esc(p.Name), t.ID))
				shown[t.ProjectID] = true
			}
		}
	}
	if len(lines) == 1 {
		return nil
	}
	return lines
}

// ReviewLines renders the 🗂 پروژه‌ها section of /review: today's
// finished work per project. It returns nil when there is
// nothing to show.
func ReviewLines(ps []Project, tasks []TaskRef, now int64) []string {
	sorted := Sorted(ps, false)
	if len(sorted) == 0 {
		return nil
	}
	start := shared.TehranDayStart(now)
	end := start + 86400
	lines := []string{"\n<b>🗂 پروژه‌ها</b>"}
	anyLine := false
	for _, p := range sorted {
		doneToday := 0
		for _, t := range tasks {
			if t.ProjectID == p.ID && t.Status == "done" && t.DoneAt >= start && t.DoneAt < end {
				doneToday++
			}
		}
		openN := len(OpenTasks(p.ID, tasks))
		if doneToday > 0 {
			_, total, _, _, pct := Progress(p.ID, tasks)
			line := fmt.Sprintf("• «%s» — %d٪", shared.Esc(p.Name), pct)
			if doneToday > 0 {
				line += fmt.Sprintf(" · امروز %d تسک تموم شد", doneToday)
			}
			if openN > 0 {
				line += fmt.Sprintf(" · %d باز", openN)
			}
			lines = append(lines, line)
			anyLine = true
			_ = total
		}
	}
	if !anyLine {
		return nil
	}
	return lines
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

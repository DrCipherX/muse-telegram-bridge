// Package tasks is the Go task store for Muse Bridge.
//
// Design (clean Go, not a port of bot.py): a small file-backed store
// holding tasks, with per-project queues. Each project has its own
// queue and at most one running task; projects advance independently
// and in parallel. The store file is the same JSON envelope the
// Python bridge writes ({"next_id": N, "tasks": [...]}), but field
// types are Go-native (project lanes are string keys, priority is an
// int, subtasks are parallel text/done arrays). Task.UnmarshalJSON
// still accepts the Python shapes at load (string priority, numeric
// project_id, "subs"), so a restored Python-era file loads instead
// of bricking startup; Go always writes its own shapes back.
//
// Observable behaviour preserved:
//   - statuses open | queued | running | done
//   - one running task per project (unassigned tasks are their own lane)
//   - completing a recurring task spawns its next occurrence
//     (daily / weekly / monthly, monthly clamps to month-end, and the
//     next due is always stepped forward past now — a stale due never
//     spawns a past occurrence)
//   - completing an already-done task spawns nothing (idempotent)
//   - a running task with no progress for 30 minutes is re-dispatched
//     exactly once (watchdog)
//   - pinned tasks sort first; done tasks older than 30 days move to
//     the archive and can be restored as open tasks
package tasks

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"musebridge/shared"
)

// Status is a task lifecycle state.
type Status string

const (
	StatusOpen    Status = "open"
	StatusQueued  Status = "queued"
	StatusRunning Status = "running"
	StatusDone    Status = "done"
)

// Repeat kinds for recurring tasks.
const (
	RepeatNone    = ""
	RepeatDaily   = "daily"
	RepeatWeekly  = "weekly"
	RepeatMonthly = "monthly"
)

// Priority levels (0 none, 1 low, 2 normal, 3 high).
const (
	PriorityNone   = 0
	PriorityLow    = 1
	PriorityNormal = 2
	PriorityHigh   = 3
)

// TehranOffset is Asia/Tehran (UTC+3:30) in seconds; the VM clock is
// UTC, and due dates / month steps are computed on the Tehran wall
// clock, so a due at 23:00 UTC lands on the next Tehran day.
const TehranOffset = 12600

// ArchiveAfterDays is the age after which a done task moves to the archive.
const ArchiveAfterDays = 30

// Task is one unit of work. ProjectID "" means unassigned.
// Project is the legacy Python project label ("project" string);
// ProjectID is the lane key. Subtasks/SubtasksDone are the Go
// shape; Python's "subs" ([{"text","done"}]) maps onto them on load.
type Task struct {
	ID           int      `json:"id"`
	Text         string   `json:"text"`
	Status       Status   `json:"status"`
	ProjectID    string   `json:"project_id,omitempty"`
	Project      string   `json:"project,omitempty"`  // legacy Python label, preserved on round-trip
	Priority     int      `json:"priority,omitempty"` // 0 none, 1 low, 2 normal, 3 high
	Due          int64    `json:"due,omitempty"`      // unix seconds, 0 = none
	Repeat       string   `json:"repeat,omitempty"`
	Subtasks     []string `json:"subtasks,omitempty"`
	SubtasksDone []bool   `json:"subtasks_done,omitempty"`
	Created      int64    `json:"created"`
	Source       string   `json:"source,omitempty"`
	DispatchedAt int64    `json:"dispatched_at,omitempty"`
	Redispatched bool     `json:"redisp,omitempty"`
	Qpos         int      `json:"qpos,omitempty"`    // position in its lane's queue, 0 = not queued
	DoneAt       int64    `json:"done_at,omitempty"` // when the task was completed, 0 = none
	ArchivedAt   int64    `json:"archived_at,omitempty"`
	Pinned       bool     `json:"pinned,omitempty"`
}

// UnmarshalJSON accepts both the Go-native shape and the shape the
// Python bridge writes: project_id as an int, priority as a string
// ("high"/"normal"/"low"), "subs" instead of the parallel subtask
// arrays, a legacy "project" label, and float timestamps
// (1796106600.0). Without this, one Python-written tasks.json
// bricked the whole engine (Bot.Open failed on every record).
func (t *Task) UnmarshalJSON(b []byte) error {
	var aux struct {
		ID           shared.FlexInt64 `json:"id"`
		Text         string           `json:"text"`
		Status       Status           `json:"status"`
		ProjectID    any              `json:"project_id"`
		Project      string           `json:"project"`
		Priority     any              `json:"priority"`
		Due          shared.FlexInt64 `json:"due"`
		Repeat       string           `json:"repeat"`
		Subtasks     []string         `json:"subtasks"`
		SubtasksDone []bool           `json:"subtasks_done"`
		Created      shared.FlexInt64 `json:"created"`
		Source       string           `json:"source"`
		DispatchedAt shared.FlexInt64 `json:"dispatched_at"`
		Redispatched bool             `json:"redisp"`
		Qpos         shared.FlexInt64 `json:"qpos"`
		DoneAt       shared.FlexInt64 `json:"done_at"`
		ArchivedAt   shared.FlexInt64 `json:"archived_at"`
		Pinned       bool             `json:"pinned"`
		Subs         []struct {
			Text string `json:"text"`
			Done bool   `json:"done"`
		} `json:"subs"`
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	if err := json.Unmarshal(b, &aux); err != nil {
		return err
	}
	*t = Task{
		ID:           int(aux.ID),
		Text:         aux.Text,
		Status:       aux.Status,
		Project:      aux.Project,
		Due:          int64(aux.Due),
		Repeat:       aux.Repeat,
		Subtasks:     aux.Subtasks,
		SubtasksDone: aux.SubtasksDone,
		Created:      int64(aux.Created),
		Source:       aux.Source,
		DispatchedAt: int64(aux.DispatchedAt),
		Redispatched: aux.Redispatched,
		Qpos:         int(aux.Qpos),
		DoneAt:       int64(aux.DoneAt),
		ArchivedAt:   int64(aux.ArchivedAt),
		Pinned:       aux.Pinned,
	}
	if _, ok := raw["project_id"]; ok {
		t.ProjectID = flexValueString(aux.ProjectID)
	}
	if _, ok := raw["priority"]; ok {
		t.Priority = flexValuePriority(aux.Priority)
	}
	if len(aux.Subs) > 0 {
		t.Subtasks = make([]string, 0, len(aux.Subs))
		t.SubtasksDone = make([]bool, 0, len(aux.Subs))
		for _, s := range aux.Subs {
			t.Subtasks = append(t.Subtasks, s.Text)
			t.SubtasksDone = append(t.SubtasksDone, s.Done)
		}
	}
	return nil
}

// flexValueString decodes a project_id decoded as any: a string
// passes through, a JSON number becomes its integer spelling.
func flexValueString(v any) string {
	switch n := v.(type) {
	case nil:
		return ""
	case string:
		return n
	case float64:
		return strconv.FormatInt(int64(n), 10)
	case json.Number:
		if i, err := n.Int64(); err == nil {
			return strconv.FormatInt(i, 10)
		}
		return n.String()
	default:
		return fmt.Sprintf("%v", v)
	}
}

// flexValuePriority decodes a priority decoded as any: a number
// passes through, a word maps to the int priority.
func flexValuePriority(v any) int {
	switch n := v.(type) {
	case nil:
		return 0
	case float64:
		return int(n)
	case json.Number:
		if i, err := n.Int64(); err == nil {
			return int(i)
		}
		return PriorityNormal
	case string:
		switch strings.ToLower(strings.TrimSpace(n)) {
		case "high", "بالا":
			return PriorityHigh
		case "low", "کم":
			return PriorityLow
		case "none", "":
			return 0
		default:
			return PriorityNormal
		}
	default:
		return PriorityNormal
	}
}

// fileData.UnmarshalJSON tolerates a float next_id (Python-written).
func (d *fileData) UnmarshalJSON(b []byte) error {
	var aux struct {
		NextID shared.FlexInt64 `json:"next_id"`
		Tasks  []*Task          `json:"tasks"`
	}
	if err := json.Unmarshal(b, &aux); err != nil {
		return err
	}
	d.NextID = int(aux.NextID)
	d.Tasks = aux.Tasks
	return nil
}

type fileData struct {
	NextID int     `json:"next_id"`
	Tasks  []*Task `json:"tasks"`
}

// Store is a mutex-guarded, file-backed task store.
type Store struct {
	mu   sync.Mutex
	path string
	data fileData
}

func (s *Store) loadLocked() error {
	b, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		s.data = fileData{NextID: 1, Tasks: nil}
		return nil
	}
	if err != nil {
		return err
	}
	var d fileData
	if err := json.Unmarshal(b, &d); err != nil {
		return fmt.Errorf("tasks: corrupt %s: %w", s.path, err)
	}
	if d.NextID < 1 {
		d.NextID = 1
	}
	// Never reuse an id: a file whose stored next_id is below
	// the largest live id (missing/0 after a bad merge) would
	// hand out an id that already exists.
	for _, t := range d.Tasks {
		if t != nil && t.ID+1 > d.NextID {
			d.NextID = t.ID + 1
		}
	}
	if d.Tasks == nil {
		d.Tasks = nil
	}
	s.data = d
	return nil
}

// Open loads (or creates) the store at path.
func Open(path string) (*Store, error) {
	s := &Store{path: path}
	if err := s.loadLocked(); err != nil {
		return nil, err
	}
	return s, nil
}

// atomicWriteJSON writes v as JSON to path via a temp file + rename.
func atomicWriteJSON(path string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".tasks-*.tmp")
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
	if err := os.Chmod(tmpName, 0o600); err != nil {
		os.Remove(tmpName)
		return err
	}
	return os.Rename(tmpName, path)
}

// saveLocked writes atomically (temp file + rename). A nil task
// list marshals as "tasks":null, which Python's load_tasks()
// returns as None and then crashes iterating — normalise to [].
func (s *Store) saveLocked() error {
	if s.data.Tasks == nil {
		s.data.Tasks = []*Task{}
	}
	return atomicWriteJSON(s.path, s.data)
}

// SetProject moves a task to another project ("": unassigned).
func (s *Store) SetProject(id int, projectID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, t := range s.data.Tasks {
		if t.ID == id {
			t.ProjectID = projectID
			return s.saveLocked()
		}
	}
	return fmt.Errorf("tasks: no task #%d", id)
}

// Add creates a new open task.
func (s *Store) Add(text, projectID, source string, now time.Time) (*Task, error) {
	if text == "" {
		return nil, errors.New("tasks: empty text")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	t := &Task{
		ID:        s.data.NextID,
		Text:      text,
		Status:    StatusOpen,
		ProjectID: projectID,
		Created:   now.Unix(),
		Source:    source,
	}
	s.data.NextID++
	s.data.Tasks = append(s.data.Tasks, t)
	if err := s.saveLocked(); err != nil {
		return nil, err
	}
	return t, nil
}

// Get returns a copy of the task with id, or nil.
func (s *Store) Get(id int) *Task {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, t := range s.data.Tasks {
		if t.ID == id {
			c := *t
			return &c
		}
	}
	return nil
}

// All returns copies of every task, ordered by id.
func (s *Store) All() []*Task {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*Task, 0, len(s.data.Tasks))
	for _, t := range s.data.Tasks {
		c := *t
		out = append(out, &c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// ByStatus returns copies with the given status, ordered by id.
func (s *Store) ByStatus(st Status) []*Task {
	all := s.All()
	out := all[:0]
	for _, t := range all {
		if t.Status == st {
			out = append(out, t)
		}
	}
	return out
}

// update applies fn to the stored task with id and persists.
func (s *Store) update(id int, fn func(*Task) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, t := range s.data.Tasks {
		if t.ID == id {
			if err := fn(t); err != nil {
				return err
			}
			return s.saveLocked()
		}
	}
	return fmt.Errorf("tasks: no task #%d", id)
}

// Delete removes a task permanently (Python's tk:delok: filter
// it out of the list). A queued task's lane is renumbered so no
// gap is left behind.
func (s *Store) Delete(id int) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, t := range s.data.Tasks {
		if t.ID == id {
			pid := t.ProjectID
			s.data.Tasks = append(s.data.Tasks[:i], s.data.Tasks[i+1:]...)
			s.renumberLaneLocked(pid)
			return true, s.saveLocked()
		}
	}
	return false, nil
}

// SetStatus moves a task to a new status.
func (s *Store) SetStatus(id int, st Status) error {
	return s.update(id, func(t *Task) error { t.Status = st; return nil })
}

// Enqueue moves an open task to the end of its project's queue.
// Queue order is enqueue order, not creation order: a task created
// later but enqueued first runs first.
func (s *Store) Enqueue(id int) error {
	return s.update(id, func(t *Task) error {
		if t.Status != StatusOpen {
			return fmt.Errorf("tasks: #%d is %s, cannot queue", id, t.Status)
		}
		t.Status = StatusQueued
		n := 0
		for _, o := range s.data.Tasks {
			if o != t && o.ProjectID == t.ProjectID && o.Status == StatusQueued {
				n++
			}
		}
		t.Qpos = n + 1
		return nil
	})
}

// laneQueueLocked returns the queued tasks of a lane in dispatch
// order (queue position, then id). Caller holds s.mu.
func laneQueueLocked(tasks []*Task, projectID string) []*Task {
	var q []*Task
	for _, t := range tasks {
		if t.ProjectID == projectID && t.Status == StatusQueued {
			q = append(q, t)
		}
	}
	sort.Slice(q, func(i, j int) bool {
		if q[i].Qpos != q[j].Qpos {
			return q[i].Qpos < q[j].Qpos
		}
		return q[i].ID < q[j].ID
	})
	return q
}

// renumberLaneLocked reassigns queue positions 1..n in dispatch
// order, closing gaps left by dispatch or removal. Caller holds s.mu.
func (s *Store) renumberLaneLocked(projectID string) {
	for i, t := range laneQueueLocked(s.data.Tasks, projectID) {
		t.Qpos = i + 1
	}
}

// dispatchLocked starts the next queued task of a lane, or returns
// nil when the lane is busy or its queue is empty. Lanes never block
// each other. Caller holds s.mu and persists.
func (s *Store) dispatchLocked(projectID string, now time.Time) *Task {
	if s.runningInLocked(projectID) {
		return nil
	}
	q := laneQueueLocked(s.data.Tasks, projectID)
	if len(q) == 0 {
		return nil
	}
	t := q[0]
	t.Status = StatusRunning
	t.DispatchedAt = now.Unix()
	t.Redispatched = false
	t.Qpos = 0
	s.renumberLaneLocked(projectID)
	c := *t
	return &c
}

// NextQueued returns the oldest queued task of the project lane that
// has no running task, and marks it running. Returns nil if the lane
// is busy or its queue is empty. Lanes never block each other.
func (s *Store) NextQueued(projectID string, now time.Time) (*Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.dispatchLocked(projectID, now)
	if next == nil {
		return nil, nil
	}
	if err := s.saveLocked(); err != nil {
		return nil, err
	}
	return next, nil
}

// MoveToFront moves a queued task to the head of its own lane's
// queue. Other lanes are untouched.
func (s *Store) MoveToFront(id int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var tgt *Task
	for _, t := range s.data.Tasks {
		if t.ID == id && t.Status == StatusQueued {
			tgt = t
		}
	}
	if tgt == nil {
		return fmt.Errorf("tasks: #%d is not queued", id)
	}
	q := laneQueueLocked(s.data.Tasks, tgt.ProjectID)
	ordered := []*Task{tgt}
	for _, t := range q {
		if t != tgt {
			ordered = append(ordered, t)
		}
	}
	for i, t := range ordered {
		t.Qpos = i + 1
	}
	return s.saveLocked()
}

// RemoveFromQueue takes a queued task back to open. Its lane's
// remaining queue is renumbered.
func (s *Store) RemoveFromQueue(id int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var lane string
	found := false
	for _, t := range s.data.Tasks {
		if t.ID == id && t.Status == StatusQueued {
			t.Status = StatusOpen
			t.Qpos = 0
			lane = t.ProjectID
			found = true
		}
	}
	if !found {
		return fmt.Errorf("tasks: #%d is not queued", id)
	}
	s.renumberLaneLocked(lane)
	return s.saveLocked()
}

// ClearQueue takes every queued task back to open and returns how
// many were cleared.
func (s *Store) ClearQueue() (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, t := range s.data.Tasks {
		if t.Status == StatusQueued {
			t.Status = StatusOpen
			t.Qpos = 0
			n++
		}
	}
	if n == 0 {
		return 0, nil
	}
	return n, s.saveLocked()
}

// TaskDone completes a task and advances ITS project's queue: if a
// task waits in the same lane it starts running; other lanes are
// untouched. It returns the newly dispatched task, or nil when the
// lane has nothing waiting. Completing an already-done task still
// nudges its lane forward but spawns nothing.
func (s *Store) TaskDone(id int, now time.Time) (*Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var lane string
	found := false
	for _, t := range s.data.Tasks {
		if t.ID != id {
			continue
		}
		found = true
		lane = t.ProjectID
		if t.Status != StatusDone {
			s.completeLocked(t, now)
		}
		break
	}
	if !found {
		return nil, fmt.Errorf("tasks: no task #%d", id)
	}
	s.renumberLaneLocked(lane)
	next := s.dispatchLocked(lane, now)
	if err := s.saveLocked(); err != nil {
		return nil, err
	}
	return next, nil
}

// runningInLocked reports whether any task of this project lane is running.
func (s *Store) runningInLocked(projectID string) bool {
	for _, t := range s.data.Tasks {
		if t.ProjectID == projectID && t.Status == StatusRunning {
			return true
		}
	}
	return false
}

// completeLocked marks t done and, when it repeats, spawns its next
// occurrence as a fresh open task: same text/project/priority/repeat,
// subtasks copied unchecked, due always set to the next occurrence
// (from now when the original has no due). Caller holds s.mu and
// persists. It returns the spawned task or nil.
func (s *Store) completeLocked(t *Task, now time.Time) *Task {
	t.Status = StatusDone
	t.DoneAt = now.Unix()
	t.Qpos = 0
	t.DispatchedAt = 0
	t.Redispatched = false
	if t.Repeat == RepeatNone {
		return nil
	}
	nt := &Task{
		ID:        s.data.NextID,
		Text:      t.Text,
		Status:    StatusOpen,
		ProjectID: t.ProjectID,
		Priority:  t.Priority,
		Repeat:    t.Repeat,
		Due:       nextOccurrence(t, now).Unix(),
		Created:   now.Unix(),
		Source:    t.Source,
	}
	if len(t.Subtasks) > 0 {
		nt.Subtasks = append([]string(nil), t.Subtasks...)
		nt.SubtasksDone = make([]bool, len(t.Subtasks))
	}
	s.data.NextID++
	s.data.Tasks = append(s.data.Tasks, nt)
	return nt
}

// Complete marks a task done. If it repeats, the next occurrence is
// spawned as a fresh open task (monthly clamps to the end of the
// month). Completing an already-done task is a no-op and spawns
// nothing — this is the idempotency guard against double dispatch.
func (s *Store) Complete(id int, now time.Time) (*Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, t := range s.data.Tasks {
		if t.ID != id {
			continue
		}
		if t.Status == StatusDone {
			c := *t
			return &c, nil
		}
		s.completeLocked(t, now)
		if err := s.saveLocked(); err != nil {
			return nil, err
		}
		c := *t
		return &c, nil
	}
	return nil, fmt.Errorf("tasks: no task #%d", id)
}

// nextOccurrence computes the next due time for a recurring task: the
// first occurrence strictly after now, stepping from the previous
// due (or from now when there is no due date). A stale due never
// spawns a past occurrence: a daily task due Nov 1 completed on
// Dec 1 rolls to Dec 2, not Nov 2.
func nextOccurrence(t *Task, now time.Time) time.Time {
	base := now.Unix()
	if t.Due != 0 {
		base = t.Due
	}
	nowUnix := now.Unix()
	switch t.Repeat {
	case RepeatDaily:
		return time.Unix(stepForwardSecs(base, 86400, nowUnix), 0)
	case RepeatWeekly:
		return time.Unix(stepForwardSecs(base, 7*86400, nowUnix), 0)
	case RepeatMonthly:
		next := base
		for i := 0; i < 1200; i++ { // safety bound: 100 years of months
			next = addMonthTehran(next)
			if next > nowUnix {
				return time.Unix(next, 0)
			}
		}
		return time.Unix(next, 0)
	default:
		return time.Unix(base, 0)
	}
}

// stepForwardSecs returns the first base + k*step strictly after now
// (k >= 1), computed arithmetically instead of looping.
func stepForwardSecs(base, step, now int64) int64 {
	next := base + step
	if next > now {
		return next
	}
	k := (now-base)/step + 1
	if k < 1 {
		k = 1
	}
	return base + k*step
}

// daysInMonth reports the length of a month (Gregorian calendar).
func daysInMonth(y, m int) int {
	// Day 0 of the next month is the last day of this month.
	return time.Date(y, time.Month(m)+1, 0, 0, 0, 0, 0, time.UTC).Day()
}

// addMonthTehran adds one calendar month to an epoch, keeping the
// same day-of-month clamped to the target month's length, on the
// Tehran wall clock: Jan 31 -> Feb 28, Feb 28 -> Mar 28 (the day
// stays clamped once it has clamped — it does not jump back to 31).
func addMonthTehran(epoch int64) int64 {
	tm := time.Unix(epoch+TehranOffset, 0).UTC()
	y, m, d := tm.Date()
	m++
	if m > 12 {
		m = 1
		y++
	}
	if last := daysInMonth(y, int(m)); d > last {
		d = last
	}
	return time.Date(y, m, d, tm.Hour(), tm.Minute(), tm.Second(), 0,
		time.UTC).Unix() - TehranOffset
}

// Progress returns (done, total) for a project lane.
func (s *Store) Progress(projectID string) (done, total int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, t := range s.data.Tasks {
		if t.ProjectID != projectID {
			continue
		}
		total++
		if t.Status == StatusDone {
			done++
		}
	}
	return done, total
}

// Stuck returns running tasks dispatched more than 30 minutes ago
// that have never been re-dispatched, and marks them re-dispatched.
// The caller re-sends each one once; the store never re-dispatches
// the same task twice.
func (s *Store) Stuck(now time.Time) ([]*Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []*Task
	changed := false
	for _, t := range s.data.Tasks {
		if t.Status != StatusRunning || t.Redispatched {
			continue
		}
		if now.Unix()-t.DispatchedAt > 1800 {
			t.Redispatched = true
			t.DispatchedAt = now.Unix()
			c := *t
			out = append(out, &c)
			changed = true
		}
	}
	if changed {
		if err := s.saveLocked(); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// Lanes returns the project lanes ("" first = unassigned) that have
// a running or queued task, in first-seen order.
func (s *Store) Lanes() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var lanes []string
	seen := map[string]bool{}
	for _, t := range s.data.Tasks {
		if t.Status != StatusRunning && t.Status != StatusQueued {
			continue
		}
		if !seen[t.ProjectID] {
			seen[t.ProjectID] = true
			lanes = append(lanes, t.ProjectID)
		}
	}
	return lanes
}

// TogglePin flips a task's pinned flag and returns the new value.
// Pinned tasks sort first in List.
func (s *Store) TogglePin(id int) (bool, error) {
	var pinned bool
	err := s.update(id, func(t *Task) error {
		t.Pinned = !t.Pinned
		pinned = t.Pinned
		return nil
	})
	return pinned, err
}

// SetPriority sets a task's priority (0 none, 1 low, 2 normal, 3 high).
func (s *Store) SetPriority(id, priority int) error {
	if priority < PriorityNone || priority > PriorityHigh {
		return fmt.Errorf("tasks: bad priority %d", priority)
	}
	return s.update(id, func(t *Task) error {
		t.Priority = priority
		return nil
	})
}

// SetRepeat sets a task's repeat kind: "", "daily", "weekly" or "monthly".
func (s *Store) SetRepeat(id int, repeat string) error {
	switch repeat {
	case RepeatNone, RepeatDaily, RepeatWeekly, RepeatMonthly:
	default:
		return fmt.Errorf("tasks: bad repeat %q", repeat)
	}
	return s.update(id, func(t *Task) error {
		t.Repeat = repeat
		return nil
	})
}

// SetDue sets a task's due date as a unix epoch; 0 clears it.
func (s *Store) SetDue(id int, due int64) error {
	return s.update(id, func(t *Task) error {
		t.Due = due
		return nil
	})
}

// AddSubtask appends a checklist item to a task. The text is cut to
// 120 characters. It returns the new subtask count.
func (s *Store) AddSubtask(id int, text string) (int, error) {
	var n int
	err := s.update(id, func(t *Task) error {
		r := []rune(text)
		if len(r) > 120 {
			r = r[:120]
		}
		t.Subtasks = append(t.Subtasks, string(r))
		t.SubtasksDone = append(t.SubtasksDone, false)
		n = len(t.Subtasks)
		return nil
	})
	return n, err
}

// ToggleSubtask flips a subtask's done flag and returns the new
// value. An out-of-range index is an error and changes nothing.
func (s *Store) ToggleSubtask(id, idx int) (bool, error) {
	var done bool
	err := s.update(id, func(t *Task) error {
		if idx < 0 || idx >= len(t.Subtasks) || idx >= len(t.SubtasksDone) {
			return fmt.Errorf("tasks: #%d has no subtask %d", id, idx)
		}
		t.SubtasksDone[idx] = !t.SubtasksDone[idx]
		done = t.SubtasksDone[idx]
		return nil
	})
	return done, err
}

// SubtaskProgress returns (done, total) for a task's checklist.
func (t *Task) SubtaskProgress() (done, total int) {
	total = len(t.Subtasks)
	for _, d := range t.SubtasksDone {
		if d {
			done++
		}
	}
	return done, total
}

func statusRank(st Status) int {
	switch st {
	case StatusRunning:
		return 0
	case StatusQueued:
		return 1
	case StatusOpen:
		return 2
	default:
		return 3
	}
}

func priorityRank(p int) int {
	switch p {
	case PriorityHigh:
		return 0
	case PriorityLow:
		return 2
	default: // none and normal sort as normal
		return 1
	}
}

const noDue = int64(1_000_000_000_000_000_000) // sorts after any real due date

// sortTasksForList orders tasks the way the task list shows them:
// pinned first, then the active project's tasks, then running,
// queued, open, done; open tasks by priority then due date, queued
// ones by queue position, ties by id.
func sortTasksForList(tasks []*Task, activeProject string) {
	sort.SliceStable(tasks, func(i, j int) bool {
		a, b := tasks[i], tasks[j]
		if a.Pinned != b.Pinned {
			return a.Pinned
		}
		aAct := activeProject != "" && a.ProjectID == activeProject
		bAct := activeProject != "" && b.ProjectID == activeProject
		if aAct != bAct {
			return aAct
		}
		if ra, rb := statusRank(a.Status), statusRank(b.Status); ra != rb {
			return ra < rb
		}
		if a.Status == StatusOpen {
			if pa, pb := priorityRank(a.Priority), priorityRank(b.Priority); pa != pb {
				return pa < pb
			}
			da, db := a.Due, b.Due
			if da == 0 {
				da = noDue
			}
			if db == 0 {
				db = noDue
			}
			if da != db {
				return da < db
			}
			return a.ID < b.ID
		}
		if a.Qpos != b.Qpos {
			return a.Qpos < b.Qpos
		}
		return a.ID < b.ID
	})
}

// List returns copies of all tasks in list order (see
// sortTasksForList). Pass "" for no active project.
func (s *Store) List(activeProject string) []*Task {
	all := s.All()
	sortTasksForList(all, activeProject)
	return all
}

// ---------------------------------------------------------------- archive

// Archive is the file-backed store for archived tasks
// (archive.json: {"items": [...]}).
type Archive struct {
	mu    sync.Mutex
	path  string
	items []*Task
}

type archiveFile struct {
	Items []*Task `json:"items"`
}

// OpenArchive loads (or creates) the archive at path.
func OpenArchive(path string) (*Archive, error) {
	a := &Archive{path: path}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return a, nil
	}
	if err != nil {
		return nil, err
	}
	var d archiveFile
	if err := json.Unmarshal(b, &d); err != nil {
		return nil, fmt.Errorf("tasks: corrupt %s: %w", path, err)
	}
	a.items = d.Items
	return a, nil
}

func (a *Archive) saveLocked() error {
	items := a.items
	if items == nil {
		items = []*Task{}
	}
	return atomicWriteJSON(a.path, archiveFile{Items: items})
}

// Items returns copies of the archived tasks in archive order.
func (a *Archive) Items() []*Task {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]*Task, 0, len(a.items))
	for _, t := range a.items {
		c := *t
		out = append(out, &c)
	}
	return out
}

// Len returns the number of archived tasks.
func (a *Archive) Len() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.items)
}

// ArchiveOld moves done tasks older than ArchiveAfterDays (30) into
// the archive. Age is measured from done_at, falling back to created
// for tasks completed before done_at was recorded. It returns how
// many tasks moved and is idempotent: a second call moves nothing.
func (s *Store) ArchiveOld(a *Archive, now time.Time) (int, error) {
	cutoff := now.AddDate(0, 0, -ArchiveAfterDays).Unix()
	s.mu.Lock()
	defer s.mu.Unlock()
	a.mu.Lock()
	defer a.mu.Unlock()
	var keep []*Task
	moved := 0
	for _, t := range s.data.Tasks {
		stamp := t.DoneAt
		if stamp == 0 {
			stamp = t.Created
		}
		if t.Status == StatusDone && stamp < cutoff {
			c := *t
			c.ArchivedAt = now.Unix()
			a.items = append(a.items, &c)
			moved++
		} else {
			keep = append(keep, t)
		}
	}
	if moved == 0 {
		return 0, nil
	}
	if err := a.saveLocked(); err != nil {
		return 0, err
	}
	orig := s.data.Tasks
	s.data.Tasks = keep
	if err := s.saveLocked(); err != nil {
		// Roll the archive append back: the tasks are still in
		// the list, so leaving them in the archive too would
		// archive them twice on the next run.
		a.items = a.items[:len(a.items)-moved]
		_ = a.saveLocked()
		s.data.Tasks = orig
		return 0, err
	}
	return moved, nil
}

// Restore moves one archived task back to the open list, clearing its
// done and archived stamps. The task store is saved BEFORE the
// archive: the old order (archive first) deleted the task from
// both files when the second save failed. A live task with the
// same id gets the restored copy a fresh id, and NextID is bumped
// past it, so a later Add can never reuse the id.
func (s *Store) Restore(a *Archive, id int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	a.mu.Lock()
	defer a.mu.Unlock()
	for i, t := range a.items {
		if t.ID != id {
			continue
		}
		// Work on a copy: mutating the archived pointer before
		// both saves succeed would corrupt the in-memory archive
		// if a save fails midway.
		c := *t
		for _, live := range s.data.Tasks {
			if live.ID == c.ID {
				c.ID = s.data.NextID
				break
			}
		}
		if c.ID+1 > s.data.NextID {
			s.data.NextID = c.ID + 1
		}
		c.Status = StatusOpen
		c.DoneAt = 0
		c.ArchivedAt = 0
		s.data.Tasks = append(s.data.Tasks, &c)
		if err := s.saveLocked(); err != nil {
			s.data.Tasks = s.data.Tasks[:len(s.data.Tasks)-1]
			return err
		}
		a.items = append(a.items[:i], a.items[i+1:]...)
		if err := a.saveLocked(); err != nil {
			// Task is safely in both places now; the archive
			// entry will be dropped on the next restore pass
			// rather than the task being lost.
			return err
		}
		return nil
	}
	return fmt.Errorf("tasks: no archived task #%d", id)
}

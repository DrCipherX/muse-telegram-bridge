package tasks

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func tmpStore(t *testing.T) (*Store, string) {
	t.Helper()
	dir := t.TempDir()
	s, err := Open(filepath.Join(dir, "tasks.json"))
	if err != nil {
		t.Fatal(err)
	}
	return s, dir
}

func TestAddAndGet(t *testing.T) {
	s, _ := tmpStore(t)
	now := time.Unix(1796130000, 0)
	ta, err := s.Add("خرید شیر", "", "chat", now)
	if err != nil {
		t.Fatal(err)
	}
	if ta.ID != 1 || ta.Status != StatusOpen {
		t.Fatalf("bad task: %+v", ta)
	}
	got := s.Get(1)
	if got == nil || got.Text != "خرید شیر" {
		t.Fatalf("get failed: %+v", got)
	}
	if s.Get(99) != nil {
		t.Fatal("missing task should be nil")
	}
}

func TestPerProjectQueuesRunInParallel(t *testing.T) {
	s, _ := tmpStore(t)
	now := time.Unix(1796130000, 0)
	a, _ := s.Add("کار الف ۱", "proj-a", "chat", now)
	b, _ := s.Add("کار ب ۱", "proj-b", "chat", now)
	c, _ := s.Add("کار الف ۲", "proj-a", "chat", now)
	for _, id := range []int{a.ID, b.ID, c.ID} {
		if err := s.Enqueue(id); err != nil {
			t.Fatal(err)
		}
	}
	// Both lanes advance at once.
	na, err := s.NextQueued("proj-a", now)
	if err != nil || na == nil || na.ID != a.ID {
		t.Fatalf("lane A first: %+v %v", na, err)
	}
	nb, err := s.NextQueued("proj-b", now)
	if err != nil || nb == nil || nb.ID != b.ID {
		t.Fatalf("lane B first: %+v %v", nb, err)
	}
	// Lane A is busy: second task waits.
	if n, _ := s.NextQueued("proj-a", now); n != nil {
		t.Fatalf("busy lane must not dispatch: %+v", n)
	}
	// Finishing A unblocks its second task, B unaffected.
	if _, err := s.Complete(a.ID, now); err != nil {
		t.Fatal(err)
	}
	nc, err := s.NextQueued("proj-a", now)
	if err != nil || nc == nil || nc.ID != c.ID {
		t.Fatalf("lane A second: %+v %v", nc, err)
	}
}

func TestCompleteIsIdempotent(t *testing.T) {
	s, _ := tmpStore(t)
	now := time.Unix(1796130000, 0)
	ta, _ := s.Add("تکرار روزانه", "", "chat", now)
	// Make it recurring daily with a due date.
	if err := s.update(ta.ID, func(x *Task) error {
		x.Repeat = RepeatDaily
		x.Due = now.Unix()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Complete(ta.ID, now); err != nil {
		t.Fatal(err)
	}
	n := len(s.All())
	if n != 2 {
		t.Fatalf("expected spawned next occurrence, got %d tasks", n)
	}
	// Completing again must NOT spawn a duplicate.
	if _, err := s.Complete(ta.ID, now); err != nil {
		t.Fatal(err)
	}
	if len(s.All()) != 2 {
		t.Fatalf("double complete spawned a duplicate: %d tasks", len(s.All()))
	}
}

func TestMonthlyClampsToMonthEnd(t *testing.T) {
	s, _ := tmpStore(t)
	// Prompt completion: Jan 31 -> Feb 28 (2026 is not a leap year).
	now := time.Date(2026, 2, 1, 9, 0, 0, 0, time.UTC)
	ta, _ := s.Add("ماهانه", "", "chat", now)
	due := time.Date(2026, 1, 31, 9, 0, 0, 0, time.UTC)
	if err := s.update(ta.ID, func(x *Task) error {
		x.Repeat = RepeatMonthly
		x.Due = due.Unix()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Complete(ta.ID, now); err != nil {
		t.Fatal(err)
	}
	var spawned *Task
	for _, x := range s.All() {
		if x.ID != ta.ID {
			spawned = x
		}
	}
	if spawned == nil {
		t.Fatal("no spawned task")
	}
	got := time.Unix(spawned.Due, 0).UTC()
	if got.Day() != 28 || got.Month() != time.February || got.Year() != 2026 {
		t.Fatalf("monthly clamp wrong: %v", got)
	}
}

func TestMonthlyStaleDueRollsPastNow(t *testing.T) {
	s, _ := tmpStore(t)
	// A stale due never spawns a past occurrence: Jan 31 completed
	// on Dec 1 rolls to Dec 28, not Feb 28.
	now := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	ta, _ := s.Add("ماهانهٔ کهنه", "", "chat", now)
	due := time.Date(2026, 1, 31, 9, 0, 0, 0, time.UTC)
	if err := s.update(ta.ID, func(x *Task) error {
		x.Repeat = RepeatMonthly
		x.Due = due.Unix()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Complete(ta.ID, now); err != nil {
		t.Fatal(err)
	}
	var spawned *Task
	for _, x := range s.All() {
		if x.ID != ta.ID {
			spawned = x
		}
	}
	if spawned == nil {
		t.Fatal("no spawned task")
	}
	got := time.Unix(spawned.Due, 0).UTC()
	if got.Day() != 28 || got.Month() != time.December || got.Year() != 2026 {
		t.Fatalf("stale monthly roll wrong: %v", got)
	}
}

func TestWatchdogRedispatchesOnce(t *testing.T) {
	s, _ := tmpStore(t)
	now := time.Unix(1796130000, 0)
	ta, _ := s.Add("گیر کرده", "", "chat", now)
	_ = s.Enqueue(ta.ID)
	if _, err := s.NextQueued("", now); err != nil {
		t.Fatal(err)
	}
	// 10 minutes later: not stuck yet.
	if stuck, _ := s.Stuck(now.Add(10 * time.Minute)); len(stuck) != 0 {
		t.Fatalf("too early: %v", stuck)
	}
	// 31 minutes later: stuck once...
	stuck, err := s.Stuck(now.Add(31 * time.Minute))
	if err != nil || len(stuck) != 1 || stuck[0].ID != ta.ID {
		t.Fatalf("stuck: %v %v", stuck, err)
	}
	// ...and never again.
	if stuck, _ := s.Stuck(now.Add(62 * time.Minute)); len(stuck) != 0 {
		t.Fatalf("second redispatch: %v", stuck)
	}
}

func TestEnqueueOnlyFromOpen(t *testing.T) {
	s, _ := tmpStore(t)
	now := time.Unix(1796130000, 0)
	ta, _ := s.Add("x", "", "chat", now)
	if err := s.Enqueue(ta.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.Enqueue(ta.ID); err == nil {
		t.Fatal("double enqueue must fail")
	}
}

func TestProgressAndLanes(t *testing.T) {
	s, _ := tmpStore(t)
	now := time.Unix(1796130000, 0)
	a, _ := s.Add("a1", "p1", "chat", now)
	b, _ := s.Add("a2", "p1", "chat", now)
	_, _ = s.Add("u1", "", "chat", now)
	_ = s.Enqueue(a.ID)
	_ = s.Enqueue(b.ID)
	if _, err := s.NextQueued("p1", now); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Complete(a.ID, now); err != nil {
		t.Fatal(err)
	}
	done, total := s.Progress("p1")
	if done != 1 || total != 2 {
		t.Fatalf("progress = %d/%d", done, total)
	}
	lanes := s.Lanes()
	if len(lanes) != 1 || lanes[0] != "p1" {
		t.Fatalf("lanes = %v", lanes)
	}
}

func TestCorruptFileRejected(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "tasks.json")
	if err := os.WriteFile(p, []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(p); err == nil {
		t.Fatal("corrupt file must be rejected, not silently reset")
	}
}

func TestStaleDailyAndWeeklyRollPastNow(t *testing.T) {
	// Ground truth from bot.py next_repeat_due: due Nov 1, now Dec 1
	// 12:00 UTC -> daily Dec 2 12:00 (1796212800), weekly Dec 6 12:00
	// (1796558400).
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	due := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		repeat string
		want   time.Time
	}{
		{RepeatDaily, time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)},
		{RepeatWeekly, time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)},
	} {
		s, _ := tmpStore(t)
		ta, _ := s.Add("stale "+tc.repeat, "", "chat", now)
		if err := s.update(ta.ID, func(x *Task) error {
			x.Repeat = tc.repeat
			x.Due = due.Unix()
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Complete(ta.ID, now); err != nil {
			t.Fatal(err)
		}
		var spawned *Task
		for _, x := range s.All() {
			if x.ID != ta.ID {
				spawned = x
			}
		}
		if spawned == nil {
			t.Fatal("no spawned task")
		}
		if spawned.Due != tc.want.Unix() {
			t.Fatalf("%s: spawned due %v, want %v", tc.repeat,
				time.Unix(spawned.Due, 0).UTC(), tc.want)
		}
	}
}

func TestMonthlyChainStaysClamped(t *testing.T) {
	// Feb 28 rolls to Mar 28, not Mar 31: once clamped, the day
	// stays clamped.
	s, _ := tmpStore(t)
	now := time.Date(2026, 3, 15, 9, 0, 0, 0, time.UTC)
	ta, _ := s.Add("monthly chain", "", "chat", now)
	due := time.Date(2026, 2, 28, 9, 0, 0, 0, time.UTC)
	if err := s.update(ta.ID, func(x *Task) error {
		x.Repeat = RepeatMonthly
		x.Due = due.Unix()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Complete(ta.ID, now); err != nil {
		t.Fatal(err)
	}
	var spawned *Task
	for _, x := range s.All() {
		if x.ID != ta.ID {
			spawned = x
		}
	}
	got := time.Unix(spawned.Due, 0).UTC()
	if got.Day() != 28 || got.Month() != time.March {
		t.Fatalf("clamped chain wrong: %v", got)
	}
}

func TestCompleteCopiesSubtasksAndSetsDue(t *testing.T) {
	s, _ := tmpStore(t)
	now := time.Unix(1796130000, 0)
	ta, _ := s.Add("with subs", "", "chat", now)
	if _, err := s.AddSubtask(ta.ID, "a"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddSubtask(ta.ID, "b"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ToggleSubtask(ta.ID, 0); err != nil {
		t.Fatal(err)
	}
	// Repeating, but no due date: the spawn still gets one (now + 1d).
	if err := s.SetRepeat(ta.ID, RepeatDaily); err != nil {
		t.Fatal(err)
	}
	done, err := s.Complete(ta.ID, now)
	if err != nil {
		t.Fatal(err)
	}
	if done.Status != StatusDone || done.DoneAt != now.Unix() {
		t.Fatalf("done task wrong: %+v", done)
	}
	if done.Qpos != 0 || done.DispatchedAt != 0 {
		t.Fatalf("queue fields not cleared: %+v", done)
	}
	var spawned *Task
	for _, x := range s.All() {
		if x.ID != ta.ID {
			spawned = x
		}
	}
	if spawned == nil {
		t.Fatal("no spawned task")
	}
	if spawned.Due != now.Unix()+86400 {
		t.Fatalf("spawned due %d, want %d", spawned.Due, now.Unix()+86400)
	}
	if len(spawned.Subtasks) != 2 || spawned.Subtasks[0] != "a" || spawned.Subtasks[1] != "b" {
		t.Fatalf("spawned subtasks wrong: %+v", spawned)
	}
	if d, n := spawned.SubtaskProgress(); d != 0 || n != 2 {
		t.Fatalf("spawned subtasks must be unchecked: %d/%d", d, n)
	}
}

func TestSubtasks(t *testing.T) {
	s, _ := tmpStore(t)
	now := time.Unix(1796130000, 0)
	ta, _ := s.Add("checklist", "", "chat", now)
	n, err := s.AddSubtask(ta.ID, strings.Repeat("x", 200))
	if err != nil || n != 1 {
		t.Fatalf("add: n=%d err=%v", n, err)
	}
	got := s.Get(ta.ID)
	if len([]rune(got.Subtasks[0])) != 120 {
		t.Fatalf("subtask not cut to 120 chars: %d", len([]rune(got.Subtasks[0])))
	}
	done, err := s.ToggleSubtask(ta.ID, 0)
	if err != nil || !done {
		t.Fatalf("toggle: done=%v err=%v", done, err)
	}
	done, err = s.ToggleSubtask(ta.ID, 0)
	if err != nil || done {
		t.Fatalf("toggle back: done=%v err=%v", done, err)
	}
	if _, err := s.ToggleSubtask(ta.ID, 5); err == nil {
		t.Fatal("out-of-range toggle must fail")
	}
	if _, err := s.ToggleSubtask(99, 0); err == nil {
		t.Fatal("toggle on missing task must fail")
	}
}

func TestTogglePinAndListOrder(t *testing.T) {
	s, _ := tmpStore(t)
	now := time.Unix(1796130000, 0)
	openHi, _ := s.Add("open high", "p1", "chat", now)
	_ = s.SetPriority(openHi.ID, PriorityHigh)
	openLo, _ := s.Add("open low", "p2", "chat", now)
	_ = s.SetPriority(openLo.ID, PriorityLow)
	run, _ := s.Add("running", "p2", "chat", now)
	_ = s.Enqueue(run.ID)
	if _, err := s.NextQueued("p2", now); err != nil {
		t.Fatal(err)
	}
	// Pin the low-priority open task: it must sort first.
	pinned, err := s.TogglePin(openLo.ID)
	if err != nil || !pinned {
		t.Fatalf("pin: %v %v", pinned, err)
	}
	list := s.List("")
	if len(list) != 3 || list[0].ID != openLo.ID || list[1].ID != run.ID || list[2].ID != openHi.ID {
		t.Fatalf("list order wrong: %v", ids(list))
	}
	// Active project first among unpinned tasks.
	list = s.List("p1")
	if len(list) != 3 || list[0].ID != openLo.ID || list[1].ID != openHi.ID {
		t.Fatalf("active-project order wrong: %v", ids(list))
	}
	// Unpin again.
	pinned, err = s.TogglePin(openLo.ID)
	if err != nil || pinned {
		t.Fatalf("unpin: %v %v", pinned, err)
	}
}

func ids(ts []*Task) []int {
	out := make([]int, len(ts))
	for i, t := range ts {
		out[i] = t.ID
	}
	return out
}

func TestQueueOrderIsEnqueueOrder(t *testing.T) {
	s, _ := tmpStore(t)
	now := time.Unix(1796130000, 0)
	a, _ := s.Add("a", "p1", "chat", now)
	b, _ := s.Add("b", "p1", "chat", now)
	c, _ := s.Add("c", "p1", "chat", now)
	// Enqueue out of creation order: b first.
	for _, id := range []int{b.ID, a.ID, c.ID} {
		if err := s.Enqueue(id); err != nil {
			t.Fatal(err)
		}
	}
	if q := s.Get(b.ID).Qpos; q != 1 {
		t.Fatalf("b qpos = %d, want 1", q)
	}
	// Move c to the front: dispatch order becomes c, b, a.
	if err := s.MoveToFront(c.ID); err != nil {
		t.Fatal(err)
	}
	first, err := s.NextQueued("p1", now)
	if err != nil || first == nil || first.ID != c.ID {
		t.Fatalf("front: %+v %v", first, err)
	}
	if _, err := s.Complete(c.ID, now); err != nil {
		t.Fatal(err)
	}
	second, err := s.NextQueued("p1", now)
	if err != nil || second == nil || second.ID != b.ID {
		t.Fatalf("second: %+v %v", second, err)
	}
	// Take b back to open: a is the only one left queued.
	if err := s.RemoveFromQueue(a.ID); err != nil {
		t.Fatal(err)
	}
	if got := s.Get(a.ID); got.Status != StatusOpen || got.Qpos != 0 {
		t.Fatalf("removed task wrong: %+v", got)
	}
	n, err := s.ClearQueue()
	if err != nil || n != 0 {
		t.Fatalf("clear empty: n=%d err=%v", n, err)
	}
	_ = s.Enqueue(a.ID)
	n, err = s.ClearQueue()
	if err != nil || n != 1 {
		t.Fatalf("clear: n=%d err=%v", n, err)
	}
	if got := s.Get(a.ID); got.Status != StatusOpen {
		t.Fatalf("cleared task wrong: %+v", got)
	}
}

func TestTaskDoneAdvancesOwnLaneOnly(t *testing.T) {
	s, _ := tmpStore(t)
	now := time.Unix(1796130000, 0)
	a1, _ := s.Add("a1", "p1", "chat", now)
	a2, _ := s.Add("a2", "p1", "chat", now)
	b1, _ := s.Add("b1", "p2", "chat", now)
	for _, id := range []int{a1.ID, a2.ID, b1.ID} {
		if err := s.Enqueue(id); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.NextQueued("p1", now); err != nil {
		t.Fatal(err)
	}
	if _, err := s.NextQueued("p2", now); err != nil {
		t.Fatal(err)
	}
	// Finishing a1 starts a2 in the same lane; b1 keeps running.
	next, err := s.TaskDone(a1.ID, now)
	if err != nil || next == nil || next.ID != a2.ID {
		t.Fatalf("TaskDone dispatched %+v, err %v", next, err)
	}
	if got := s.Get(b1.ID); got.Status != StatusRunning {
		t.Fatalf("other lane disturbed: %+v", got)
	}
	if _, err := s.TaskDone(999, now); err == nil {
		t.Fatal("TaskDone on missing task must fail")
	}
	// TaskDone on an already-done task spawns nothing but still
	// nudges its lane.
	before := len(s.All())
	if _, err := s.TaskDone(a1.ID, now); err != nil {
		t.Fatal(err)
	}
	if len(s.All()) != before {
		t.Fatal("second TaskDone must not spawn")
	}
}

func TestSettersValidate(t *testing.T) {
	s, _ := tmpStore(t)
	now := time.Unix(1796130000, 0)
	ta, _ := s.Add("x", "", "chat", now)
	if err := s.SetPriority(ta.ID, 9); err == nil {
		t.Fatal("bad priority must fail")
	}
	if err := s.SetPriority(ta.ID, PriorityHigh); err != nil {
		t.Fatal(err)
	}
	if err := s.SetRepeat(ta.ID, "bogus"); err == nil {
		t.Fatal("bad repeat must fail")
	}
	if err := s.SetRepeat(ta.ID, RepeatWeekly); err != nil {
		t.Fatal(err)
	}
	if err := s.SetDue(ta.ID, now.Unix()+3600); err != nil {
		t.Fatal(err)
	}
	if got := s.Get(ta.ID); got.Due != now.Unix()+3600 {
		t.Fatalf("due not set: %+v", got)
	}
	if err := s.SetDue(ta.ID, 0); err != nil {
		t.Fatal(err)
	}
	if got := s.Get(ta.ID); got.Due != 0 {
		t.Fatalf("due not cleared: %+v", got)
	}
}

func TestArchiveOldAndRestore(t *testing.T) {
	s, dir := tmpStore(t)
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	arch, err := OpenArchive(filepath.Join(dir, "archive.json"))
	if err != nil {
		t.Fatal(err)
	}
	old, _ := s.Add("done 31d ago", "", "chat", now)
	recent, _ := s.Add("done 10d ago", "", "chat", now)
	openOld, _ := s.Add("open, created long ago", "", "chat", now)
	noStamp, _ := s.Add("done, no done_at", "", "chat", now)
	set := func(id int, status Status, created, doneAt int64) {
		if err := s.update(id, func(x *Task) error {
			x.Status = status
			x.Created = created
			x.DoneAt = doneAt
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	set(old.ID, StatusDone, now.AddDate(0, 0, -40).Unix(), now.AddDate(0, 0, -31).Unix())
	set(recent.ID, StatusDone, now.AddDate(0, 0, -40).Unix(), now.AddDate(0, 0, -10).Unix())
	set(openOld.ID, StatusOpen, now.AddDate(0, 0, -40).Unix(), 0)
	set(noStamp.ID, StatusDone, now.AddDate(0, 0, -40).Unix(), 0)
	moved, err := s.ArchiveOld(arch, now)
	if err != nil || moved != 2 {
		t.Fatalf("archived %d, err %v", moved, err)
	}
	if arch.Len() != 2 {
		t.Fatalf("archive len %d", arch.Len())
	}
	if s.Get(old.ID) != nil || s.Get(noStamp.ID) != nil {
		t.Fatal("archived tasks must leave the store")
	}
	if s.Get(recent.ID) == nil || s.Get(openOld.ID) == nil {
		t.Fatal("recent/open tasks must stay")
	}
	// Idempotent: a second call moves nothing.
	moved, err = s.ArchiveOld(arch, now)
	if err != nil || moved != 0 {
		t.Fatalf("second archive moved %d, err %v", moved, err)
	}
	// Restore one: back open, stamps cleared.
	if err := s.Restore(arch, old.ID); err != nil {
		t.Fatal(err)
	}
	got := s.Get(old.ID)
	if got == nil || got.Status != StatusOpen || got.DoneAt != 0 || got.ArchivedAt != 0 {
		t.Fatalf("restored task wrong: %+v", got)
	}
	if arch.Len() != 1 {
		t.Fatalf("archive len %d after restore", arch.Len())
	}
	if err := s.Restore(arch, 999); err == nil {
		t.Fatal("restore of missing task must fail")
	}
	// Archive survives a reload.
	arch2, err := OpenArchive(filepath.Join(dir, "archive.json"))
	if err != nil || arch2.Len() != 1 {
		t.Fatalf("reload: len=%d err=%v", arch2.Len(), err)
	}
}

// A Python-written tasks.json must load: project_id as a number,
// priority as a word, "subs" instead of parallel arrays, a legacy
// "project" label, and float timestamps — and a later save must not
// drop the subtasks or the label.
func TestPythonShapedTasksLoad(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "tasks.json")
	raw := `{"next_id": 4.0, "tasks": [
		{"id": 1, "text": "خرید", "status": "open", "project_id": 3, "priority": "high",
		 "due": 1796227200.0, "created": 1796130000.0,
		 "subs": [{"text": "شیر", "done": true}, {"text": "نان", "done": false}],
		 "project": "خانه"},
		{"id": 2, "text": "تماس", "status": "open", "project_id": "3", "priority": "low",
		 "created": 1796130000}
	]}`
	if err := os.WriteFile(p, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := Open(p)
	if err != nil {
		t.Fatalf("Python-shaped file must load: %v", err)
	}
	got := s.Get(1)
	if got == nil {
		t.Fatal("task 1 missing")
	}
	if got.ProjectID != "3" || got.Priority != PriorityHigh {
		t.Fatalf("task 1 project/priority = %q/%d, want 3/3", got.ProjectID, got.Priority)
	}
	if len(got.Subtasks) != 2 || got.Subtasks[0] != "شیر" || !got.SubtasksDone[0] || got.SubtasksDone[1] {
		t.Fatalf("subs not mapped: %+v", got)
	}
	if got.Project != "خانه" || got.Due != 1796227200 || got.Created != 1796130000 {
		t.Fatalf("label/due/created wrong: %+v", got)
	}
	if got2 := s.Get(2); got2 == nil || got2.ProjectID != "3" || got2.Priority != PriorityLow {
		t.Fatalf("task 2 wrong: %+v", got2)
	}
	// Save round-trip keeps the subtasks and the label.
	if _, err := s.Add("سوم", "", "chat", time.Unix(1796130000, 0)); err != nil {
		t.Fatal(err)
	}
	s2, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	if g := s2.Get(1); g == nil || len(g.Subtasks) != 2 || g.Project != "خانه" {
		t.Fatalf("save dropped subs/label: %+v", g)
	}
}

// next_id below the largest live id must never hand out a used id.
func TestNextIDNeverGoesBackwards(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "tasks.json")
	raw := `{"next_id": 1, "tasks": [
		{"id": 5, "text": "پنج", "status": "open", "created": 1796130000}
	]}`
	if err := os.WriteFile(p, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	nt, err := s.Add("ششم", "", "chat", time.Unix(1796130000, 0))
	if err != nil {
		t.Fatal(err)
	}
	if nt.ID != 6 {
		t.Fatalf("new id = %d, want 6 (max+1, not stored next_id)", nt.ID)
	}
}

// A null task list must save as [] — Python's load_tasks() returns
// None for "tasks":null and crashes iterating it.
func TestSaveNullTaskListAsEmptyArray(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "tasks.json")
	if err := os.WriteFile(p, []byte(`{"next_id": 1, "tasks": null}`), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Add("اول", "", "chat", time.Unix(1796130000, 0)); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), `"tasks":null`) {
		t.Fatalf("saved null task list: %s", b)
	}
}

// Restoring over a live task with the same id must not clobber it:
// the restored copy gets a fresh id and NextID moves past it.
func TestRestoreIDCollisionGetsFreshID(t *testing.T) {
	s, dir := tmpStore(t)
	now := time.Unix(1796130000, 0)
	arch, err := OpenArchive(filepath.Join(dir, "archive.json"))
	if err != nil {
		t.Fatal(err)
	}
	live, _ := s.Add("زنده", "", "chat", now)
	// Put a task with the SAME id as the live one into the archive
	// by hand (as a hand-edited backup could).
	archRaw := `{"items": [{"id": ` + strconv.Itoa(live.ID) + `, "text": "بایگانی‌شده", "status": "done", "created": 1796130000}]}`
	if err := os.WriteFile(filepath.Join(dir, "archive.json"), []byte(archRaw), 0o600); err != nil {
		t.Fatal(err)
	}
	arch, err = OpenArchive(filepath.Join(dir, "archive.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Restore(arch, live.ID); err != nil {
		t.Fatalf("restore with colliding id: %v", err)
	}
	if g := s.Get(live.ID); g == nil || g.Text != "زنده" {
		t.Fatalf("live task clobbered: %+v", g)
	}
	restored := false
	for _, tk := range s.All() {
		if tk.Text == "بایگانی‌شده" && tk.ID != live.ID && tk.Status == StatusOpen {
			restored = true
		}
	}
	if !restored {
		t.Fatal("restored copy missing (want a fresh id, status open)")
	}
	nt, err := s.Add("بعدی", "", "chat", now)
	if err != nil {
		t.Fatal(err)
	}
	if nt.ID == live.ID {
		t.Fatalf("NextID reused the collided id: %d", nt.ID)
	}
}

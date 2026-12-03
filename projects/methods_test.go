package projects

import (
	"testing"
	"time"
)

func openTestStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(t.TempDir() + "/projects.json")
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestNewProjectMethods(t *testing.T) {
	s := openTestStore(t)
	now := time.Unix(1796130000, 0)
	id, errMsg := s.Create("پروژهٔ تست", "توضیح", now.Unix())
	if errMsg != "" || id != 1 {
		t.Fatalf("Create: id=%d err=%q", id, errMsg)
	}
	if _, msg := s.SetName(1, "نام تازه"); msg != "" {
		t.Fatalf("SetName: %q", msg)
	}
	if p, _ := s.ByID(1); p.Name != "نام تازه" {
		t.Fatalf("name not updated: %q", p.Name)
	}
	if _, msg := s.SetName(1, ""); msg == "" {
		t.Fatal("empty name should be rejected")
	}
	if _, err := s.SetDesc(1, "توضیح تازه"); err != nil {
		t.Fatalf("SetDesc: %v", err)
	}
	if _, err := s.AddMilestone(1, "فاز یک", now.Unix()); err != nil {
		t.Fatalf("AddMilestone: %v", err)
	}
	if _, err := s.AddNote(1, "یادداشت یک", now.Unix()); err != nil {
		t.Fatalf("AddNote: %v", err)
	}
	if p, _ := s.ByID(1); len(p.Milestones) != 1 || len(p.Notes) != 1 {
		t.Fatalf("milestone/note not stored: %+v", p)
	}
	if _, err := s.ToggleMilestone(1, 1); err != nil {
		t.Fatalf("ToggleMilestone: %v", err)
	}
	if p, _ := s.ByID(1); !p.Milestones[0].Done {
		t.Fatal("milestone not toggled done")
	}
	if _, err := s.DeleteNote(1, 1); err != nil {
		t.Fatalf("DeleteNote: %v", err)
	}
	if _, err := s.DeleteMilestone(1, 1); err != nil {
		t.Fatalf("DeleteMilestone: %v", err)
	}
	if p, _ := s.ByID(1); len(p.Milestones) != 0 || len(p.Notes) != 0 {
		t.Fatalf("milestone/note not deleted: %+v", p)
	}
	if ok, err := s.Delete(1); !ok || err != nil {
		t.Fatalf("Delete: ok=%v err=%v", ok, err)
	}
	if p, _ := s.ByID(1); p != nil {
		t.Fatal("project still present after delete")
	}
	if ok, _ := s.Delete(99); ok {
		t.Fatal("Delete(99) should report not-found")
	}
}

func TestMoveProjectOrder(t *testing.T) {
	s := openTestStore(t)
	now := int64(1796130000)
	for _, name := range []string{"یک", "دو", "سه"} {
		if _, msg := s.Create(name, "", now); msg != "" {
			t.Fatalf("Create %s: %q", name, msg)
		}
	}
	ids := func() []int {
		ps, _ := s.Projects(false)
		out := make([]int, len(ps))
		for i, p := range ps {
			out[i] = p.ID
		}
		return out
	}
	if got := ids(); len(got) != 3 || got[0] != 1 || got[1] != 2 || got[2] != 3 {
		t.Fatalf("initial order: %v", got)
	}
	// Move #3 up: 1,3,2.
	if ok, err := s.Move(3, -1); err != nil || !ok {
		t.Fatalf("Move(3,-1): ok=%v err=%v", ok, err)
	}
	if got := ids(); got[0] != 1 || got[1] != 3 || got[2] != 2 {
		t.Fatalf("after up: %v", got)
	}
	// Move #1 down: 3,1,2.
	if ok, err := s.Move(1, 1); err != nil || !ok {
		t.Fatalf("Move(1,+1): ok=%v err=%v", ok, err)
	}
	if got := ids(); got[0] != 3 || got[1] != 1 || got[2] != 2 {
		t.Fatalf("after down: %v", got)
	}
	// At the ends: no-op.
	if ok, err := s.Move(3, -1); err != nil || ok {
		t.Fatalf("Move(top,-1) should be no-op: ok=%v err=%v", ok, err)
	}
	if ok, err := s.Move(2, 1); err != nil || ok {
		t.Fatalf("Move(bottom,+1) should be no-op: ok=%v err=%v", ok, err)
	}
	// Unknown id: no-op.
	if ok, err := s.Move(99, -1); err != nil || ok {
		t.Fatalf("Move(99) should be no-op: ok=%v err=%v", ok, err)
	}
	// Archived projects are not neighbours.
	if _, err := s.SetStatus(1, StatusArchived); err != nil {
		t.Fatalf("SetStatus: %v", err)
	}
	if ok, err := s.Move(3, 1); err != nil || !ok {
		t.Fatalf("Move(3,+1) past archived: ok=%v err=%v", ok, err)
	}
	if got := ids(); got[0] != 2 || got[1] != 3 {
		t.Fatalf("after move past archived: %v", got)
	}
}

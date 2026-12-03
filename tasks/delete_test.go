package tasks

import (
	"testing"
	"time"
)

func TestDelete(t *testing.T) {
	s, _ := tmpStore(t)
	now := time.Unix(1796130000, 0)
	for _, text := range []string{"یک", "دو", "سه"} {
		if _, err := s.Add(text, "", "chat", now); err != nil {
			t.Fatal(err)
		}
	}
	if ok, err := s.Delete(2); err != nil || !ok {
		t.Fatalf("Delete(2): ok=%v err=%v", ok, err)
	}
	if s.Get(2) != nil {
		t.Fatal("task 2 still present after delete")
	}
	// IDs are stable (only queue positions renumber): #3 stays #3.
	if got := s.Get(3); got == nil || got.Text != "سه" {
		t.Fatalf("task 3 after delete: %+v", got)
	}
	if ok, err := s.Delete(99); err != nil || ok {
		t.Fatalf("Delete(99): ok=%v err=%v", ok, err)
	}
}

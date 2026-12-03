// v0.6.33 follow-on fixes (msg 570038902 — "بگرد بیشتر"):
// follow-up merge liveness (a long live turn accepts follow-ups)
// and the tasks.json lost-update race (one dispatch per task).
package runner

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"musebridge/bot"
	"musebridge/tasks"
)

// writeProgress writes a progress.json doc for uid with the
// given ts; mtime 0 leaves the file's real mtime (fresh), a
// non-zero mtime backdates it (stale).
func writeProgress(t *testing.T, dir string, uid, ts, mtime int64) {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"text": "در حال کار…", "ts": ts, "update_id": uid})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "progress.json")
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if mtime != 0 {
		mt := time.Unix(mtime, 0)
		if err := os.Chtimes(path, mt, mt); err != nil {
			t.Fatal(err)
		}
	}
}

// A turn running longer than the 45s follow-up window still
// accepts follow-ups while its worker is alive: freshness is
// liveness (fresh progress.json naming this uid), not the
// claimed file's drop time.
func TestTurnAcceptsFollowUpLiveLongTurn(t *testing.T) {
	now := int64(1700000000)
	inflight := bot.InboxRecord{UpdateID: 5000, ChatID: 111, Text: "متن اصلی پیام", Session: "main"}
	follow := bot.InboxRecord{UpdateID: 5001, ChatID: 111, Text: "و اینم اضافه کن", Session: "main"}

	// Old claim (dropped 300s ago) + live worker: merge.
	dir := fixtureDir(t)
	r := newTestRunner(dir)
	writeClaimed(t, dir, 5000, inflight, now-300)
	writeProgress(t, dir, 5000, now, 0)
	if !r.tryAppendFollowUp(follow) {
		t.Fatal("live long turn did not accept the follow-up")
	}
	if got := readClaimedText(t, dir, 5000); !strings.Contains(got, "[پیام تکمیلی]: و اینم اضافه کن") {
		t.Fatalf("merged text = %q", got)
	}

	// Same, targeted (✏️ button) path.
	dir = fixtureDir(t)
	r = newTestRunner(dir)
	writeClaimed(t, dir, 5000, inflight, now-300)
	writeProgress(t, dir, 5000, now, 0)
	if !r.tryAppendFollowUpTo(follow, 5000) {
		t.Fatal("live long turn did not accept the targeted follow-up")
	}
	if got := readClaimedText(t, dir, 5000); !strings.Contains(got, "[پیام تکمیلی]: و اینم اضافه کن") {
		t.Fatalf("merged text = %q", got)
	}

	// Old claim + stale progress (no live worker): no merge.
	dir = fixtureDir(t)
	r = newTestRunner(dir)
	writeClaimed(t, dir, 5000, inflight, now-300)
	writeProgress(t, dir, 5000, now-300, now-300)
	if r.tryAppendFollowUp(follow) {
		t.Fatal("dead turn accepted a follow-up")
	}
	if r.tryAppendFollowUpTo(follow, 5000) {
		t.Fatal("dead turn accepted a targeted follow-up")
	}
}

// Two queue-watchdog passes racing on one queued task must
// dispatch it exactly once: without the TasksJSONMu
// serialization both load the queued task, mark it running in
// their own copy, and drop a "[صف کار]" note each — two
// workers, two replies for one task.
func TestQueueWatchdogNoDoubleDispatch(t *testing.T) {
	now := int64(1700000000)
	for i := 0; i < 10; i++ {
		dir := fixtureDir(t)
		writeJSONFile(t, filepath.Join(dir, "state.json"), map[string]any{
			"owner_chat_id": 111, "queue_active": true,
		})
		store, err := tasks.Open(filepath.Join(dir, "tasks.json"))
		if err != nil {
			t.Fatal(err)
		}
		tk, err := store.Add("کار صف", "", "test", time.Unix(now, 0))
		if err != nil {
			t.Fatal(err)
		}
		if err := store.Enqueue(tk.ID); err != nil {
			t.Fatal(err)
		}
		r := newTestRunner(dir)
		start := make(chan struct{})
		var wg sync.WaitGroup
		for g := 0; g < 2; g++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				r.queueWatchdog(context.Background())
			}()
		}
		close(start)
		wg.Wait()
		ents, err := os.ReadDir(filepath.Join(dir, "inbox"))
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, e := range ents {
			if strings.HasPrefix(e.Name(), "msg-") {
				n++
			}
		}
		if n != 1 {
			t.Fatalf("iteration %d: dispatched %d times, want 1", i, n)
		}
		store2, err := tasks.Open(filepath.Join(dir, "tasks.json"))
		if err != nil {
			t.Fatal(err)
		}
		if got := store2.Get(tk.ID); got == nil || got.Status != tasks.StatusRunning {
			t.Fatalf("iteration %d: task status = %v, want running", i, got)
		}
	}
}

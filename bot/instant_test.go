// Instant-button tests: the buttons the user asked to fix
// (msg 570038589) must answer in place, without a worker turn.
package bot

import (
	"strings"
	"testing"
)

func tap(t *testing.T, b *Bot, id int64, action string) Reply {
	t.Helper()
	return b.Dispatch(InboxRecord{UpdateID: id, ChatID: 1, Text: "[دکمه] " + action})
}

func TestInstantButtons(t *testing.T) {
	b := openTestBot(t)
	// Instant panels.
	for _, a := range []string{"weekly", "catchup", "sc:list", "ses:list", "st:show", "sys:doctor", "grp:list", "qu:show"} {
		if r := tap(t, b, 1, a); r.Deferred {
			t.Errorf("%s deferred: %q", a, r.DeferReason)
		}
	}
	// Pending prompts are instant, not deferred, and set pending.
	for _, a := range []string{"tk:new", "hb:new", "pj:new", "qu:add", "sc:new", "ses:new", "srch:ask"} {
		if r := tap(t, b, 2, a); r.Deferred {
			t.Errorf("%s deferred: %q", a, r.DeferReason)
		}
		if b.state.Pending() == "" {
			t.Errorf("%s did not set pending", a)
		}
		_ = b.SetPending("")
	}
	// Queue controls: start activates + kicks, pause deactivates.
	if r := tap(t, b, 3, "qu:start"); r.Deferred || !r.QueueKick {
		t.Errorf("qu:start: deferred=%v kick=%v", r.Deferred, r.QueueKick)
	}
	if !b.state.QueueActive() {
		t.Error("qu:start did not activate the queue")
	}
	if r := tap(t, b, 4, "qu:pause"); r.Deferred || r.QueueKick {
		t.Errorf("qu:pause: deferred=%v kick=%v", r.Deferred, r.QueueKick)
	}
	if b.state.QueueActive() {
		t.Error("qu:pause did not deactivate the queue")
	}
	// Delete is two-step: confirm first, delete only on :delok.
	if r := b.Dispatch(InboxRecord{UpdateID: 5, ChatID: 1, Text: "/newtask حذفم کن"}); r.Deferred {
		t.Fatalf("/newtask deferred: %q", r.DeferReason)
	}
	if r := tap(t, b, 6, "tk:del:1"); r.Deferred || !strings.Contains(r.Text, "حذف بشه") {
		t.Errorf("tk:del: deferred=%v text=%.80q", r.Deferred, r.Text)
	}
	if b.Tasks.Get(1) == nil {
		t.Fatal("tk:del deleted before confirmation")
	}
	if r := tap(t, b, 7, "tk:delok:1"); r.Deferred || b.Tasks.Get(1) != nil {
		t.Errorf("tk:delok: deferred=%v still stored", r.Deferred)
	}
	// Native games answer instantly (only حدس کلمه remains).
	if r := tap(t, b, 14, "gm:hnew"); r.Deferred || !strings.Contains(r.Text, "حدس") {
		t.Errorf("gm:hnew: deferred=%v text=%.60q", r.Deferred, r.Text)
	}
	// Project lifecycle through buttons + pending answers.
	if r := tap(t, b, 15, "pj:new"); r.Deferred {
		t.Fatalf("pj:new deferred: %q", r.DeferReason)
	}
	if r := b.Dispatch(InboxRecord{UpdateID: 16, ChatID: 1, Text: "پروژهٔ تست"}); r.Deferred {
		t.Fatalf("newproject answer deferred: %q", r.DeferReason)
	}
	if r := tap(t, b, 17, "pj:act:1"); r.Deferred {
		t.Errorf("pj:act deferred: %q", r.DeferReason)
	}
	if b.activeProjectID() != 1 {
		t.Errorf("pj:act did not activate project 1")
	}
	if r := tap(t, b, 18, "pj:qstart:1"); r.Deferred || !r.QueueKick {
		t.Errorf("pj:qstart: deferred=%v kick=%v", r.Deferred, r.QueueKick)
	}
	if r := tap(t, b, 19, "pj:del:1"); r.Deferred || !strings.Contains(r.Text, "حذف بشه") {
		t.Errorf("pj:del: deferred=%v text=%.80q", r.Deferred, r.Text)
	}
	if r := tap(t, b, 20, "pj:delok:1"); r.Deferred {
		t.Errorf("pj:delok deferred: %q", r.DeferReason)
	}
	if p, _ := b.Projects.ByID(1); p != nil {
		t.Error("pj:delok did not delete the project")
	}
}

func TestPendingAnswersLocal(t *testing.T) {
	b := openTestBot(t)
	// newhabit → habit stored, panel shown.
	if r := tap(t, b, 1, "hb:new"); r.Deferred {
		t.Fatalf("hb:new deferred: %q", r.DeferReason)
	}
	if r := b.Dispatch(InboxRecord{UpdateID: 2, ChatID: 1, Text: "ورزش صبح"}); r.Deferred || !strings.Contains(r.Text, "ورزش صبح") {
		t.Errorf("newhabit answer: deferred=%v text=%.80q", r.Deferred, r.Text)
	}
	if items, _ := b.Habits.Items(); len(items) != 1 {
		t.Errorf("habit not stored: %d", len(items))
	}
	// newshortcut → shortcut stored.
	if r := tap(t, b, 5, "sc:new"); r.Deferred {
		t.Fatalf("sc:new deferred: %q", r.DeferReason)
	}
	if r := b.Dispatch(InboxRecord{UpdateID: 6, ChatID: 1, Text: "صبح /today"}); r.Deferred || !strings.Contains(r.Text, "میان‌بر") {
		t.Errorf("newshortcut answer: deferred=%v text=%.80q", r.Deferred, r.Text)
	}
	if d := b.loadShortcuts(); len(d.Items) != 1 || d.Items[0].Name != "صبح" {
		t.Errorf("shortcut not stored: %+v", d.Items)
	}
	// newqueue → task created, queued, kick set.
	if r := tap(t, b, 7, "qu:add"); r.Deferred {
		t.Fatalf("qu:add deferred: %q", r.DeferReason)
	}
	if r := b.Dispatch(InboxRecord{UpdateID: 8, ChatID: 1, Text: "کار صف‌شده"}); r.Deferred || !r.QueueKick {
		t.Errorf("newqueue answer: deferred=%v kick=%v", r.Deferred, r.QueueKick)
	}
	if got := b.Tasks.Get(1); got == nil || got.Status != "queued" {
		t.Errorf("newqueue task not queued: %+v", got)
	}
	// search answers locally (empty transcript → no match).
	if r := tap(t, b, 9, "srch:ask"); r.Deferred {
		t.Fatalf("srch:ask deferred: %q", r.DeferReason)
	}
	if r := b.Dispatch(InboxRecord{UpdateID: 10, ChatID: 1, Text: "شیر"}); r.Deferred {
		t.Errorf("search answer deferred: %q", r.DeferReason)
	}
	// panel answers still defer to a worker turn.
	if r := tap(t, b, 11, "app:newdoc"); r.Deferred {
		t.Fatalf("app:newdoc deferred: %q", r.DeferReason)
	}
	if r := b.Dispatch(InboxRecord{UpdateID: 12, ChatID: 1, Text: "گزارش ماه"}); !r.Deferred {
		t.Errorf("panel:newdoc answer should defer, got %+v", r)
	}
}

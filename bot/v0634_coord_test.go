// v0.6.34 coordination tests (msg 570038904): the panels the
// footer audit did not cover — /system and /queue had NO back
// button at all, /proactive promised a mute toggle the panel did
// not offer, and the two-step confirm dialogs had no home
// button. Every panel must have a way back to its parent and to
// the main menu.
package bot

import (
	"testing"

	"musebridge/proactive"
)

func TestV0634SystemAndQueuePanelsHaveBack(t *testing.T) {
	b := openTestBot(t)
	for _, a := range []string{"sys:show", "sys:queue"} {
		r := tap(t, b, 1, a)
		if r.Deferred {
			t.Fatalf("%s deferred", a)
		}
		if !hasButton(r.Inline, "cat:sys:health") {
			t.Errorf("%s: no ⬅️ برگشت to cat:sys:health in %v", a, r.Inline)
		}
		if !hasButton(r.Inline, "menu") {
			t.Errorf("%s: no 🏠 home button in %v", a, r.Inline)
		}
	}
}

func TestV0634ProactiveMuteToggle(t *testing.T) {
	b := openTestBot(t)
	r := b.Dispatch(InboxRecord{UpdateID: 1, ChatID: 1, Text: "/proactive"})
	if r.Deferred {
		t.Fatal("/proactive deferred")
	}
	if !hasButton(r.Inline, "pro:mute") {
		t.Fatalf("/proactive panel offers no mute button: %v", r.Inline)
	}
	if !hasButton(r.Inline, "menu") {
		t.Fatalf("/proactive panel has no home button: %v", r.Inline)
	}
	// Mute from the panel: the toggle flips, and the panel
	// re-renders with the unmute button.
	r = tap(t, b, 2, "pro:mute")
	if r.Deferred {
		t.Fatal("pro:mute deferred")
	}
	cfg, _ := proactive.Load(b.Dir)
	if !cfg.Muted {
		t.Fatal("pro:mute did not mute the cycle")
	}
	if !hasButton(r.Inline, "pro:unmute") {
		t.Fatalf("muted panel offers no unmute button: %v", r.Inline)
	}
	r = tap(t, b, 3, "pro:unmute")
	if r.Deferred {
		t.Fatal("pro:unmute deferred")
	}
	cfg, _ = proactive.Load(b.Dir)
	if cfg.Muted {
		t.Fatal("pro:unmute did not unmute the cycle")
	}
	if !hasButton(r.Inline, "pro:mute") {
		t.Fatalf("unmuted panel offers no mute button: %v", r.Inline)
	}
}

func TestV0634ConfirmKBHasHome(t *testing.T) {
	kb := confirmKB("🗑 بله، حذف کن", "tk:delok:1", "tk:list")
	if !hasButton(kb, "menu") {
		t.Errorf("confirmKB has no home button: %v", kb)
	}
	if !hasButton(kb, "tk:delok:1") || !hasButton(kb, "tk:list") {
		t.Errorf("confirmKB lost yes/no: %v", kb)
	}
	// A live confirm renders the helper's keyboard.
	b := openTestBot(t)
	for _, a := range []string{"tk:del:1", "qu:clear", "cr:del:0"} {
		r := tap(t, b, 1, a)
		if r.Deferred {
			continue // cr:del:0 has no job; no panel to check
		}
		if !hasButton(r.Inline, "menu") {
			t.Errorf("%s: confirm has no home button: %v", a, r.Inline)
		}
	}
}

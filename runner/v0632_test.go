// Tests for v0.6.32 (msg 570038901): audit #4 — a render that
// started against the OLD ⏳ card must not commit to, silence,
// or drop a NEW card installed after the edit started. The three
// conditional helpers (commitRenderIf, setEditBlockedIf,
// dropPlaceholderStateIf) guard every mutation on the showing mid;
// without them the coordinator's call sites did not even compile,
// and without this test a future refactor could silently drop the
// guard again.
package runner

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"musebridge/bot"
)

func TestRenderHelpersIgnoreStaleCard(t *testing.T) {
	dir := fixtureDir(t)
	r := newTestRunner(dir)
	r.sender = &recordingSender{}
	r.ensurePlaceholder(context.Background(), bot.InboxRecord{UpdateID: 4242, ChatID: 111, Text: "سلام"})
	if r.phMsgID == 0 {
		t.Fatal("no placeholder card installed")
	}
	real, stale := r.phMsgID, r.phMsgID+1

	// A stale commit must not touch the new card's frame/text.
	r.commitRenderIf(stale, 7, 1700000100, "stale")
	if r.phFrame != 0 || r.phText == "stale" {
		t.Fatalf("stale commitRenderIf mutated the card: frame=%d text=%q", r.phFrame, r.phText)
	}
	// The showing card's own commit lands.
	r.commitRenderIf(real, 7, 1700000100, "fresh")
	if r.phFrame != 7 || r.phText != "fresh" || r.phLastRender != 1700000100 {
		t.Fatalf("own commitRenderIf did not land: frame=%d text=%q last=%d", r.phFrame, r.phText, r.phLastRender)
	}

	// A stale 429 block must not silence the new card.
	r.setEditBlockedIf(stale, 1700000999)
	if r.phEditBlockedUntil != 0 {
		t.Fatalf("stale setEditBlockedIf blocked edits until %d", r.phEditBlockedUntil)
	}
	r.setEditBlockedIf(real, 1700000999)
	if r.phEditBlockedUntil != 1700000999 {
		t.Fatalf("own setEditBlockedIf did not land: %d", r.phEditBlockedUntil)
	}

	// A stale "message to edit not found" must not kill the new card.
	if r.dropPlaceholderStateIf(stale) {
		t.Fatal("stale dropPlaceholderStateIf reported a drop")
	}
	if !r.placeholderActive() {
		t.Fatal("stale dropPlaceholderStateIf killed the showing card")
	}
	if _, err := os.Stat(filepath.Join(dir, "placeholder.json")); err != nil {
		t.Fatalf("stale drop removed placeholder.json: %v", err)
	}
	// The showing card's own drop clears state and the file.
	if !r.dropPlaceholderStateIf(real) {
		t.Fatal("own dropPlaceholderStateIf reported no drop")
	}
	if r.placeholderActive() {
		t.Fatal("own dropPlaceholderStateIf left the card active")
	}
	if _, err := os.Stat(filepath.Join(dir, "placeholder.json")); !os.IsNotExist(err) {
		t.Fatalf("own drop left placeholder.json: %v", err)
	}
}

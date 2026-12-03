// Placeholder persistence (2026-12-02): the ⏳ card's identity
// survives a restart via placeholder.json — adopted when fresh,
// deleted when stale, dropped when corrupt. Fakes only, temp
// bridge dirs, no live token or network.
package runner

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"musebridge/bot"
)

func readPlaceholderDoc(t *testing.T, dir string) placeholderDoc {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, "placeholder.json"))
	if err != nil {
		t.Fatalf("placeholder.json unreadable: %v", err)
	}
	var doc placeholderDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("placeholder.json unparsable: %v", err)
	}
	return doc
}

// ensurePlaceholder persists the card at once.
func TestEnsurePlaceholderPersistsFile(t *testing.T) {
	dir := fixtureDir(t)
	sender := &recordingSender{}
	r := newTestRunner(dir)
	r.sender = sender
	rec := bot.InboxRecord{UpdateID: 4242, ChatID: 111, Text: "سلام"}
	r.ensurePlaceholder(context.Background(), rec)
	if !r.placeholderActive() {
		t.Fatal("placeholder not active after ensurePlaceholder")
	}
	doc := readPlaceholderDoc(t, dir)
	if doc.Mid == 0 || doc.ChatID != 111 || doc.UpdateID != 4242 || doc.Since != 1700000000 {
		t.Fatalf("persisted placeholder = %+v, want mid!=0 chat 111 update 4242 since 1700000000", doc)
	}
}

// A fresh ⏳ card seeds its own progress-<uid>.json at once
// (v0.6.10, msg 570038678): before this the card showed an
// empty spinner until the worker woke (13s on a good day,
// minutes when the platform wake queue was clogged), which the
// user read as "the progress bar comes up late".
func TestEnsurePlaceholderSeedsInitialProgress(t *testing.T) {
	dir := fixtureDir(t)
	sender := &recordingSender{}
	r := newTestRunner(dir)
	r.sender = sender
	r.ensurePlaceholder(context.Background(), bot.InboxRecord{UpdateID: 4242, ChatID: 111, Text: "سلام", MessageID: 10})
	raw, err := os.ReadFile(filepath.Join(dir, "progress-4242.json"))
	if err != nil {
		t.Fatalf("progress-4242.json missing after ensurePlaceholder: %v", err)
	}
	var p progressDoc
	if err := json.Unmarshal(raw, &p); err != nil {
		t.Fatalf("progress-4242.json unparsable: %v", err)
	}
	if p.UpdateID != 4242 || p.Ts != 1700000000 || p.Started != 1700000000 {
		t.Fatalf("initial progress = %+v, want update 4242 ts/started 1700000000", p)
	}
	if p.Text != "پیام رسید — دارم بیدار می‌شم…" {
		t.Fatalf("initial progress text = %q", p.Text)
	}
	if len(p.Steps) != 2 || p.Steps[0] != (progressStep{T: "دریافت پیام", S: "done"}) ||
		p.Steps[1] != (progressStep{T: "بیدار شدن Muse", S: "doing"}) {
		t.Fatalf("initial progress steps = %+v", p.Steps)
	}
}

// A fast worker's fresh first write for the same turn is never
// clobbered by the seed.
func TestEnsurePlaceholderKeepsFreshWorkerProgress(t *testing.T) {
	dir := fixtureDir(t)
	sender := &recordingSender{}
	r := newTestRunner(dir)
	r.sender = sender
	worker := progressDoc{
		Text: "دارم تست‌ها رو اجرا می‌کنم", Ts: 1700000000,
		Started: 1700000000, UpdateID: 4242,
		Steps: []progressStep{{T: "تست‌ها", S: "doing"}},
	}
	b, _ := json.Marshal(worker)
	if err := os.WriteFile(filepath.Join(dir, "progress-4242.json"), b, 0o644); err != nil {
		t.Fatal(err)
	}
	r.ensurePlaceholder(context.Background(), bot.InboxRecord{UpdateID: 4242, ChatID: 111, Text: "سلام", MessageID: 10})
	raw, err := os.ReadFile(filepath.Join(dir, "progress-4242.json"))
	if err != nil {
		t.Fatal(err)
	}
	var p progressDoc
	if err := json.Unmarshal(raw, &p); err != nil {
		t.Fatal(err)
	}
	if p.Text != worker.Text || len(p.Steps) != 1 || p.Steps[0].T != "تست‌ها" {
		t.Fatalf("seed clobbered fresh worker progress: %+v", p)
	}
}

// Seeding a second card must not touch another live turn's
// progress file (v0.6.38, msg 570038945 — the per-turn file
// replaces the v0.6.32 update_ids merge: each turn has its
// own file, so there is nothing to merge and nothing to
// clobber).
func TestEnsurePlaceholderSeedPreservesOtherLiveTurn(t *testing.T) {
	dir := fixtureDir(t)
	sender := &recordingSender{}
	r := newTestRunner(dir)
	r.sender = sender
	other := progressDoc{
		Text: "کار نوبت دیگر", Ts: 1700000000,
		Started: 1700000000, UpdateID: 1111,
		Steps: []progressStep{{T: "کاری", S: "doing"}},
	}
	b, _ := json.Marshal(other)
	if err := os.WriteFile(filepath.Join(dir, "progress-1111.json"), b, 0o644); err != nil {
		t.Fatal(err)
	}
	r.ensurePlaceholder(context.Background(), bot.InboxRecord{UpdateID: 4242, ChatID: 111, Text: "سلام", MessageID: 10})
	raw, err := os.ReadFile(filepath.Join(dir, "progress-4242.json"))
	if err != nil {
		t.Fatal(err)
	}
	var p progressDoc
	if err := json.Unmarshal(raw, &p); err != nil {
		t.Fatal(err)
	}
	if p.UpdateID != 4242 {
		t.Fatalf("seed primary = %d, want 4242", p.UpdateID)
	}
	// The other turn's file is byte-identical: seeding never
	// touches it.
	rawOther, err := os.ReadFile(filepath.Join(dir, "progress-1111.json"))
	if err != nil {
		t.Fatal(err)
	}
	if string(rawOther) != string(b) {
		t.Fatalf("other turn's progress file changed: %s", rawOther)
	}
}

// A second deferred turn deletes the old card and sends a fresh
// reply-card for the new message (v0.6.8): a reused card would
// stay attached to the old message with the old turn's ❌ لغو.
func TestEnsurePlaceholderReusePersists(t *testing.T) {
	dir := fixtureDir(t)
	sender := &recordingSender{}
	r := newTestRunner(dir)
	r.sender = sender
	r.ensurePlaceholder(context.Background(), bot.InboxRecord{UpdateID: 4242, ChatID: 111, Text: "سلام", MessageID: 10})
	first := readPlaceholderDoc(t, dir)
	// Simulate time passing: the runner's clock moves on.
	r.cfg.Now = func() int64 { return 1700000060 }
	r.ensurePlaceholder(context.Background(), bot.InboxRecord{UpdateID: 4243, ChatID: 111, Text: "دوباره", MessageID: 20})
	second := readPlaceholderDoc(t, dir)
	if second.Mid == first.Mid {
		t.Fatalf("second turn reused the old card: mid %d", first.Mid)
	}
	if second.Since != 1700000060 {
		t.Fatalf("fresh placeholder since = %d, want 1700000060", second.Since)
	}
	if second.UpdateID != 4243 {
		t.Fatalf("fresh placeholder update_id = %d, want 4243 (the card's ❌ لغو button)", second.UpdateID)
	}
	if sender.count("deleteMessage") != 1 {
		t.Fatalf("deleteMessage calls = %d, want 1 (old card deleted)", sender.count("deleteMessage"))
	}
}

// A second deferred turn whose replacement card send FAILS
// (v0.6.12, msgs 683/686): the old turn's live card must
// survive — deleting it first and then failing to send the
// replacement left the user with no card at all mid-work, which
// read as "stuck" (the 429 storm of 2026-12-02 09:41 Tehran).
func TestEnsurePlaceholderKeepsOldCardWhenReplacementFails(t *testing.T) {
	dir := fixtureDir(t)
	sender := &recordingSender{}
	r := newTestRunner(dir)
	r.sender = sender
	r.ensurePlaceholder(context.Background(), bot.InboxRecord{UpdateID: 4242, ChatID: 111, Text: "سلام", MessageID: 10})
	first := readPlaceholderDoc(t, dir)
	// The replacement send now fails (429 storm).
	sender.sendMessageReplyErr = errors.New("telegram 429")
	r.cfg.Now = func() int64 { return 1700000060 }
	r.ensurePlaceholder(context.Background(), bot.InboxRecord{UpdateID: 4243, ChatID: 111, Text: "دوباره", MessageID: 20})
	if sender.count("deleteMessage") != 0 {
		t.Fatalf("deleteMessage calls = %d, want 0 (old card must survive a failed replacement)", sender.count("deleteMessage"))
	}
	second := readPlaceholderDoc(t, dir)
	if second.Mid != first.Mid || second.UpdateID != 4242 {
		t.Fatalf("placeholder after failed replacement = %+v, want the first card %+v", second, first)
	}
	if !r.placeholderActive() {
		t.Fatal("placeholder not active after failed replacement")
	}
}

// The ⏳ card is a reply to the user's message (v0.6.8): with a
// message_id it is sent via sendMessageReply threaded onto that
// message; without one (synthetic queue records) it falls back
// to a plain send.
func TestEnsurePlaceholderIsReply(t *testing.T) {
	dir := fixtureDir(t)
	sender := &recordingSender{}
	r := newTestRunner(dir)
	r.sender = sender
	r.ensurePlaceholder(context.Background(), bot.InboxRecord{UpdateID: 4242, ChatID: 111, Text: "سلام", MessageID: 55})
	if sender.count("sendMessageReply") != 1 || sender.count("sendMessage") != 0 {
		t.Fatalf("calls = %v, want exactly one sendMessageReply", sender.calls)
	}
	if c := sender.calls[0]; c.replyTo != 55 {
		t.Fatalf("card replyTo = %d, want 55", c.replyTo)
	}
	// No message_id: plain send, no reply threading.
	dir2 := fixtureDir(t)
	sender2 := &recordingSender{}
	r2 := newTestRunner(dir2)
	r2.sender = sender2
	r2.ensurePlaceholder(context.Background(), bot.InboxRecord{UpdateID: 4244, ChatID: 111, Text: "[صف کار — تسک #1] انجامش بده"})
	if sender2.count("sendMessage") != 1 || sender2.count("sendMessageReply") != 0 {
		t.Fatalf("calls = %v, want exactly one plain sendMessage", sender2.calls)
	}
}

// clearPlaceholder deletes the message AND the persisted file.
func TestClearPlaceholderDropsFile(t *testing.T) {
	dir := fixtureDir(t)
	sender := &recordingSender{}
	r := newTestRunner(dir)
	r.sender = sender
	r.ensurePlaceholder(context.Background(), bot.InboxRecord{UpdateID: 4242, ChatID: 111, Text: "سلام"})
	r.clearPlaceholder(context.Background())
	if _, err := os.Stat(filepath.Join(dir, "placeholder.json")); !os.IsNotExist(err) {
		t.Fatal("placeholder.json still exists after clearPlaceholder")
	}
	if sender.count("deleteMessage") != 1 {
		t.Fatalf("deleteMessage calls = %d, want 1", sender.count("deleteMessage"))
	}
}

// A fresh persisted placeholder is adopted at startup: the
// jobs loop can resume rendering it, no new card is sent.
func TestRecoverPlaceholderFresh(t *testing.T) {
	dir := fixtureDir(t)
	sender := &recordingSender{}
	r := newTestRunner(dir)
	r.sender = sender
	writeJSONFile(t, filepath.Join(dir, "placeholder.json"), map[string]any{
		"mid": 77, "chat_id": 111, "since": 1700000000 - 30, "update_id": 4242,
	})
	r.recoverPlaceholder(context.Background())
	if !r.placeholderActive() {
		t.Fatal("fresh placeholder was not adopted")
	}
	if sender.count("deleteMessage") != 0 {
		t.Fatal("fresh placeholder must not be deleted")
	}
	if sender.count("sendMessage") != 0 {
		t.Fatal("adopting must not send a new card")
	}
	// The adopted card keeps its ❌ لغو button.
	r.phMu.Lock()
	kb := r.phKB
	r.phMu.Unlock()
	if kb == nil {
		t.Fatal("adopted placeholder has no cancel keyboard")
	}
}

// A stale persisted placeholder is deleted via the API and the
// file is dropped.
func TestRecoverPlaceholderStale(t *testing.T) {
	dir := fixtureDir(t)
	sender := &recordingSender{}
	r := newTestRunner(dir)
	r.sender = sender
	writeJSONFile(t, filepath.Join(dir, "placeholder.json"), map[string]any{
		"mid": 77, "chat_id": 111, "since": 1700000000 - 300, "update_id": 4242,
	})
	r.recoverPlaceholder(context.Background())
	if r.placeholderActive() {
		t.Fatal("stale placeholder was adopted")
	}
	if sender.count("deleteMessage") != 1 {
		t.Fatalf("deleteMessage calls = %d, want 1 (stale card deleted)", sender.count("deleteMessage"))
	}
	if _, err := os.Stat(filepath.Join(dir, "placeholder.json")); !os.IsNotExist(err) {
		t.Fatal("stale placeholder.json was not dropped")
	}
}

// A corrupt persisted file is dropped silently, no API calls.
func TestRecoverPlaceholderCorrupt(t *testing.T) {
	dir := fixtureDir(t)
	sender := &recordingSender{}
	r := newTestRunner(dir)
	r.sender = sender
	if err := os.WriteFile(filepath.Join(dir, "placeholder.json"), []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	r.recoverPlaceholder(context.Background())
	if r.placeholderActive() {
		t.Fatal("corrupt placeholder was adopted")
	}
	if len(sender.calls) != 0 {
		t.Fatalf("corrupt placeholder caused API calls: %v", sender.calls)
	}
	if _, err := os.Stat(filepath.Join(dir, "placeholder.json")); !os.IsNotExist(err) {
		t.Fatal("corrupt placeholder.json was not dropped")
	}
}

// A file with mid/since but no chat_id falls back to
// state.json's owner_chat_id (Python's behaviour).
func TestRecoverPlaceholderOwnerFallback(t *testing.T) {
	dir := fixtureDir(t)
	sender := &recordingSender{}
	r := newTestRunner(dir)
	r.sender = sender
	writeJSONFile(t, filepath.Join(dir, "state.json"), map[string]any{"owner_chat_id": 999})
	writeJSONFile(t, filepath.Join(dir, "placeholder.json"), map[string]any{
		"mid": 77, "since": 1700000000 - 10, "update_id": 4242,
	})
	r.recoverPlaceholder(context.Background())
	if !r.placeholderActive() {
		t.Fatal("placeholder with owner fallback was not adopted")
	}
	r.phMu.Lock()
	chatID := r.phChatID
	r.phMu.Unlock()
	if chatID != 999 {
		t.Fatalf("adopted chat_id = %d, want 999 (owner fallback)", chatID)
	}
}

// No file at all: recovery is a silent no-op.
func TestRecoverPlaceholderNoFile(t *testing.T) {
	dir := fixtureDir(t)
	sender := &recordingSender{}
	r := newTestRunner(dir)
	r.sender = sender
	r.recoverPlaceholder(context.Background())
	if r.placeholderActive() {
		t.Fatal("no placeholder file but one is active")
	}
	if len(sender.calls) != 0 {
		t.Fatalf("no-file recovery caused API calls: %v", sender.calls)
	}
}

// A stale placeholder whose turn is STILL IN FLIGHT (the
// worker still holds the claim) is adopted regardless of age —
// a restart mid-turn must not lose the live card (v0.6.6).
func TestRecoverPlaceholderStaleButClaimed(t *testing.T) {
	dir := fixtureDir(t)
	sender := &recordingSender{}
	r := newTestRunner(dir)
	r.sender = sender
	writeJSONFile(t, filepath.Join(dir, "inbox", "claimed-msg-4242.json"), map[string]any{
		"update_id": 4242, "chat_id": 111, "text": "سلام",
	})
	writeJSONFile(t, filepath.Join(dir, "placeholder.json"), map[string]any{
		"mid": 77, "chat_id": 111, "since": 1700000000 - 300, "update_id": 4242,
	})
	r.recoverPlaceholder(context.Background())
	if !r.placeholderActive() {
		t.Fatal("stale-but-claimed placeholder was not adopted")
	}
	if sender.count("deleteMessage") != 0 {
		t.Fatal("stale-but-claimed placeholder must not be deleted")
	}
	if _, err := os.Stat(filepath.Join(dir, "placeholder.json")); err != nil {
		t.Fatal("stale-but-claimed placeholder.json was dropped")
	}
	// The adopted card keeps its ❌ لغو button.
	r.phMu.Lock()
	kb := r.phKB
	r.phMu.Unlock()
	if kb == nil {
		t.Fatal("adopted in-flight placeholder has no cancel keyboard")
	}
}

// A stale placeholder with FRESH per-turn progress (a live
// worker refreshing its own progress-<uid>.json) is adopted
// too — the claim file is not the only in-flight signal
// (v0.6.6).
func TestRecoverPlaceholderStaleButFreshProgress(t *testing.T) {
	dir := fixtureDir(t)
	sender := &recordingSender{}
	r := newTestRunner(dir)
	r.sender = sender
	writeJSONFile(t, filepath.Join(dir, "progress-4242.json"), map[string]any{
		"text": "دارم کار می‌کنم", "ts": 1700000000 - 60,
	})
	writeJSONFile(t, filepath.Join(dir, "placeholder.json"), map[string]any{
		"mid": 77, "chat_id": 111, "since": 1700000000 - 300, "update_id": 4242,
	})
	r.recoverPlaceholder(context.Background())
	if !r.placeholderActive() {
		t.Fatal("stale placeholder with fresh progress was not adopted")
	}
	if sender.count("deleteMessage") != 0 {
		t.Fatal("stale placeholder with fresh progress must not be deleted")
	}
}

// Legacy fallback: a stale placeholder is still adopted when
// the SHARED progress.json (pre-0.6.38 worker) is fresh and
// names this turn — but a fresh shared file naming ANOTHER
// turn must not rescue a dead card (v0.6.38).
func TestRecoverPlaceholderStaleButFreshLegacyProgress(t *testing.T) {
	dir := fixtureDir(t)
	sender := &recordingSender{}
	r := newTestRunner(dir)
	r.sender = sender
	writeJSONFile(t, filepath.Join(dir, "progress.json"), map[string]any{
		"text": "دارم کار می‌کنم", "ts": 1700000000 - 60, "update_id": 4242,
	})
	writeJSONFile(t, filepath.Join(dir, "placeholder.json"), map[string]any{
		"mid": 77, "chat_id": 111, "since": 1700000000 - 300, "update_id": 4242,
	})
	r.recoverPlaceholder(context.Background())
	if !r.placeholderActive() {
		t.Fatal("stale placeholder with fresh legacy progress naming it was not adopted")
	}

	dir2 := fixtureDir(t)
	r2 := newTestRunner(dir2)
	r2.sender = sender
	writeJSONFile(t, filepath.Join(dir2, "progress.json"), map[string]any{
		"text": "کار نوبت دیگر", "ts": 1700000000 - 60, "update_id": 9999,
	})
	writeJSONFile(t, filepath.Join(dir2, "placeholder.json"), map[string]any{
		"mid": 77, "chat_id": 111, "since": 1700000000 - 300, "update_id": 4242,
	})
	r2.recoverPlaceholder(context.Background())
	if r2.placeholderActive() {
		t.Fatal("stale placeholder rescued by another turn's legacy progress")
	}
	if sender.count("deleteMessage") != 1 {
		t.Fatalf("deleteMessage calls = %d, want 1 (dead stale card deleted)", sender.count("deleteMessage"))
	}
}

// A stale placeholder with STALE per-turn progress and no
// claim is still deleted — stale progress must not rescue a
// dead card (v0.6.6).
func TestRecoverPlaceholderStaleDeadProgress(t *testing.T) {
	dir := fixtureDir(t)
	sender := &recordingSender{}
	r := newTestRunner(dir)
	r.sender = sender
	writeJSONFile(t, filepath.Join(dir, "progress-4242.json"), map[string]any{
		"text": "دارم کار می‌کنم", "ts": 1700000000 - 900,
	})
	writeJSONFile(t, filepath.Join(dir, "placeholder.json"), map[string]any{
		"mid": 77, "chat_id": 111, "since": 1700000000 - 300, "update_id": 4242,
	})
	r.recoverPlaceholder(context.Background())
	if r.placeholderActive() {
		t.Fatal("stale placeholder with stale progress was adopted")
	}
	if sender.count("deleteMessage") != 1 {
		t.Fatalf("deleteMessage calls = %d, want 1 (dead stale card deleted)", sender.count("deleteMessage"))
	}
	if _, err := os.Stat(filepath.Join(dir, "placeholder.json")); !os.IsNotExist(err) {
		t.Fatal("dead stale placeholder.json was not dropped")
	}
}

// dropPlaceholderState (card deleted mid-turn) also drops the
// persisted file, so a later startup never adopts a dead card.
func TestDropPlaceholderStateDropsFile(t *testing.T) {
	dir := fixtureDir(t)
	sender := &recordingSender{}
	r := newTestRunner(dir)
	r.sender = sender
	r.ensurePlaceholder(context.Background(), bot.InboxRecord{UpdateID: 4242, ChatID: 111, Text: "سلام"})
	r.dropPlaceholderState()
	if _, err := os.Stat(filepath.Join(dir, "placeholder.json")); !os.IsNotExist(err) {
		t.Fatal("placeholder.json still exists after dropPlaceholderState")
	}
	if sender.count("deleteMessage") != 0 {
		t.Fatal("dropPlaceholderState must not delete the (already gone) message")
	}
}

// clearPlaceholderFor (v0.6.8): only the reply of the turn the
// card belongs to clears it — an instant menu answer delivered
// while a worker turn is in flight leaves the live card alone.
func TestClearPlaceholderForOwnerOnly(t *testing.T) {
	dir := fixtureDir(t)
	sender := &recordingSender{}
	r := newTestRunner(dir)
	r.sender = sender
	r.ensurePlaceholder(context.Background(), bot.InboxRecord{UpdateID: 4242, ChatID: 111, Text: "سلام"})
	// Another turn's reply (e.g. an instant menu answer) clears nothing.
	r.clearPlaceholderFor(context.Background(), "4243")
	if !r.placeholderActive() {
		t.Fatal("another turn's reply cleared the live card")
	}
	if sender.count("deleteMessage") != 0 {
		t.Fatalf("deleteMessage calls = %d, want 0", sender.count("deleteMessage"))
	}
	// The owning turn's reply clears it.
	r.clearPlaceholderFor(context.Background(), "4242")
	if r.placeholderActive() {
		t.Fatal("owning turn's reply did not clear the card")
	}
	if sender.count("deleteMessage") != 1 {
		t.Fatalf("deleteMessage calls = %d, want 1", sender.count("deleteMessage"))
	}
}

// afterSendEffects clears the card only for its owner's reply
// (v0.6.8): a menu answer flushed mid-turn must not kill the
// progress bar.
func TestAfterSendEffectsKeepsForeignCard(t *testing.T) {
	dir := fixtureDir(t)
	sender := &recordingSender{}
	r := newTestRunner(dir)
	r.sender = sender
	r.ensurePlaceholder(context.Background(), bot.InboxRecord{UpdateID: 4242, ChatID: 111, Text: "سلام"})
	doc := OutboxDoc{ChatID: 111, Text: "منو"}
	r.afterSendEffects(context.Background(), doc, "4243", true)
	if !r.placeholderActive() {
		t.Fatal("menu reply cleared the in-flight card")
	}
	if sender.count("deleteMessage") != 0 {
		t.Fatalf("deleteMessage calls = %d, want 0", sender.count("deleteMessage"))
	}
	r.afterSendEffects(context.Background(), doc, "4242", true)
	if r.placeholderActive() {
		t.Fatal("owning reply did not clear the card")
	}
	if sender.count("deleteMessage") != 1 {
		t.Fatalf("deleteMessage calls = %d, want 1", sender.count("deleteMessage"))
	}
}

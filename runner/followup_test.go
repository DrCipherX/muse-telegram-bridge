// Follow-up append (v0.6.8, msg 570038677): a plain message
// arriving while a turn is in flight in the same session joins
// that turn instead of waking a second worker for it. Fakes
// only, temp bridge dirs, no live token or network.
package runner

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"musebridge/bot"
)

func writeClaimed(t *testing.T, dir string, uid int64, rec bot.InboxRecord, mtime int64) {
	t.Helper()
	raw, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "inbox", "claimed-msg-"+itoa(uid)+".json")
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

func readClaimedText(t *testing.T, dir string, uid int64) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, "inbox", "claimed-msg-"+itoa(uid)+".json"))
	if err != nil {
		t.Fatalf("claimed file unreadable: %v", err)
	}
	var rec bot.InboxRecord
	if err := json.Unmarshal(raw, &rec); err != nil {
		t.Fatal(err)
	}
	return rec.Text
}

func TestTryAppendFollowUp(t *testing.T) {
	now := int64(1700000000)
	inflight := bot.InboxRecord{UpdateID: 5000, ChatID: 111, Text: "متن اصلی پیام", Session: "main"}
	follow := bot.InboxRecord{UpdateID: 5001, ChatID: 111, Text: "و اینم اضافه کن", Session: "main"}

	// Merges into a fresh in-flight turn of the same session.
	dir := fixtureDir(t)
	r := newTestRunner(dir)
	writeClaimed(t, dir, 5000, inflight, now)
	if !r.tryAppendFollowUp(follow) {
		t.Fatal("fresh in-flight turn did not accept the follow-up")
	}
	got := readClaimedText(t, dir, 5000)
	if !strings.Contains(got, "متن اصلی پیام") || !strings.Contains(got, "[پیام تکمیلی]: و اینم اضافه کن") {
		t.Fatalf("merged text = %q", got)
	}

	// No in-flight turn: no merge.
	dir = fixtureDir(t)
	r = newTestRunner(dir)
	if r.tryAppendFollowUp(follow) {
		t.Fatal("merged with no turn in flight")
	}

	// Follow-up is a command: never merges.
	dir = fixtureDir(t)
	r = newTestRunner(dir)
	writeClaimed(t, dir, 5000, inflight, now)
	if r.tryAppendFollowUp(bot.InboxRecord{UpdateID: 5001, ChatID: 111, Text: "/menu", Session: "main"}) {
		t.Fatal("command merged as a follow-up")
	}

	// Follow-up is a button tap: never merges.
	dir = fixtureDir(t)
	r = newTestRunner(dir)
	writeClaimed(t, dir, 5000, inflight, now)
	if r.tryAppendFollowUp(bot.InboxRecord{UpdateID: 5001, ChatID: 111, Text: "[دکمه] menu", Session: "main"}) {
		t.Fatal("button tap merged as a follow-up")
	}

	// In-flight turn is a queue dispatch: never accepts.
	dir = fixtureDir(t)
	r = newTestRunner(dir)
	writeClaimed(t, dir, 5000, bot.InboxRecord{UpdateID: 5000, ChatID: 111, Text: "[صف کار — تسک #1] انجامش بده", Session: "main"}, now)
	if r.tryAppendFollowUp(follow) {
		t.Fatal("queue turn accepted a follow-up")
	}

	// Stale claim (older than the 45s recovery window): no merge.
	dir = fixtureDir(t)
	r = newTestRunner(dir)
	writeClaimed(t, dir, 5000, inflight, now-300)
	if r.tryAppendFollowUp(follow) {
		t.Fatal("stale claim accepted a follow-up")
	}

	// Different session: no merge.
	dir = fixtureDir(t)
	r = newTestRunner(dir)
	writeClaimed(t, dir, 5000, bot.InboxRecord{UpdateID: 5000, ChatID: 111, Text: "متن اصلی پیام", Session: "g123"}, now)
	if r.tryAppendFollowUp(follow) {
		t.Fatal("other session's turn accepted a follow-up")
	}

	// Different chat: no merge.
	dir = fixtureDir(t)
	r = newTestRunner(dir)
	writeClaimed(t, dir, 5000, bot.InboxRecord{UpdateID: 5000, ChatID: 222, Text: "متن اصلی پیام", Session: "main"}, now)
	if r.tryAppendFollowUp(follow) {
		t.Fatal("other chat's turn accepted a follow-up")
	}
}

// dispatchOne merges a deferred follow-up instead of restoring
// it for the hook (v0.6.8): the follow-up's claimed file is
// deleted, no placeholder is sent, no second turn is woken.
func TestDispatchMergesFollowUp(t *testing.T) {
	dir := fixtureDir(t)
	sender := &recordingSender{}
	r := newTestRunner(dir)
	r.sender = sender
	r.cfg.Dispatch = func(ctx context.Context, rec bot.InboxRecord) (bot.Reply, error) {
		return bot.Reply{Deferred: true}, nil
	}
	// The in-flight turn (a hook worker holds this claim).
	writeClaimed(t, dir, 5000, bot.InboxRecord{UpdateID: 5000, ChatID: 111, Text: "متن اصلی", Session: "main"}, 1700000000)
	// The follow-up, as the dispatch loop would claim it.
	raw, _ := json.Marshal(bot.InboxRecord{UpdateID: 5001, ChatID: 111, Text: "و اینم اضافه کن", Session: "main"})
	if err := os.WriteFile(filepath.Join(dir, "inbox", "msg-5001.json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	r.dispatchOne(context.Background(), 5001)
	if _, err := os.Stat(filepath.Join(dir, "inbox", "claimed-msg-5001.json")); !os.IsNotExist(err) {
		t.Fatal("follow-up's claimed file was not deleted")
	}
	if _, err := os.Stat(filepath.Join(dir, "inbox", "msg-5001.json")); !os.IsNotExist(err) {
		t.Fatal("follow-up was restored for the hook instead of merging")
	}
	if sender.count("sendMessage") != 0 || sender.count("sendMessageReply") != 0 {
		t.Fatalf("merge sent a placeholder: %v", sender.calls)
	}
	if got := readClaimedText(t, dir, 5000); !strings.Contains(got, "[پیام تکمیلی]: و اینم اضافه کن") {
		t.Fatalf("in-flight text = %q", got)
	}
}

// v0.6.32 claim race: when a redelivered update re-created the
// plain file beside a live claim, dispatchOne's blind rename
// OVERWROTE the worker's claimed record (rename(2) replaces the
// destination) and started a second turn within ~1s. The claim
// wins: the plain duplicate is left for the gateway's
// skip-claimed, and the claimed record is untouched.
func TestDispatchOneDoesNotOverwriteLiveClaim(t *testing.T) {
	dir := fixtureDir(t)
	sender := &recordingSender{}
	r := newTestRunner(dir)
	r.sender = sender
	r.cfg.Dispatch = func(ctx context.Context, rec bot.InboxRecord) (bot.Reply, error) {
		return bot.Reply{Deferred: true}, nil
	}
	// A worker holds this claim (the live record).
	writeClaimed(t, dir, 5000, bot.InboxRecord{UpdateID: 5000, ChatID: 111, Text: "متن اصلی", Session: "main"}, 1700000000)
	// A redelivered update re-created the plain file.
	raw, _ := json.Marshal(bot.InboxRecord{UpdateID: 5000, ChatID: 111, Text: "متن اصلی (دوباره)", Session: "main"})
	if err := os.WriteFile(filepath.Join(dir, "inbox", "msg-5000.json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	r.dispatchOne(context.Background(), 5000)
	if got := readClaimedText(t, dir, 5000); got != "متن اصلی" {
		t.Fatalf("live claim overwritten: %q", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "inbox", "msg-5000.json")); err != nil {
		t.Fatalf("plain duplicate must be left alone: %v", err)
	}
	if sender.count("sendMessage") != 0 || sender.count("sendMessageReply") != 0 {
		t.Fatalf("no placeholder may be sent for a skipped record: %v", sender.calls)
	}
}

// isPlainUserText: commands and "[...]" control notes are not
// prose; ordinary text (including keypad labels, which the
// engine answers instantly and never defers) is.
func TestIsPlainUserText(t *testing.T) {
	if !isPlainUserText("سلام دنیا") {
		t.Fatal("ordinary text is not plain")
	}
	if isPlainUserText("/menu") || isPlainUserText("[دکمه] menu") || isPlainUserText("[صف کار — تسک #1] x") {
		t.Fatal("control note counted as plain text")
	}
	if isPlainUserText("") || isPlainUserText("   ") {
		t.Fatal("empty text counted as plain")
	}
}

// itoa is the poll package's int-to-string; the runner tests
// need the same spelling for claimed file names.
func itoa(n int64) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}

// Targeted append (v0.6.14, ✏️ button): the sentence joins the
// tapped turn, not the newest in-flight one.
func TestTryAppendFollowUpTo(t *testing.T) {
	now := int64(1700000000)
	target := bot.InboxRecord{UpdateID: 5000, ChatID: 111, Text: "متن اصلی پیام", Session: "main"}
	other := bot.InboxRecord{UpdateID: 5002, ChatID: 111, Text: "کار دیگه", Session: "main"}
	follow := bot.InboxRecord{UpdateID: 5001, ChatID: 111, Text: "و اینم اضافه کن", Session: "main"}

	// Merges into the tapped turn even when a newer turn runs.
	dir := fixtureDir(t)
	r := newTestRunner(dir)
	writeClaimed(t, dir, 5000, target, now)
	writeClaimed(t, dir, 5002, other, now)
	if !r.tryAppendFollowUpTo(follow, 5000) {
		t.Fatal("tapped turn did not accept the follow-up")
	}
	if got := readClaimedText(t, dir, 5000); !strings.Contains(got, "[پیام تکمیلی]: و اینم اضافه کن") {
		t.Fatalf("target text = %q", got)
	}
	if got := readClaimedText(t, dir, 5002); strings.Contains(got, "و اینم اضافه کن") {
		t.Fatalf("newer turn got the follow-up: %q", got)
	}

	// Finished turn (no claimed file): no merge.
	dir = fixtureDir(t)
	r = newTestRunner(dir)
	if r.tryAppendFollowUpTo(follow, 5000) {
		t.Fatal("finished turn accepted a follow-up")
	}

	// Stale claim: no merge.
	dir = fixtureDir(t)
	r = newTestRunner(dir)
	writeClaimed(t, dir, 5000, target, now-300)
	if r.tryAppendFollowUpTo(follow, 5000) {
		t.Fatal("stale claim accepted a follow-up")
	}
}

// dispatchOne with a FollowUpUID merges into the tapped turn,
// never into a newer running turn (v0.6.14).
func TestDispatchMergesButtonFollowUp(t *testing.T) {
	dir := fixtureDir(t)
	sender := &recordingSender{}
	r := newTestRunner(dir)
	r.sender = sender
	r.cfg.Dispatch = func(ctx context.Context, rec bot.InboxRecord) (bot.Reply, error) {
		return bot.Reply{Deferred: true, FollowUpUID: 5000,
			RewriteText: "[پیام تکمیلی به جواب قبلی]: و اینم"}, nil
	}
	writeClaimed(t, dir, 5000, bot.InboxRecord{UpdateID: 5000, ChatID: 111, Text: "متن اصلی", Session: "main"}, 1700000000)
	writeClaimed(t, dir, 5002, bot.InboxRecord{UpdateID: 5002, ChatID: 111, Text: "کار دیگه", Session: "main"}, 1700000000)
	raw, _ := json.Marshal(bot.InboxRecord{UpdateID: 5001, ChatID: 111, Text: "و اینم اضافه کن", Session: "main"})
	if err := os.WriteFile(filepath.Join(dir, "inbox", "msg-5001.json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	r.dispatchOne(context.Background(), 5001)
	if _, err := os.Stat(filepath.Join(dir, "inbox", "claimed-msg-5001.json")); !os.IsNotExist(err) {
		t.Fatal("follow-up's claimed file was not deleted")
	}
	if _, err := os.Stat(filepath.Join(dir, "inbox", "msg-5001.json")); !os.IsNotExist(err) {
		t.Fatal("follow-up was restored for the hook instead of merging")
	}
	if got := readClaimedText(t, dir, 5000); !strings.Contains(got, "[پیام تکمیلی]: و اینم اضافه کن") {
		t.Fatalf("target text = %q", got)
	}
	if got := readClaimedText(t, dir, 5002); strings.Contains(got, "و اینم اضافه کن") {
		t.Fatalf("newer turn got the follow-up: %q", got)
	}
}

// dispatchOne with a FollowUpUID whose turn already finished
// restores the record for the hook with the rewritten
// "[پیام تکمیلی …]" text (v0.6.14).
func TestDispatchButtonFollowUpFinishedTurn(t *testing.T) {
	dir := fixtureDir(t)
	sender := &recordingSender{}
	r := newTestRunner(dir)
	r.sender = sender
	r.cfg.Dispatch = func(ctx context.Context, rec bot.InboxRecord) (bot.Reply, error) {
		return bot.Reply{Deferred: true, FollowUpUID: 5000,
			RewriteText: "[پیام تکمیلی به جواب قبلی]: و اینم"}, nil
	}
	raw, _ := json.Marshal(bot.InboxRecord{UpdateID: 5001, ChatID: 111, Text: "و اینم اضافه کن", Session: "main"})
	if err := os.WriteFile(filepath.Join(dir, "inbox", "msg-5001.json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	r.dispatchOne(context.Background(), 5001)
	raw2, err := os.ReadFile(filepath.Join(dir, "inbox", "msg-5001.json"))
	if err != nil {
		t.Fatalf("follow-up was not restored for the hook: %v", err)
	}
	var rec bot.InboxRecord
	if err := json.Unmarshal(raw2, &rec); err != nil {
		t.Fatal(err)
	}
	if rec.Text != "[پیام تکمیلی به جواب قبلی]: و اینم" {
		t.Fatalf("restored text = %q", rec.Text)
	}
}

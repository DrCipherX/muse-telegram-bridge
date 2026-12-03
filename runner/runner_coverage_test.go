// Supplementary runner coverage (step 6): the paths the main
// runner_test.go does not exercise — duplicate suppression,
// 429/ambiguous/permanent failures, task_done queue advance,
// HTML 400 fallback, action-button round-trip, gates, pairing,
// callbacks, reminders, and live progress. Same rules: fakes
// only, temp bridge dirs, no live token or network.
package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"musebridge/bot"
	"musebridge/outbox"
	"musebridge/poll"
	"musebridge/tg"
)

// recordingSender records calls per method and can inject one
// failure into SendMessage (returned once, then cleared) or a
// persistent failure into EditMessageText.
type recordingSender struct {
	mu sync.Mutex

	calls               []recCall
	sendMessageErr      error
	sendMessageOnce     error
	sendMessageReplyErr error
	editMessageErr      error
	nextMsgID           int64
}

type recCall struct {
	method    string
	chatID    int64
	text      string
	parseMode string
	msgID     int64
	replyTo   int64
	kb        map[string]any
}

func (f *recordingSender) record(c recCall) {
	f.mu.Lock()
	f.calls = append(f.calls, c)
	f.mu.Unlock()
}

func (f *recordingSender) SendMessage(ctx context.Context, chatID int64, text, parseMode string, kb map[string]any, threadID int64) (int64, error) {
	f.nextMsgID++
	mid := f.nextMsgID
	if f.sendMessageOnce != nil {
		err := f.sendMessageOnce
		f.sendMessageOnce = nil
		f.record(recCall{method: "sendMessage", chatID: chatID, text: text, parseMode: parseMode, msgID: mid, kb: kb})
		return 0, err
	}
	if f.sendMessageErr != nil {
		f.record(recCall{method: "sendMessage", chatID: chatID, text: text, parseMode: parseMode, msgID: mid, kb: kb})
		return 0, f.sendMessageErr
	}
	f.record(recCall{method: "sendMessage", chatID: chatID, text: text, parseMode: parseMode, msgID: mid, kb: kb})
	return mid, nil
}

func (f *recordingSender) SendMessageReply(ctx context.Context, chatID int64, text, parseMode string, kb map[string]any, threadID, replyTo int64) (int64, error) {
	f.nextMsgID++
	mid := f.nextMsgID
	if f.sendMessageReplyErr != nil {
		f.record(recCall{method: "sendMessageReply", chatID: chatID, text: text, parseMode: parseMode, msgID: mid, replyTo: replyTo, kb: kb})
		return 0, f.sendMessageReplyErr
	}
	f.record(recCall{method: "sendMessageReply", chatID: chatID, text: text, parseMode: parseMode, msgID: mid, replyTo: replyTo, kb: kb})
	return mid, nil
}

func (f *recordingSender) SendDocument(ctx context.Context, chatID int64, path, caption string, threadID int64) error {
	f.record(recCall{method: "sendDocument", chatID: chatID, text: caption})
	return nil
}

func (f *recordingSender) SendPoll(ctx context.Context, chatID int64, question string, options []string, multi bool, threadID int64) error {
	f.record(recCall{method: "sendPoll", chatID: chatID, text: question})
	return nil
}

func (f *recordingSender) AnswerCallback(ctx context.Context, id, text string) error {
	f.record(recCall{method: "answerCallbackQuery", text: id})
	return nil
}

func (f *recordingSender) EditMessageText(ctx context.Context, chatID, messageID int64, text, parseMode string, kb map[string]any) error {
	if f.editMessageErr != nil {
		f.record(recCall{method: "editMessageText", chatID: chatID, text: text, msgID: messageID})
		return f.editMessageErr
	}
	f.record(recCall{method: "editMessageText", chatID: chatID, text: text, msgID: messageID})
	return nil
}

func (f *recordingSender) EditMessageReplyMarkup(ctx context.Context, chatID, messageID int64, kb map[string]any) error {
	f.record(recCall{method: "editMessageReplyMarkup", chatID: chatID, msgID: messageID, kb: kb})
	return nil
}

func (f *recordingSender) DeleteMessage(ctx context.Context, chatID, messageID int64) error {
	f.record(recCall{method: "deleteMessage", chatID: chatID, msgID: messageID})
	return nil
}

func (f *recordingSender) SendChatAction(ctx context.Context, chatID int64, action string) error {
	f.record(recCall{method: "sendChatAction", chatID: chatID, text: action})
	return nil
}

func (f *recordingSender) SetMessageReaction(ctx context.Context, chatID, messageID int64, emoji string) error {
	f.record(recCall{method: "setMessageReaction", chatID: chatID, msgID: messageID, text: emoji})
	return nil
}

func (f *recordingSender) count(method string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if c.method == method {
			n++
		}
	}
	return n
}

func (f *recordingSender) texts(method string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, c := range f.calls {
		if c.method == method {
			out = append(out, c.text)
		}
	}
	return out
}

func writeJSONFile(t *testing.T, path string, v any) {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

func dropInboxMsg(t *testing.T, dir string, id, chatID int64, text string) {
	t.Helper()
	writeJSONFile(t, filepath.Join(dir, "inbox", fmt.Sprintf("msg-%d.json", id)), map[string]any{
		"update_id": id, "chat_id": chatID, "text": text,
		"date": 1700000000, "from": "tester", "session": "main",
	})
}

func newTestRunner(dir string) *Runner {
	return New(Config{
		LiveDir:      dir,
		Now:          func() int64 { return 1700000000 },
		PythonActive: func() bool { return false },
	})
}

func testFlusher(t *testing.T, dir string) (*Runner, *recordingSender) {
	t.Helper()
	sender := &recordingSender{}
	r := newTestRunner(dir)
	r.sender = sender
	reg, err := outbox.LoadRegistry(filepath.Join(dir, "sent_registry.json"))
	if err != nil {
		t.Fatal(err)
	}
	r.registry = reg
	r.flusher = outbox.NewFlusher(
		filepath.Join(dir, "outbox"), filepath.Join(dir, "sent"),
		filepath.Join(dir, "failed"), filepath.Join(dir, "trash"),
		reg, cancelledIDs(dir))
	r.flusher.Now = func() int64 { return 1700000000 }
	return r, sender
}

// ---- dispatch ------------------------------------------------

// An instant local answer writes exactly one outbox reply and
// appends the exchange to the transcript.
func TestDispatchInstantAnswerWritesReplyAndTranscript(t *testing.T) {
	dir := fixtureDir(t)
	sender := &recordingSender{}
	r := newTestRunner(dir)
	r.sender = sender
	r.cfg.Dispatch = func(ctx context.Context, rec bot.InboxRecord) (bot.Reply, error) {
		return bot.Reply{ChatID: rec.ChatID, Text: "منو"}, nil
	}
	dropInboxMsg(t, dir, 100, 111, "/menu")
	r.dispatchScan(context.Background())
	r.dispatchScan(context.Background()) // second scan must not duplicate

	raw, err := os.ReadFile(filepath.Join(dir, "outbox", "reply-100.json"))
	if err != nil {
		t.Fatalf("reply-100 missing: %v", err)
	}
	var doc OutboxDoc
	if err := json.Unmarshal(raw, &doc); err != nil || doc.Text != "منو" {
		t.Fatalf("reply-100 = %s (err %v)", raw, err)
	}
	ents, _ := os.ReadDir(filepath.Join(dir, "outbox"))
	if len(ents) != 1 {
		t.Fatalf("outbox has %d files, want 1", len(ents))
	}
	tr, err := os.ReadFile(filepath.Join(dir, "transcript.md"))
	if err != nil || !strings.Contains(string(tr), "کاربر (تلگرام): /menu") || !strings.Contains(string(tr), "[Muse]: منو") {
		t.Fatalf("transcript missing the exchange: %q (err %v)", tr, err)
	}
}

// A cancelled note is answered with silence.
func TestDispatchCancelledSilence(t *testing.T) {
	dir := fixtureDir(t)
	writeJSONFile(t, filepath.Join(dir, "state.json"), map[string]any{
		"owner_chat_id": 111,
		"cancelled":     map[string]int64{"102": 1700000000},
	})
	sender := &recordingSender{}
	r := newTestRunner(dir)
	r.sender = sender
	r.cfg.Dispatch = func(ctx context.Context, rec bot.InboxRecord) (bot.Reply, error) {
		return bot.Reply{ChatID: rec.ChatID, Text: "must not land"}, nil
	}
	dropInboxMsg(t, dir, 102, 111, "/menu")
	r.dispatchScan(context.Background())
	if _, err := os.Stat(filepath.Join(dir, "outbox", "reply-102.json")); !os.IsNotExist(err) {
		t.Fatalf("cancelled record produced a reply")
	}
	if _, err := os.Stat(filepath.Join(dir, "inbox", "msg-102.json")); !os.IsNotExist(err) {
		t.Fatalf("cancelled record not removed from inbox")
	}
	raw, _ := os.ReadFile(filepath.Join(dir, "state.json"))
	if strings.Contains(string(raw), `"102"`) {
		t.Fatalf("cancelled id not dropped from state: %s", raw)
	}
}

// An unparsable inbox record is parked in trash, not retried forever.
func TestDispatchUnparsableParked(t *testing.T) {
	dir := fixtureDir(t)
	r := newTestRunner(dir)
	r.sender = &recordingSender{}
	if err := os.WriteFile(filepath.Join(dir, "inbox", "msg-103.json"), []byte("{broken"), 0o644); err != nil {
		t.Fatal(err)
	}
	r.dispatchScan(context.Background())
	r.dispatchScan(context.Background())
	ents, _ := os.ReadDir(filepath.Join(dir, "trash"))
	found := false
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), "unparsable-msg-103-") {
			found = true
		}
	}
	if !found {
		t.Fatalf("unparsable record not parked in trash (trash=%v)", ents)
	}
}

// ---- flush -----------------------------------------------------

// A reply whose update_id is already in sent/ is suppressed as
// a duplicate and never sent.
func TestFlushDuplicateSuppressed(t *testing.T) {
	dir := fixtureDir(t)
	r, sender := testFlusher(t, dir)
	writeJSONFile(t, filepath.Join(dir, "sent", "reply-201.json"), map[string]any{
		"chat_id": 111, "text": "قبلاً فرستاده شده",
	})
	writeJSONFile(t, filepath.Join(dir, "outbox", "reply-201.json"), map[string]any{
		"chat_id": 111, "text": "تکراری",
	})
	r.flushScan(context.Background())
	if sender.count("sendMessage") != 0 {
		t.Fatalf("duplicate reply was sent (%d calls)", sender.count("sendMessage"))
	}
	if _, err := os.Stat(filepath.Join(dir, "outbox", "reply-201.json")); !os.IsNotExist(err) {
		t.Fatalf("duplicate reply still in outbox")
	}
}

// A 429 keeps the file in the outbox for a later retry (no
// attempt burned, no second send within the retry window).
func TestFlushRateLimitedKeepsFile(t *testing.T) {
	dir := fixtureDir(t)
	r, sender := testFlusher(t, dir)
	sender.sendMessageErr = &RateLimitedError{RetryAfter: 30}
	writeJSONFile(t, filepath.Join(dir, "outbox", "reply-202.json"), map[string]any{
		"chat_id": 111, "text": "محدود",
	})
	r.flushScan(context.Background())
	r.flushScan(context.Background())
	if sender.count("sendMessage") != 1 {
		t.Fatalf("sendMessage calls = %d, want 1 (no resend inside the window)", sender.count("sendMessage"))
	}
	if _, err := os.Stat(filepath.Join(dir, "outbox", "reply-202.json")); err != nil {
		t.Fatalf("rate-limited reply left the outbox: %v", err)
	}
}

// An ambiguous failure is treated as delivered, never resent.
func TestFlushAmbiguousTreatedAsDelivered(t *testing.T) {
	dir := fixtureDir(t)
	r, sender := testFlusher(t, dir)
	sender.sendMessageErr = &AmbiguousError{Err: errors.New("remote end closed")}
	writeJSONFile(t, filepath.Join(dir, "outbox", "reply-203.json"), map[string]any{
		"chat_id": 111, "text": "مبهم",
	})
	r.flushScan(context.Background())
	r.flushScan(context.Background())
	if sender.count("sendMessage") != 1 {
		t.Fatalf("sendMessage calls = %d, want 1 (ambiguous must not resend)", sender.count("sendMessage"))
	}
	if _, err := os.Stat(filepath.Join(dir, "sent", "reply-203.json")); err != nil {
		t.Fatalf("ambiguous reply not moved to sent/: %v", err)
	}
}

// A missing attachment still sends the text (Python parity: the
// caption goes as a text message); only a file with NO text parks.
func TestFlushMissingFileParked(t *testing.T) {
	dir := fixtureDir(t)
	r, sender := testFlusher(t, dir)
	writeJSONFile(t, filepath.Join(dir, "outbox", "reply-204.json"), map[string]any{
		"chat_id": 111, "text": "فایل", "file": filepath.Join(dir, "files", "nope.jpg"),
	})
	r.flushScan(context.Background())
	if sender.count("sendDocument") != 0 {
		t.Fatalf("missing file was attempted to send")
	}
	if sender.count("sendMessage") == 0 {
		t.Fatalf("missing-file text was not sent")
	}
	if _, err := os.Stat(filepath.Join(dir, "sent", "reply-204.json")); err != nil {
		t.Fatalf("missing-file reply not moved to sent/: %v", err)
	}
	// A missing file with no text still parks.
	writeJSONFile(t, filepath.Join(dir, "outbox", "reply-205.json"), map[string]any{
		"chat_id": 111, "file": filepath.Join(dir, "files", "nope.jpg"),
	})
	r.flushScan(context.Background())
	if _, err := os.Stat(filepath.Join(dir, "failed", "reply-205.json")); err != nil {
		t.Fatalf("missing-file reply without text not parked in failed/: %v", err)
	}
}

// task_done advances the task's project queue: the task is
// completed and the next queued task of the same project is
// dropped as a "[صف کار]" inbox record. The queue must be on
// (state.json queue_active): with it off or absent, task_done
// only completes the task — Python's _queue_advance returns
// early there, and the old unconditional advance dispatched
// into a paused queue.
func TestFlushTaskDoneAdvancesQueue(t *testing.T) {
	dir := fixtureDir(t)
	r, _ := testFlusher(t, dir)
	writeJSONFile(t, filepath.Join(dir, "state.json"), map[string]any{
		"owner_chat_id": 111, "queue_active": true,
	})
	writeJSONFile(t, filepath.Join(dir, "tasks.json"), map[string]any{
		"tasks": []map[string]any{
			{"id": 1, "text": "اول", "status": "running", "qpos": 1, "created": 1700000000},
			{"id": 2, "text": "دوم", "status": "queued", "qpos": 2, "created": 1700000000},
		},
		"next_id": 3,
	})
	writeJSONFile(t, filepath.Join(dir, "outbox", "reply-205.json"), map[string]any{
		"chat_id": 111, "text": "انجام شد", "task_done": 1,
	})
	r.flushScan(context.Background())
	raw, err := os.ReadFile(filepath.Join(dir, "tasks.json"))
	if err != nil {
		t.Fatal(err)
	}
	var tasksDoc struct {
		Tasks []struct {
			ID     int    `json:"id"`
			Status string `json:"status"`
		} `json:"tasks"`
	}
	if err := json.Unmarshal(raw, &tasksDoc); err != nil {
		t.Fatal(err)
	}
	byID := map[int]string{}
	for _, tk := range tasksDoc.Tasks {
		byID[tk.ID] = tk.Status
	}
	if byID[1] != "done" {
		t.Fatalf("task 1 status = %q, want done", byID[1])
	}
	if byID[2] != "running" {
		t.Fatalf("task 2 status = %q, want running (dispatched next)", byID[2])
	}
	ents, _ := os.ReadDir(filepath.Join(dir, "inbox"))
	found := false
	for _, e := range ents {
		raw, _ := os.ReadFile(filepath.Join(dir, "inbox", e.Name()))
		if strings.Contains(string(raw), "[صف کار — تسک #2]") {
			found = true
		}
	}
	if !found {
		t.Fatalf("no [صف کار] record for task 2 in inbox (inbox=%v)", ents)
	}
}

// task_done with the queue paused (or never started: the fixture
// state has no queue_active) completes the task but dispatches
// nothing — the next task stays queued for when the queue resumes.
func TestFlushTaskDonePausedQueue(t *testing.T) {
	dir := fixtureDir(t)
	r, _ := testFlusher(t, dir)
	writeJSONFile(t, filepath.Join(dir, "tasks.json"), map[string]any{
		"tasks": []map[string]any{
			{"id": 1, "text": "اول", "status": "running", "qpos": 1, "created": 1700000000},
			{"id": 2, "text": "دوم", "status": "queued", "qpos": 2, "created": 1700000000},
		},
		"next_id": 3,
	})
	writeJSONFile(t, filepath.Join(dir, "outbox", "reply-205.json"), map[string]any{
		"chat_id": 111, "text": "انجام شد", "task_done": 1,
	})
	r.flushScan(context.Background())
	raw, err := os.ReadFile(filepath.Join(dir, "tasks.json"))
	if err != nil {
		t.Fatal(err)
	}
	var tasksDoc struct {
		Tasks []struct {
			ID     int    `json:"id"`
			Status string `json:"status"`
		} `json:"tasks"`
	}
	if err := json.Unmarshal(raw, &tasksDoc); err != nil {
		t.Fatal(err)
	}
	byID := map[int]string{}
	for _, tk := range tasksDoc.Tasks {
		byID[tk.ID] = tk.Status
	}
	if byID[1] != "done" {
		t.Fatalf("task 1 status = %q, want done", byID[1])
	}
	if byID[2] != "queued" {
		t.Fatalf("task 2 status = %q, want queued (paused queue must not advance)", byID[2])
	}
	ents, _ := os.ReadDir(filepath.Join(dir, "inbox"))
	for _, e := range ents {
		raw, _ := os.ReadFile(filepath.Join(dir, "inbox", e.Name()))
		if strings.Contains(string(raw), "[صف کار") {
			t.Fatalf("paused queue dispatched a record: %s", e.Name())
		}
	}
}

// ---- delivery --------------------------------------------------

// A 400 on HTML resends the remaining chunks as plain text.
func TestDeliverHTML400FallsBackToPlain(t *testing.T) {
	dir := fixtureDir(t)
	sender := &recordingSender{}
	sender.sendMessageOnce = &tg.APIError{StatusCode: 400, Description: "can't parse entities"}
	reg := newActionsRegistry(dir)
	doc := OutboxDoc{ChatID: 111, Text: "<b>سلام</b> دنیا", ParseMode: "html"}
	if err := deliverDoc(context.Background(), sender, reg, doc, 0, 1700000000, dir, "reply-html400.json"); err != nil {
		t.Fatalf("deliverDoc: %v", err)
	}
	if len(sender.calls) != 2 {
		t.Fatalf("sendMessage calls = %d, want 2 (html fail + plain retry)", len(sender.calls))
	}
	if sender.calls[0].parseMode != "HTML" {
		t.Fatalf("first call parseMode = %q, want HTML", sender.calls[0].parseMode)
	}
	if sender.calls[1].parseMode != "" {
		t.Fatalf("retry parseMode = %q, want plain", sender.calls[1].parseMode)
	}
	if strings.Contains(sender.calls[1].text, "<b>") {
		t.Fatalf("plain retry still contains tags: %q", sender.calls[1].text)
	}
}

// Worker action buttons mint act: keys that resolve back.
func TestBuildMarkupActionsRoundTrip(t *testing.T) {
	dir := fixtureDir(t)
	reg := newActionsRegistry(dir)
	// The test clock is frozen at 1700000000; the registry must
	// judge expiry on that clock, like the Runner wires its own.
	reg.now = func() int64 { return 1700000000 }
	doc := OutboxDoc{
		ChatID: 111, Text: "پنل",
		Buttons: [][]bot.ActionButton{{{Text: "اهداف", Action: "goal:list"}}},
	}
	markup := buildMarkup(reg, doc, time.Now().Unix())
	rows, _ := markup["inline_keyboard"].([]any)
	if len(rows) != 1 {
		t.Fatalf("markup rows = %d, want 1", len(rows))
	}
	row, _ := rows[0].([]any)
	if len(row) != 1 {
		t.Fatalf("row cells = %d, want 1", len(row))
	}
	cell, _ := row[0].(map[string]any)
	cb, _ := cell["callback_data"].(string)
	if !strings.HasPrefix(cb, "act:") {
		t.Fatalf("callback_data = %q, want act:<key>", cb)
	}
	if got := reg.resolve(strings.TrimPrefix(cb, "act:")); got != "goal:list" {
		t.Fatalf("resolve(%q) = %q, want goal:list", cb, got)
	}
}

// chunkText never loses runes and never exceeds the limit.
func TestChunkTextPreservesRunes(t *testing.T) {
	text := strings.Repeat("سلام دنیا\n", 2000)
	chunks := chunkText(text, 4000)
	joined := strings.Join(chunks, "")
	if joined != text {
		t.Fatalf("chunks rejoin to %d runes, want %d", len([]rune(joined)), len([]rune(text)))
	}
	for i, c := range chunks {
		if len([]rune(c)) > 4000 {
			t.Fatalf("chunk %d has %d runes, over the limit", i, len([]rune(c)))
		}
	}
}

// ---- update handling / gates -----------------------------------

// A callback tap is answered at once and dropped as a
// "[دکمه] <data>" inbox record.
func TestHandleCallbackDropsButtonRecord(t *testing.T) {
	dir := fixtureDir(t)
	sender := &recordingSender{}
	r := newTestRunner(dir)
	r.sender = sender
	r.botID = 1
	r.botUsername = "TestBot"
	upd := tg.Update{UpdateID: 300, Raw: map[string]any{
		"callback_query": map[string]any{
			"id":   "cq-1",
			"data": "menu",
			"from": map[string]any{"id": 111, "first_name": "tester"},
			"message": map[string]any{
				"message_id": 7,
				"chat":       map[string]any{"id": 111, "type": "private"},
			},
		},
	}}
	if err := r.handleCallback(context.Background(), upd); err != nil {
		t.Fatalf("handleCallback: %v", err)
	}
	if sender.count("answerCallbackQuery") != 1 {
		t.Fatalf("answerCallbackQuery calls = %d, want 1", sender.count("answerCallbackQuery"))
	}
	raw, err := os.ReadFile(filepath.Join(dir, "inbox", "msg-300.json"))
	if err != nil {
		t.Fatalf("button inbox record missing: %v", err)
	}
	if !strings.Contains(string(raw), `"[دکمه] menu"`) {
		t.Fatalf("button record text wrong: %s", raw)
	}
}

// Gates: owner DM passes, a stranger's DM does not, a plain
// group message does not, a group mention does.
func TestMessageGate(t *testing.T) {
	dir := fixtureDir(t)
	r := newTestRunner(dir)
	r.botID = 1
	r.botUsername = "TestBot"
	msg := func(chatID, sender int64, chatType, text string) map[string]any {
		return map[string]any{
			"chat": map[string]any{"id": chatID, "type": chatType, "title": "گروه تست"},
			"from": map[string]any{"id": sender},
			"text": text,
		}
	}
	if !r.messageGate(context.Background(), msg(111, 111, "private", "سلام")) {
		t.Fatalf("owner DM denied")
	}
	if r.messageGate(context.Background(), msg(999, 999, "private", "سلام")) {
		t.Fatalf("stranger DM allowed")
	}
	if r.messageGate(context.Background(), msg(-100, 999, "group", "سلام بچه‌ها")) {
		t.Fatalf("plain group message allowed")
	}
	// Default audience is "owner": a stranger's mention is
	// denied, the owner's mention passes.
	if r.messageGate(context.Background(), msg(-100, 999, "group", "سلام @TestBot")) {
		t.Fatalf("stranger group mention allowed with owner-only audience")
	}
	if !r.messageGate(context.Background(), msg(-100, 111, "group", "سلام @TestBot")) {
		t.Fatalf("owner group mention denied")
	}
	// Audience "mentioners": a stranger's mention passes, a
	// plain message still does not.
	writeJSONFile(t, filepath.Join(dir, "groups.json"), map[string]any{
		"groups": map[string]any{
			"-100": map[string]any{"audience": "mentioners"},
		},
	})
	if !r.messageGate(context.Background(), msg(-100, 999, "group", "سلام @TestBot")) {
		t.Fatalf("mentioners-audience group mention denied")
	}
	if r.messageGate(context.Background(), msg(-100, 999, "group", "سلام بچه‌ها")) {
		t.Fatalf("plain group message allowed with mentioners audience")
	}
}

// Pairing: "/start <code>" binds the owner and rotates the code.
func TestHandleUnboundBindsOwner(t *testing.T) {
	dir := fixtureDir(t)
	writeJSONFile(t, filepath.Join(dir, "state.json"), map[string]any{"offset": 0})
	if err := os.WriteFile(filepath.Join(dir, "pairing_code.txt"), []byte("abcd1234\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sender := &recordingSender{}
	r := newTestRunner(dir)
	r.sender = sender
	m := map[string]any{
		"chat": map[string]any{"id": 111, "type": "private"},
		"from": map[string]any{"id": 111},
		"text": "/start abcd1234",
	}
	if r.messageGate(context.Background(), m) {
		t.Fatalf("unbound message passed the gate")
	}
	if got := ownerChatID(dir); got != 111 {
		t.Fatalf("owner after bind = %d, want 111", got)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, "pairing_code.txt"))
	if strings.TrimSpace(string(raw)) == "abcd1234" {
		t.Fatalf("pairing code was not rotated")
	}
	got := sender.texts("sendMessage")
	if len(got) == 0 || !strings.Contains(got[0], "وصل شدی") {
		t.Fatalf("bind confirmation not sent: %v", got)
	}
}

// ---- jobs --------------------------------------------------------

// Due reminders fire through the sender.
func TestFireReminders(t *testing.T) {
	dir := fixtureDir(t)
	sender := &recordingSender{}
	r := newTestRunner(dir)
	r.sender = sender
	writeJSONFile(t, filepath.Join(dir, "reminders.json"), map[string]any{
		"next_id": 2,
		"items": []map[string]any{
			{"id": 1, "text": "زنگ بزن", "at": 1699999999},
		},
	})
	r.fireReminders(context.Background())
	got := sender.texts("sendMessage")
	if len(got) != 1 || !strings.Contains(got[0], "زنگ بزن") {
		t.Fatalf("reminder sends = %v, want one ⏰ زنگ بزن", got)
	}
}

// Quiet hours silence user reminders too (v0.6.12, msg 570038683
// audit): a due reminder is NOT sent while the quiet window is
// active — it stays due and fires on the first scan tick after
// the window ends. newTestRunner's clock (1700000000) is 01:43
// Tehran, inside the default 23:00–07:00 window.
func TestFireRemindersDuringQuietHours(t *testing.T) {
	dir := fixtureDir(t)
	sender := &recordingSender{}
	r := newTestRunner(dir)
	r.sender = sender
	writeJSONFile(t, filepath.Join(dir, "settings.json"), map[string]any{
		"quiet_enabled": true, "quiet_start": "23:00", "quiet_end": "07:00",
	})
	writeJSONFile(t, filepath.Join(dir, "reminders.json"), map[string]any{
		"next_id": 2,
		"items": []map[string]any{
			{"id": 1, "text": "زنگ بزن", "at": 1699999999},
		},
	})
	// Quiet hours defer ALERTS only: the /quiet text and the
	// settings panel both promise reminders still arrive, and
	// Python's fire_due_reminders has no quiet check (v0.6.13 —
	// v0.6.12 silenced reminders here by mistake).
	r.fireReminders(context.Background())
	got := sender.texts("sendMessage")
	if len(got) != 1 || !strings.Contains(got[0], "زنگ بزن") {
		t.Fatalf("quiet-hours reminder sends = %v, want one ⏰ زنگ بزن", got)
	}
}

// Inline search (v0.6.12, msg 570038683 audit; unified sources +
// hint-only empty query in v0.6.22, proposal 5): tasks, notes,
// sessions and transcript lines match by substring, capped at 10
// results; an empty query returns only the hint article instead
// of flooding the cap with the oldest items.
func TestInlineResults(t *testing.T) {
	dir := fixtureDir(t)
	r := newTestRunner(dir)
	writeJSONFile(t, filepath.Join(dir, "tasks.json"), map[string]any{
		"next_id": 3,
		"tasks": []map[string]any{
			{"id": 1, "text": "خرید شیر", "status": "open", "created": 1700000000},
			{"id": 2, "text": "تماس با بانک", "status": "done", "created": 1700000000},
		},
	})
	writeJSONFile(t, filepath.Join(dir, "notes.json"), map[string]any{
		"next_id": 2,
		"items": []map[string]any{
			{"id": 1, "text": "یادداشت خرید هفتگی", "created": 1700000000},
		},
	})
	writeJSONFile(t, filepath.Join(dir, "sessions.json"), map[string]any{
		"current": "main",
		"sessions": []map[string]any{
			{"id": "main", "title": "چت اصلی"},
			{"id": "work", "title": "خرید و کارها"},
		},
	})
	got := r.inlineResults("خرید")
	if len(got) != 3 {
		t.Fatalf("inlineResults(خرید) = %d results, want 3: %v", len(got), got)
	}
	ids := []string{}
	for _, res := range got {
		m, _ := res.(map[string]any)
		ids = append(ids, m["id"].(string))
	}
	for _, want := range []string{"task1", "note1", "seswork"} {
		found := false
		for _, id := range ids {
			if id == want {
				found = true
			}
		}
		if !found {
			t.Fatalf("inlineResults ids %v lack %q", ids, want)
		}
	}
	if got := r.inlineResults(""); len(got) != 1 {
		t.Fatalf("inlineResults(empty) = %d, want 1 (hint only)", len(got))
	} else {
		m, _ := got[0].(map[string]any)
		if m["id"] != "hint" {
			t.Fatalf("inlineResults(empty) id = %v, want hint", m["id"])
		}
	}
	if got := r.inlineResults("zzz-no-match"); len(got) != 0 {
		t.Fatalf("inlineResults(no match) = %d, want 0", len(got))
	}
	// Transcript lines are a search source too (v0.6.22): a
	// matching line in transcript.md shows up as a tr result.
	if err := os.WriteFile(filepath.Join(dir, "transcript.md"),
		[]byte("## 2026-12-02\n\n[Muse]: گفت‌وگو دربارهٔ خرید نان\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got = r.inlineResults("خرید")
	if len(got) != 4 {
		t.Fatalf("inlineResults(خرید) with transcript = %d results, want 4: %v", len(got), got)
	}
	foundTr := false
	for _, res := range got {
		m, _ := res.(map[string]any)
		if id, _ := m["id"].(string); strings.HasPrefix(id, "tr") {
			foundTr = true
		}
	}
	if !foundTr {
		t.Fatalf("inlineResults(خرید) lacks a transcript result: %v", got)
	}
}

// Live progress edits the showing placeholder while fresh.
func TestRenderProgress(t *testing.T) {
	dir := fixtureDir(t)
	sender := &recordingSender{}
	r := newTestRunner(dir)
	r.sender = sender
	r.phMu.Lock()
	r.phChatID, r.phMsgID, r.phText = 111, 55, ""
	r.phMu.Unlock()
	writeJSONFile(t, filepath.Join(dir, "progress.json"), map[string]any{
		"text": "در حال بررسی",
		"ts":   1700000000,
		"steps": []map[string]any{
			{"t": "خواندن پیام", "s": "done"},
			{"t": "نوشتن جواب", "s": "doing"},
		},
	})
	r.renderProgress(context.Background())
	edits := sender.texts("editMessageText")
	if len(edits) != 1 || !strings.Contains(edits[0], "در حال بررسی") || !strings.Contains(edits[0], "✅ خواندن پیام") {
		t.Fatalf("progress edits = %v, want the rendered card", edits)
	}
}

// A cancelled turn's ⏳ card is deleted, not left animating
// stale progress (v0.6.13): tapping ❌ لغو only flagged
// state.cancelled before, and the worker only drops
// progress.json — the card spun for up to an hour.
func TestRenderProgressCancelledClearsCard(t *testing.T) {
	dir := fixtureDir(t)
	sender := &recordingSender{}
	r := newTestRunner(dir)
	r.sender = sender
	r.phMu.Lock()
	r.phChatID, r.phMsgID, r.phUpdateID = 111, 55, 42
	r.phMu.Unlock()
	writeJSONFile(t, filepath.Join(dir, "state.json"), map[string]any{
		"cancelled": map[string]int64{"42": 1700000000},
	})
	r.renderProgress(context.Background())
	if n := sender.count("deleteMessage"); n != 1 {
		t.Fatalf("deleteMessage calls = %d, want 1 (cancelled card deleted)", n)
	}
	if r.placeholderActive() {
		t.Fatalf("placeholder still active after cancel")
	}
}

// The ⏳ placeholder carries both buttons (v0.6.28): ✏️ اضافه
// کردن جمله to extend the running turn, and ❌ لغو to cancel
// it (cancel:<uid>, Python's _cancel_kb on the ⏳ ack).
func TestEnsurePlaceholderHasCancelButton(t *testing.T) {
	dir := fixtureDir(t)
	sender := &recordingSender{}
	r := newTestRunner(dir)
	r.sender = sender
	rec := bot.InboxRecord{UpdateID: 4242, ChatID: 111, Text: "سلام"}
	r.ensurePlaceholder(context.Background(), rec)
	if !r.placeholderActive() {
		t.Fatal("placeholder not active after ensurePlaceholder")
	}
	sender.mu.Lock()
	defer sender.mu.Unlock()
	if len(sender.calls) != 1 || sender.calls[0].method != "sendMessage" {
		t.Fatalf("placeholder sends = %v", sender.calls)
	}
	kb := sender.calls[0].kb
	if kb == nil {
		t.Fatal("placeholder has no keyboard (no cancel button)")
	}
	rows, _ := kb["inline_keyboard"].([]any)
	if len(rows) != 2 {
		t.Fatalf("placeholder keyboard rows = %v", kb)
	}
	cells0, _ := rows[0].([]any)
	cells1, _ := rows[1].([]any)
	if len(cells0) != 1 || len(cells1) != 1 {
		t.Fatalf("placeholder keyboard cells = %v", rows)
	}
	cell0, _ := cells0[0].(map[string]any)
	if cell0["text"] != "✏️ اضافه کردن جمله" || cell0["callback_data"] != "followup:4242" {
		t.Fatalf("follow-up button = %v, want ✏️ / followup:4242", cell0)
	}
	cell1, _ := cells1[0].(map[string]any)
	if cell1["text"] != "❌ لغو" || cell1["callback_data"] != "cancel:4242" {
		t.Fatalf("cancel button = %v, want ❌ لغو / cancel:4242", cell1)
	}
}

// Auto-backup pruning keeps the newest 3 Go archives (v0.6.20,
// proposal 3) and never touches other files in backup/.
func TestPruneBackupsKeepsThree(t *testing.T) {
	dir := t.TempDir()
	base := time.Unix(1700000000, 0)
	for i := 0; i < 9; i++ {
		name := fmt.Sprintf("muse-bridge-go-2026120%d-000000.tar.gz", i)
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, base.Add(time.Duration(i)*time.Hour), base.Add(time.Duration(i)*time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	// A Python-era archive and a stray file must survive.
	if err := os.WriteFile(filepath.Join(dir, "telegram-bridge-20261201-1900-pre-go-cutover.tar.gz"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	pruneBackups(dir)
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	kept := []string{}
	for _, e := range ents {
		kept = append(kept, e.Name())
	}
	if len(kept) != 5 { // 3 Go archives + python archive + notes
		t.Fatalf("kept = %v, want 5 files", kept)
	}
	for _, n := range []string{"muse-bridge-go-20261200-000000.tar.gz", "muse-bridge-go-20261201-000000.tar.gz"} {
		if _, err := os.Stat(filepath.Join(dir, n)); !os.IsNotExist(err) {
			t.Fatalf("oldest archive %s should have been pruned", n)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "telegram-bridge-20261201-1900-pre-go-cutover.tar.gz")); err != nil {
		t.Fatal("python-era archive must survive pruning")
	}
}

// noteInflight/clearInflight round-trip in state.json.
func TestNoteClearInflight(t *testing.T) {
	dir := fixtureDir(t)
	noteInflight(dir, 777, 1700000000)
	m, err := loadStateRaw(dir)
	if err != nil {
		t.Fatal(err)
	}
	var infl map[string]int64
	if !stateGet(m, "inflight_uids", &infl) || infl["777"] != 1700000000 {
		t.Fatalf("inflight_uids = %v", infl)
	}
	clearInflight(dir, "777")
	m, _ = loadStateRaw(dir)
	infl = nil
	_ = stateGet(m, "inflight_uids", &infl)
	if len(infl) != 0 {
		t.Fatalf("inflight_uids after clear = %v", infl)
	}
	// Clearing an absent uid is a no-op, not an error.
	clearInflight(dir, "777")
}

// A deferred record is tracked as in-flight (Python's
// PLACEHOLDER['uids']) so the keypad ❌ لغو can cancel it; once
// its reply is sent the tracking is dropped.
func TestDeferredNotesAndClearsInflight(t *testing.T) {
	dir := fixtureDir(t)
	sender := &recordingSender{}
	r := newTestRunner(dir)
	r.sender = sender
	r.cfg.Dispatch = func(ctx context.Context, rec bot.InboxRecord) (bot.Reply, error) {
		return bot.Reply{ChatID: rec.ChatID, Deferred: true, DeferReason: "test"}, nil
	}
	dropInboxMsg(t, dir, 4242, 111, "سلام")
	r.dispatchScan(context.Background())
	m, err := loadStateRaw(dir)
	if err != nil {
		t.Fatal(err)
	}
	var infl map[string]int64
	if !stateGet(m, "inflight_uids", &infl) || infl["4242"] == 0 {
		t.Fatalf("deferred uid not tracked: %v", infl)
	}
	// The worker's reply arrives through the outbox: sending it
	// clears the tracking.
	r2, sender2 := testFlusher(t, dir)
	_ = sender2
	writeJSONFile(t, filepath.Join(dir, "outbox", "reply-4242.json"), map[string]any{
		"chat_id": 111, "text": "جواب",
	})
	r2.flushScan(context.Background())
	m, _ = loadStateRaw(dir)
	infl = nil
	_ = stateGet(m, "inflight_uids", &infl)
	if len(infl) != 0 {
		t.Fatalf("inflight_uids after reply sent = %v", infl)
	}
}

// A stranger tapping a panel button in a group must not reach
// the inbox: only the owner's tap counts (Python's gate). The
// spinner is still answered so their client does not hang.
func TestHandleCallbackStrangerInGroupDropped(t *testing.T) {
	dir := fixtureDir(t)
	sender := &recordingSender{}
	r := newTestRunner(dir)
	r.sender = sender
	r.botID = 1
	r.botUsername = "TestBot"
	upd := tg.Update{UpdateID: 301, Raw: map[string]any{
		"callback_query": map[string]any{
			"id":   "cq-2",
			"data": "tk:done:5",
			"from": map[string]any{"id": 999, "first_name": "stranger"},
			"message": map[string]any{
				"message_id": 7,
				"chat":       map[string]any{"id": -100, "type": "supergroup"},
			},
		},
	}}
	if err := r.handleCallback(context.Background(), upd); err != nil {
		t.Fatalf("handleCallback: %v", err)
	}
	if sender.count("answerCallbackQuery") != 1 {
		t.Fatalf("answerCallbackQuery calls = %d, want 1", sender.count("answerCallbackQuery"))
	}
	if _, err := os.Stat(filepath.Join(dir, "inbox", "msg-301.json")); !os.IsNotExist(err) {
		t.Fatal("a stranger's group tap must not drop an inbox record")
	}
}

// The owner's own tap in a group still reaches the inbox.
func TestHandleCallbackOwnerInGroupPasses(t *testing.T) {
	dir := fixtureDir(t)
	sender := &recordingSender{}
	r := newTestRunner(dir)
	r.sender = sender
	r.botID = 1
	r.botUsername = "TestBot"
	upd := tg.Update{UpdateID: 302, Raw: map[string]any{
		"callback_query": map[string]any{
			"id":   "cq-3",
			"data": "menu",
			"from": map[string]any{"id": 111, "first_name": "tester"},
			"message": map[string]any{
				"message_id": 7,
				"chat":       map[string]any{"id": -100, "type": "supergroup"},
			},
		},
	}}
	if err := r.handleCallback(context.Background(), upd); err != nil {
		t.Fatalf("handleCallback: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "inbox", "msg-302.json")); err != nil {
		t.Fatalf("owner's group tap must drop an inbox record: %v", err)
	}
}

// Joining a group registers it and greets it once (Python's
// handle_my_chat_member); leaving disables it and resets the
// greeting so a re-add greets again (v0.6.13).
func TestHandleMyChatMemberJoinWelcomesOnce(t *testing.T) {
	dir := fixtureDir(t)
	sender := &recordingSender{}
	r := newTestRunner(dir)
	r.sender = sender
	member := func(id int64, status string) {
		upd := tg.Update{UpdateID: id, Raw: map[string]any{
			"my_chat_member": map[string]any{
				"chat":            map[string]any{"id": -100, "type": "supergroup", "title": "گروه تست"},
				"new_chat_member": map[string]any{"status": status},
			},
		}}
		if err := r.handleMyChatMember(context.Background(), upd); err != nil {
			t.Fatalf("handleMyChatMember: %v", err)
		}
	}
	member(400, "member")
	g := loadGroups(dir).Groups["-100"]
	if g.Title != "گروه تست" || !g.enabled() || !g.Welcomed {
		t.Fatalf("group after join: %+v", g)
	}
	if got := sender.texts("sendMessage"); len(got) != 1 || !strings.Contains(got[0], "سلام 👋") {
		t.Fatalf("welcome sends = %v, want one سلام", got)
	}
	// A second join event must not greet again.
	member(401, "member")
	if got := sender.texts("sendMessage"); len(got) != 1 {
		t.Fatalf("welcome sends after re-join = %d, want 1", len(got))
	}
	// Leave disables and resets the greeting.
	member(402, "left")
	g = loadGroups(dir).Groups["-100"]
	if g.enabled() || g.Welcomed {
		t.Fatalf("group after leave: %+v", g)
	}
	// Re-add greets again.
	member(403, "member")
	if got := sender.texts("sendMessage"); len(got) != 2 {
		t.Fatalf("welcome sends after re-add = %d, want 2", len(got))
	}
}

// A worker action button minted as act:<key> is resolved to the
// real action before the inbox record is dropped: without this
// the worker receives an opaque key it cannot interpret.
func TestHandleCallbackResolvesActKey(t *testing.T) {
	dir := fixtureDir(t)
	sender := &recordingSender{}
	r := newTestRunner(dir)
	r.sender = sender
	r.botID = 1
	r.botUsername = "TestBot"
	reg := newActionsRegistry(dir)
	reg.now = func() int64 { return 1700000000 }
	key := reg.mint("goal:123", 1700000000)
	upd := tg.Update{UpdateID: 303, Raw: map[string]any{
		"callback_query": map[string]any{
			"id":   "cq-4",
			"data": "act:" + key,
			"from": map[string]any{"id": 111, "first_name": "tester"},
			"message": map[string]any{
				"message_id": 7,
				"chat":       map[string]any{"id": 111, "type": "private"},
			},
		},
	}}
	if err := r.handleCallback(context.Background(), upd); err != nil {
		t.Fatalf("handleCallback: %v", err)
	}
	if sender.count("answerCallbackQuery") != 1 {
		t.Fatalf("answerCallbackQuery calls = %d, want 1", sender.count("answerCallbackQuery"))
	}
	raw, err := os.ReadFile(filepath.Join(dir, "inbox", "msg-303.json"))
	if err != nil {
		t.Fatalf("button inbox record missing: %v", err)
	}
	if !strings.Contains(string(raw), `"[دکمه] goal:123"`) {
		t.Fatalf("button record must carry the resolved action: %s", raw)
	}
}

// An unknown or expired act:<key> answers the tap with the
// expiry toast and drops no inbox record.
func TestHandleCallbackExpiredActKey(t *testing.T) {
	dir := fixtureDir(t)
	sender := &recordingSender{}
	r := newTestRunner(dir)
	r.sender = sender
	r.botID = 1
	r.botUsername = "TestBot"
	upd := tg.Update{UpdateID: 304, Raw: map[string]any{
		"callback_query": map[string]any{
			"id":   "cq-5",
			"data": "act:deadbeef0000",
			"from": map[string]any{"id": 111, "first_name": "tester"},
			"message": map[string]any{
				"message_id": 7,
				"chat":       map[string]any{"id": 111, "type": "private"},
			},
		},
	}}
	if err := r.handleCallback(context.Background(), upd); err != nil {
		t.Fatalf("handleCallback: %v", err)
	}
	if sender.count("answerCallbackQuery") != 1 {
		t.Fatalf("answerCallbackQuery calls = %d, want 1", sender.count("answerCallbackQuery"))
	}
	if _, err := os.Stat(filepath.Join(dir, "inbox", "msg-304.json")); !os.IsNotExist(err) {
		t.Fatal("an expired act: tap must not drop an inbox record")
	}
}

// A tap on a deleted message (no cq.message) is answered with
// the stale toast instead of being silently dropped.
func TestHandleCallbackDeletedMessageToast(t *testing.T) {
	dir := fixtureDir(t)
	sender := &recordingSender{}
	r := newTestRunner(dir)
	r.sender = sender
	r.botID = 1
	r.botUsername = "TestBot"
	upd := tg.Update{UpdateID: 305, Raw: map[string]any{
		"callback_query": map[string]any{
			"id":   "cq-6",
			"data": "menu",
			"from": map[string]any{"id": 111, "first_name": "tester"},
		},
	}}
	if err := r.handleCallback(context.Background(), upd); err != nil {
		t.Fatalf("handleCallback: %v", err)
	}
	if sender.count("answerCallbackQuery") != 1 {
		t.Fatalf("answerCallbackQuery calls = %d, want 1", sender.count("answerCallbackQuery"))
	}
	if _, err := os.Stat(filepath.Join(dir, "inbox", "msg-305.json")); !os.IsNotExist(err) {
		t.Fatal("a tap without a message must not drop an inbox record")
	}
}

// A deferred pending answer keeps its question context: the
// restored record carries "[پنل‌پاسخ: kind] answer", not a
// bare answer the worker cannot attribute.
func TestDispatchPendingRewrite(t *testing.T) {
	dir := fixtureDir(t)
	sender := &recordingSender{}
	r := newTestRunner(dir)
	r.sender = sender
	r.cfg.Dispatch = func(ctx context.Context, rec bot.InboxRecord) (bot.Reply, error) {
		return bot.Reply{ChatID: rec.ChatID, Deferred: true, DeferReason: "pending:panel:newdoc", RewriteText: "[پنل‌پاسخ: newdoc] گزارش هفتگی"}, nil
	}
	dropInboxMsg(t, dir, 400, 111, "گزارش هفتگی")
	r.dispatchScan(context.Background())
	raw, err := os.ReadFile(filepath.Join(dir, "inbox", "msg-400.json"))
	if err != nil {
		t.Fatalf("restored record missing: %v", err)
	}
	if !strings.Contains(string(raw), `"[پنل‌پاسخ: newdoc] گزارش هفتگی"`) {
		t.Fatalf("restored record must carry the rewritten text: %s", raw)
	}
}

// The owner's vote on a bot-sent poll becomes a "[نظرسنجی]"
// inbox note naming the chosen option (Python parity).
func TestHandlePollAnswerOwnerVote(t *testing.T) {
	dir := fixtureDir(t)
	writeJSONFile(t, filepath.Join(dir, "polls.json"), map[string]any{
		"poll-1": map[string]any{"question": "نظرسنجی تست", "options": []any{"الف", "ب"}},
	})
	r := newTestRunner(dir)
	upd := tg.Update{UpdateID: 400, Raw: map[string]any{
		"poll_answer": map[string]any{
			"poll_id":    "poll-1",
			"user":       map[string]any{"id": 111},
			"option_ids": []any{1},
		},
	}}
	if err := r.handlePollAnswer(context.Background(), upd); err != nil {
		t.Fatalf("handlePollAnswer: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "inbox", "msg-400.json"))
	if err != nil {
		t.Fatalf("poll vote inbox record missing: %v", err)
	}
	if !strings.Contains(string(raw), "[نظرسنجی]") ||
		!strings.Contains(string(raw), "«ب»") ||
		!strings.Contains(string(raw), "نظرسنجی تست") {
		t.Fatalf("poll vote record text wrong: %s", raw)
	}
}

// A stranger's poll vote is ignored, like Python's.
func TestHandlePollAnswerStrangerIgnored(t *testing.T) {
	dir := fixtureDir(t)
	writeJSONFile(t, filepath.Join(dir, "polls.json"), map[string]any{
		"poll-1": map[string]any{"question": "نظرسنجی تست", "options": []any{"الف", "ب"}},
	})
	r := newTestRunner(dir)
	upd := tg.Update{UpdateID: 401, Raw: map[string]any{
		"poll_answer": map[string]any{
			"poll_id":    "poll-1",
			"user":       map[string]any{"id": 999},
			"option_ids": []any{0},
		},
	}}
	if err := r.handlePollAnswer(context.Background(), upd); err != nil {
		t.Fatalf("handlePollAnswer: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "inbox", "msg-401.json")); !os.IsNotExist(err) {
		t.Fatal("a stranger's poll vote must not drop an inbox record")
	}
}

// A poll_answer update routed through handleUpdate (the live
// dispatch path, not just the handler) drops the same
// "[نظرسنجی]" inbox note.
func TestHandleUpdatePollAnswerRoutesToInbox(t *testing.T) {
	dir := fixtureDir(t)
	writeJSONFile(t, filepath.Join(dir, "polls.json"), map[string]any{
		"poll-1": map[string]any{"question": "نظرسنجی تست", "options": []any{"الف", "ب"}},
	})
	r := newTestRunner(dir)
	upd := tg.Update{UpdateID: 402, Raw: map[string]any{
		"poll_answer": map[string]any{
			"poll_id":    "poll-1",
			"user":       map[string]any{"id": 111},
			"option_ids": []any{0},
		},
	}}
	if err := r.handleUpdate(context.Background(), upd); err != nil {
		t.Fatalf("handleUpdate: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "inbox", "msg-402.json"))
	if err != nil {
		t.Fatalf("poll vote inbox record missing: %v", err)
	}
	if !strings.Contains(string(raw), "[نظرسنجی]") ||
		!strings.Contains(string(raw), "«الف»") {
		t.Fatalf("poll vote record text wrong: %s", raw)
	}
}

// sendDocument's transport errors must scrub the token too,
// without losing the *url.Error type ambiguous classification
// needs.
func TestSanitizeSendErrRedactsToken(t *testing.T) {
	err := &url.Error{Op: "Post", URL: "https://api.telegram.org/botSECRET123/sendDocument", Err: errors.New("context canceled")}
	got := sanitizeSendErr(err, "SECRET123")
	if strings.Contains(got.Error(), "SECRET123") {
		t.Fatalf("token leaked: %v", got)
	}
	var ue *url.Error
	if !errors.As(got, &ue) {
		t.Fatalf("lost *url.Error type: %T", got)
	}
	if !strings.Contains(ue.URL, "***") {
		t.Fatalf("URL not scrubbed: %s", ue.URL)
	}
}

// ---- live progress card + reactions ----------------------------

// renderProgressText is the Hermes card (Python's
// _render_progress_body): spinner frame + current step +
// elapsed clock on line 1, one line per step, 9 lines max.
func TestRenderProgressText(t *testing.T) {
	var p progressDoc
	if err := json.Unmarshal([]byte(`{"text":"در حال بررسی","started":1699999940,"steps":[
		{"t":"خواندن پیام","s":"done"},
		{"t":"نوشتن جواب","s":"doing"},
		{"t":"ارسال","s":"todo"}]}`), &p); err != nil {
		t.Fatal(err)
	}
	got := renderProgressText(p, 1, 1700000000, 1699999940)
	want := "⠙ در حال بررسی ⏱ 1:00 ▓▓▓░░░░░ 1/3\n✅ خواندن پیام\n🔄 نوشتن جواب\n⬜ ارسال"
	if got != want {
		t.Fatalf("card = %q, want %q", got, want)
	}
	// No text at all: the default line, frame 0, clock from the
	// placeholder's creation.
	if got := renderProgressText(progressDoc{}, 0, 100, 100); got != "⠋ دارم روش کار می‌کنم… ⏱ 0:00" {
		t.Fatalf("empty card = %q", got)
	}
	// More steps than fit: the message stays at 9 lines.
	var many progressDoc
	steps := make([]string, 0, 12)
	for i := 0; i < 12; i++ {
		steps = append(steps, fmt.Sprintf(`{"t":"قدم %d","s":"todo"}`, i+1))
	}
	if err := json.Unmarshal([]byte(`{"text":"کار","steps":[`+strings.Join(steps, ",")+`]}`), &many); err != nil {
		t.Fatal(err)
	}
	if lines := strings.Count(renderProgressText(many, 0, 100, 100), "\n") + 1; lines != 9 {
		t.Fatalf("capped card has %d lines, want 9", lines)
	}
}

// TestRenderProgressTextNoSnippet (v0.6.8, msg 570038677): the
// card names NO message text — it is itself a reply to the
// user's message, so no 💬 line is ever rendered, however many
// steps the card carries.
func TestRenderProgressTextNoSnippet(t *testing.T) {
	p := progressDoc{Text: "نوشتن جواب", Started: 100}
	got := renderProgressText(p, 0, 160, 100)
	if strings.Contains(got, "💬") {
		t.Fatalf("card still copies the message: %q", got)
	}
	var many progressDoc
	steps := make([]string, 0, 12)
	for i := 0; i < 12; i++ {
		steps = append(steps, fmt.Sprintf(`{"t":"قدم %d","s":"todo"}`, i+1))
	}
	if err := json.Unmarshal([]byte(`{"text":"کار","steps":[`+strings.Join(steps, ",")+`]}`), &many); err != nil {
		t.Fatal(err)
	}
	if lines := strings.Count(renderProgressText(many, 0, 100, 100), "\n") + 1; lines != 9 {
		t.Fatalf("capped card has %d lines, want 9", lines)
	}
}

// TestSendChunksReplyTo: the first chunk threads onto the
// user's message (sendMessageReply); later chunks are plain.
// When the replied-to message is gone (deleted by the user),
// the reply falls back to a plain send instead of failing.
func TestSendChunksReplyTo(t *testing.T) {
	s := &recordingSender{}
	ctx := t.Context()
	if err := sendChunks(ctx, s, 7, "سلام", "", nil, 0, 77, "", ""); err != nil {
		t.Fatalf("sendChunks: %v", err)
	}
	if s.count("sendMessageReply") != 1 || s.count("sendMessage") != 0 {
		t.Fatalf("calls = %v", s.calls)
	}
	if c := s.calls[0]; c.replyTo != 77 {
		t.Fatalf("replyTo = %d, want 77", c.replyTo)
	}
	// Two chunks: only the first threads.
	long := strings.Repeat("x", 5000)
	s2 := &recordingSender{}
	if err := sendChunks(ctx, s2, 7, long, "", nil, 0, 55, "", ""); err != nil {
		t.Fatalf("sendChunks long: %v", err)
	}
	if s2.count("sendMessageReply") != 1 || s2.count("sendMessage") != 1 {
		t.Fatalf("long calls = %v", s2.calls)
	}
	// Deleted question: reply-to 400 falls back to plain send.
	s3 := &recordingSender{sendMessageReplyErr: &tg.APIError{StatusCode: 400, Description: "Bad Request: message to be replied not found"}}
	if err := sendChunks(ctx, s3, 7, "سلام", "", nil, 0, 99, "", ""); err != nil {
		t.Fatalf("sendChunks fallback: %v", err)
	}
	if s3.count("sendMessageReply") != 1 || s3.count("sendMessage") != 1 {
		t.Fatalf("fallback calls = %v", s3.calls)
	}
}

// TestWriteReplyFileUIDReplyTo: an instant reply carries
// reply_to from the inbox record; an in-place edit never does.
func TestWriteReplyFileUIDReplyTo(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "outbox"), 0o755); err != nil {
		t.Fatal(err)
	}
	r := bot.Reply{ChatID: 7, Text: "سلام", ParseMode: "html"}
	if err := writeReplyFileUID(dir, r, 5, 99); err != nil {
		t.Fatalf("write: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "outbox", "reply-5.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if doc["reply_to"] != float64(99) {
		t.Fatalf("reply_to = %v, want 99", doc["reply_to"])
	}
	r.Edit = 42
	if err := writeReplyFileUID(dir, r, 6, 99); err != nil {
		t.Fatalf("write edit: %v", err)
	}
	raw, err = os.ReadFile(filepath.Join(dir, "outbox", "reply-6.json"))
	if err != nil {
		t.Fatal(err)
	}
	var editDoc map[string]any
	if err := json.Unmarshal(raw, &editDoc); err != nil {
		t.Fatal(err)
	}
	if _, ok := editDoc["reply_to"]; ok {
		t.Fatalf("edit reply carries reply_to: %v", editDoc)
	}
}

// TestWriteReplyFileUIDPoll: a /poll reply carries the poll in
// the outbox file (v0.6.12) so the flusher can sendPoll it.
func TestWriteReplyFileUIDPoll(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "outbox"), 0o755); err != nil {
		t.Fatal(err)
	}
	r := bot.Reply{ChatID: 7, Poll: &bot.PollRequest{Question: "بریم؟", Options: []string{"آره", "نه"}}}
	if err := writeReplyFileUID(dir, r, 8, 0); err != nil {
		t.Fatalf("write: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "outbox", "reply-8.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	poll, ok := doc["poll"].(map[string]any)
	if !ok || poll["question"] != "بریم؟" {
		t.Fatalf("poll = %v, want question بریم؟", doc["poll"])
	}
	opts, _ := poll["options"].([]any)
	if len(opts) != 2 || opts[0] != "آره" || opts[1] != "نه" {
		t.Fatalf("poll options = %v", poll["options"])
	}
}

// progressBar: 8 blocks, rounded fill, clamped ends.
func TestProgressBar(t *testing.T) {
	cases := []struct {
		done, total int
		want        string
	}{
		{0, 3, "░░░░░░░░"},
		{1, 3, "▓▓▓░░░░░"},
		{3, 3, "▓▓▓▓▓▓▓▓"},
		{1, 2, "▓▓▓▓░░░░"},
		{5, 3, "▓▓▓▓▓▓▓▓"}, // over-done clamps to full
		{0, 0, "░░░░░░░░"},
	}
	for _, c := range cases {
		if got := progressBar(c.done, c.total); got != c.want {
			t.Fatalf("progressBar(%d,%d) = %q, want %q", c.done, c.total, got, c.want)
		}
	}
}

// The card animates without fresh progress (spinner + clock
// advance every ~1s) and KEEPS animating when progress goes
// stale: a worker in a long step may not rewrite progress.json
// for minutes, and the old 180s pause froze the spinner and
// the clock — the "card gets stuck" bug (2026-12-02). It stops
// only after the one-hour animation bound.
func TestRenderProgressAnimatesWhenStale(t *testing.T) {
	dir := fixtureDir(t)
	sender := &recordingSender{}
	now := int64(1700000000)
	r := New(Config{
		LiveDir:      dir,
		Now:          func() int64 { return now },
		PythonActive: func() bool { return false },
	})
	r.sender = sender
	r.phMu.Lock()
	r.phChatID, r.phMsgID, r.phSince, r.phText = 111, 55, 1699999940, ""
	r.phMu.Unlock()
	writeJSONFile(t, filepath.Join(dir, "progress.json"), map[string]any{
		"text": "در حال بررسی", "ts": 1700000000, "started": 1699999940,
		"steps": []map[string]any{
			{"t": "خواندن پیام", "s": "done"},
			{"t": "نوشتن جواب", "s": "doing"},
		},
	})
	r.renderProgress(context.Background())
	edits := sender.texts("editMessageText")
	if len(edits) != 1 || !strings.Contains(edits[0], "⏱ 1:00") || !strings.Contains(edits[0], "🔄 نوشتن جواب") {
		t.Fatalf("fresh card edits = %v, want spinner + 1:00 + 🔄 step", edits)
	}
	// No fresh progress, 1s later: no edit yet — the card
	// re-renders at most every 3s (v0.6.17; v0.6.16 flood fix:
	// the 1s edit stream 429'd the bot three times on 2026-12-02).
	now = 1700000001
	r.renderProgress(context.Background())
	if n := len(sender.texts("editMessageText")); n != 1 {
		t.Fatalf("1s-later edits = %d, want 1 (3s cadence)", n)
	}
	// 3s later: the spinner and clock advance.
	now = 1700000003
	r.renderProgress(context.Background())
	edits = sender.texts("editMessageText")
	if len(edits) != 2 || !strings.Contains(edits[1], "⠹") || !strings.Contains(edits[1], "⏱ 1:03") {
		t.Fatalf("animation edits = %v, want second frame ⠹ + 1:03", edits)
	}
	// 200s after the last fresh progress: still animating with
	// the last known text and a ticking clock (was: frozen).
	// Clock runs from the card's creation (1699999940):
	// 260s = 4:20 (v0.6.35: never from the worker's Started).
	now = 1700000200
	r.renderProgress(context.Background())
	edits = sender.texts("editMessageText")
	if len(edits) != 3 || !strings.Contains(edits[2], "⏱ 4:20") || !strings.Contains(edits[2], "در حال بررسی") {
		t.Fatalf("stale card edits = %v, want third frame + 4:20 + last text", edits)
	}
	// Past the one-hour animation bound: rendering stops.
	now = 1700003601
	r.renderProgress(context.Background())
	if n := len(sender.texts("editMessageText")); n != 3 {
		t.Fatalf("past-hour card rendered %d edits, want 3", n)
	}
}

// A 429 on a card edit pauses re-renders until retry_after
// passes (v0.6.16): retrying every tick hammers Telegram's
// closed door and prolongs the flood limit.
func TestRenderProgressBacksOffAfter429(t *testing.T) {
	dir := fixtureDir(t)
	sender := &recordingSender{
		editMessageErr: &tg.APIError{StatusCode: 429, RetryAfter: 60, Description: "Too Many Requests"},
	}
	now := int64(1700000000)
	r := New(Config{
		LiveDir:      dir,
		Now:          func() int64 { return now },
		PythonActive: func() bool { return false },
	})
	r.sender = sender
	r.phMu.Lock()
	r.phChatID, r.phMsgID, r.phSince, r.phText = 111, 55, 1700000000, ""
	r.phMu.Unlock()
	r.renderProgress(context.Background())
	if n := len(sender.texts("editMessageText")); n != 1 {
		t.Fatalf("first edit attempts = %d, want 1", n)
	}
	// 10s later, inside the 60s backoff: no retry.
	now = 1700000010
	r.renderProgress(context.Background())
	if n := len(sender.texts("editMessageText")); n != 1 {
		t.Fatalf("backed-off edits = %d, want 1", n)
	}
	// Past retry_after: rendering resumes.
	sender.editMessageErr = nil
	now = 1700000061
	r.renderProgress(context.Background())
	if n := len(sender.texts("editMessageText")); n != 2 {
		t.Fatalf("resumed edits = %d, want 2", n)
	}
}

// A placeholder deleted mid-turn ("message to edit not found")
// is forgotten, so the next deferred turn can send a fresh
// card instead of failing every re-render forever.
func TestRenderProgressDropsMissingPlaceholder(t *testing.T) {
	dir := fixtureDir(t)
	sender := &recordingSender{
		editMessageErr: &tg.APIError{StatusCode: 400, Description: "Bad Request: message to edit not found"},
	}
	now := int64(1700000000)
	r := New(Config{
		LiveDir:      dir,
		Now:          func() int64 { return now },
		PythonActive: func() bool { return false },
	})
	r.sender = sender
	r.phMu.Lock()
	r.phChatID, r.phMsgID, r.phSince, r.phText = 111, 55, 1700000000, ""
	r.phMu.Unlock()
	r.renderProgress(context.Background())
	if r.placeholderActive() {
		t.Fatal("placeholder still active after message-not-found edit")
	}
	// A fresh placeholder can be sent again afterwards.
	rec := bot.InboxRecord{UpdateID: 99, ChatID: 111, Text: "[دکمه] menu"}
	r.ensurePlaceholder(context.Background(), rec)
	if !r.placeholderActive() {
		t.Fatal("no fresh placeholder after the deleted one was dropped")
	}
	if n := sender.count("sendMessage"); n != 1 {
		t.Fatalf("sendMessage calls = %d, want 1", n)
	}
}

// A second deferred turn does NOT reuse the showing ⏳ message
// (v0.6.8, msg 570038677): the card is a reply to its message,
// so reusing it would leave it attached to the old message
// with the old turn's ❌ لغو button. The old card is deleted
// and a fresh reply-card is sent for the new message — still
// at most one ⏳ in the chat, now attached to the right message
// and cancelling the right turn.
func TestEnsurePlaceholderReusesAndResets(t *testing.T) {
	dir := fixtureDir(t)
	sender := &recordingSender{}
	now := int64(1700000000)
	r := New(Config{
		LiveDir:      dir,
		Now:          func() int64 { return now },
		PythonActive: func() bool { return false },
	})
	r.sender = sender
	rec := bot.InboxRecord{UpdateID: 1, ChatID: 111, Text: "first", MessageID: 10}
	r.ensurePlaceholder(context.Background(), rec)
	if n := sender.count("sendMessageReply"); n != 1 {
		t.Fatalf("sendMessageReply calls = %d, want 1 (card is a reply)", n)
	}
	if c := sender.calls[0]; c.replyTo != 10 {
		t.Fatalf("card replyTo = %d, want 10 (the user's message)", c.replyTo)
	}
	first := readPlaceholderDoc(t, dir)
	// 700s later a new turn starts while the old card shows.
	now = 1700000700
	rec2 := bot.InboxRecord{UpdateID: 2, ChatID: 111, Text: "second", MessageID: 20}
	r.ensurePlaceholder(context.Background(), rec2)
	if n := sender.count("deleteMessage"); n != 1 {
		t.Fatalf("deleteMessage calls = %d, want 1 (old card deleted)", n)
	}
	if n := sender.count("sendMessageReply"); n != 2 {
		t.Fatalf("sendMessageReply calls = %d, want 2 (fresh card for the new turn)", n)
	}
	// The fresh card is sent BEFORE the old one is deleted
	// (v0.6.12: send-then-delete, so a failed replacement
	// send never leaves the user card-less) — so the last
	// call overall is the delete, not the fresh card.
	lastReply := -1
	for i := len(sender.calls) - 1; i >= 0; i-- {
		if sender.calls[i].method == "sendMessageReply" {
			lastReply = i
			break
		}
	}
	if lastReply < 0 || sender.calls[lastReply].replyTo != 20 {
		t.Fatalf("fresh card replyTo = %d, want 20 (the new message)", sender.calls[lastReply].replyTo)
	}
	second := readPlaceholderDoc(t, dir)
	if second.Mid == first.Mid {
		t.Fatalf("second turn reused the old card: mid %d", first.Mid)
	}
	if second.Since != 1700000700 {
		t.Fatalf("placeholder since = %d, want 1700000700 (fresh card, fresh clock)", second.Since)
	}
	if second.UpdateID != 2 {
		t.Fatalf("placeholder update_id = %d, want 2 (the card's ❌ لغو button)", second.UpdateID)
	}
}

// Wake hints never block and coalesce: two rapid wakes queue
// at most one scan each.
func TestWakeChannelsCoalesce(t *testing.T) {
	r := newTestRunner(fixtureDir(t))
	r.wakeDispatch()
	r.wakeDispatch()
	r.wakeFlush()
	r.wakeFlush()
	select {
	case <-r.dispatchWake:
	default:
		t.Fatal("dispatch wake lost")
	}
	select {
	case <-r.dispatchWake:
		t.Fatal("dispatch wake queued twice")
	default:
	}
	select {
	case <-r.flushWake:
	default:
		t.Fatal("flush wake lost")
	}
	select {
	case <-r.flushWake:
		t.Fatal("flush wake queued twice")
	default:
	}
}

// An owner text message gets the 👀 reaction once its inbox
// record is dropped (Python's react() after drop_inbox).
func TestHandleUpdateReactsOnText(t *testing.T) {
	dir := fixtureDir(t)
	sender := &fakeSender{}
	r := newTestRunner(dir)
	r.sender = sender
	r.handler = &poll.MessageHandler{Base: dir, Now: func() int64 { return 1700000000 }}
	upd := tg.Update{UpdateID: 500, Raw: map[string]any{
		"message": map[string]any{
			"message_id": json.Number("42"),
			"chat":       map[string]any{"id": json.Number("111"), "type": "private"},
			"from":       map[string]any{"id": json.Number("111"), "first_name": "سایفر"},
			"text":       "سلام",
		},
	}}
	if err := r.handleUpdate(context.Background(), upd); err != nil {
		t.Fatalf("handleUpdate: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		sender.mu.Lock()
		n := len(sender.reactions)
		sender.mu.Unlock()
		if n > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no reaction recorded")
		}
		time.Sleep(10 * time.Millisecond)
	}
	sender.mu.Lock()
	defer sender.mu.Unlock()
	if len(sender.reactions) != 1 || sender.reactions[0] != (reaction{chatID: 111, messageID: 42, emoji: "👀"}) {
		t.Fatalf("reactions = %+v, want one {111 42 👀}", sender.reactions)
	}
}

// A media message does NOT react from the update path: its
// reaction comes from the poll handler after the download.
func TestHandleUpdateNoReactOnMedia(t *testing.T) {
	dir := fixtureDir(t)
	sender := &fakeSender{}
	r := newTestRunner(dir)
	r.sender = sender
	r.handler = &poll.MessageHandler{Base: dir, Now: func() int64 { return 1700000000 }}
	upd := tg.Update{UpdateID: 501, Raw: map[string]any{
		"message": map[string]any{
			"message_id": json.Number("43"),
			"chat":       map[string]any{"id": json.Number("111"), "type": "private"},
			"from":       map[string]any{"id": json.Number("111"), "first_name": "سایفر"},
			"photo": []any{
				map[string]any{"file_id": "small"},
			},
		},
	}}
	if err := r.handleUpdate(context.Background(), upd); err != nil {
		t.Fatalf("handleUpdate: %v", err)
	}
	time.Sleep(300 * time.Millisecond)
	sender.mu.Lock()
	defer sender.mu.Unlock()
	if len(sender.reactions) != 0 {
		t.Fatalf("media reacted from the update path: %+v", sender.reactions)
	}
}

// Tests for the live runner (step 6). No live token is ever used:
// the end-to-end test polls a fake Telegram server (httptest),
// everything else uses in-memory fakes on temp bridge dirs.
package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"musebridge/bot"
	"musebridge/outbox"
	"musebridge/tg"
)

// fixtureDir builds a minimal bridge dir: token, owner state,
// and the inbox/outbox/sent/failed/trash dirs.
func fixtureDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, d := range []string{"inbox", "outbox", "sent", "failed", "trash"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "token.txt"), []byte("FAKE-TOKEN"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(`{"owner_chat_id":111}`), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

// fakeSender records every send. It never touches the network.
type reaction struct {
	chatID    int64
	messageID int64
	emoji     string
}

type fakeSender struct {
	mu        sync.Mutex
	texts     []string
	chatIDs   []int64
	nextID    int64
	actions   []string
	edits     int
	deletes   int
	callback  int
	reactions []reaction
	polls     []OutboxPoll
}

func (f *fakeSender) SendMessage(ctx context.Context, chatID int64, text, parseMode string, kb map[string]any, threadID int64) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.texts = append(f.texts, text)
	f.chatIDs = append(f.chatIDs, chatID)
	f.nextID++
	return f.nextID, nil
}

// SendMessageReply records the text like SendMessage (tests
// assert threading through the recording sender instead).
func (f *fakeSender) SendMessageReply(ctx context.Context, chatID int64, text, parseMode string, kb map[string]any, threadID, replyTo int64) (int64, error) {
	return f.SendMessage(ctx, chatID, text, parseMode, kb, threadID)
}

func (f *fakeSender) SendDocument(ctx context.Context, chatID int64, path, caption string, threadID int64) error {
	return nil
}

func (f *fakeSender) SendPoll(ctx context.Context, chatID int64, question string, options []string, multi bool, threadID int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.polls = append(f.polls, OutboxPoll{Question: question, Options: options, Multi: multi})
	return nil
}

func (f *fakeSender) AnswerCallback(ctx context.Context, id, text string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.callback++
	return nil
}

func (f *fakeSender) EditMessageText(ctx context.Context, chatID, messageID int64, text, parseMode string, kb map[string]any) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.edits++
	return nil
}

func (f *fakeSender) EditMessageReplyMarkup(ctx context.Context, chatID, messageID int64, kb map[string]any) error {
	return nil
}

func (f *fakeSender) DeleteMessage(ctx context.Context, chatID, messageID int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deletes++
	return nil
}

func (f *fakeSender) SendChatAction(ctx context.Context, chatID int64, action string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.actions = append(f.actions, action)
	return nil
}

func (f *fakeSender) SetMessageReaction(ctx context.Context, chatID, messageID int64, emoji string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reactions = append(f.reactions, reaction{chatID: chatID, messageID: messageID, emoji: emoji})
	return nil
}

func (f *fakeSender) messageCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.texts)
}

func (f *fakeSender) allText() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.texts, "\n")
}

// neverUpdates fails the test if the runner ever polls: used to
// prove dry-run performs no network I/O.
type neverUpdates struct{ t *testing.T }

func (n neverUpdates) GetUpdates(ctx context.Context, offset int64) ([]tg.Update, bool, error) {
	n.t.Error("dry-run must not call getUpdates")
	return nil, false, nil
}

// TestPythonActiveRefuses: while the Python service is up the
// runner must refuse to start — two long-polls on one token
// would split updates.
func TestPythonActiveRefuses(t *testing.T) {
	dir := fixtureDir(t)
	r := New(Config{
		LiveDir:      dir,
		PythonActive: func() bool { return true },
	})
	err := r.Run(context.Background())
	if !errors.Is(err, ErrPythonActive) {
		t.Fatalf("Run with Python active: got %v, want ErrPythonActive", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "go-runner.lock")); err == nil {
		t.Fatal("refused run must not create go-runner.lock")
	}
}

// TestDryRunExitsWithoutPolling: --dry-run validates, builds
// the client, reports the guard state, and returns without any
// getUpdates call, send, or lock file.
func TestDryRunExitsWithoutPolling(t *testing.T) {
	dir := fixtureDir(t)
	sender := &fakeSender{}
	r := New(Config{
		LiveDir:      dir,
		DryRun:       true,
		PythonActive: func() bool { return true }, // guard reported, not enforced
		Updates:      neverUpdates{t},
		Sender:       sender,
	})
	if err := r.Run(context.Background()); err != nil {
		t.Fatalf("dry-run: %v", err)
	}
	if sender.messageCount() != 0 {
		t.Fatalf("dry-run sent %d messages", sender.messageCount())
	}
	if _, err := os.Stat(filepath.Join(dir, "go-runner.lock")); err == nil {
		t.Fatal("dry-run must not take the flock")
	}
	if _, err := os.Stat(filepath.Join(dir, "heartbeat.txt")); err == nil {
		t.Fatal("dry-run must not write a heartbeat")
	}
}

// TestValidateNoToken: a missing token is a startup error, and
// the token value is never part of it.
func TestValidateNoToken(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}
	r := New(Config{LiveDir: dir})
	_, err := r.Validate()
	if !errors.Is(err, ErrNoToken) {
		t.Fatalf("Validate without token.txt: got %v, want ErrNoToken", err)
	}
}

// TestLockExclusive: the flock admits exactly one runner.
func TestLockExclusive(t *testing.T) {
	dir := t.TempDir()
	unlock, err := lockRunner(dir)
	if err != nil {
		t.Fatalf("first lock: %v", err)
	}
	if _, err := lockRunner(dir); err == nil {
		t.Fatal("second lock in the same process must fail")
	}
	unlock()
	unlock2, err := lockRunner(dir)
	if err != nil {
		t.Fatalf("lock after release: %v", err)
	}
	unlock2()
}

// TestDeferredClaimedOnce: a Deferred record is restored to
// msg-<id>.json for the hook and never re-claimed by this
// process — the dispatch loop must not steal it back from the
// hook's 10s poll.
func TestDeferredClaimedOnce(t *testing.T) {
	dir := fixtureDir(t)
	sender := &fakeSender{}
	r := New(Config{
		LiveDir: dir,
		Dispatch: func(ctx context.Context, rec bot.InboxRecord) (bot.Reply, error) {
			return bot.Reply{ChatID: rec.ChatID, Deferred: true, DeferReason: "test"}, nil
		},
	})
	r.sender = sender // dispatchScan runs without Run(); wire the sender directly
	rec := bot.InboxRecord{UpdateID: 500, ChatID: 111, Text: "سلام", Session: "main"}
	raw, _ := json.Marshal(rec)
	if err := os.WriteFile(filepath.Join(dir, "inbox", "msg-500.json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}

	r.dispatchScan(context.Background())
	if _, err := os.Stat(filepath.Join(dir, "inbox", "msg-500.json")); err != nil {
		t.Fatal("deferred record must be restored to msg-500.json for the hook")
	}
	if _, err := os.Stat(filepath.Join(dir, "inbox", "claimed-msg-500.json")); err == nil {
		t.Fatal("deferred record must not stay claimed")
	}
	if sender.messageCount() != 1 {
		t.Fatalf("placeholder sends: got %d, want 1", sender.messageCount())
	}

	r.dispatchScan(context.Background()) // second scan: seen, must not touch it
	if _, err := os.Stat(filepath.Join(dir, "inbox", "msg-500.json")); err != nil {
		t.Fatal("second scan must leave the restored record alone")
	}
	if _, err := os.Stat(filepath.Join(dir, "inbox", "claimed-msg-500.json")); err == nil {
		t.Fatal("second scan must not re-claim the deferred record")
	}
	if sender.messageCount() != 1 {
		t.Fatalf("placeholder sends after second scan: got %d, want 1", sender.messageCount())
	}
}

// TestFlushScanSends: one flush pass sends an outbox file
// through the Sender and moves it to sent/.
func TestFlushScanSends(t *testing.T) {
	dir := fixtureDir(t)
	reg, err := outbox.LoadRegistry(filepath.Join(dir, "sent_registry.json"))
	if err != nil {
		t.Fatal(err)
	}
	sender := &fakeSender{}
	r := New(Config{LiveDir: dir})
	r.sender = sender
	r.flusher = outbox.NewFlusher(
		filepath.Join(dir, "outbox"), filepath.Join(dir, "sent"),
		filepath.Join(dir, "failed"), filepath.Join(dir, "trash"),
		reg, map[string]int64{})
	doc := `{"chat_id":111,"text":"سلام تست"}`
	if err := os.WriteFile(filepath.Join(dir, "outbox", "announce-1.json"), []byte(doc), 0o644); err != nil {
		t.Fatal(err)
	}
	r.flushScan(context.Background())
	if !strings.Contains(sender.allText(), "سلام تست") {
		t.Fatalf("flush did not send the text; got %q", sender.allText())
	}
	if _, err := os.Stat(filepath.Join(dir, "sent", "announce-1.json")); err != nil {
		t.Fatal("sent file must move to sent/")
	}
	if _, err := os.Stat(filepath.Join(dir, "outbox", "announce-1.json")); err == nil {
		t.Fatal("sent file must leave the outbox")
	}
}

// fakeTG is a minimal Telegram Bot API: getMe, getUpdates (one
// /menu update, then empty), sendMessage, setMyCommands.
type fakeTG struct {
	mu           sync.Mutex
	sent         []map[string]any
	servedMenu   bool
	getUpdatesN  int
	sendMessageN int
}

func (f *fakeTG) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	method := strings.TrimPrefix(r.URL.Path, "/botFAKE/")
	var params map[string]any
	_ = json.NewDecoder(r.Body).Decode(&params)
	write := func(v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	switch method {
	case "getMe":
		write(map[string]any{"ok": true, "result": map[string]any{"id": 999, "username": "TestBot"}})
	case "setMyCommands", "sendChatAction", "answerCallbackQuery":
		write(map[string]any{"ok": true, "result": true})
	case "getUpdates":
		f.mu.Lock()
		f.getUpdatesN++
		var result []any
		off, _ := params["offset"].(float64)
		if !f.servedMenu && int64(off) <= 1001 {
			f.servedMenu = true
			result = []any{map[string]any{
				"update_id": 1001,
				"message": map[string]any{
					"message_id": 1,
					"date":       time.Now().Unix(),
					"chat":       map[string]any{"id": 111, "type": "private"},
					"from":       map[string]any{"id": 111, "first_name": "Test"},
					"text":       "/menu",
				},
			}}
		}
		f.mu.Unlock()
		write(map[string]any{"ok": true, "result": result})
	case "sendMessage":
		f.mu.Lock()
		f.sent = append(f.sent, params)
		f.sendMessageN++
		f.mu.Unlock()
		write(map[string]any{"ok": true, "result": map[string]any{"message_id": 7}})
	default:
		write(map[string]any{"ok": true, "result": true})
	}
}

func (f *fakeTG) sentTexts() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, 0, len(f.sent))
	for _, p := range f.sent {
		if s, ok := p["text"].(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// getUpdatesCount reads getUpdatesN under the lock: ServeHTTP
// writes it from the server goroutine, so a bare read here races
// (caught by -race in TestEndToEndFakeTelegram).
func (f *fakeTG) getUpdatesCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.getUpdatesN
}

// TestEndToEndFakeTelegram: poll → gate → dispatch → flush
// against a fake Telegram server, with no live token and no
// live network. Proves the whole live cycle works.
func TestEndToEndFakeTelegram(t *testing.T) {
	dir := fixtureDir(t)
	fake := &fakeTG{}
	srv := httptest.NewServer(fake)
	defer srv.Close()

	client := &tg.Client{BaseURL: srv.URL, Token: "FAKE"}
	r := New(Config{
		LiveDir:           dir,
		Client:            client,
		PythonActive:      func() bool { return false },
		ScanInterval:      50 * time.Millisecond,
		HeartbeatInterval: 100 * time.Millisecond,
		Log:               func(format string, args ...any) { t.Logf(format, args...) },
	})
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	errCh := make(chan error, 1)
	go func() { errCh <- r.Run(ctx) }()

	// Wait for the /menu reply to reach the fake server.
	deadline := time.Now().Add(8 * time.Second)
	var gotMenu bool
	for time.Now().Before(deadline) {
		for _, text := range fake.sentTexts() {
			if strings.Contains(text, "منوی کنترل Muse") {
				gotMenu = true
			}
		}
		if gotMenu {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	cancel()
	if err := <-errCh; err != nil {
		t.Fatalf("Run returned: %v", err)
	}
	if !gotMenu {
		t.Fatalf("fake Telegram never got the /menu reply; sent=%v", fake.sentTexts())
	}
	if fake.getUpdatesCount() == 0 {
		t.Fatal("runner never polled getUpdates")
	}
	// /menu takes the fast path (v0.6.20): it is sent straight to
	// Telegram (asserted above via fake.sentTexts), so no outbox
	// reply file — and no inbox record — may remain.
	if ents, _ := os.ReadDir(filepath.Join(dir, "inbox")); len(ents) != 0 {
		t.Fatalf("inbox has %d file(s) after fast path, want none", len(ents))
	}
	if _, err := os.Stat(filepath.Join(dir, "outbox", "reply-1001.json")); !os.IsNotExist(err) {
		t.Fatal("reply-1001.json must not be in outbox/: /menu takes the fast path")
	}
	if _, err := os.Stat(filepath.Join(dir, "heartbeat.txt")); err != nil {
		t.Fatal("heartbeat.txt must exist while the runner runs")
	}
	if _, err := os.Stat(filepath.Join(dir, "poll_ok.txt")); err != nil {
		t.Fatal("poll_ok.txt must be stamped after a successful poll")
	}
	// The offset must have advanced past the served update.
	raw, err := os.ReadFile(filepath.Join(dir, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	var st map[string]any
	if err := json.Unmarshal(raw, &st); err != nil {
		t.Fatal(err)
	}
	off, _ := st["offset"].(float64)
	if int64(off) <= 1001 {
		t.Fatalf("offset not advanced: %v (state %s)", off, string(raw))
	}
	if _, err := os.Stat(filepath.Join(dir, "go-runner.lock")); err != nil {
		t.Fatalf("lock file missing: %v", err)
	}
	fmt.Println("e2e: menu reply delivered via fake Telegram, offset advanced past 1001")
}

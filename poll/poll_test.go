// Tests for package poll. The Telegram side is an httptest
// server (never the live token: two long-polls on one token race
// on the getUpdates offset). All file state lives in temp dirs.
// Transport-level tests live in package tg.
package poll

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"musebridge/tg"
)

func testBase(t *testing.T) string {
	t.Helper()
	base := t.TempDir()
	for _, d := range []string{"inbox", "sent", "outbox", "files"} {
		if err := os.MkdirAll(filepath.Join(base, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return base
}

// fakeTG serves one canned getUpdates batch and records requests.
type fakeTG struct {
	batch    string
	calls    int
	lastBody map[string]any
	status   int // 0 = 200
}

func (f *fakeTG) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/botTOKEN/getUpdates") {
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &f.lastBody)
		f.calls++
		if f.status != 0 {
			w.WriteHeader(f.status)
			_, _ = w.Write([]byte(`{"ok":false,"description":"conflict","error_code":409}`))
			return
		}
		resp := f.batch
		if resp == "" {
			resp = `{"ok":true,"result":[]}`
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(resp))
		return
	}
	w.WriteHeader(404)
}

func newClient(srv *httptest.Server) *tg.Client {
	return &tg.Client{BaseURL: srv.URL, Token: "TOKEN"}
}

func TestPollOnceCommitsOffsetBeforeHandling(t *testing.T) {
	base := testBase(t)
	store := &StateFile{Path: filepath.Join(base, "state.json")}
	_ = store.SaveOffset(100)
	fake := &fakeTG{batch: `{"ok":true,"result":[
		  {"update_id":100,"message":{"chat":{"id":1},"text":"a"}},
		  {"update_id":101,"message":{"chat":{"id":1},"text":"b"}}]}`}
	srv := httptest.NewServer(fake)
	defer srv.Close()

	var offsetSeenInHandler int64 = -1
	var dropped []int64
	p := &Poller{
		Client:     newClient(srv),
		Store:      store,
		PollOKPath: filepath.Join(base, "poll_ok.txt"),
		Now:        func() int64 { return 1796110000 },
		Handler: func(ctx context.Context, u tg.Update) error {
			// The offset must ALREADY be committed when the first
			// update is handled (crash-safety property).
			off, _ := store.LoadOffset()
			if offsetSeenInHandler < 0 {
				offsetSeenInHandler = off
			}
			msg := u.Raw["message"].(map[string]any)
			text, _ := msg["text"].(string)
			ok, err := DropInbox(base, u.UpdateID, 1, text, "OWNER", "main", 1796110000)
			if err != nil {
				return err
			}
			if ok {
				dropped = append(dropped, u.UpdateID)
			}
			return nil
		},
	}
	res := p.PollOnce(context.Background())
	if res.Updates != 2 || res.Backoff != 0 {
		t.Fatalf("PollOnce: %+v", res)
	}
	// Offset committed BEFORE handling: 101+1 = 102.
	if offsetSeenInHandler != 102 {
		t.Fatalf("offset seen in handler: got %d want 102", offsetSeenInHandler)
	}
	off, _ := store.LoadOffset()
	if off != 102 {
		t.Fatalf("final offset: got %d want 102", off)
	}
	if len(dropped) != 2 {
		t.Fatalf("dropped: %v", dropped)
	}
	// poll_ok stamped with the fake now.
	b, _ := os.ReadFile(filepath.Join(base, "poll_ok.txt"))
	if string(b) != "1796110000" {
		t.Fatalf("poll_ok: %q", string(b))
	}
	// Inbox records are well-formed.
	for _, uid := range []int64{100, 101} {
		raw, err := os.ReadFile(filepath.Join(base, "inbox", fmt.Sprintf("msg-%d.json", uid)))
		if err != nil {
			t.Fatal(err)
		}
		var rec InboxRecord
		if err := json.Unmarshal(raw, &rec); err != nil {
			t.Fatal(err)
		}
		if rec.UpdateID != uid || rec.ChatID != 1 || rec.Date != 1796110000 || rec.Session != "main" {
			t.Fatalf("record %d: %+v", uid, rec)
		}
	}
}

func TestPollOnceHandlerErrorIsolated(t *testing.T) {
	base := testBase(t)
	store := &StateFile{Path: filepath.Join(base, "state.json")}
	_ = store.SaveOffset(0)
	fake := &fakeTG{batch: `{"ok":true,"result":[
		  {"update_id":10,"message":{"chat":{"id":1},"text":"bad"}},
		  {"update_id":11,"message":{"chat":{"id":1},"text":"good"}}]}`}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	seen := []int64{}
	p := &Poller{
		Client: newClient(srv),
		Store:  store,
		Handler: func(ctx context.Context, u tg.Update) error {
			seen = append(seen, u.UpdateID)
			if u.UpdateID == 10 {
				return fmt.Errorf("boom")
			}
			return nil
		},
	}
	res := p.PollOnce(context.Background())
	if res.Updates != 2 {
		t.Fatalf("updates: %d", res.Updates)
	}
	if len(seen) != 2 || seen[1] != 11 {
		t.Fatalf("handler must continue after an error: %v", seen)
	}
	off, _ := store.LoadOffset()
	if off != 12 {
		t.Fatalf("offset still committed after handler error: %d", off)
	}
}

func TestPollOnceBackoffs(t *testing.T) {
	base := testBase(t)
	store := &StateFile{Path: filepath.Join(base, "state.json")}
	_ = store.SaveOffset(7)

	// 409: another instance polling -> 20s, no poll_ok, no offset move.
	fake := &fakeTG{status: 409}
	srv := httptest.NewServer(fake)
	p := &Poller{
		Client:     newClient(srv),
		Store:      store,
		PollOKPath: filepath.Join(base, "poll_ok.txt"),
	}
	res := p.PollOnce(context.Background())
	if res.Backoff != ConflictBackoff {
		t.Fatalf("409 backoff: got %v want %v", res.Backoff, ConflictBackoff)
	}
	if _, err := os.Stat(filepath.Join(base, "poll_ok.txt")); !os.IsNotExist(err) {
		t.Fatalf("409 must not stamp poll_ok")
	}
	off, _ := store.LoadOffset()
	if off != 7 {
		t.Fatalf("409 must not move offset: %d", off)
	}
	srv.Close()

	// Transport error -> 2s.
	p.Client = &tg.Client{BaseURL: "http://127.0.0.1:1", Token: "TOKEN"}
	res = p.PollOnce(context.Background())
	if res.Backoff != NetworkBackoff {
		t.Fatalf("network backoff: got %v", res.Backoff)
	}

	// Telegram "ok": false -> 3s, no poll_ok stamp.
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"ok":false,"description":"bad"}`))
	}))
	defer srv2.Close()
	p.Client = newClient(srv2)
	res = p.PollOnce(context.Background())
	if res.Backoff != NotOKBackoff {
		t.Fatalf("not-ok backoff: got %v", res.Backoff)
	}
	if _, err := os.Stat(filepath.Join(base, "poll_ok.txt")); !os.IsNotExist(err) {
		t.Fatalf("not-ok must not stamp poll_ok")
	}

	// Empty batch -> poll_ok stamped, offset untouched.
	srv3 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"ok":true,"result":[]}`))
	}))
	defer srv3.Close()
	p.Client = newClient(srv3)
	p.Now = func() int64 { return 1796110001 }
	res = p.PollOnce(context.Background())
	if res.Updates != 0 || res.Backoff != 0 {
		t.Fatalf("empty batch: %+v", res)
	}
	b, _ := os.ReadFile(filepath.Join(base, "poll_ok.txt"))
	if string(b) != "1796110001" {
		t.Fatalf("empty batch must stamp poll_ok: %q", string(b))
	}
}

func TestPollOnceContextCancelled(t *testing.T) {
	base := testBase(t)
	store := &StateFile{Path: filepath.Join(base, "state.json")}
	_ = store.SaveOffset(0)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {} // never reply; the context must abort the cycle
	}))
	defer srv.Close()
	p := &Poller{Client: newClient(srv), Store: store}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	res := p.PollOnce(ctx)
	if res.Backoff != NetworkBackoff || res.Err == nil {
		t.Fatalf("cancelled poll must back off with an error: %+v", res)
	}
}

func TestPollOnceCorruptStateIsExplicit(t *testing.T) {
	base := testBase(t)
	path := filepath.Join(base, "state.json")
	_ = os.WriteFile(path, []byte(`{corrupt`), 0o644)
	store := &StateFile{Path: path}
	if _, err := store.LoadOffset(); err == nil || !strings.Contains(err.Error(), "corrupt") {
		t.Fatalf("corrupt state must be an explicit error: %v", err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"ok":true,"result":[]}`))
	}))
	defer srv.Close()
	p := &Poller{Client: newClient(srv), Store: store}
	res := p.PollOnce(context.Background())
	if res.Backoff != NetworkBackoff || res.Err == nil {
		t.Fatalf("corrupt state must back off, not silently reset offset: %+v", res)
	}
}

func TestStateFilePreservesKeys(t *testing.T) {
	base := testBase(t)
	path := filepath.Join(base, "state.json")
	_ = os.WriteFile(path, []byte(`{"offset": 5, "owner_chat_id": 1234567890, "other": 1}`), 0o644)
	s := &StateFile{Path: path}
	off, err := s.LoadOffset()
	if err != nil || off != 5 {
		t.Fatalf("load: %d %v", off, err)
	}
	if err := s.SaveOffset(9); err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	b, _ := os.ReadFile(path)
	_ = json.Unmarshal(b, &m)
	if m["offset"] != float64(9) || m["owner_chat_id"] != float64(1234567890) || m["other"] != float64(1) {
		t.Fatalf("keys not preserved: %v", m)
	}
}

func TestDropInbox(t *testing.T) {
	base := testBase(t)
	// sessions.json: current session is "work".
	_ = os.WriteFile(filepath.Join(base, "sessions.json"), []byte(`{"current":"work","sessions":[]}`), 0o644)

	// Default session comes from sessions.json.
	ok, err := DropInbox(base, 100, 1234567890, "سلام", "OWNER", "", 1796110000)
	if err != nil || !ok {
		t.Fatalf("drop: ok=%v err=%v", ok, err)
	}
	raw, _ := os.ReadFile(filepath.Join(base, "inbox", "msg-100.json"))
	var rec map[string]any
	_ = json.Unmarshal(raw, &rec)
	if rec["session"] != "work" || rec["text"] != "سلام" || rec["from"] != "OWNER" || rec["date"] != float64(1796110000) {
		t.Fatalf("record: %v", rec)
	}
	if _, err := os.Stat(filepath.Join(base, "inbox", "msg-100.json.tmp")); !os.IsNotExist(err) {
		t.Fatalf("tmp file left behind")
	}

	// Redelivery: same update_id again is skipped, file untouched.
	_ = os.WriteFile(filepath.Join(base, "inbox", "msg-100.json"), []byte(`{"sentinel":true}`), 0o644)
	ok, err = DropInbox(base, 100, 1234567890, "دوباره", "OWNER", "main", 1796110001)
	if err != nil || ok {
		t.Fatalf("redelivery must be skipped: ok=%v err=%v", ok, err)
	}
	raw, _ = os.ReadFile(filepath.Join(base, "inbox", "msg-100.json"))
	if !strings.Contains(string(raw), "sentinel") {
		t.Fatalf("redelivery overwrote the record")
	}

	// Forum-topic session maps the thread.
	ok, err = DropInbox(base, 101, 123, "hi", nil, "g-1006009078945t7", 1796110000)
	if err != nil || !ok {
		t.Fatalf("thread drop: ok=%v err=%v", ok, err)
	}
	tb, _ := os.ReadFile(filepath.Join(base, "group_threads.json"))
	var tm map[string]any
	_ = json.Unmarshal(tb, &tm)
	if tm["101"] != float64(7) {
		t.Fatalf("thread mapping: %v", tm)
	}
	// Non-topic session maps nothing.
	ok, err = DropInbox(base, 102, 123, "hi", nil, "main", 1796110000)
	if err != nil || !ok {
		t.Fatalf("plain drop: ok=%v err=%v", ok, err)
	}
	_ = json.Unmarshal(tb, &tm)
	if len(tm) != 1 {
		t.Fatalf("plain session must not add a thread: %v", tm)
	}

	// relay_to: owner + sidechat relay + plain text (not [ or /).
	st := `{"owner_chat_id": 1234567890, "relay": {"mode": "sidechat", "target": "side-1"}}`
	_ = os.WriteFile(filepath.Join(base, "state.json"), []byte(st), 0o644)
	ok, err = DropInbox(base, 103, 1234567890, "plain text", nil, "main", 1796110000)
	if err != nil || !ok {
		t.Fatalf("relay drop: ok=%v err=%v", ok, err)
	}
	raw, _ = os.ReadFile(filepath.Join(base, "inbox", "msg-103.json"))
	_ = json.Unmarshal(raw, &rec)
	if rec["relay_to"] != "side-1" {
		t.Fatalf("relay_to missing: %v", rec)
	}
	// Bracketed text (a panel/button note) is NOT relayed.
	ok, _ = DropInbox(base, 104, 1234567890, "[دکمه] x", nil, "main", 1796110000)
	raw, _ = os.ReadFile(filepath.Join(base, "inbox", "msg-104.json"))
	var rec104 map[string]any
	_ = json.Unmarshal(raw, &rec104)
	if _, has := rec104["relay_to"]; has {
		t.Fatalf("bracketed text must not relay: %v", rec104)
	}

	// v0.6.32 claim race: a redelivered update must NOT re-drop
	// while a worker holds the claim -- the plain file would be
	// routed and wake a second worker for the same turn.
	_ = os.WriteFile(filepath.Join(base, "inbox", "claimed-msg-105.json"),
		[]byte(`{"update_id":105}`), 0o644)
	ok, err = DropInbox(base, 105, 1234567890, "دوباره", "OWNER", "main", 1796110001)
	if err != nil || ok {
		t.Fatalf("claimed redelivery must be skipped: ok=%v err=%v", ok, err)
	}
	if _, err := os.Stat(filepath.Join(base, "inbox", "msg-105.json")); !os.IsNotExist(err) {
		t.Fatalf("claimed redelivery recreated the plain file")
	}
}

func TestSessionThread(t *testing.T) {
	if n, ok := SessionThread("g-1006009078945t7"); !ok || n != 7 {
		t.Fatalf("got %d %v", n, ok)
	}
	if n, ok := SessionThread("g123t42"); !ok || n != 42 {
		t.Fatalf("got %d %v", n, ok)
	}
	for _, s := range []string{"main", "g123", "g123x7", "", "g-1t"} {
		if _, ok := SessionThread(s); ok {
			t.Fatalf("%q must not match", s)
		}
	}
}

func TestMediaNotes(t *testing.T) {
	if got := MediaNote("photo", "/x/1-photo.jpg", ""); got != "[photo فرستاده شد — فایل: /x/1-photo.jpg]" {
		t.Fatalf("media note: %q", got)
	}
	if got := MediaNote("voice", "/x/2-voice.ogg", "سلام"); got != "[voice فرستاده شد — فایل: /x/2-voice.ogg] کپشن: سلام" {
		t.Fatalf("media note+caption: %q", got)
	}
	if got := MediaFailedNote("video"); got != "[video فرستاده شد ولی دانلودش ناموفق بود]" {
		t.Fatalf("failed note: %q", got)
	}
	if got := AlbumNote([]string{"/a.jpg", "/b.jpg"}, ""); got != "[آلبوم — 2 فایل فرستاده شد: /a.jpg، /b.jpg]" {
		t.Fatalf("album note: %q", got)
	}
	if got := AlbumNote([]string{"/a.jpg"}, "کپشن"); got != "[آلبوم — 1 فایل فرستاده شد: /a.jpg] کپشن: کپشن" {
		t.Fatalf("album note+caption: %q", got)
	}
	if got := MediaDest("/base", 42, "photo", ".jpg"); got != "/base/files/42-photo.jpg" {
		t.Fatalf("media dest: %q", got)
	}
}

// fakeUpdates is an UpdatesAPI with no network: the poll cycle is
// tested through the interface, never through HTTP.
type fakeUpdates struct {
	updates    []tg.Update
	seenOffset int64
}

func (f *fakeUpdates) GetUpdates(ctx context.Context, offset int64) ([]tg.Update, bool, error) {
	f.seenOffset = offset
	return f.updates, true, nil
}

func TestPollOnceWithFakeAPI(t *testing.T) {
	base := testBase(t)
	store := &StateFile{Path: filepath.Join(base, "state.json")}
	_ = store.SaveOffset(100)
	fake := &fakeUpdates{updates: []tg.Update{
		{UpdateID: 100, Raw: map[string]any{"message": map[string]any{"text": "a"}}},
		{UpdateID: 101, Raw: map[string]any{"message": map[string]any{"text": "b"}}},
	}}
	seen := []int64{}
	p := &Poller{
		Client: fake,
		Store:  store,
		Handler: func(ctx context.Context, u tg.Update) error {
			seen = append(seen, u.UpdateID)
			return nil
		},
	}
	res := p.PollOnce(context.Background())
	if res.Updates != 2 || res.Backoff != 0 || res.Err != nil {
		t.Fatalf("PollOnce via fake API: %+v", res)
	}
	if fake.seenOffset != 100 {
		t.Fatalf("fake saw offset %d, want 100", fake.seenOffset)
	}
	if len(seen) != 2 || seen[0] != 100 || seen[1] != 101 {
		t.Fatalf("handler saw %v", seen)
	}
	off, _ := store.LoadOffset()
	if off != 102 {
		t.Fatalf("offset: %d, want 102", off)
	}
}

func TestStateFilePreservesRawNumbers(t *testing.T) {
	base := testBase(t)
	path := filepath.Join(base, "state.json")
	// 9007199254740993 is 2^53+1: a float64 cannot hold it, so a
	// decode/re-encode round trip would silently store
	// 9007199254740992 instead.
	_ = os.WriteFile(path, []byte(`{"offset": 5, "owner_chat_id": 9007199254740993, "ratio": 1.5}`), 0o644)
	s := &StateFile{Path: path}
	if err := s.SaveOffset(9); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	if !strings.Contains(string(b), "9007199254740993") {
		t.Fatalf("big int must survive byte-for-byte: %s", b)
	}
	if !strings.Contains(string(b), `"ratio":1.5`) {
		t.Fatalf("float must survive byte-for-byte: %s", b)
	}
	off, err := s.LoadOffset()
	if err != nil || off != 9 {
		t.Fatalf("load: %d %v", off, err)
	}
	// A non-integer offset is an error, not a silent floor.
	_ = os.WriteFile(path, []byte(`{"offset": 5.5}`), 0o644)
	if _, err := s.LoadOffset(); err == nil {
		t.Fatal("non-integer offset must be an error")
	}
}

// LoadOffset accepts an integral float (123.0): it used to fail
// every poll cycle forever until a manual fix.
func TestLoadOffsetFloatIntegral(t *testing.T) {
	base := testBase(t)
	path := filepath.Join(base, "state.json")
	if err := os.WriteFile(path, []byte(`{"offset": 123.0}`), 0o644); err != nil {
		t.Fatal(err)
	}
	s := &StateFile{Path: path}
	off, err := s.LoadOffset()
	if err != nil || off != 123 {
		t.Fatalf("LoadOffset(123.0) = (%d, %v), want (123, nil)", off, err)
	}
	// A genuinely fractional offset is still an error.
	if err := os.WriteFile(path, []byte(`{"offset": 5.5}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := s.LoadOffset(); err == nil {
		t.Fatalf("LoadOffset(5.5) must fail")
	}
}

// A 429 on getUpdates must honour retry_after instead of retrying
// every 2s against the closed door.
func TestPollOnce429HonoursRetryAfter(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(429)
		_, _ = w.Write([]byte(`{"ok":false,"error_code":429,"description":"Too Many Requests","parameters":{"retry_after":30}}`))
	}))
	defer srv.Close()
	base := testBase(t)
	store := &StateFile{Path: filepath.Join(base, "state.json")}
	p := &Poller{Client: newClient(srv), Store: store}
	res := p.PollOnce(context.Background())
	if res.Backoff != 30*time.Second {
		t.Fatalf("PollOnce 429 backoff=%v, want 30s", res.Backoff)
	}
	if res.Err == nil {
		t.Fatalf("PollOnce 429 must report an error")
	}
}

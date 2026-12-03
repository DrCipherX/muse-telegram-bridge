// Transport tests for package tg. The Telegram side is an
// httptest server — never the live token: two long-polls on one
// token race on the getUpdates offset.
package tg

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeTG serves canned getUpdates batches and records requests.
type fakeTG struct {
	t        *testing.T
	batches  []string // JSON bodies for successive getUpdates calls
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
		idx := f.calls - 1
		resp := `{"ok":true,"result":[]}`
		if idx < len(f.batches) {
			resp = f.batches[idx]
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(resp))
		return
	}
	if strings.HasPrefix(r.URL.Path, "/botTOKEN/getMe") {
		_, _ = w.Write([]byte(`{"ok":true,"result":{"id":123456789,"username":"your-bot"}}`))
		return
	}
	if strings.HasPrefix(r.URL.Path, "/botTOKEN/getFile") {
		_, _ = w.Write([]byte(`{"ok":true,"result":{"file_path":"photos/f1.jpg"}}`))
		return
	}
	w.WriteHeader(404)
}

func TestGetUpdatesParams(t *testing.T) {
	fake := &fakeTG{t: t, batches: []string{
		`{"ok":true,"result":[{"update_id":100,"message":{"chat":{"id":1},"text":"hi"}}]}`,
	}}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, Token: "TOKEN"}
	updates, ok, err := c.GetUpdates(context.Background(), 42)
	if err != nil || !ok {
		t.Fatalf("GetUpdates: ok=%v err=%v", ok, err)
	}
	if len(updates) != 1 || updates[0].UpdateID != 100 {
		t.Fatalf("updates: %+v", updates)
	}
	// The bridge's exact parameters.
	if got := fake.lastBody["offset"]; got != float64(42) {
		t.Fatalf("offset param: %v", got)
	}
	if got := fake.lastBody["timeout"]; got != float64(PollTimeoutSecs) {
		t.Fatalf("timeout param: %v", got)
	}
	if got := fake.lastBody["limit"]; got != float64(PollLimit) {
		t.Fatalf("limit param: %v", got)
	}
	au, _ := fake.lastBody["allowed_updates"].([]any)
	if len(au) != len(AllowedUpdates) {
		t.Fatalf("allowed_updates: %v", fake.lastBody["allowed_updates"])
	}
	for i, want := range AllowedUpdates {
		if au[i] != want {
			t.Fatalf("allowed_updates[%d]: got %v want %s", i, au[i], want)
		}
	}
}

// Entries with a missing or unparseable update_id are skipped:
// keeping one as 0 would regress the saved offset to 1 and
// redeliver all history as duplicate Muse turns.
func TestGetUpdatesSkipsBadIDs(t *testing.T) {
	fake := &fakeTG{t: t, batches: []string{
		`{"ok":true,"result":[{"update_id":100,"message":{"chat":{"id":1},"text":"hi"}},{"message":{"chat":{"id":1},"text":"no id"}},{"update_id":0,"message":{"chat":{"id":1},"text":"zero"}}]}`,
	}}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, Token: "TOKEN"}
	updates, ok, err := c.GetUpdates(context.Background(), 42)
	if err != nil || !ok {
		t.Fatalf("GetUpdates: ok=%v err=%v", ok, err)
	}
	if len(updates) != 1 || updates[0].UpdateID != 100 {
		t.Fatalf("updates: %+v", updates)
	}
}

func TestGetUpdatesNotOK(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"ok":false,"description":"bad"}`))
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, Token: "TOKEN"}
	updates, ok, err := c.GetUpdates(context.Background(), 0)
	if err != nil || ok || updates != nil {
		t.Fatalf("not-ok must be (nil, false, nil): %v %v %v", updates, ok, err)
	}
}

func TestGetUpdatesHTTPError(t *testing.T) {
	fake := &fakeTG{t: t, status: 409}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, Token: "TOKEN"}
	_, _, err := c.GetUpdates(context.Background(), 0)
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != 409 {
		t.Fatalf("409 must be *APIError{409}: %v", err)
	}
	if apiErr.Description != "conflict" {
		t.Fatalf("description: %q", apiErr.Description)
	}
}

func TestAPIErrorRetryAfter(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(429)
		_, _ = w.Write([]byte(`{"ok":false,"description":"Too Many Requests","parameters":{"retry_after":42}}`))
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, Token: "TOKEN"}
	_, err := c.GetMe(context.Background())
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != 429 || apiErr.RetryAfter != 42 {
		t.Fatalf("429 must carry retry_after=42: %v", err)
	}
}

func TestCallRejectsOversizeBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"result":` + strings.Repeat(" ", MaxResponseBody) + `}`))
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, Token: "TOKEN"}
	if _, err := c.Call(context.Background(), "getMe", nil, 5*time.Second); err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("oversize reply must fail: %v", err)
	}
}

func TestCallContextCancelled(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Never reply; the caller's context must abort the call.
		select {}
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, Token: "TOKEN"}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.Call(ctx, "getMe", nil, 5*time.Second); err == nil {
		t.Fatal("cancelled context must fail the call")
	}
}

func TestUpdateKind(t *testing.T) {
	cases := map[string]string{
		`{"update_id":1,"callback_query":{"id":"x"}}`:        "callback_query",
		`{"update_id":2,"poll_answer":{"poll_id":"p"}}`:      "poll_answer",
		`{"update_id":3,"my_chat_member":{}}`:                "my_chat_member",
		`{"update_id":4,"inline_query":{"id":"q"}}`:          "inline_query",
		`{"update_id":5,"chosen_inline_result":{}}`:          "chosen_inline_result",
		`{"update_id":6,"message":{"chat":{"id":1}}}`:        "message",
		`{"update_id":7,"edited_message":{"chat":{"id":1}}}`: "edited_message",
		`{"update_id":8,"other":{}}`:                         "unknown",
	}
	for raw, want := range cases {
		var m map[string]any
		if err := json.Unmarshal([]byte(raw), &m); err != nil {
			t.Fatal(err)
		}
		id, _ := m["update_id"].(float64)
		if got := (Update{UpdateID: int64(id), Raw: m}).Kind(); got != want {
			t.Fatalf("kind of %s: got %s want %s", raw, got, want)
		}
	}
}

// zeroReader yields endless 'x' bytes for the oversize test.
type zeroReader struct{}

func (zeroReader) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 'x'
	}
	return len(p), nil
}

func TestGetFileAndDownload(t *testing.T) {
	base := t.TempDir()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/botTOKEN/getFile"):
			_, _ = w.Write([]byte(`{"ok":true,"result":{"file_path":"photos/f1.jpg"}}`))
		case strings.HasPrefix(r.URL.Path, "/file/botTOKEN/photos/f1.jpg"):
			_, _ = w.Write([]byte("fake-jpeg-bytes"))
		case strings.HasPrefix(r.URL.Path, "/file/botTOKEN/big.bin"):
			// Stream >20 MB without holding it in memory.
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = io.CopyN(w, zeroReader{}, 21<<20)
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, Token: "TOKEN"}

	path, err := c.GetFile(context.Background(), "fid1")
	if err != nil || path != "photos/f1.jpg" {
		t.Fatalf("getFile: %q %v", path, err)
	}
	dest := filepath.Join(base, "f1.jpg")
	if err := c.DownloadFile(context.Background(), "photos/f1.jpg", dest); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(dest)
	if string(b) != "fake-jpeg-bytes" {
		t.Fatalf("downloaded: %q", string(b))
	}
	if _, err := os.Stat(dest + ".tmp"); !os.IsNotExist(err) {
		t.Fatal("temp file left behind after a good download")
	}

	// Over the 20 MB cap: refused, no partial file left behind.
	big := filepath.Join(base, "big.bin")
	err = c.DownloadFile(context.Background(), "big.bin", big)
	if err == nil || !strings.Contains(err.Error(), "20 MB") {
		t.Fatalf("oversize must fail: %v", err)
	}
	if _, serr := os.Stat(big); !os.IsNotExist(serr) {
		t.Fatalf("partial oversize file left behind")
	}
	if _, serr := os.Stat(big + ".tmp"); !os.IsNotExist(serr) {
		t.Fatalf("partial oversize temp file left behind")
	}
}

func TestGetMe(t *testing.T) {
	fake := &fakeTG{t: t}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, Token: "TOKEN"}
	res, err := c.GetMe(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	result, _ := res["result"].(map[string]any)
	if result["username"] != "your-bot" {
		t.Fatalf("getMe: %v", res)
	}
}

// A transport failure must never leak the token: Go's http errors
// embed the full request URL, and a shutdown "context canceled"
// once printed the live token to the journal. The error type
// (*url.Error) must survive scrubbing so callers can still
// classify timeouts/ambiguity.
func TestCallRedactsTokenOnTransportError(t *testing.T) {
	c := &Client{BaseURL: "http://127.0.0.1:1", Token: "SECRETTOKEN123"}
	_, err := c.Call(context.Background(), "getMe", nil, time.Second)
	if err == nil {
		t.Fatal("unreachable host must fail")
	}
	if strings.Contains(err.Error(), "SECRETTOKEN123") {
		t.Fatalf("token leaked into error: %v", err)
	}
	var ue *url.Error
	if !errors.As(err, &ue) {
		t.Fatalf("error lost its *url.Error type: %T %v", err, err)
	}
}

func TestDownloadRedactsTokenOnTransportError(t *testing.T) {
	c := &Client{BaseURL: "http://127.0.0.1:1", Token: "SECRETTOKEN123"}
	err := c.DownloadFile(context.Background(), "photos/f1.jpg", filepath.Join(t.TempDir(), "f.jpg"))
	if err == nil {
		t.Fatal("unreachable host must fail")
	}
	if strings.Contains(err.Error(), "SECRETTOKEN123") {
		t.Fatalf("token leaked into error: %v", err)
	}
	var ue *url.Error
	if !errors.As(err, &ue) {
		t.Fatalf("error lost its *url.Error type: %T %v", err, err)
	}
}

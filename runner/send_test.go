// Tests for the live sender (tgSender) and the caption cap.
// The Telegram side is an httptest server — never the live token.
package runner

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"musebridge/shared"
	"musebridge/tg"
)

// SendMessage must return the real message_id: tg.Client decodes
// with UseNumber, so result.message_id is a json.Number —
// messageIDOf used to handle only float64/int64 and returned 0,
// leaving the ⏳ placeholder untracked forever.
func TestSendMessageReturnsRealID(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":12345,"chat":{"id":111},"text":"hi"}}`))
	}))
	defer srv.Close()
	s := NewSender(&tg.Client{BaseURL: srv.URL, Token: "TOKEN"}, "")
	id, err := s.SendMessage(context.Background(), 111, "hi", "", nil, 0)
	if err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	if id != 12345 {
		t.Fatalf("SendMessage returned id=%d, want 12345", id)
	}
}

func TestTruncateCaption(t *testing.T) {
	short := "سلام"
	if got := truncateCaption(short); got != short {
		t.Fatalf("short caption changed: %q", got)
	}
	long := strings.Repeat("x", 2000)
	if got := truncateCaption(long); len([]rune(got)) != 1024 {
		t.Fatalf("long caption: %d runes, want 1024", len([]rune(got)))
	}
	// A cut inside an HTML entity pulls back before the '&'.
	ent := strings.Repeat("a", 1020) + "&amp;aaaaaa"
	if got := truncateCaption(ent); strings.Contains(got, "&") {
		t.Fatalf("entity split not pulled back: %.30q", got)
	}
	// A cut inside a tag pulls back before the '<'.
	tag := strings.Repeat("b", 1022) + "<b>bold"
	if got := truncateCaption(tag); strings.Contains(got, "<") {
		t.Fatalf("tag split not pulled back: %.30q", got)
	}
	// A complete entity/tag before the cut survives.
	ok := strings.Repeat("c", 1000) + " &amp; " + strings.Repeat("d", 30)
	if got := truncateCaption(ok); !strings.Contains(got, "&amp;") {
		t.Fatalf("complete entity dropped: %.40q", got)
	}
}

// SendDocument on a 429 must translate to *RateLimitedError (like
// call() does), or a file send burns its attempt budget instead of
// backing off.
func TestSendDocument429IsRateLimited(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(429)
		_, _ = w.Write([]byte(`{"ok":false,"error_code":429,"description":"Too Many Requests","parameters":{"retry_after":30}}`))
	}))
	defer srv.Close()
	dir := t.TempDir()
	f := filepath.Join(dir, "doc.txt")
	if err := os.WriteFile(f, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	s := NewSender(&tg.Client{BaseURL: srv.URL, Token: "TOKEN"}, dir)
	err := s.SendDocument(context.Background(), 111, f, "", 0)
	var rl *RateLimitedError
	if !errors.As(err, &rl) {
		t.Fatalf("SendDocument 429 err=%T %v, want *RateLimitedError", err, err)
	}
	if rl.RetryAfter != 32 {
		t.Fatalf("RetryAfter=%d, want 32 (retry_after+2)", rl.RetryAfter)
	}
}

// HTTP 200 with {"ok":false} is a failure, not a delivery
// (v0.6.32, audit #2): before this fix SendDocument returned
// nil, so the file reply was marked sent and silently lost.
func TestSendDocument200NotOKIsError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":false,"error_code":400,"description":"Bad Request: file is too big"}`))
	}))
	defer srv.Close()
	dir := t.TempDir()
	f := filepath.Join(dir, "doc.txt")
	if err := os.WriteFile(f, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	s := NewSender(&tg.Client{BaseURL: srv.URL, Token: "TOKEN"}, dir)
	err := s.SendDocument(context.Background(), 111, f, "", 0)
	if err == nil {
		t.Fatal("SendDocument 200 ok:false must be an error")
	}
	var apiErr *tg.APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != 200 {
		t.Fatalf("SendDocument 200 ok:false err=%T %v, want *tg.APIError 200", err, err)
	}
	if !strings.Contains(apiErr.Description, "too big") {
		t.Fatalf("description lost: %q", apiErr.Description)
	}
}

// SendPoll must register the poll in polls.json, so a later
// poll_answer vote can be reported in words, and must send it
// non-anonymous: Telegram only delivers poll_answer updates for
// non-anonymous polls (v0.6.13 — without is_anonymous:false the
// v0.6.11 poll_answer handler could never fire).
func TestSendPollRegistersPoll(t *testing.T) {
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":7,"poll":{"id":"poll-xyz","question":"بهترین؟","options":[{"text":"الف"},{"text":"ب"}]}}}`))
	}))
	defer srv.Close()
	dir := t.TempDir()
	s := NewSender(&tg.Client{BaseURL: srv.URL, Token: "TOKEN"}, dir)
	if err := s.SendPoll(context.Background(), 111, "بهترین؟", []string{"الف", "ب"}, false, 0); err != nil {
		t.Fatalf("SendPoll: %v", err)
	}
	if anon, ok := gotBody["is_anonymous"].(bool); !ok || anon {
		t.Fatalf("sendPoll is_anonymous = %v, want false (else no poll_answer ever arrives)", gotBody["is_anonymous"])
	}
	var reg map[string]pollRegistryEntry
	if ok := shared.LoadJSON(filepath.Join(dir, "polls.json"), &reg); !ok {
		t.Fatalf("polls.json not written")
	}
	e, ok := reg["poll-xyz"]
	if !ok {
		t.Fatalf("poll-xyz not registered: %+v", reg)
	}
	if e.Question != "بهترین؟" || len(e.Options) != 2 || e.Options[0] != "الف" {
		t.Fatalf("registry entry wrong: %+v", e)
	}
}

// SetMessageReaction must post the 👀 reaction for the exact
// chat/message (Python's react() after drop_inbox).
func TestSetMessageReaction(t *testing.T) {
	var gotPath string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"result":true}`))
	}))
	defer srv.Close()
	s := NewSender(&tg.Client{BaseURL: srv.URL, Token: "TOKEN"}, "")
	if err := s.SetMessageReaction(context.Background(), 111, 42, "👀"); err != nil {
		t.Fatalf("SetMessageReaction: %v", err)
	}
	if !strings.HasSuffix(gotPath, "/setMessageReaction") {
		t.Fatalf("path = %q, want */setMessageReaction", gotPath)
	}
	if gotBody["chat_id"] != float64(111) || gotBody["message_id"] != float64(42) {
		t.Fatalf("body chat/message = %v/%v, want 111/42", gotBody["chat_id"], gotBody["message_id"])
	}
	reactions, _ := gotBody["reaction"].([]any)
	if len(reactions) != 1 {
		t.Fatalf("reaction = %v, want one emoji reaction", gotBody["reaction"])
	}
	first, _ := reactions[0].(map[string]any)
	if first["type"] != "emoji" || first["emoji"] != "👀" {
		t.Fatalf("reaction[0] = %v, want {type:emoji emoji:👀}", first)
	}
}

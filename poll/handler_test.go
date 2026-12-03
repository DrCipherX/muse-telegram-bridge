package poll

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"musebridge/tg"
)

// fakeDownloader records calls and either succeeds or fails.
// handleMedia runs in a goroutine per update, so the recorded
// fields are mutex-guarded (a bare fake raced under -race).
type fakeDownloader struct {
	mu          sync.Mutex
	getFileErr  error
	downloadErr error
	gotFileID   string
	gotDest     string
}

func (f *fakeDownloader) GetFile(ctx context.Context, fileID string) (string, error) {
	f.mu.Lock()
	f.gotFileID = fileID
	f.mu.Unlock()
	if f.getFileErr != nil {
		return "", f.getFileErr
	}
	return "photos/file_1.jpg", nil
}

func (f *fakeDownloader) DownloadFile(ctx context.Context, filePath, dest string) error {
	f.mu.Lock()
	f.gotDest = dest
	f.mu.Unlock()
	if f.downloadErr != nil {
		return f.downloadErr
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	return os.WriteFile(dest, []byte("fake-bytes"), 0o644)
}

// got returns the last recorded file_id and dest (locked: the
// handler goroutines write them while the test reads).
func (f *fakeDownloader) got() (string, string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.gotFileID, f.gotDest
}

func updWithMsg(msg map[string]any) tg.Update {
	raw := map[string]any{"update_id": json.Number("100"), "message": msg}
	return tg.Update{UpdateID: 100, Raw: raw}
}

func waitForInbox(t *testing.T, base, name string) InboxRecord {
	t.Helper()
	path := filepath.Join(base, "inbox", name)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		b, err := os.ReadFile(path)
		if err == nil {
			var rec InboxRecord
			if err := json.Unmarshal(b, &rec); err == nil {
				return rec
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("inbox file %s never appeared", name)
	return InboxRecord{}
}

func TestHandlerTextMessage(t *testing.T) {
	base := t.TempDir()
	h := &MessageHandler{Base: base, Now: func() int64 { return 1700000000 }}
	upd := updWithMsg(map[string]any{
		"message_id": json.Number("555"),
		"chat":       map[string]any{"id": json.Number("123"), "type": "private"},
		"from":       map[string]any{"first_name": "سایفر"},
		"text":       "سلام",
	})
	if err := h.Handle(t.Context(), upd); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	rec := waitForInbox(t, base, "msg-100.json")
	if rec.Text != "سلام" || rec.ChatID != 123 || rec.Session != "main" {
		t.Fatalf("record mismatch: %+v", rec)
	}
	if rec.MessageID != 555 {
		t.Fatalf("message_id: got %d want 555", rec.MessageID)
	}
	if rec.From != "سایفر" {
		t.Fatalf("from mismatch: %v", rec.From)
	}
}

func TestHandlerGroupThreadSession(t *testing.T) {
	base := t.TempDir()
	h := &MessageHandler{Base: base}
	upd := updWithMsg(map[string]any{
		"chat":              map[string]any{"id": json.Number("-456"), "type": "supergroup"},
		"message_thread_id": json.Number("7"),
		"text":              "سلام گروه",
	})
	if err := h.Handle(t.Context(), upd); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	rec := waitForInbox(t, base, "msg-100.json")
	if rec.Session != "g-456t7" {
		t.Fatalf("session: got %q want %q", rec.Session, "g-456t7")
	}
}

func TestHandlerPhotoDownloadsLargest(t *testing.T) {
	base := t.TempDir()
	dl := &fakeDownloader{}
	h := &MessageHandler{Base: base, Downloader: dl, Now: func() int64 { return 1700000000 }}
	upd := updWithMsg(map[string]any{
		"chat": map[string]any{"id": json.Number("123"), "type": "private"},
		"from": map[string]any{"first_name": "سایفر"},
		"photo": []any{
			map[string]any{"file_id": "small"},
			map[string]any{"file_id": "large"},
		},
		"caption": "عکس تست",
	})
	if err := h.Handle(t.Context(), upd); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	rec := waitForInbox(t, base, "msg-100.json")
	gotFileID, gotDest := dl.got()
	if gotFileID != "large" {
		t.Fatalf("downloaded file_id: got %q want %q", gotFileID, "large")
	}
	wantDest := filepath.Join(base, "files", "100-photo.jpg")
	if gotDest != wantDest {
		t.Fatalf("dest: got %q want %q", gotDest, wantDest)
	}
	want := "[photo فرستاده شد — فایل: " + wantDest + "] کپشن: عکس تست"
	if rec.Text != want {
		t.Fatalf("note: got %q want %q", rec.Text, want)
	}
	if _, err := os.Stat(wantDest); err != nil {
		t.Fatalf("downloaded file missing: %v", err)
	}
}

func TestHandlerVoiceDownloadFails(t *testing.T) {
	base := t.TempDir()
	dl := &fakeDownloader{downloadErr: errors.New("boom")}
	h := &MessageHandler{Base: base, Downloader: dl}
	upd := updWithMsg(map[string]any{
		"chat":  map[string]any{"id": json.Number("123"), "type": "private"},
		"voice": map[string]any{"file_id": "v1"},
	})
	if err := h.Handle(t.Context(), upd); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	rec := waitForInbox(t, base, "msg-100.json")
	if rec.Text != "[voice فرستاده شد ولی دانلودش ناموفق بود]" {
		t.Fatalf("note: got %q", rec.Text)
	}
}

func TestHandlerAlbumFlushesOnce(t *testing.T) {
	base := t.TempDir()
	dl := &fakeDownloader{}
	h := &MessageHandler{Base: base, Downloader: dl, FlushDelay: 50 * time.Millisecond}
	mk := func(updID int64, caption string) tg.Update {
		return tg.Update{UpdateID: updID, Raw: map[string]any{
			"update_id": json.Number("101"),
			"message": map[string]any{
				"chat":           map[string]any{"id": json.Number("123"), "type": "private"},
				"photo":          []any{map[string]any{"file_id": "p1"}},
				"caption":        caption,
				"media_group_id": "g1",
			},
		}}
	}
	if err := h.Handle(t.Context(), mk(101, "")); err != nil {
		t.Fatalf("Handle 1: %v", err)
	}
	if err := h.Handle(t.Context(), mk(102, "آلبوم من")); err != nil {
		t.Fatalf("Handle 2: %v", err)
	}
	// Only the first part's update_id gets the single album note.
	rec := waitForInbox(t, base, "msg-101.json")
	d1 := filepath.Join(base, "files", "101-photo.jpg")
	d2 := filepath.Join(base, "files", "102-photo.jpg")
	want := "[آلبوم — 2 فایل فرستاده شد: " + d1 + "، " + d2 + "] کپشن: آلبوم من"
	if rec.Text != want {
		t.Fatalf("album note: got %q want %q", rec.Text, want)
	}
	// No per-part record for the second part.
	if _, err := os.Stat(filepath.Join(base, "inbox", "msg-102.json")); !os.IsNotExist(err) {
		t.Fatalf("second album part must not get its own inbox record")
	}
}

func TestHandlerNonTextNonMedia(t *testing.T) {
	base := t.TempDir()
	h := &MessageHandler{Base: base}
	upd := updWithMsg(map[string]any{
		"chat":    map[string]any{"id": json.Number("123"), "type": "private"},
		"contact": map[string]any{"phone_number": "1"},
	})
	if err := h.Handle(t.Context(), upd); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	rec := waitForInbox(t, base, "msg-100.json")
	if rec.Text != "[پیام غیرمتنی]" {
		t.Fatalf("note: got %q", rec.Text)
	}
}

func TestHandlerNonMessageUpdateSkipped(t *testing.T) {
	base := t.TempDir()
	h := &MessageHandler{Base: base}
	upd := tg.Update{UpdateID: 100, Raw: map[string]any{
		"update_id":      json.Number("100"),
		"callback_query": map[string]any{"id": "cb1"},
	}}
	if err := h.Handle(t.Context(), upd); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	time.Sleep(50 * time.Millisecond)
	if ents, _ := os.ReadDir(filepath.Join(base, "inbox")); len(ents) != 0 {
		t.Fatalf("callback_query must not produce an inbox record, got %v", ents)
	}
}

func TestMediaOfPicksLargestPhoto(t *testing.T) {
	msg := map[string]any{"photo": []any{
		map[string]any{"file_id": "a"},
		map[string]any{"file_id": "b"},
	}}
	kind, id := mediaOf(msg)
	if kind != "photo" || id != "b" {
		t.Fatalf("mediaOf: got (%q,%q) want (photo,b)", kind, id)
	}
	if k, _ := mediaOf(map[string]any{"text": "x"}); k != "" {
		t.Fatalf("mediaOf on text: got %q", k)
	}
}

// A photo message reacts once its download finishes (Python's
// react() in _handle_media), before the inbox note is dropped.
func TestHandlerPhotoReacts(t *testing.T) {
	base := t.TempDir()
	dl := &fakeDownloader{}
	var mu sync.Mutex
	var reacts [][2]int64
	h := &MessageHandler{
		Base:       base,
		Downloader: dl,
		Now:        func() int64 { return 1700000000 },
		React: func(chatID, mid int64) {
			mu.Lock()
			reacts = append(reacts, [2]int64{chatID, mid})
			mu.Unlock()
		},
	}
	upd := updWithMsg(map[string]any{
		"message_id": json.Number("42"),
		"chat":       map[string]any{"id": json.Number("123"), "type": "private"},
		"from":       map[string]any{"first_name": "سایفر"},
		"photo": []any{
			map[string]any{"file_id": "small"},
			map[string]any{"file_id": "large"},
		},
		"caption": "عکس تست",
	})
	if err := h.Handle(t.Context(), upd); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	waitForInbox(t, base, "msg-100.json")
	mu.Lock()
	defer mu.Unlock()
	if len(reacts) != 1 || reacts[0] != [2]int64{123, 42} {
		t.Fatalf("reactions = %v, want one (123, 42)", reacts)
	}
}

// A failed download still reacts: the acknowledgement is not
// the download, it is "I saw your message".
func TestHandlerMediaReactOnFailure(t *testing.T) {
	base := t.TempDir()
	dl := &fakeDownloader{downloadErr: errors.New("boom")}
	var mu sync.Mutex
	reacted := 0
	h := &MessageHandler{
		Base:       base,
		Downloader: dl,
		React: func(chatID, mid int64) {
			mu.Lock()
			reacted++
			mu.Unlock()
		},
	}
	upd := updWithMsg(map[string]any{
		"message_id": json.Number("43"),
		"chat":       map[string]any{"id": json.Number("123"), "type": "private"},
		"voice":      map[string]any{"file_id": "v1"},
	})
	if err := h.Handle(t.Context(), upd); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	waitForInbox(t, base, "msg-100.json")
	mu.Lock()
	defer mu.Unlock()
	if reacted != 1 {
		t.Fatalf("reactions = %d, want 1 even when the download fails", reacted)
	}
}

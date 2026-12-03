// MessageHandler is the transport-level update classifier: it turns
// one tg.Update into the inbox record the worker will answer.
//
// It deliberately does NONE of the bot's own logic — no owner gate,
// no pairing, no group trigger/audience gate, no pending-prompt
// handling, no reactions. Those live in the bot layer (step 4+).
// What it does is exactly the receive-side work Python's
// handle_message/_handle_media do before the worker exists:
//
//   - text message            -> DropInbox with the text as-is
//   - photo/document/voice/
//     video/sticker           -> getFile + download to
//     files/<upd>-<kind><ext>, then DropInbox with the
//     "[<kind> فرستاده شد — فایل: <dest>]" note (or the
//     download-failed note on error)
//   - album (media_group_id)  -> parts buffered, one AlbumNote
//     flushed 2.5s after the last part (first part's update_id)
//   - non-text, non-media     -> DropInbox with "[پیام غیرمتنی]"
//
// Media downloads run in a goroutine, like Python's download
// thread: a big photo must not stall the poll loop behind it.
// The caller (Poller) passes Handle as its Handler.
package poll

import (
	"context"
	"encoding/json"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"musebridge/tg"
)

// MediaDownloader is the one Telegram operation media handling
// needs. *tg.Client is the live implementation; tests use a fake.
type MediaDownloader interface {
	GetFile(ctx context.Context, fileID string) (string, error)
	DownloadFile(ctx context.Context, filePath, dest string) error
}

// MediaKinds, in Python's check order.
var MediaKinds = []string{"photo", "document", "voice", "video", "sticker"}

// AlbumFlushDelay is the quiet period after an album's last part
// before its single note is flushed (Python: threading.Timer 2.5s).
const AlbumFlushDelay = 2500 * time.Millisecond

// albumPart is one downloaded album part, kept with its
// update_id so the flush order is deterministic: media downloads
// run in goroutines, so arrival order is not guaranteed, but the
// album note must list parts in update_id order (the first part's
// update_id, like Python, where parts arrive in order).
type albumPart struct {
	updID int64
	path  string
	msgID int64 // the part's Telegram message_id (reply threading)
}

// albumBuf is one buffered media group.
type albumBuf struct {
	parts   []albumPart
	chatID  int64
	from    any
	caption string
	updID   int64
	session string
	timer   *time.Timer
}

// MessageHandler classifies updates into inbox records.
type MessageHandler struct {
	// Base is the bridge directory (inbox/, files/, state.json...).
	Base string
	// Downloader fetches media files. Required for media messages.
	Downloader MediaDownloader
	// Now is the clock, injectable for tests.
	Now func() int64
	// FlushDelay overrides AlbumFlushDelay (tests use a short one).
	FlushDelay time.Duration
	// Log receives the same lines the Python bridge's log() prints.
	// Nil means silent.
	Log func(...any)
	// React, when set, is called with (chatID, messageID) once a
	// media download finishes (success or failure), like
	// Python's react() in _handle_media: the 👀 acknowledgement
	// on the user's message. The runner wires it to the live
	// sender; nil means no reaction. Text messages react from
	// the runner instead, right after the inbox record lands.
	React func(chatID, messageID int64)

	mu     sync.Mutex
	albums map[string]*albumBuf
}

func (h *MessageHandler) now() int64 {
	if h.Now != nil {
		return h.Now()
	}
	return time.Now().Unix()
}

func (h *MessageHandler) flushDelay() time.Duration {
	if h.FlushDelay > 0 {
		return h.FlushDelay
	}
	return AlbumFlushDelay
}

func (h *MessageHandler) log(a ...any) {
	if h.Log != nil {
		h.Log(a...)
	}
}

// Handle classifies one update. Non-message updates
// (callback_query, poll_answer, ...) produce no inbox record:
// Python handles those inline in the bot, never via inbox.
func (h *MessageHandler) Handle(ctx context.Context, upd tg.Update) error {
	msg := messageOf(upd)
	if msg == nil {
		return nil
	}
	chatID := chatIDOf(msg)
	text, _ := msg["text"].(string)
	// The user's message_id is stored on the record (not only
	// for callback_query taps): the runner threads the reply
	// onto the original message (reply_to_message_id) and the
	// progress card names the message being worked on, so the
	// user can see which of several messages is being answered.
	mid, _ := toInt64(msg["message_id"])
	if text != "" {
		_, err := DropInboxMsg(h.Base, upd.UpdateID, chatID, text, fromNameOf(msg), h.sessionOf(msg), h.now(), mid)
		return err
	}
	kind, fileID := mediaOf(msg)
	if kind == "" {
		_, err := DropInboxMsg(h.Base, upd.UpdateID, chatID, "[پیام غیرمتنی]", fromNameOf(msg), h.sessionOf(msg), h.now(), mid)
		return err
	}
	// Media downloads run off the poll loop, like Python's thread.
	go h.handleMedia(ctx, upd, msg, kind, fileID)
	return nil
}

// handleMedia is the goroutine half: getFile + download, then one
// inbox record — the media note, the album buffer, or the
// download-failed note.
func (h *MessageHandler) handleMedia(ctx context.Context, upd tg.Update, msg map[string]any, kind, fileID string) {
	chatID := chatIDOf(msg)
	session := h.sessionOf(msg)
	caption, _ := msg["caption"].(string)
	note := MediaFailedNote(kind)
	albumGID, _ := msg["media_group_id"].(string)
	dest := ""
	if h.Downloader != nil {
		if filePath, err := h.Downloader.GetFile(ctx, fileID); err == nil {
			dest = MediaDest(h.Base, upd.UpdateID, kind, filepath.Ext(filePath))
			if err := h.Downloader.DownloadFile(ctx, filePath, dest); err == nil {
				note = MediaNote(kind, dest, caption)
			} else {
				dest = ""
				h.log("file download error:", err)
			}
		} else {
			h.log("file download error:", err)
		}
	}
	// Python reacts once the download finishes (or fails),
	// before the note is dropped — the reaction is the
	// acknowledgement, the inbox record is the work.
	mid, _ := toInt64(msg["message_id"])
	if h.React != nil {
		if mid != 0 {
			h.React(chatID, mid)
		}
	}
	if dest != "" && albumGID != "" {
		h.bufferAlbum(albumGID, dest, chatID, fromNameOf(msg), caption, upd.UpdateID, session, mid)
		return
	}
	_, _ = DropInboxMsg(h.Base, upd.UpdateID, chatID, note, fromNameOf(msg), session, h.now(), mid)
}

// bufferAlbum appends one downloaded part and (re)arms the flush
// timer; the timer fires FlushAlbum 2.5s after the last part.
func (h *MessageHandler) bufferAlbum(gid, dest string, chatID int64, from any, caption string, updID int64, session string, msgID int64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.albums == nil {
		h.albums = map[string]*albumBuf{}
	}
	buf, ok := h.albums[gid]
	if !ok {
		buf = &albumBuf{chatID: chatID, from: from, updID: updID, session: session}
		h.albums[gid] = buf
	}
	buf.parts = append(buf.parts, albumPart{updID: updID, path: dest, msgID: msgID})
	if updID < buf.updID {
		buf.updID = updID
	}
	if caption != "" {
		buf.caption = caption
	}
	if buf.timer != nil {
		buf.timer.Stop()
	}
	gidCopy := gid
	buf.timer = time.AfterFunc(h.flushDelay(), func() { h.FlushAlbum(gidCopy) })
}

// FlushAlbum drops the buffered album's single note (first part's
// update_id) and forgets the group. A no-op for unknown groups.
func (h *MessageHandler) FlushAlbum(gid string) {
	h.mu.Lock()
	buf, ok := h.albums[gid]
	if ok {
		delete(h.albums, gid)
	}
	h.mu.Unlock()
	if !ok || len(buf.parts) == 0 {
		return
	}
	sort.Slice(buf.parts, func(i, j int) bool { return buf.parts[i].updID < buf.parts[j].updID })
	paths := make([]string, len(buf.parts))
	for i, p := range buf.parts {
		paths[i] = p.path
	}
	note := AlbumNote(paths, buf.caption)
	_, _ = DropInboxMsg(h.Base, buf.updID, buf.chatID, note, buf.from, buf.session, h.now(), buf.parts[0].msgID)
}

// messageOf returns the message (or edited_message) of an update,
// or nil when the update carries no message.
func messageOf(upd tg.Update) map[string]any {
	if m, ok := upd.Raw["message"].(map[string]any); ok {
		return m
	}
	if m, ok := upd.Raw["edited_message"].(map[string]any); ok {
		return m
	}
	return nil
}

// sessionOf derives the bridge session from the message itself: a
// forum topic maps to "g<chat>t<thread>", a group to "g<chat>",
// anything else to "" (DropInbox resolves the current session).
// The group trigger/audience gate is bot-layer logic, not here.
func (h *MessageHandler) sessionOf(msg map[string]any) string {
	chat, _ := msg["chat"].(map[string]any)
	chatType, _ := chat["type"].(string)
	if chatType != "group" && chatType != "supergroup" {
		return ""
	}
	chatID := chatIDOf(msg)
	sess := "g" + itoa(chatID)
	if thread, ok := toInt64(msg["message_thread_id"]); ok {
		sess += "t" + itoa(thread)
	}
	return sess
}

func chatIDOf(msg map[string]any) int64 {
	chat, _ := msg["chat"].(map[string]any)
	id, _ := toInt64(chat["id"])
	return id
}

func fromNameOf(msg map[string]any) any {
	from, _ := msg["from"].(map[string]any)
	if from == nil {
		return nil
	}
	if name, ok := from["first_name"].(string); ok {
		return name
	}
	return nil
}

// mediaOf returns (kind, file_id) for a media message, or ("", "").
// Photo takes the last (largest) size, like Python's msg["photo"][-1].
func mediaOf(msg map[string]any) (string, string) {
	for _, kind := range MediaKinds {
		v, ok := msg[kind]
		if !ok {
			continue
		}
		if kind == "photo" {
			if sizes, ok := v.([]any); ok && len(sizes) > 0 {
				if last, ok := sizes[len(sizes)-1].(map[string]any); ok {
					if id, _ := last["file_id"].(string); id != "" {
						return kind, id
					}
				}
			}
			continue
		}
		if item, ok := v.(map[string]any); ok {
			if id, _ := item["file_id"].(string); id != "" {
				return kind, id
			}
		}
	}
	return "", ""
}

// toInt64 decodes a JSON number (json.Number from tg's decoder,
// or float64/int from a hand-built map) as int64.
func toInt64(v any) (int64, bool) {
	switch n := v.(type) {
	case json.Number:
		id, err := n.Int64()
		return id, err == nil
	case int64:
		return n, true
	case int:
		return int64(n), true
	case float64:
		return int64(n), true
	default:
		return 0, false
	}
}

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

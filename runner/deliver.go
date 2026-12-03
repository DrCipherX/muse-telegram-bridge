// Doc-level delivery: one outbox file → Sender calls.
//
// This sits on the package's Sender interface (send.go) and
// mirrors Python flush_outbox's send branch:
//   - poll, then file, then text;
//   - "buttons" via the actions registry (act:<key>), an
//     "inline_keyboard" carried in the file sent as-is, "menu"
//     sends the main inline menu; panel_footer appends the
//     standard footer row (PANEL_FOOTERS);
//   - HTML parse_mode as-is, markdown-lite converted, plain
//     text prefixed with RLM; a 400 on HTML resends the
//     remaining chunks as plain text (Python's send_text
//     fallback).
package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"musebridge/bot"
	"musebridge/outbox"
	"musebridge/panels"
	"musebridge/shared"
	"musebridge/tg"
)

// OutboxDoc is the JSON of one outbox file (the fields delivery
// needs; unknown fields are ignored).
type OutboxDoc struct {
	ChatID      int64                `json:"chat_id"`
	Text        string               `json:"text"`
	File        string               `json:"file"`
	ParseMode   string               `json:"parse_mode"`
	Buttons     [][]bot.ActionButton `json:"buttons"`
	Inline      [][]panels.Button    `json:"inline_keyboard"`
	Menu        bool                 `json:"menu"`
	PanelFooter string               `json:"panel_footer"`
	CachePanel  *CachePanelDoc       `json:"cache_panel"`
	TaskDone    json.RawMessage      `json:"task_done"`
	Alert       bool                 `json:"alert"`
	Poll        *OutboxPoll          `json:"poll"`
	Force       bool                 `json:"force"`
	NotBefore   int64                `json:"not_before"`
	// ReplyKB is a persistent reply keyboard (the phone's
	// keypad) to send as reply_markup (v0.6.40): unlike an
	// inline keyboard it replaces the keypad the phone keeps
	// showing. A doc carries either this or an inline
	// keyboard, never both — one reply_markup per message.
	ReplyKB map[string]any `json:"reply_keyboard,omitempty"`
	// DeferSince is the first deferral epoch of a quiet-hours
	// alert (Python's defer_since): after 12h deferred, the
	// alert is sent anyway so a forgotten setting can't bury
	// it forever.
	DeferSince int64 `json:"defer_since,omitempty"`
	// EditMessageID edits this message in place instead of
	// sending a new one (an engine answer to a button tap:
	// Python's edit() on the tapped panel message).
	EditMessageID int64 `json:"edit_message_id,omitempty"`
	// ReplyTo threads a fresh reply onto the user's message
	// (reply_to_message_id): the answer shows attached to the
	// question it answers. Zero means a plain send.
	ReplyTo int64 `json:"reply_to,omitempty"`
}

// CachePanelDoc mirrors a worker-rendered panel to panel_cache.
type CachePanelDoc struct {
	Kind    string               `json:"kind"`
	Text    string               `json:"text"`
	Buttons [][]bot.ActionButton `json:"buttons"`
}

// OutboxPoll is a sendPoll request in an outbox file.
type OutboxPoll struct {
	Question string   `json:"question"`
	Options  []string `json:"options"`
	Multi    bool     `json:"multi"`
}

// decodeOutboxDoc parses one outbox file.
func decodeOutboxDoc(path string) (OutboxDoc, error) {
	var doc OutboxDoc
	raw, err := os.ReadFile(path)
	if err != nil {
		return doc, err
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return doc, err
	}
	return doc, nil
}

// dedupeKeyFor mirrors the flusher's dedupe input: text-only,
// non-file docs.
func dedupeKeyFor(doc OutboxDoc) string {
	if doc.Text == "" || doc.File != "" {
		return ""
	}
	return outbox.DedupeKey(doc.ChatID, doc.Text)
}

// mainMenu is Python's MENU inline keyboard.
var mainMenu = [][]panels.Button{
	{
		{Text: "📋 کارها", CallbackData: "cat:work"},
		{Text: "📱 پنل‌های اپ", CallbackData: "app:menu"},
	},
	{
		{Text: "🎮 بازی‌ها", CallbackData: "gm:menu"},
		{Text: "⚙️ سیستم", CallbackData: "cat:sys"},
	},
	{
		{Text: "💬 چت‌ها", CallbackData: "cat:chats"},
		{Text: "❓ راهنما", CallbackData: "help"},
	},
}

// panelFooters mirrors Python's PANEL_FOOTERS (footer kind ->
// back-button callback).
var panelFooters = map[string]string{
	"app": "app:menu", "sys": "cat:sys",
	"work": "cat:work", "chats": "cat:chats",
}

// footerRow builds the standard footer row for a panel footer
// kind (empty when the kind is unknown).
func footerRow(footer string) []any {
	back, ok := panelFooters[footer]
	if !ok {
		return nil
	}
	return []any{
		map[string]any{"text": "⬅️ برگشت", "callback_data": back},
		map[string]any{"text": "🏠 منوی اصلی", "callback_data": "menu"},
	}
}

// appendFooterRow appends the footer row to an inline-keyboard
// markup (creating one when there is no keyboard yet).
func appendFooterRow(markup map[string]any, footer string) map[string]any {
	row := footerRow(footer)
	if row == nil {
		return markup
	}
	if markup == nil {
		return map[string]any{"inline_keyboard": []any{row}}
	}
	rows, _ := markup["inline_keyboard"].([]any)
	// Drop a pre-existing home-only row first (shared.Foot's
	// rule): a panel never grows two home buttons.
	kept := rows[:0]
	for _, r := range rows {
		if isHomeOnlyRow(r) {
			continue
		}
		kept = append(kept, r)
	}
	return map[string]any{"inline_keyboard": append(kept, row)}
}

// isHomeOnlyRow reports whether a keyboard row is a single
// 🏠 منوی اصلی button.
func isHomeOnlyRow(row any) bool {
	cells, ok := row.([]any)
	if !ok || len(cells) != 1 {
		return false
	}
	b, ok := cells[0].(map[string]any)
	if !ok {
		return false
	}
	cb, _ := b["callback_data"].(string)
	return cb == "menu"
}

// buildMarkup builds the reply_markup for a doc: worker action
// buttons (via the actions registry) win, then an inline
// keyboard carried in the file, then the main menu, then a
// persistent reply keyboard (v0.6.40 — the phone's keypad; a
// doc carries either that or an inline keyboard, never both).
// The panel footer row is appended whenever panel_footer is
// set — except onto a reply keyboard: an inline footer row
// inside a ReplyKeyboardMarkup is invalid, so it is dropped
// there instead of silently replacing the keypad. No button
// is added by the flusher (v0.6.29, msg 570038871): a
// delivered reply carries only the buttons its own answer
// calls for — the generic ✏️ «اضافه کردن جمله» row is gone,
// and the worker puts reply-relevant buttons in "buttons"
// when the answer has a natural follow-up, or none at all.
func buildMarkup(reg *actionsRegistry, doc OutboxDoc, now int64) map[string]any {
	var markup map[string]any
	switch {
	case len(doc.Buttons) > 0:
		// actionsRegistry.storeActions takes [][]actionButton;
		// bot.ActionButton has the same JSON shape, so convert.
		conv := make([][]actionButton, len(doc.Buttons))
		for i, row := range doc.Buttons {
			conv[i] = make([]actionButton, len(row))
			for j, b := range row {
				conv[i][j] = actionButton{Text: b.Text, Action: b.Action}
			}
		}
		markup = reg.storeActions(conv, now)
	case len(doc.Inline) > 0:
		markup = inlineKeyboard(doc.Inline)
	case doc.Menu:
		markup = inlineKeyboard(mainMenu)
	case doc.ReplyKB != nil:
		markup = doc.ReplyKB
	}
	if doc.PanelFooter != "" {
		if markup == nil {
			markup = appendFooterRow(markup, doc.PanelFooter)
		} else if _, isInline := markup["inline_keyboard"]; isInline {
			markup = appendFooterRow(markup, doc.PanelFooter)
		}
	}
	return markup
}

// deliverDoc sends one outbox file through s. It returns
// (*tg.APIError on a definitive HTTP failure, *AmbiguousError
// when the outcome is unknown, or a plain error). A missing file
// with no text is a *PermanentError: it can never succeed. A
// missing file WITH text still sends the text (Python parity).
// dir/name identify the outbox file for chunked-send resume
// state (v0.6.33): empty means "no resume" (tests, direct sends).
func deliverDoc(ctx context.Context, s Sender, reg *actionsRegistry, doc OutboxDoc, thread int64, now int64, dir, name string) error {
	if doc.Poll != nil {
		return s.SendPoll(ctx, doc.ChatID, doc.Poll.Question, doc.Poll.Options, doc.Poll.Multi, thread)
	}
	// An engine answer to a button tap edits the tapped message
	// in place (Python's edit()); a file cannot be edited into
	// a message, so file docs always send fresh. A reply
	// keyboard cannot be edited onto a message either
	// (editMessageText takes inline keyboards only), so a doc
	// carrying one sends fresh instead of failing into park.
	if doc.EditMessageID != 0 && doc.File == "" && doc.Text != "" && doc.ReplyKB == nil {
		return editTextDoc(ctx, s, reg, doc, thread, now, dir, name)
	}
	if doc.File != "" {
		if _, err := os.Stat(doc.File); err != nil {
			// Python logs + alerts on a missing file, then still
			// sends the text if there is one. Parking the whole
			// message meant the user got nothing at all.
			if doc.Text != "" {
				return sendTextDoc(ctx, s, reg, doc, thread, now, dir, name)
			}
			return &PermanentError{Err: fmt.Errorf("outbox file missing: %s", doc.File)}
		}
		if info, err := os.Stat(doc.File); err == nil && info.Size() > 20*1024*1024 {
			return &PermanentError{Err: fmt.Errorf("file too large for Telegram (>20 MB): %s", doc.File)}
		}
		return sendFileDoc(ctx, s, doc, thread)
	}
	if doc.Text == "" {
		return nil // nothing sendable (a marker file)
	}
	return sendTextDoc(ctx, s, reg, doc, thread, now, dir, name)
}

// editTextDoc edits the tapped message in place (Python's edit()
// on panel taps), with the same parse-mode rules as sendTextDoc.
// A text too long for one message, or a tapped message that was
// deleted, falls back to a fresh send; tapping the same panel
// twice ("message is not modified") is success, not a failure.
func editTextDoc(ctx context.Context, s Sender, reg *actionsRegistry, doc OutboxDoc, thread int64, now int64, dir, name string) error {
	markup := buildMarkup(reg, doc, now)
	text, parseMode := doc.Text, doc.ParseMode
	switch {
	case parseMode == "html":
	case parseMode == "markdown" || strings.Contains(text, "**") || strings.Contains(text, "`"):
		text, parseMode = shared.MdLiteToHTML(text), "HTML"
	default:
		text, parseMode = shared.RLM+text, ""
	}
	chunks := chunkText(text, 4000)
	if len(chunks) > 1 {
		return sendTextDoc(ctx, s, reg, doc, thread, now, dir, name)
	}
	// Always send reply_markup: an empty keyboard clears the
	// tapped message's stale buttons (Python's edit() replaces
	// the markup; omitting it would leave dead buttons live).
	if markup == nil {
		markup = map[string]any{"inline_keyboard": []any{}}
	}
	err := s.EditMessageText(ctx, doc.ChatID, doc.EditMessageID, chunks[0], parseMode, markup)
	if err == nil {
		return nil
	}
	var apiErr *tg.APIError
	if errors.As(err, &apiErr) && apiErr.StatusCode == 400 {
		if strings.Contains(apiErr.Description, "message is not modified") {
			return nil
		}
		if strings.Contains(apiErr.Description, "message to edit not found") {
			return sendTextDoc(ctx, s, reg, doc, thread, now, dir, name)
		}
		if parseMode != "" {
			// HTML 400: retry as plain text, like send_text.
			if err2 := s.EditMessageText(ctx, doc.ChatID, doc.EditMessageID, stripTags(chunks[0]), "", markup); err2 == nil {
				return nil
			}
		}
	}
	return err
}

// sendFileDoc sends a file doc with Python's caption rules
// (HTML caption: markdown-lite converted, else RLM + escaped).
func sendFileDoc(ctx context.Context, s Sender, doc OutboxDoc, thread int64) error {
	caption := doc.Text
	if caption != "" && doc.ParseMode != "html" {
		if strings.Contains(caption, "**") || strings.Contains(caption, "`") {
			caption = shared.MdLiteToHTML(caption)
		} else {
			caption = shared.RLM + shared.Esc(caption)
		}
	}
	// Telegram caps captions at 1024 characters: an over-long
	// one fails every attempt with a 400 and the file is parked
	// undelivered after 6 tries.
	return s.SendDocument(ctx, doc.ChatID, doc.File, truncateCaption(caption), thread)
}

// truncateCaption caps a caption at Telegram's 1024-character
// limit. A cut that would split an HTML entity or tag is pulled
// back before the '&' or '<' so the caption stays parseable.
func truncateCaption(s string) string {
	r := []rune(s)
	if len(r) <= 1024 {
		return s
	}
	r = r[:1024]
	cut := string(r)
	if i := strings.LastIndex(cut, "&"); i >= 0 && !strings.Contains(cut[i:], ";") {
		return cut[:i]
	}
	if i := strings.LastIndex(cut, "<"); i >= 0 && !strings.Contains(cut[i:], ">") {
		return cut[:i]
	}
	return cut
}

// sendTextDoc sends the doc's text with its markup, applying
// Python's parse-mode rules.
func sendTextDoc(ctx context.Context, s Sender, reg *actionsRegistry, doc OutboxDoc, thread int64, now int64, dir, name string) error {
	markup := buildMarkup(reg, doc, now)
	switch {
	case doc.ParseMode == "html":
		return sendChunks(ctx, s, doc.ChatID, doc.Text, "HTML", markup, thread, doc.ReplyTo, dir, name)
	case doc.ParseMode == "markdown" || strings.Contains(doc.Text, "**") || strings.Contains(doc.Text, "`"):
		return sendChunks(ctx, s, doc.ChatID, shared.MdLiteToHTML(doc.Text), "HTML", markup, thread, doc.ReplyTo, dir, name)
	default:
		return sendChunks(ctx, s, doc.ChatID, shared.RLM+doc.Text, "", markup, thread, doc.ReplyTo, dir, name)
	}
}

// sendChunkOne sends one chunk, threading the first chunk onto
// replyTo when set. When the message being replied to is gone
// (user deleted it), Telegram 400s with "message to be replied
// not found" — the reply still goes out as a plain send instead
// of failing the whole doc into park-after-60s: a deleted
// question must not eat its answer.
func sendChunkOne(ctx context.Context, s Sender, chatID int64, chunk, parseMode string, markup map[string]any, thread, replyTo int64) error {
	if replyTo == 0 {
		_, err := s.SendMessage(ctx, chatID, chunk, parseMode, markup, thread)
		return err
	}
	_, err := s.SendMessageReply(ctx, chatID, chunk, parseMode, markup, thread, replyTo)
	if err == nil {
		return nil
	}
	var apiErr *tg.APIError
	if errors.As(err, &apiErr) && apiErr.StatusCode == 400 &&
		(strings.Contains(apiErr.Description, "message to be replied not found") ||
			strings.Contains(apiErr.Description, "reply message not found")) {
		_, err2 := s.SendMessage(ctx, chatID, chunk, parseMode, markup, thread)
		return err2
	}
	return err
}

// sendChunks sends text chunked at 4000 runes (markup only on
// the first chunk). On a 400 with HTML, the remaining chunks go
// out as plain text, like Python's send_text fallback.
//
// Resume (v0.6.33): a transient failure on chunk k used to make
// the flusher retry the whole doc from chunk 0, so chunks
// 0..k-1 were delivered twice. Each delivered chunk is now
// recorded in the doc's chunk-progress sidecar (dir/name), and
// a retry resumes after the last delivered chunk instead of
// from the top. dir/name empty means "no resume" (direct sends
// and tests). A crash between a send and its progress write can
// still duplicate one chunk — that window is one file write,
// not a whole retry.
func sendChunks(ctx context.Context, s Sender, chatID int64, text, parseMode string, markup map[string]any, thread, replyTo int64, dir, name string) error {
	chunks := chunkText(text, 4000)
	start := 0
	if dir != "" && name != "" {
		start = loadChunkProgress(dir, name, text)
		if start < 0 || start > len(chunks) {
			start = 0
		}
	}
	for i := start; i < len(chunks); i++ {
		mk := markup
		if i > 0 {
			mk = nil
		}
		rt := replyTo
		if i > 0 {
			rt = 0 // only the first chunk threads onto the question
		}
		if err := sendChunkOne(ctx, s, chatID, chunks[i], parseMode, mk, thread, rt); err != nil {
			var apiErr *tg.APIError
			if parseMode != "" && errors.As(err, &apiErr) && apiErr.StatusCode == 400 {
				for j := i; j < len(chunks); j++ {
					mk2 := markup
					if j > 0 {
						mk2 = nil
					}
					rt2 := replyTo
					if j > 0 {
						rt2 = 0
					}
					if err := sendChunkOne(ctx, s, chatID, stripTags(chunks[j]), "", mk2, thread, rt2); err != nil {
						return err
					}
					saveChunkProgress(dir, name, text, j+1)
				}
				clearChunkProgress(dir, name)
				return nil
			}
			return err
		}
		saveChunkProgress(dir, name, text, i+1)
	}
	clearChunkProgress(dir, name)
	return nil
}

// stripTags removes <...> tags (plain-text fallback after a 400).
func stripTags(s string) string {
	var b strings.Builder
	inTag := false
	for _, r := range s {
		switch {
		case r == '<':
			inTag = true
		case r == '>':
			inTag = false
		case !inTag:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// PermanentError means retrying can never succeed (missing or
// oversize file): park at once, don't burn the budget.
type PermanentError struct{ Err error }

func (e *PermanentError) Error() string { return "permanent send failure: " + e.Err.Error() }
func (e *PermanentError) Unwrap() error { return e.Err }

// Package runner is the live Go runner: the process that replaces
// the Python bot at cutover. It wires the tested modules into one
// long-running loop —
//
//   - poll.Poller (25s getUpdates long-poll, offset committed before
//     handling, 409 backoff) with a gate + MessageHandler that drops
//     inbox records;
//   - inbox scan: claim → bot.Dispatch → engine reply to outbox, or
//     restore the record for a Muse worker when deferred;
//   - callback_query handling inline (engine panels) or deferred to
//     inbox as "[دکمه] <action>";
//   - outbox flush through outbox.Flusher (dedupe, cancel
//     suppression, 429 backoff, park-after-~60s) with a live Sender;
//   - background jobs on a 1s tick: due reminders, queue watchdog,
//     progress rendering into the ⏳ placeholder, heartbeat,
//     hourly auto-backup + transcript rotation.
//
// The runner never starts against the live token while the Python
// bot is alive: two long-polls on one token race on the getUpdates
// offset (the Poller backs off 20s on 409 instead of spinning).
// It is exercised end-to-end against a fake Telegram server in
// runner_test.go; the systemd unit ships disabled.
package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"musebridge/panels"
	"musebridge/tg"
)

// Sender is the one Telegram surface the runner needs. The live
// implementation is tgSender over *tg.Client; tests substitute a
// recording fake. Every method takes a context so shutdown can
// cancel a hung call.
type Sender interface {
	SendMessage(ctx context.Context, chatID int64, text, parseMode string, kb map[string]any, threadID int64) (int64, error)
	// SendMessageReply is SendMessage threaded onto an earlier
	// message (reply_to_message_id): the answer shows attached
	// to the question it answers, so the user can tell which
	// of several messages a reply belongs to.
	SendMessageReply(ctx context.Context, chatID int64, text, parseMode string, kb map[string]any, threadID, replyTo int64) (int64, error)
	SendDocument(ctx context.Context, chatID int64, path, caption string, threadID int64) error
	SendPoll(ctx context.Context, chatID int64, question string, options []string, multi bool, threadID int64) error
	AnswerCallback(ctx context.Context, id, text string) error
	EditMessageText(ctx context.Context, chatID, messageID int64, text, parseMode string, kb map[string]any) error
	EditMessageReplyMarkup(ctx context.Context, chatID, messageID int64, kb map[string]any) error
	DeleteMessage(ctx context.Context, chatID, messageID int64) error
	SendChatAction(ctx context.Context, chatID int64, action string) error
	// SetMessageReaction puts an emoji reaction on a message
	// (Python's react(): instant 👀 acknowledgement on the
	// user's message). Best-effort decoration: callers ignore
	// the error, like Python swallowing it.
	SetMessageReaction(ctx context.Context, chatID, messageID int64, emoji string) error
}

// RateLimitedError marks a Telegram 429: the caller must wait
// RetryAfter seconds and retry WITHOUT burning the attempt
// budget (a parked reply is a lost reply).
type RateLimitedError struct {
	RetryAfter int // seconds Telegram asked to wait (+2 already applied by the translator)
}

func (e *RateLimitedError) Error() string {
	return fmt.Sprintf("telegram rate-limited, retry after %ds", e.RetryAfter)
}

// AmbiguousError marks a send whose outcome is unknown: the request
// may have reached Telegram but the reply was lost (proxy dropped
// it, connection reset while reading). Like the Python bridge's
// AmbiguousSendError, the caller must treat it as delivered and
// never resend — a duplicate reply is worse than a lost one.
type AmbiguousError struct{ Err error }

func (e *AmbiguousError) Error() string {
	return "ambiguous send (probably delivered): " + e.Err.Error()
}
func (e *AmbiguousError) Unwrap() error { return e.Err }

// apiErrorFromBody decodes a non-200 Bot API error body (same
// fields tg.decodeAPIError reads, re-implemented here because that
// helper is package-private).
func apiErrorFromBody(status int, raw []byte) *tg.APIError {
	apiErr := &tg.APIError{StatusCode: status}
	var parsed map[string]any
	if json.Unmarshal(raw, &parsed) == nil {
		if d, _ := parsed["description"].(string); d != "" {
			apiErr.Description = d
		}
		if p, ok := parsed["parameters"].(map[string]any); ok {
			if ra, ok := p["retry_after"].(float64); ok {
				apiErr.RetryAfter = int(ra)
			}
		}
	}
	if apiErr.Description == "" {
		apiErr.Description = http.StatusText(status)
	}
	return apiErr
}

// IsAmbiguous reports whether err is an AmbiguousError.
func IsAmbiguous(err error) bool {
	var ae *AmbiguousError
	return errors.As(err, &ae)
}

// isAmbiguousTransport classifies a *tg.Client.Call failure: a
// failure after the request was written (timeout / reset / EOF
// while reading the reply) is ambiguous; a failure to even reach
// the server (DNS, connect refused) is not — nothing was sent.
func isAmbiguousTransport(err error) bool {
	var ue *url.Error
	if !errors.As(err, &ue) {
		return false
	}
	if ue.Timeout() {
		return true
	}
	var ne net.Error
	if errors.As(ue.Err, &ne) && ne.Timeout() {
		return true
	}
	msg := strings.ToLower(ue.Err.Error())
	return strings.Contains(msg, "connection reset") ||
		strings.Contains(msg, "eof") ||
		strings.Contains(msg, "broken pipe")
}

// redactToken removes the bot token from s: Go's http errors
// embed the full request URL, so a transport error logged
// anywhere would print the live token (seen in the journal on
// a shutdown "context canceled").
func redactToken(s, token string) string {
	if token == "" {
		return s
	}
	return strings.ReplaceAll(s, token, "***")
}

// sanitizeSendErr mirrors tg.Client.sanitizeErr for the
// multipart sendDocument path, which bypasses tg.Call: a
// *url.Error is rebuilt with the token scrubbed from its URL
// so ambiguous classification (errors.As) keeps working.
func sanitizeSendErr(err error, token string) error {
	if err == nil {
		return nil
	}
	var ue *url.Error
	if errors.As(err, &ue) {
		inner := ue.Err
		if inner != nil && token != "" && strings.Contains(inner.Error(), token) {
			inner = errors.New(redactToken(inner.Error(), token))
		}
		return &url.Error{Op: ue.Op, URL: redactToken(ue.URL, token), Err: inner}
	}
	if token != "" && strings.Contains(err.Error(), token) {
		return errors.New(redactToken(err.Error(), token))
	}
	return err
}

// tgSender is the live Sender over *tg.Client. dir is the bridge
// directory ("" in tests): SendPoll registers sent polls there.
type tgSender struct {
	client *tg.Client
	dir    string
}

// NewSender builds the live Sender over c.
func NewSender(c *tg.Client, dir string) Sender { return &tgSender{client: c, dir: dir} }

func (s *tgSender) call(ctx context.Context, method string, params map[string]any, timeout time.Duration) (map[string]any, error) {
	res, err := s.client.Call(ctx, method, params, timeout)
	if err != nil {
		var apiErr *tg.APIError
		if errors.As(err, &apiErr) && apiErr.StatusCode == 429 {
			delay := 60
			if apiErr.RetryAfter > 0 {
				delay = apiErr.RetryAfter + 2
			}
			return nil, &RateLimitedError{RetryAfter: delay}
		}
		if isAmbiguousTransport(err) {
			return nil, &AmbiguousError{Err: err}
		}
		return nil, err
	}
	if ok, _ := res["ok"].(bool); !ok {
		return nil, &tg.APIError{StatusCode: 200, Description: fmt.Sprintf("%v", res["description"])}
	}
	return res, nil
}

func messageIDOf(res map[string]any) int64 {
	m, _ := res["result"].(map[string]any)
	switch v := m["message_id"].(type) {
	case float64:
		return int64(v)
	case int64:
		return v
	case json.Number:
		// tg.Client decodes with UseNumber, so live replies
		// always arrive as json.Number — without this case
		// every SendMessage returned 0 and the ⏳ placeholder
		// was never tracked, edited or deleted.
		id, _ := v.Int64()
		return id
	}
	return 0
}

// SendMessage sends one chunk as-is (chunking is the caller's job:
// sendText below). It returns the sent message_id.
func (s *tgSender) SendMessage(ctx context.Context, chatID int64, text, parseMode string, kb map[string]any, threadID int64) (int64, error) {
	return s.sendMessage(ctx, chatID, text, parseMode, kb, threadID, 0)
}

// SendMessageReply is SendMessage threaded onto replyTo
// (reply_to_message_id). A replyTo of 0 is a plain send.
func (s *tgSender) SendMessageReply(ctx context.Context, chatID int64, text, parseMode string, kb map[string]any, threadID, replyTo int64) (int64, error) {
	return s.sendMessage(ctx, chatID, text, parseMode, kb, threadID, replyTo)
}

func (s *tgSender) sendMessage(ctx context.Context, chatID int64, text, parseMode string, kb map[string]any, threadID, replyTo int64) (int64, error) {
	params := map[string]any{"chat_id": chatID, "text": text}
	if parseMode != "" {
		params["parse_mode"] = parseMode
	}
	if kb != nil {
		params["reply_markup"] = kb
	}
	if threadID != 0 {
		params["message_thread_id"] = threadID
	}
	if replyTo != 0 {
		params["reply_to_message_id"] = replyTo
	}
	res, err := s.call(ctx, "sendMessage", params, 30*time.Second)
	if err != nil {
		return 0, err
	}
	return messageIDOf(res), nil
}

// sendText sends text in ≤4000-char chunks, like the Python bot's
// send_text. It returns the first chunk's message_id.
func sendText(ctx context.Context, s Sender, chatID int64, text, parseMode string, kb map[string]any, threadID int64) (int64, error) {
	chunks := chunkText(text, 4000)
	var first int64
	for i, ch := range chunks {
		markup := kb
		if i > 0 {
			markup = nil // keyboard only on the first chunk
		}
		mid, err := s.SendMessage(ctx, chatID, ch, parseMode, markup, threadID)
		if err != nil {
			return first, err
		}
		if i == 0 {
			first = mid
		}
	}
	return first, nil
}

// SendDocument uploads a local file as a document with an optional
// caption (multipart/form-data; Telegram's 20 MB bot-upload cap is
// enforced up front so a huge file parks instead of stalling).
func (s *tgSender) SendDocument(ctx context.Context, chatID int64, path, caption string, threadID int64) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if info.Size() > 20*1024*1024 {
		return fmt.Errorf("file too large (>20 MB): %s", path)
	}
	// Build the multipart body in a pipe so the file streams
	// instead of loading into RAM (the box is tight on memory).
	pr, pw := io.Pipe()
	mw := multipart.NewWriter(pw)
	go func() {
		defer pw.Close()
		defer mw.Close()
		_ = mw.WriteField("chat_id", fmt.Sprintf("%d", chatID))
		if caption != "" {
			_ = mw.WriteField("caption", caption)
			_ = mw.WriteField("parse_mode", "HTML")
		}
		if threadID != 0 {
			_ = mw.WriteField("message_thread_id", fmt.Sprintf("%d", threadID))
		}
		part, err := mw.CreateFormFile("document", filepath.Base(path))
		if err != nil {
			return
		}
		_, _ = io.Copy(part, f)
	}()
	ctx, cancel := context.WithTimeout(ctx, 120*time.Second)
	defer cancel()
	base := s.client.BaseURL
	if base == "" {
		base = "https://api.telegram.org"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/bot"+s.client.Token+"/sendDocument", pr)
	if err != nil {
		// The pipe writer blocks until someone reads: drain it
		// or the goroutine leaks forever on an early error.
		go func() { _, _ = io.Copy(io.Discard, pr) }()
		return sanitizeSendErr(err, s.client.Token)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	hc := s.client.HTTPClient
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(req)
	if err != nil {
		go func() { _, _ = io.Copy(io.Discard, pr) }()
		err = sanitizeSendErr(err, s.client.Token)
		if isAmbiguousTransport(err) {
			return &AmbiguousError{Err: err}
		}
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, tg.MaxResponseBody+1))
	if err != nil {
		return &AmbiguousError{Err: err}
	}
	if resp.StatusCode != http.StatusOK {
		apiErr := apiErrorFromBody(resp.StatusCode, raw)
		// 429 must translate like call() does, or a file send
		// burns its attempt budget instead of backing off.
		if resp.StatusCode == http.StatusTooManyRequests {
			delay := 60
			if apiErr.RetryAfter > 0 {
				delay = apiErr.RetryAfter + 2
			}
			return &RateLimitedError{RetryAfter: delay}
		}
		return apiErr
	}
	// HTTP 200 with {"ok":false} is a Telegram failure, not a
	// delivery (v0.6.32, audit #2): returning nil here moved the
	// file to sent/ and the reply was silently lost -- never
	// retried, parked or alerted. A 200 carrying a 429 pays the
	// same backoff as a real 429.
	var okDoc struct {
		OK        bool `json:"ok"`
		ErrorCode int  `json:"error_code"`
	}
	if err := json.Unmarshal(raw, &okDoc); err == nil && !okDoc.OK {
		apiErr := apiErrorFromBody(resp.StatusCode, raw)
		if okDoc.ErrorCode == http.StatusTooManyRequests {
			delay := 60
			if apiErr.RetryAfter > 0 {
				delay = apiErr.RetryAfter + 2
			}
			return &RateLimitedError{RetryAfter: delay}
		}
		return apiErr
	}
	return nil
}

// SendPoll posts a poll (question + options) and registers it in
// polls.json, so a later poll_answer vote can be reported in words
// (Python parity: bot.py registers poll_id → {question, options}
// after every sendPoll; without the registry every vote arrived
// as "گزینهٔ N (poll: ؟)"). Non-anonymous on purpose (v0.6.13):
// Telegram only delivers poll_answer updates for non-anonymous
// polls (is_anonymous defaults to true), so without this the
// v0.6.11 poll_answer handler could never fire.
func (s *tgSender) SendPoll(ctx context.Context, chatID int64, question string, options []string, multi bool, threadID int64) error {
	params := map[string]any{
		"chat_id": chatID, "question": question, "options": options,
		"is_anonymous": false,
	}
	if multi {
		params["allows_multiple_answers"] = true
	}
	if threadID != 0 {
		params["message_thread_id"] = threadID
	}
	res, err := s.call(ctx, "sendPoll", params, 30*time.Second)
	if err != nil {
		return err
	}
	if s.dir != "" {
		if result, ok := res["result"].(map[string]any); ok {
			if poll, ok := result["poll"].(map[string]any); ok {
				if id, _ := poll["id"].(string); id != "" {
					registerPoll(s.dir, id, question, options)
				}
			}
		}
	}
	return nil
}

// AnswerCallback answers a callback query (toast text optional).
func (s *tgSender) AnswerCallback(ctx context.Context, id, text string) error {
	params := map[string]any{"callback_query_id": id}
	if text != "" {
		params["text"] = text
	}
	_, err := s.call(ctx, "answerCallbackQuery", params, 20*time.Second)
	return err
}

// EditMessageText edits a sent message's text (+ keyboard).
func (s *tgSender) EditMessageText(ctx context.Context, chatID, messageID int64, text, parseMode string, kb map[string]any) error {
	params := map[string]any{
		"chat_id": chatID, "message_id": messageID, "text": text,
	}
	if parseMode != "" {
		params["parse_mode"] = parseMode
	}
	if kb != nil {
		params["reply_markup"] = kb
	}
	_, err := s.call(ctx, "editMessageText", params, 15*time.Second)
	return err
}

// EditMessageReplyMarkup replaces only the inline keyboard.
func (s *tgSender) EditMessageReplyMarkup(ctx context.Context, chatID, messageID int64, kb map[string]any) error {
	params := map[string]any{
		"chat_id": chatID, "message_id": messageID, "reply_markup": kb,
	}
	_, err := s.call(ctx, "editMessageReplyMarkup", params, 15*time.Second)
	return err
}

// DeleteMessage deletes a sent message (best-effort callers ignore
// the error: a message already gone is not a failure).
func (s *tgSender) DeleteMessage(ctx context.Context, chatID, messageID int64) error {
	params := map[string]any{"chat_id": chatID, "message_id": messageID}
	_, err := s.call(ctx, "deleteMessage", params, 15*time.Second)
	return err
}

// SendChatAction sends a chat action (typing…).
func (s *tgSender) SendChatAction(ctx context.Context, chatID int64, action string) error {
	params := map[string]any{"chat_id": chatID, "action": action}
	_, err := s.call(ctx, "sendChatAction", params, 10*time.Second)
	return err
}

// SetMessageReaction puts one emoji reaction on a message
// (Python's react(), emoji 👀). The Bot API answers
// {"ok":true,"result":true}; a 400 (e.g. the message is too
// old for reactions) is an error the caller swallows.
func (s *tgSender) SetMessageReaction(ctx context.Context, chatID, messageID int64, emoji string) error {
	params := map[string]any{
		"chat_id":    chatID,
		"message_id": messageID,
		"reaction":   []any{map[string]any{"type": "emoji", "emoji": emoji}},
	}
	_, err := s.call(ctx, "setMessageReaction", params, 3*time.Second)
	return err
}

// inlineKeyboard converts engine panel buttons to a Telegram
// reply_markup map.
func inlineKeyboard(kb [][]panels.Button) map[string]any {
	rows := make([]any, 0, len(kb))
	for _, row := range kb {
		r := make([]any, 0, len(row))
		for _, b := range row {
			r = append(r, map[string]any{"text": b.Text, "callback_data": b.CallbackData})
		}
		rows = append(rows, r)
	}
	return map[string]any{"inline_keyboard": rows}
}

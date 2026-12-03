// Package tg is the Bot API transport for Muse Bridge: the only
// place that talks HTTP to api.telegram.org.
//
// Design: transport is deliberately separate from every decision
// the bridge makes. This package knows nothing about inbox files,
// wake routing, dedup or retries — it sends one JSON request and
// returns one decoded reply (or a typed error), and it streams one
// file download to disk. All policy (backoffs, budgets, caps)
// lives in the packages that call it (poll, outbox).
//
// Safety: the token is used only to build the request URL. It
// never appears in an error, a log line, or a returned value.
package tg

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Limits for the transport.
const (
	// MaxResponseBody caps a Bot API reply body; a reply larger
	// than this is a protocol violation, not a message.
	MaxResponseBody = 10 * 1024 * 1024
	// MaxDownloadSize is Telegram's bot-download limit.
	MaxDownloadSize = 20 * 1024 * 1024
	// DownloadChunk is the streaming buffer size.
	DownloadChunk = 256 * 1024
)

// APIError is a non-200 Bot API reply. Description comes from
// Telegram; RetryAfter is set when Telegram sends retry_after
// (HTTP 429). The token is never part of it.
type APIError struct {
	StatusCode  int
	Description string
	RetryAfter  int // seconds, when Telegram sends retry_after (429)
}

func (e *APIError) Error() string {
	return fmt.Sprintf("telegram API HTTP %d: %s", e.StatusCode, e.Description)
}

// Client is a minimal Bot API client (POST JSON, like the Python
// bridge's api()). BaseURL defaults to https://api.telegram.org;
// tests point it at an httptest server.
type Client struct {
	BaseURL    string
	Token      string
	HTTPClient *http.Client
}

func (c *Client) httpClient() *http.Client {
	if c.HTTPClient != nil {
		return c.HTTPClient
	}
	return http.DefaultClient
}

func (c *Client) baseURL() string {
	if c.BaseURL != "" {
		return c.BaseURL
	}
	return "https://api.telegram.org"
}

// redactToken replaces the client token in s with "***".
// A token must never reach a log line: Go's http errors embed
// the full request URL, so every transport error is scrubbed
// at this layer before any caller can log it (a shutdown
// "context canceled" once printed the live token to the journal).
func (c *Client) redactToken(s string) string {
	if c == nil || c.Token == "" {
		return s
	}
	return strings.ReplaceAll(s, c.Token, "***")
}

// sanitizeErr returns err with the token removed from its text.
// A *url.Error is rebuilt (same Op/Err) so callers can still
// classify timeouts/ambiguity with errors.As; any other error
// carrying the token is re-created from the scrubbed text.
func (c *Client) sanitizeErr(err error) error {
	if err == nil {
		return nil
	}
	var ue *url.Error
	if errors.As(err, &ue) {
		inner := ue.Err
		if inner != nil && c.Token != "" && strings.Contains(inner.Error(), c.Token) {
			inner = errors.New(c.redactToken(inner.Error()))
		}
		return &url.Error{Op: ue.Op, URL: c.redactToken(ue.URL), Err: inner}
	}
	if c.Token != "" && strings.Contains(err.Error(), c.Token) {
		return errors.New(c.redactToken(err.Error()))
	}
	return err
}

// downloadBufs reuses the 256 KiB streaming buffers instead of
// allocating one per download.
var downloadBufs = sync.Pool{
	New: func() any {
		b := make([]byte, DownloadChunk)
		return &b
	},
}

// Call POSTs method with a JSON body and returns the decoded
// reply, numbers preserved (json.Number) so chat_id/date survive
// as integers. A non-200 status becomes *APIError. The response
// body is capped: an unbounded ReadAll on a hostile or broken
// peer used to be able to grow RAM without limit.
func (c *Client) Call(ctx context.Context, method string, params map[string]any, timeout time.Duration) (map[string]any, error) {
	body, err := json.Marshal(params)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL()+"/bot"+c.Token+"/"+method, bytes.NewReader(body))
	if err != nil {
		return nil, c.sanitizeErr(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return nil, c.sanitizeErr(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, MaxResponseBody+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > MaxResponseBody {
		return nil, fmt.Errorf("telegram API %s: response exceeds %d bytes", method, MaxResponseBody)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, decodeAPIError(resp.StatusCode, raw)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var parsed map[string]any
	if err := dec.Decode(&parsed); err != nil {
		return nil, fmt.Errorf("telegram API %s: invalid JSON reply: %w", method, err)
	}
	return parsed, nil
}

func decodeAPIError(status int, raw []byte) *APIError {
	apiErr := &APIError{StatusCode: status}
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

// GetMe is the startup check (timeout 10s, v0.6.22: was 30s —
// one hung attempt used to eat 30s of startup per retry inside
// the old unbounded waitForGetMe, adding up to minutes before
// the flush loop could start).
func (c *Client) GetMe(ctx context.Context) (map[string]any, error) {
	return c.Call(ctx, "getMe", nil, 10*time.Second)
}

// Update is one decoded getUpdates entry. Raw keeps the full
// entry (numbers preserved) for the caller's classifier.
type Update struct {
	UpdateID int64
	Raw      map[string]any
}

// Kind classifies an update in the bridge's dispatch order:
// callback_query, poll_answer, my_chat_member, inline_query,
// chosen_inline_result, else message / edited_message.
func (u Update) Kind() string {
	for _, k := range []string{"callback_query", "poll_answer", "my_chat_member", "inline_query", "chosen_inline_result"} {
		if _, ok := u.Raw[k]; ok {
			return k
		}
	}
	if _, ok := u.Raw["message"]; ok {
		return "message"
	}
	if _, ok := u.Raw["edited_message"]; ok {
		return "edited_message"
	}
	return "unknown"
}

// GetUpdates calls getUpdates with the bridge's exact parameters
// (timeout 25s, limit 50, the fixed allowed_updates list).
// A Telegram "ok": false reply is returned as (nil, false, nil).
func (c *Client) GetUpdates(ctx context.Context, offset int64) ([]Update, bool, error) {
	params := map[string]any{
		"offset":          offset,
		"timeout":         PollTimeoutSecs,
		"limit":           PollLimit,
		"allowed_updates": AllowedUpdates,
	}
	res, err := c.Call(ctx, "getUpdates", params, PollHTTPTimeout)
	if err != nil {
		return nil, false, err
	}
	if ok, _ := res["ok"].(bool); !ok {
		return nil, false, nil
	}
	rawList, _ := res["result"].([]any)
	updates := make([]Update, 0, len(rawList))
	for _, item := range rawList {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		var id int64
		switch v := m["update_id"].(type) {
		case json.Number:
			id, _ = v.Int64()
		case float64:
			id = int64(v)
		}
		// A malformed entry (missing/unparseable update_id)
		// stays 0: keeping it would regress the saved offset
		// to 1 and redeliver all history as duplicate turns.
		if id <= 0 {
			continue
		}
		updates = append(updates, Update{UpdateID: id, Raw: m})
	}
	return updates, true, nil
}

// GetFile returns the result's file_path for a file_id.
func (c *Client) GetFile(ctx context.Context, fileID string) (string, error) {
	res, err := c.Call(ctx, "getFile", map[string]any{"file_id": fileID}, 30*time.Second)
	if err != nil {
		return "", err
	}
	result, _ := res["result"].(map[string]any)
	path, _ := result["file_path"].(string)
	if path == "" {
		return "", errors.New("getFile: empty file_path")
	}
	return path, nil
}

// DownloadFile streams a Telegram file to dest in chunks (never
// whole in RAM), refusing anything over the 20 MB bot-download
// limit. The download goes to a temp file first and is renamed
// into place only when complete, so a half-written file is never
// visible as a finished download; on any error the partial file
// is removed.
func (c *Client) DownloadFile(ctx context.Context, filePath, dest string) error {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL()+"/file/bot"+c.Token+"/"+filePath, nil)
	if err != nil {
		return c.sanitizeErr(err)
	}
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return c.sanitizeErr(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return &APIError{StatusCode: resp.StatusCode, Description: http.StatusText(resp.StatusCode)}
	}
	tmp := dest + ".tmp"
	// The files/ dir may not exist on a fresh checkout/VM:
	// Python created it at startup, Go never did, so every media
	// download failed until the dir reappeared.
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	bufPtr := downloadBufs.Get().(*[]byte)
	buf := *bufPtr
	defer downloadBufs.Put(bufPtr)
	total := 0
	failed := func(err error) error {
		f.Close()
		_ = os.Remove(tmp)
		return err
	}
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			total += n
			if total > MaxDownloadSize {
				return failed(errors.New("file too large (>20 MB)"))
			}
			if _, werr := f.Write(buf[:n]); werr != nil {
				return failed(werr)
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return failed(rerr)
		}
	}
	if err := f.Close(); err != nil {
		return failed(err)
	}
	return os.Rename(tmp, dest)
}

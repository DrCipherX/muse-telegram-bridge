package poll

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"musebridge/shared"
)

// InboxRecord is the JSON record drop_inbox writes.
type InboxRecord struct {
	UpdateID int64  `json:"update_id"`
	ChatID   int64  `json:"chat_id"`
	Text     string `json:"text"`
	Date     int64  `json:"date"`
	From     any    `json:"from"`
	Session  string `json:"session"`
	RelayTo  any    `json:"relay_to,omitempty"`
	// MessageID is the Telegram message_id of the user's
	// message (typed, media, album first part) or, for
	// callback_query records, the tapped message's id: the
	// engine edits that message in place instead of sending a
	// new one (Python's edit()), and the runner threads fresh
	// replies onto it (reply_to_message_id) so an answer is
	// visibly attached to the question it answers. Zero only
	// when the update carried no message_id.
	MessageID int64 `json:"message_id,omitempty"`
}

// CurrentSession reads sessions.json "current", default "main".
func CurrentSession(base string) string {
	b, err := os.ReadFile(filepath.Join(base, "sessions.json"))
	if err != nil {
		return "main"
	}
	var d struct {
		Current string `json:"current"`
	}
	if err := json.Unmarshal(b, &d); err != nil || d.Current == "" {
		return "main"
	}
	return d.Current
}

var sessionThreadRe = regexp.MustCompile(`^g-?\d+t(\d+)$`)

// SessionThread maps a forum-topic session "g<chat>t<thread>" to
// its thread id, else none. The session string is the only place
// the topic survives.
func SessionThread(session string) (int64, bool) {
	m := sessionThreadRe.FindStringSubmatch(session)
	if m == nil {
		return 0, false
	}
	n, err := strconv.ParseInt(m[1], 10, 64)
	if err != nil {
		return 0, false
	}
	return n, true
}

// relayRule is the state.json fragment the relay_to rule reads:
// the owner's chat id plus the sidechat relay target. Typed, so a
// mistyped state.json fails the rule instead of silently
// matching nothing (or everything).
type relayRule struct {
	OwnerChatID int64 `json:"owner_chat_id"`
	Relay       *struct {
		Mode   string `json:"mode"`
		Target any    `json:"target"`
	} `json:"relay"`
}

// relayTarget applies the relay_to rule best-effort from
// state.json: owner chat + sidechat relay + text not starting
// with "[" or "/". A missing or corrupt state.json just means no
// relay — that is the only silent fallback left here, and it is
// deliberate: relay is a routing hint, never load-bearing.
func relayTarget(base string, chatID int64, text string) (any, bool) {
	b, err := os.ReadFile(filepath.Join(base, "state.json"))
	if err != nil {
		return nil, false
	}
	var rule relayRule
	if err := json.Unmarshal(b, &rule); err != nil {
		return nil, false
	}
	if rule.Relay == nil {
		return nil, false
	}
	if rule.OwnerChatID == chatID && rule.Relay.Mode == "sidechat" && rule.Relay.Target != nil &&
		!strings.HasPrefix(text, "[") && !strings.HasPrefix(text, "/") {
		return rule.Relay.Target, true
	}
	return nil, false
}

// DropInbox writes msg-<upd_id>.json atomically (tmp + rename).
// A redelivered update (file already exists) is skipped — the
// message is already queued. Returns false when skipped. session
// "" means CurrentSession(base). fromName may be nil (JSON null).
func DropInbox(base string, updID, chatID int64, text string, fromName any, session string, now int64) (bool, error) {
	return dropInbox(base, updID, chatID, text, fromName, session, now, 0)
}

// DropInboxMsg is DropInbox plus the tapped message's id, for
// callback_query records the engine answers by editing that
// message in place (Python's edit()).
func DropInboxMsg(base string, updID, chatID int64, text string, fromName any, session string, now, messageID int64) (bool, error) {
	return dropInbox(base, updID, chatID, text, fromName, session, now, messageID)
}

func dropInbox(base string, updID, chatID int64, text string, fromName any, session string, now, messageID int64) (bool, error) {
	inboxDir := filepath.Join(base, "inbox")
	if err := os.MkdirAll(inboxDir, 0o755); err != nil {
		return false, err
	}
	path := filepath.Join(inboxDir, fmt.Sprintf("msg-%d.json", updID))
	if _, err := os.Stat(path); err == nil {
		return false, nil // inbox dup skipped
	}
	// A redelivered update for a uid a worker already claimed
	// must not re-create the plain file (v0.6.32 claim race,
	// msg 570038901): the gateway would route the plain file and
	// wake a second worker, whose mv would OVERWRITE the first
	// worker's claimed file instead of failing, so two workers
	// ran the same turn. The message is already in flight; the
	// claim (or its recovery) owns its delivery.
	if _, err := os.Stat(filepath.Join(inboxDir, fmt.Sprintf("claimed-msg-%d.json", updID))); err == nil {
		return false, nil // claimed dup skipped
	}
	if session == "" {
		session = CurrentSession(base)
	}
	rec := InboxRecord{
		UpdateID:  updID,
		ChatID:    chatID,
		Text:      text,
		Date:      now,
		From:      fromName,
		Session:   session,
		MessageID: messageID,
	}
	if target, ok := relayTarget(base, chatID, text); ok {
		rec.RelayTo = target
	}
	data, err := json.Marshal(rec)
	if err != nil {
		return false, err
	}
	if err := shared.WriteFileAtomic(path, data, 0o644); err != nil {
		return false, err
	}
	// Forum-topic session remembers its thread so the reply can
	// go back to the same topic (flush_outbox reads this mapping).
	if thread, ok := SessionThread(session); ok {
		threadsPath := filepath.Join(base, "group_threads.json")
		tm := map[string]int64{}
		if b, err := os.ReadFile(threadsPath); err == nil {
			_ = json.Unmarshal(b, &tm)
		}
		tm[fmt.Sprintf("%d", updID)] = thread
		if data, err := json.Marshal(tm); err == nil {
			_ = shared.WriteFileAtomic(threadsPath, data, 0o644)
		}
	}
	return true, nil
}

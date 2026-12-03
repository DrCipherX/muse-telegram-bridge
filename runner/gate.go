// Package runner, gate.go: the receive-side gates the poll layer
// deliberately does NOT do — owner pairing and the per-group
// trigger/audience gate (Python bot.py handle_message / _group_gate).
//
// A message that fails a gate never reaches the inbox, so Muse is
// never woken for it: a stranger's DM, a group message with no
// mention when the trigger is mention-only, or anyone outside the
// group's audience.
package runner

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"musebridge/shared"
)

// groupSettings is one groups.json entry. Absent keys mean the
// Python defaults: enabled, trigger mention_or_reply, audience owner.
type groupSettings struct {
	Enabled  *bool  `json:"enabled,omitempty"`
	Trigger  string `json:"trigger,omitempty"`
	Audience string `json:"audience,omitempty"`
	Title    string `json:"title,omitempty"`
	Seen     int64  `json:"seen,omitempty"`
	// Welcomed tracks the one-time join greeting (Python's
	// "welcomed"): a re-add after a leave greets again.
	Welcomed bool `json:"welcomed,omitempty"`
}

type groupsFile struct {
	Groups map[string]groupSettings `json:"groups"`
}

func loadGroups(dir string) groupsFile {
	var gf groupsFile
	shared.LoadJSON(filepath.Join(dir, "groups.json"), &gf)
	if gf.Groups == nil {
		gf.Groups = map[string]groupSettings{}
	}
	return gf
}

func saveGroups(dir string, gf groupsFile) {
	_ = shared.SaveJSON(filepath.Join(dir, "groups.json"), gf)
}

func (g groupSettings) enabled() bool {
	if g.Enabled == nil {
		return true
	}
	return *g.Enabled
}

func (g groupSettings) trigger() string {
	if g.Trigger == "" {
		return "mention_or_reply"
	}
	return g.Trigger
}

func (g groupSettings) audience() string {
	if g.Audience == "" {
		return "owner"
	}
	return g.Audience
}

// groupTrigger classifies how a message addresses the bot:
// "mention", "reply", "command", or "" for a plain message.
func groupTrigger(msg map[string]any, botID int64, botUsername string) string {
	text, _ := msg["text"].(string)
	if strings.HasPrefix(strings.TrimSpace(text), "/") {
		return "command"
	}
	if reply, ok := msg["reply_to_message"].(map[string]any); ok {
		if from, ok := reply["from"].(map[string]any); ok {
			if id, ok := toInt64Any(from["id"]); ok && id == botID {
				return "reply"
			}
		}
	}
	// Mention: an entity of type mention/text_mention naming the
	// bot, or a literal @username in the text.
	if botUsername != "" && strings.Contains(text, "@"+botUsername) {
		return "mention"
	}
	if ents, ok := msg["entities"].([]any); ok {
		for _, e := range ents {
			em, _ := e.(map[string]any)
			if em == nil {
				continue
			}
			t, _ := em["type"].(string)
			if t == "mention" {
				off, _ := toInt64Any(em["offset"])
				ln, _ := toInt64Any(em["length"])
				// Entity offsets are UTF-16 code units, not runes:
				// a mention after an emoji sits past the rune
				// index and would be missed (or read wrong).
				if i, j, ok := utf16Range(text, off, ln); ok {
					runes := []rune(text)
					if strings.TrimPrefix(string(runes[i:j]), "@") == botUsername {
						return "mention"
					}
				}
			}
			if t == "text_mention" {
				if user, ok := em["user"].(map[string]any); ok {
					if id, ok := toInt64Any(user["id"]); ok && id == botID {
						return "mention"
					}
				}
			}
		}
	}
	return ""
}

func toInt64Any(v any) (int64, bool) {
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
	}
	return 0, false
}

// groupAdminIDs returns the admin user ids of a group (cached 10
// minutes; a failure means "unknown", never "everyone is admin").
// It uses the runner's Admins hook (default: getChatAdministrators
// over the live client).
func (r *Runner) groupAdminIDs(ctx context.Context, chatID int64) map[int64]bool {
	r.adminMu.Lock()
	defer r.adminMu.Unlock()
	now := time.Now()
	if ent, ok := r.adminCache[chatID]; ok && now.Sub(ent.at) < 10*time.Minute {
		return ent.ids
	}
	ids := map[int64]bool{}
	if r.cfg.Admins != nil {
		if list, err := r.cfg.Admins(ctx, chatID); err == nil {
			for _, id := range list {
				ids[id] = true
			}
		}
	}
	if r.adminCache == nil {
		r.adminCache = map[int64]adminCacheEntry{}
	}
	r.adminCache[chatID] = adminCacheEntry{ids: ids, at: now}
	return ids
}

type adminCacheEntry struct {
	ids map[int64]bool
	at  time.Time
}

// groupGate decides whether a group message may reach Muse. It
// registers the group (title + seen) on any message, like Python's
// _group_gate, and returns false for anything outside the trigger
// or audience.
func (r *Runner) groupGate(ctx context.Context, msg map[string]any, chatID, senderID, owner int64) bool {
	chat, _ := msg["chat"].(map[string]any)
	title, _ := chat["title"].(string)
	gf := loadGroups(r.dir)
	key := strconv.FormatInt(chatID, 10)
	g := gf.Groups[key]
	changed := false
	// Python refreshes `seen` on EVERY group message
	// (_register_group); only refreshing it on title change left
	// /groups sorted by stale activity.
	if g.Title != title {
		g.Title = title
		changed = true
	}
	if g.Seen != r.now() {
		g.Seen = r.now()
		changed = true
	}
	if changed {
		gf.Groups[key] = g
		saveGroups(r.dir, gf)
	}
	if !g.enabled() {
		return false
	}
	bid, buser := r.identity()
	trig := groupTrigger(msg, bid, buser)
	setting := g.trigger()
	var trigOK bool
	switch trig {
	case "mention":
		trigOK = setting == "mention" || setting == "mention_or_reply" || setting == "all"
	case "reply":
		trigOK = setting == "reply" || setting == "mention_or_reply" || setting == "all"
	case "command":
		// The owner's own commands always work in a group.
		trigOK = setting == "command" || setting == "all" || senderID == owner
	default:
		trigOK = setting == "all"
	}
	if !trigOK {
		return false
	}
	if senderID == owner {
		return true
	}
	switch g.audience() {
	case "all":
		return true
	case "admins":
		return r.groupAdminIDs(ctx, chatID)[senderID]
	case "mentioners":
		return trig == "mention" || trig == "reply"
	default: // "owner" and anything unknown
		return false
	}
}

// rotatePairingCode replaces pairing_code.txt with a fresh random
// code after a successful bind, so a leaked old code can never
// bind a second owner.
func rotatePairingCode(dir string) {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return
	}
	_ = shared.WriteFileAtomic(filepath.Join(dir, "pairing_code.txt"), []byte(hex.EncodeToString(b[:])), 0o600)
}

// handleUnbound serves a private chat while no owner is bound:
// "/start <code>" binds this chat as owner, "/start" (or anything
// else) gets the pairing prompt. Returns true when it handled the
// message (the caller must not drop an inbox record for it).
func (r *Runner) handleUnbound(ctx context.Context, chatID int64, text string) (bool, error) {
	text = strings.TrimSpace(text)
	code := ""
	if raw, err := os.ReadFile(filepath.Join(r.dir, "pairing_code.txt")); err == nil {
		code = strings.TrimSpace(string(raw))
	}
	if code != "" && text == "/start "+code {
		if err := mutateState(r.dir, func(m map[string]json.RawMessage) error {
			return stateSet(m, "owner_chat_id", chatID)
		}); err != nil {
			return true, err
		}
		rotatePairingCode(r.dir)
		r.logf("owner bound: %d", chatID)
		_, err := sendText(ctx, r.sender, chatID, "وصل شدی ✅", "", nil, 0)
		return true, err
	}
	if strings.HasPrefix(text, "/start") {
		r.logf("unbound /start attempt from chat: %d", chatID)
		_, err := sendText(ctx, r.sender, chatID,
			"این ربات خصوصیه. کد اتصال رو از Muse بگیر و بفرست: <code>/start &lt;کد&gt;</code>",
			"html", nil, 0)
		return true, err
	}
	return true, nil
}

// messageGate is the receive-side gate for one message update:
// pairing (unbound), owner-only DMs, and the group gate. It
// returns false when the message must be dropped silently.
func (r *Runner) messageGate(ctx context.Context, msg map[string]any) bool {
	chat, _ := msg["chat"].(map[string]any)
	chatType, _ := chat["type"].(string)
	chatID, _ := toInt64Any(chat["id"])
	from, _ := msg["from"].(map[string]any)
	senderID, _ := toInt64Any(from["id"])
	text, _ := msg["text"].(string)
	owner := ownerChatID(r.dir)

	if owner == 0 {
		if chatType != "private" {
			return false // pairing only ever happens in the private chat
		}
		_, _ = r.handleUnbound(ctx, chatID, text)
		return false
	}
	if chatType == "group" || chatType == "supergroup" {
		return r.groupGate(ctx, msg, chatID, senderID, owner)
	}
	// Private chat: the chat id equals the user's id, so check the
	// sender too — a forged/foreign sender must never pass.
	return chatID == owner && senderID == owner
}

// groupSessionFor builds the bridge session for a group message:
// "g<chat>" plus "t<thread>" for a forum topic, like Python.
func groupSessionFor(chatID, threadID int64) string {
	sess := "g" + strconv.FormatInt(chatID, 10)
	if threadID != 0 {
		sess += "t" + strconv.FormatInt(threadID, 10)
	}
	return sess
}

// utf16Range converts a Telegram entity range (offset/length in
// UTF-16 code units) to rune indices into text. Characters above
// the BMP count as two units; anything out of range is rejected.
func utf16Range(text string, off, ln int64) (int, int, bool) {
	if off < 0 || ln <= 0 {
		return 0, 0, false
	}
	start, end := -1, -1
	unit := int64(0)
	ri := 0
	for _, r := range text {
		if unit == off {
			start = ri
		}
		w := int64(1)
		if r > 0xFFFF {
			w = 2
		}
		unit += w
		if unit == off+ln {
			// End of the entity: the rune after this one.
			end = ri + 1
			break
		}
		ri++
	}
	if start < 0 || end < 0 {
		return 0, 0, false
	}
	return start, end, true
}

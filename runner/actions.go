package runner

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"

	"musebridge/shared"
)

// actionsRegistry mirrors the Python bridge's actions.json: outbox
// "buttons" (worker action buttons) become inline-keyboard buttons
// with callback_data "act:<key>", and the key → action mapping is
// kept here for the callback handler to resolve later. Entries
// older than 7 days are pruned on every store, like _store_actions.
type actionsRegistry struct {
	mu   sync.Mutex
	path string
	// now is the logical clock for expiry checks (defaults to wall
	// time; the Runner wires its own clock so mint/resolve agree).
	now func() int64
}

type actionEntry struct {
	Action  string `json:"action"`
	Created int64  `json:"created"`
}

func newActionsRegistry(dir string) *actionsRegistry {
	return &actionsRegistry{path: filepath.Join(dir, "actions.json"), now: nowUnix}
}

func (r *actionsRegistry) load() map[string]actionEntry {
	reg := map[string]actionEntry{}
	raw, err := os.ReadFile(r.path)
	if err != nil || len(raw) == 0 {
		return reg
	}
	_ = json.Unmarshal(raw, &reg)
	return reg
}

func (r *actionsRegistry) save(reg map[string]actionEntry) {
	_ = shared.SaveJSON(r.path, reg)
}

// mint stores one action and returns its 12-hex-char key.
func (r *actionsRegistry) mint(action string, now int64) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	reg := r.load()
	cutoff := now - 7*86400
	for k, v := range reg {
		if v.Created < cutoff {
			delete(reg, k)
		}
	}
	var b [6]byte
	_, _ = rand.Read(b[:])
	key := hex.EncodeToString(b[:])
	reg[key] = actionEntry{Action: action, Created: now}
	r.save(reg)
	return key
}

// resolve returns the action for a key ("" when unknown/expired).
// Expiry is judged on the registry's clock, the same clock the
// caller minted with — never wall time behind the caller's back.
func (r *actionsRegistry) resolve(key string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	reg := r.load()
	e, ok := reg[key]
	if !ok {
		return ""
	}
	now := nowUnix
	if r.now != nil {
		now = r.now
	}
	if now()-e.Created > 7*86400 {
		return ""
	}
	return e.Action
}

// storeActions converts outbox "buttons" rows into an inline
// keyboard, minting one act: key per button — the Go equivalent of
// the Python bridge's _store_actions.
func (r *actionsRegistry) storeActions(buttons [][]actionButton, now int64) map[string]any {
	rows := make([]any, 0, len(buttons))
	for _, row := range buttons {
		rw := make([]any, 0, len(row))
		for _, b := range row {
			text := b.Text
			if text == "" {
				text = "•"
			}
			key := r.mint(b.Action, now)
			rw = append(rw, map[string]any{
				"text": text, "callback_data": "act:" + key,
			})
		}
		if len(rw) > 0 {
			rows = append(rows, rw)
		}
	}
	if len(rows) == 0 {
		return nil
	}
	return map[string]any{"inline_keyboard": rows}
}

// actionButton is one outbox-style worker action button.
type actionButton struct {
	Text   string `json:"text"`
	Action string `json:"action"`
}

// panelFooterRow is the standard footer the Python bridge appends
// to worker-rendered panels (panel_footer "app" → back to app:menu,
// "sys" → back to cat:sys, plus 🏠 منوی اصلی).
func panelFooterRow(footer string) []any {
	back := "app:menu"
	if footer == "sys" {
		back = "cat:sys"
	}
	return []any{
		map[string]any{"text": "⬅️ برگشت", "callback_data": back},
		map[string]any{"text": "🏠 منوی اصلی", "callback_data": "menu"},
	}
}

// cacheablePanels is the set of panel kinds the flush mirrors into
// state.json panel_cache (CACHEABLE_PANELS in the Python bridge).
var cacheablePanels = map[string]bool{
	"goals": true, "feed": true, "spaces": true, "ideas": true,
	"topics": true, "permissions": true,
}

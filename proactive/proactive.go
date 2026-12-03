// Proactive suggestion cycle (v0.6.27): Muse speaks first.
//
// The runner is only the clock: at each configured slot (Tehran
// time) it drops one "[چرخه پیشنهاد فعالانه]" inbox record, which
// wakes a Muse worker turn through the normal gateway path. The
// worker reads the live stores, composes one short Persian
// suggestion — or quietly skips when there is nothing fresh —
// and records the outcome back into proactive.json. The runner
// never writes suggestion text itself, so a suggestion is always
// Muse's own words, never a template.
//
// One wake per slot per day at most (LastSlot guard); a slot
// missed by more than the grace window is simply skipped —
// suggestions are best-effort, and a restart must not replay a
// whole day of them at once. Muted (the user said stop) or
// disabled means no wake at all.
package proactive

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"musebridge/shared"
)

// FileName is the cycle's config/state file in the bridge dir.
const FileName = "proactive.json"

// DefaultSlots are the four daily slots (Tehran) the cycle was
// created with: morning, midday, afternoon, evening — all before
// the 23:00 quiet hours.
var DefaultSlots = []string{"09:00", "13:00", "17:00", "21:00"}

// SlotGraceMinutes is how long after a slot the runner may still
// fire it: a restart inside the slot minute (or a tick that lands
// just after it) must not lose the slot, but a slot hours old
// must not fire late either.
const SlotGraceMinutes = 10

// TriggerText is the inbox record text the runner drops at a due
// slot. Workers match on it (see context-brief.md).
const TriggerText = "[چرخه پیشنهاد فعالانه]"

// Config is the on-disk shape of proactive.json. Fields the
// parallel worker's trial run wrote (created_by_msg, last_run,
// sent/skipped totals, recent/muted topics, last_skip_reason)
// are kept as-is; LastSlot is new in v0.6.27 and guards the
// once-per-slot-per-day rule.
type Config struct {
	Enabled        bool     `json:"enabled"`
	Muted          bool     `json:"muted"`
	Slots          []string `json:"slots"`
	Timezone       string   `json:"timezone"`
	Created        string   `json:"created"`
	CreatedByMsg   int64    `json:"created_by_msg"`
	LastRun        int64    `json:"last_run"`
	LastSentAt     *int64   `json:"last_sent_at"`
	SentTotal      int      `json:"sent_total"`
	SkippedTotal   int      `json:"skipped_total"`
	LastTopic      string   `json:"last_topic"`
	RecentTopics   []string `json:"recent_topics"`
	MutedTopics    []string `json:"muted_topics"`
	LastSkipReason string   `json:"last_skip_reason"`
	LastSlot       string   `json:"last_slot"`
}

// Defaults returns the cycle as created: on, unmuted, four slots.
func Defaults() *Config {
	return &Config{
		Enabled:  true,
		Muted:    false,
		Slots:    append([]string(nil), DefaultSlots...),
		Timezone: "Asia/Tehran",
	}
}

// Load reads proactive.json; a missing or corrupt file returns
// Defaults with ok=false, so the caller can tell a fresh cycle
// from a configured one without treating absence as an error.
func Load(dir string) (*Config, bool) {
	cfg := Defaults()
	ok := shared.LoadJSON(filepath.Join(dir, FileName), cfg)
	if cfg.Slots == nil {
		cfg.Slots = append([]string(nil), DefaultSlots...)
	}
	return cfg, ok
}

// Save writes the config atomically.
func Save(dir string, cfg *Config) error {
	return shared.SaveJSON(filepath.Join(dir, FileName), cfg)
}

// slotMinutes parses "HH:MM" to minutes after midnight, or -1.
func slotMinutes(slot string) int {
	var h, m int
	if _, err := fmt.Sscanf(slot, "%d:%d", &h, &m); err != nil {
		return -1
	}
	if h < 0 || h > 23 || m < 0 || m > 59 {
		return -1
	}
	return h*60 + m
}

// sortedSlots returns the configured slots in time order,
// dropping malformed entries.
func sortedSlots(cfg *Config) []string {
	slots := append([]string(nil), cfg.Slots...)
	sort.Slice(slots, func(i, j int) bool { return slotMinutes(slots[i]) < slotMinutes(slots[j]) })
	out := slots[:0]
	for _, s := range slots {
		if slotMinutes(s) >= 0 {
			out = append(out, s)
		}
	}
	return out
}

// DueSlot returns the slot due at now ("HH:MM"), or "" when none
// is due: the slot's minute must be within the grace window
// behind Tehran now, and the slot must not have fired already
// today (LastSlot is "YYYY-MM-DD HH:MM" Tehran).
func DueSlot(cfg *Config, now int64) string {
	if cfg == nil || !cfg.Enabled || cfg.Muted {
		return ""
	}
	date := shared.TehranStr(now, "%Y-%m-%d")
	nowMin := slotMinutes(shared.TehranStr(now, "%H:%M"))
	for _, slot := range sortedSlots(cfg) {
		sm := slotMinutes(slot)
		if sm < 0 {
			continue
		}
		if nowMin-sm < 0 || nowMin-sm >= SlotGraceMinutes {
			continue
		}
		if cfg.LastSlot == date+" "+slot {
			continue
		}
		return slot
	}
	return ""
}

// MarkFired records that slot fired at now (called when the
// runner drops the wake record, not when the suggestion lands:
// a worker that skips still consumed the slot).
func MarkFired(cfg *Config, slot string, now int64) {
	cfg.LastRun = now
	cfg.LastSlot = shared.TehranStr(now, "%Y-%m-%d") + " " + slot
}

// NextSlot returns the next slot after now as ("HH:MM", "امروز")
// or ("HH:MM", "فردا") — the first slot tomorrow when today's
// are all past. Empty when the cycle has no valid slots.
func NextSlot(cfg *Config, now int64) (string, string) {
	slots := sortedSlots(cfg)
	if len(slots) == 0 {
		return "", ""
	}
	nowMin := slotMinutes(shared.TehranStr(now, "%H:%M"))
	for _, slot := range slots {
		if slotMinutes(slot) > nowMin {
			return slot, "امروز"
		}
	}
	return slots[0], "فردا"
}

// MutedTopic reports whether the user muted a topic: a worker
// must never suggest it again.
func (cfg *Config) MutedTopic(topic string) bool {
	topic = strings.TrimSpace(topic)
	if topic == "" {
		return false
	}
	for _, m := range cfg.MutedTopics {
		if strings.EqualFold(strings.TrimSpace(m), topic) {
			return true
		}
	}
	return false
}

// RecordSent books a delivered suggestion (worker-side): the
// topic joins the recent list (newest first, capped at 10) and
// the counters move. A repeated topic does not duplicate.
func (cfg *Config) RecordSent(topic string, now int64) {
	cfg.SentTotal++
	cfg.LastSentAt = &now
	topic = strings.TrimSpace(topic)
	if topic != "" {
		cfg.LastTopic = topic
		recent := []string{topic}
		for _, t := range cfg.RecentTopics {
			if !strings.EqualFold(t, topic) {
				recent = append(recent, t)
			}
		}
		if len(recent) > 10 {
			recent = recent[:10]
		}
		cfg.RecentTopics = recent
	}
}

// RecordSkipped books a quiet slot (worker-side): no message was
// sent, and the reason says why, so the next slot's worker can
// see what was already considered.
func (cfg *Config) RecordSkipped(reason string) {
	cfg.SkippedTotal++
	cfg.LastSkipReason = reason
}

// StatusText renders the /proactive panel: state, slots, next
// slot, and the sent/skipped counters — the same numbers the
// worker maintains in proactive.json.
func StatusText(cfg *Config, now int64) string {
	var b strings.Builder
	b.WriteString(shared.RLM + "💡 <b>چرخهٔ پیشنهاد فعالانه</b>\n\n")
	switch {
	case !cfg.Enabled:
		b.WriteString("وضعیت: ⚪ <b>خاموش</b> — رانر هیچ اسلاتی را بیدار نمی‌کند.\n")
	case cfg.Muted:
		b.WriteString("وضعیت: 🔇 <b>بی‌صدا</b> — پیشنهادها خاموش‌اند؛ با «پیشنهادها رو روشن کن» برمی‌گردند.\n")
	default:
		b.WriteString("وضعیت: 🟢 <b>فعال</b> — در هر اسلات خودم حرف می‌زنم.\n")
	}
	slots := sortedSlots(cfg)
	if len(slots) == 0 {
		b.WriteString("اسلات‌ها: —\n")
	} else {
		b.WriteString("اسلات‌ها (تهران): <b>" + strings.Join(slots, "</b> · <b>") + "</b>\n")
	}
	if next, when := NextSlot(cfg, now); next != "" {
		b.WriteString(fmt.Sprintf("اسلات بعدی: <b>%s %s</b>\n", when, next))
	}
	b.WriteString(fmt.Sprintf("فرستاده‌شده: <b>%d</b> · ردشده (چیزی تازه نبود): <b>%d</b>\n", cfg.SentTotal, cfg.SkippedTotal))
	if cfg.LastTopic != "" {
		b.WriteString("آخرین موضوع: " + shared.Esc(cfg.LastTopic) + "\n")
	}
	if cfg.LastSkipReason != "" && cfg.LastTopic == "" {
		b.WriteString("آخرین رد: " + shared.Esc(cfg.LastSkipReason) + "\n")
	}
	b.WriteString("\n<i>خاموش‌کردن: «پیشنهادها رو خاموش کن» — روشن‌کردن: «پیشنهادها رو روشن کن»</i>")
	return b.String()
}

// Reminders panel rendering: the ⏰ یادآوری‌ها list, pure and
// file-free — the caller supplies the reminders.
package reminders

import (
	"fmt"
	"sort"
	"strings"

	"musebridge/panels"
	"musebridge/shared"
)

// Panel renders the ⏰ یادآوری‌ها list, sorted by fire time,
// exactly as the user sees it.
func Panel(items []Reminder) panels.Panel {
	sorted := make([]Reminder, len(items))
	copy(sorted, items)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].At < sorted[j].At })
	if len(sorted) == 0 {
		return panels.Panel{
			Text: shared.RLM + "<b>⏰ یادآوری‌ها</b>\nیادآوری‌ای نیست. مثال: " +
				shared.Code("/remind 30m تماس با علی") + " یا " + shared.Code("/remind 08:30 بیدار شدن"),
			Keyboard: panels.Foot(panels.BackMainKB, "cat:work:daily"),
		}
	}
	lines := []string{fmt.Sprintf("%s<b>⏰ یادآوری‌ها (%d)</b>", shared.RLM, len(sorted))}
	kb := [][]panels.Button{}
	if len(sorted) > 20 {
		lines = append(lines, fmt.Sprintf("<i>(۲۰ تای اول نشون داده می‌شه؛ %d تای دیگه هم هست)</i>", len(sorted)-20))
	}
	for _, r := range sorted[:min(len(sorted), 20)] {
		when := shared.TehranStr(r.At, "%m/%d %H:%M")
		jd := shared.JalaliStr(r.At, "%Y/%m/%d")
		rep := ""
		if label := RepeatLabel(r.Every); label != "" {
			rep = " 🔁 " + label
		}
		lines = append(lines, fmt.Sprintf("<b>#%d</b>%s — %s\n   🕐 %s (تهران) — %s (شمسی)",
			r.ID, rep, shared.Esc(r.Text),
			shared.Code(when), shared.Code(jd)))
		kb = append(kb, []panels.Button{{Text: fmt.Sprintf("🗑 لغو #%d", r.ID), CallbackData: fmt.Sprintf("rem:del:%d", r.ID)}})
	}
	kb = append(kb, []panels.Button{{Text: "🏠 منوی اصلی", CallbackData: "menu"}})
	return panels.Panel{
		Text:     strings.Join(lines, "\n"),
		Keyboard: panels.Foot(panels.Keyboard{InlineKeyboard: kb}, "cat:work:daily"),
	}
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

package runner

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"musebridge/habits"
	"musebridge/projects"
	"musebridge/reminders"
	"musebridge/shared"
	"musebridge/tasks"
	"musebridge/tg"
)

// answerInlineQuery mirrors Python's handle_inline_query
// (bot.py): owner only; substring search over the same sources
// /search uses — transcript + archive, tasks, projects, notes,
// reminders, habits, reads — plus chat sessions,
// up to 10 article results. Anyone else gets an empty answer
// (cached briefly, like Python's cache=1).
//
// Inline mode must be enabled for @your-bot in BotFather
// (/setinline) for Telegram clients to offer it; without that
// the handler still answers, but no client ever asks.
func (r *Runner) answerInlineQuery(ctx context.Context, upd tg.Update) {
	q, _ := upd.Raw["inline_query"].(map[string]any)
	id, _ := q["id"].(string)
	if id == "" {
		return
	}
	results := []any{}
	cacheTime := 1
	if owner := ownerChatID(r.dir); owner != 0 {
		if from, _ := q["from"].(map[string]any); from != nil {
			if fid, ok := toInt64Any(from["id"]); ok && fid == owner {
				query, _ := q["query"].(string)
				results = r.inlineResults(strings.ToLower(strings.TrimSpace(query)))
				cacheTime = 5
			}
		}
	}
	_, _ = r.client.Call(ctx, "answerInlineQuery",
		map[string]any{"inline_query_id": id, "results": results,
			"cache_time": cacheTime, "is_personal": true},
		15*time.Second)
}

// inlineHint is the single article an empty query returns:
// inline search needs something typed first — listing every
// task/note/session would flood the 10-result cap with the
// oldest items and hide the newest ones.
func inlineHint() map[string]any {
	return map[string]any{
		"type": "article", "id": "hint",
		"title":       "🔎 جستجو در Muse Bridge",
		"description": "چیزی بنویس — تسک‌ها، یادداشت‌ها، یادآوری‌ها، سابقهٔ گفت‌وگو…",
		"input_message_content": map[string]any{
			"message_text": "🔎 <b>جستجو در Muse Bridge</b>\nدر کادر اینلاین چیزی بنویس؛ تسک‌ها، یادداشت‌ها، یادآوری‌ها، عادت‌ها، صف مطالعه و سابقهٔ گفت‌وگو را می‌گردم.",
			"parse_mode":   "HTML"},
	}
}

// inlineResults searches the unified-search sources for q
// (already lower-cased) and returns at most 10 article results,
// in /search order: live transcript, archive, tasks, projects,
// notes, reminders, habits, reads, then sessions.
// An empty query returns only the hint article.
func (r *Runner) inlineResults(q string) []any {
	if q == "" {
		return []any{inlineHint()}
	}
	results := []any{}
	art := func(aid, title, desc, text string) {
		results = append(results, map[string]any{
			"type": "article", "id": aid, "title": title,
			"description": desc,
			"input_message_content": map[string]any{
				"message_text": text, "parse_mode": "HTML"},
		})
	}
	match := func(s string) bool {
		return strings.Contains(strings.ToLower(s), q)
	}
	full := func() bool { return len(results) >= 10 }
	// Transcript lines, newest first — a typed query also
	// matches what was actually said, not just titles. Day
	// headers ("## ...") are skipped. The live transcript
	// first, then the rotated archives (oldest archive last,
	// like /search's 🗄 section).
	linesFrom := func(path, prefix string) {
		if full() {
			return
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return
		}
		lines := strings.Split(string(raw), "\n")
		for i := len(lines) - 1; i >= 0 && !full(); i-- {
			ln := strings.TrimSpace(lines[i])
			if ln == "" || strings.HasPrefix(ln, "## ") {
				continue
			}
			if !match(ln) {
				continue
			}
			mark := "💬"
			if prefix == "ar" {
				mark = "🗄"
			}
			art(fmt.Sprintf("%s%d", prefix, i+1),
				mark+" "+shared.Truncate(ln, 60),
				shared.Truncate(ln, 120),
				shared.Esc(shared.Truncate(ln, 2000)))
		}
	}
	linesFrom(filepath.Join(r.dir, "transcript.md"), "tr")
	if archives, err := filepath.Glob(filepath.Join(r.dir, "transcript-archive*.md")); err == nil {
		for _, a := range archives {
			linesFrom(a, "ar")
		}
	}
	if store, err := tasks.Open(filepath.Join(r.dir, "tasks.json")); err == nil {
		for _, t := range store.All() {
			if full() {
				break
			}
			if !match(t.Text) {
				continue
			}
			mark := "📋"
			if t.Status == tasks.StatusDone {
				mark = "✔️"
			}
			art(fmt.Sprintf("task%d", t.ID),
				fmt.Sprintf("%s تسک #%d", mark, t.ID),
				shared.Truncate(t.Text, 120),
				fmt.Sprintf("📋 <b>تسک #%d</b>\n%s", t.ID, shared.Esc(t.Text)))
		}
	}
	if store, err := projects.Open(filepath.Join(r.dir, "projects.json")); err == nil {
		if projs, err := store.Projects(true); err == nil {
			for _, p := range projs {
				if full() {
					break
				}
				if !match(p.Name) && !match(p.Desc) {
					continue
				}
				art(fmt.Sprintf("proj%d", p.ID),
					fmt.Sprintf("🗂 پروژه #%d", p.ID),
					shared.Truncate(p.Name, 120),
					fmt.Sprintf("🗂 <b>پروژه #%d: %s</b>", p.ID, shared.Esc(p.Name)))
			}
		}
	}
	var notes struct {
		Items []struct {
			ID   int    `json:"id"`
			Text string `json:"text"`
		} `json:"items"`
	}
	shared.LoadJSON(filepath.Join(r.dir, "notes.json"), &notes)
	for _, n := range notes.Items {
		if full() {
			break
		}
		if !match(n.Text) {
			continue
		}
		art(fmt.Sprintf("note%d", n.ID),
			fmt.Sprintf("📝 یادداشت #%d", n.ID),
			shared.Truncate(n.Text, 120),
			fmt.Sprintf("📝 <b>یادداشت #%d</b>\n%s", n.ID, shared.Esc(n.Text)))
	}
	if rems, err := (&reminders.Store{Path: filepath.Join(r.dir, "reminders.json")}).Load(); err == nil {
		for _, rem := range rems {
			if full() {
				break
			}
			if !match(rem.Text) {
				continue
			}
			art(fmt.Sprintf("rem%d", rem.ID),
				fmt.Sprintf("⏰ یادآوری #%d", rem.ID),
				shared.Truncate(rem.Text, 120),
				fmt.Sprintf("⏰ <b>یادآوری #%d</b>\n%s", rem.ID, shared.Esc(rem.Text)))
		}
	}
	if store, err := habits.Open(filepath.Join(r.dir, "habits.json")); err == nil {
		if items, err := store.Items(); err == nil {
			for _, h := range items {
				if full() {
					break
				}
				if !match(h.Name) {
					continue
				}
				art(fmt.Sprintf("hab%d", h.ID),
					fmt.Sprintf("🔁 عادت #%d", h.ID),
					shared.Truncate(h.Name, 120),
					fmt.Sprintf("🔁 <b>عادت #%d: %s</b>", h.ID, shared.Esc(h.Name)))
			}
		}
	}
	var reads struct {
		Items []struct {
			ID   int    `json:"id"`
			Text string `json:"text"`
		} `json:"items"`
	}
	shared.LoadJSON(filepath.Join(r.dir, "reads.json"), &reads)
	for _, rd := range reads.Items {
		if full() {
			break
		}
		if !match(rd.Text) {
			continue
		}
		art(fmt.Sprintf("read%d", rd.ID),
			fmt.Sprintf("📖 مطالعه #%d", rd.ID),
			shared.Truncate(rd.Text, 120),
			fmt.Sprintf("📖 <b>مطالعه #%d</b>\n%s", rd.ID, shared.Esc(rd.Text)))
	}
	var sessions struct {
		Sessions []struct {
			ID    string `json:"id"`
			Title string `json:"title"`
		} `json:"sessions"`
	}
	shared.LoadJSON(filepath.Join(r.dir, "sessions.json"), &sessions)
	for _, s := range sessions.Sessions {
		if full() {
			break
		}
		if !match(s.Title) {
			continue
		}
		art("ses"+s.ID, "💬 "+s.Title, "چت Muse",
			fmt.Sprintf("💬 <b>چت: %s</b>", shared.Esc(s.Title)))
	}
	if len(results) > 10 {
		results = results[:10]
	}
	return results
}

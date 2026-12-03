package bot

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"musebridge/panels"
	"musebridge/proactive"
	"musebridge/reminders"
	"musebridge/shared"
	"musebridge/tasks"
)

func openTestBot(t *testing.T) *Bot {
	t.Helper()
	dir := t.TempDir()
	now := int64(1796133000) // 2026-12-01 ~17:30 Tehran
	b, err := Open(dir, func() int64 { return now })
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	return b
}

// TestCatSysHasQueueButton (v0.6.6, split v0.6.24): the 📬 صف پیام‌ها
// panel is reachable from سیستم ← سلامت بریج — the queue used to
// be reachable only from /system, although the dead SysMenuKB
// copy already had the button.
func TestCatSysHasQueueButton(t *testing.T) {
	b := openTestBot(t)
	r := b.Dispatch(InboxRecord{UpdateID: 1, ChatID: 1, Text: "[دکمه] cat:sys:health"})
	if r.Deferred || !hasButton(r.Inline, "sys:queue") {
		t.Fatalf("cat:sys:health: no sys:queue button in %v (deferred=%v)", r.Inline, r.Deferred)
	}
}

// TestMergedHealthPanel (v0.6.26): the سلامت بریج submenu has one
// «🩺 سلامت بریج» button (sys:health) whose panel merges the
// dashboard, the system status and the doctor check; the three
// commands still render their own panels.
func TestMergedHealthPanel(t *testing.T) {
	b := openTestBot(t)
	r := b.Dispatch(InboxRecord{UpdateID: 1, ChatID: 1, Text: "[دکمه] sys:health"})
	if r.Deferred {
		t.Fatalf("sys:health deferred (should render locally)")
	}
	for _, want := range []string{"📊 داشبورد", "🖥 وضعیت سیستم", "🩺 عیب‌یابی"} {
		if !strings.Contains(r.Text, want) {
			t.Fatalf("sys:health panel lacks %q in %.200q", want, r.Text)
		}
	}
	if n := utf8.RuneCountInString(r.Text); n > 4000 {
		t.Fatalf("sys:health panel too long for one message: %d runes", n)
	}
	if !hasButton(r.Inline, "sys:health") {
		t.Fatalf("sys:health panel has no refresh button in %v", r.Inline)
	}
}

// TestNotesReadsFilter (v0.6.26): the «خواندنی» filter inside
// 📝 یادداشت‌ها lists the read-later items; /reads still works.
func TestNotesReadsFilter(t *testing.T) {
	b := openTestBot(t)
	plain := func(text string) Reply {
		return b.Dispatch(InboxRecord{UpdateID: 1, ChatID: 1, Text: text})
	}
	if r := plain("/read"); r.Deferred || b.state.Pending() != "newread" {
		t.Fatalf("/read bare: deferred=%v pending=%q", r.Deferred, b.state.Pending())
	}
	if r := plain("https://example.com/x"); r.Deferred || !strings.Contains(r.Text, "صف مطالعه اضافه شد (#1)") {
		t.Fatalf("newread answer: deferred=%v text=%q", r.Deferred, r.Text)
	}
	r := b.Dispatch(InboxRecord{UpdateID: 2, ChatID: 1, Text: "[دکمه] nt:reads"})
	if r.Deferred || !strings.Contains(r.Text, "خواندنی") || !strings.Contains(r.Text, "example.com") {
		t.Fatalf("nt:reads: deferred=%v text=%.120q", r.Deferred, r.Text)
	}
	if !hasButton(r.Inline, "nt:list") {
		t.Fatalf("nt:reads: no back-to-notes button in %v", r.Inline)
	}
	r = b.Dispatch(InboxRecord{UpdateID: 3, ChatID: 1, Text: "[دکمه] nt:list"})
	if r.Deferred || !hasButton(r.Inline, "nt:reads") {
		t.Fatalf("nt:list: no nt:reads button in %v (deferred=%v)", r.Inline, r.Deferred)
	}
}

// TestTasksPanelHasQueueSection (v0.6.26): the work queue is the
// top section of 📋 تسک‌ها now.
func TestTasksPanelHasQueueSection(t *testing.T) {
	b := openTestBot(t)
	if r := b.Dispatch(InboxRecord{UpdateID: 1, ChatID: 1, Text: "/newtask خرید شیر"}); r.Deferred {
		t.Fatalf("/newtask deferred")
	}
	if r := b.Dispatch(InboxRecord{UpdateID: 2, ChatID: 1, Text: "[دکمه] tk:queue:1"}); r.Deferred {
		t.Fatalf("tk:queue:1 deferred")
	}
	r := b.Dispatch(InboxRecord{UpdateID: 3, ChatID: 1, Text: "[دکمه] tk:list"})
	if r.Deferred || !strings.Contains(r.Text, "📋 صف کار:") || !strings.Contains(r.Text, "1. #1 — خرید شیر") {
		t.Fatalf("tk:list queue section: deferred=%v text=%.250q", r.Deferred, r.Text)
	}
}

// help — on the first page, so the guide and the buttons agree.
func TestHelpMentionsMessageQueue(t *testing.T) {
	for _, want := range []string{"صف پیام‌ها", "⏳", "بعدی ➡️", "⬅️ قبلی", "چسبیده می‌شه"} {
		if !strings.Contains(HelpPages[0], want) {
			t.Fatalf("HelpPages[0] lacks %q:\n%s", want, HelpPages[0])
		}
	}
}

// TestCmdQueue ("کدوم پیام؟", v0.6.5): the 📬 صف پیام‌ها panel
// lists the message in a worker turn and the ones still
// waiting, each with a snippet and its age, plus refresh/back
// buttons; /system carries the same counts.
func TestCmdQueue(t *testing.T) {
	b := openTestBot(t)
	inbox := filepath.Join(b.Dir, "inbox")
	if err := os.MkdirAll(inbox, 0o755); err != nil {
		t.Fatal(err)
	}
	now := int64(1796133000)
	write := func(name, text string, date int64) {
		if err := os.WriteFile(filepath.Join(inbox, name),
			[]byte(fmt.Sprintf(`{"update_id":1,"chat_id":1,"text":%q,"date":%d}`, text, date)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("claimed-msg-2.json", "خب ببین الان مثلاً متن راهنما خیلی بزرگه", now-120)
	write("msg-3.json", "یه پیام دیگه", now-30)
	write("msg-4.json", "و یکی دیگه", now-5)
	r := b.cmdQueue(1)
	if r.Deferred || !strings.Contains(r.Text, "در حال انجام (1)") ||
		!strings.Contains(r.Text, "در انتظار (2)") ||
		!strings.Contains(r.Text, "متن راهنما خیلی بزرگه") ||
		!strings.Contains(r.Text, "2 دقیقه پیش") ||
		!strings.Contains(r.Text, "5 ثانیه پیش") {
		t.Fatalf("queue panel: %q", r.Text)
	}
	if !hasButton(r.Inline, "sys:queue") || !hasButton(r.Inline, "sys:show") {
		t.Fatalf("queue panel buttons: %v", r.Inline)
	}
	// Empty queue: the panel says so instead of blank.
	if err := os.Remove(filepath.Join(inbox, "claimed-msg-2.json")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(inbox, "msg-3.json")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(inbox, "msg-4.json")); err != nil {
		t.Fatal(err)
	}
	if r := b.cmdQueue(1); !strings.Contains(r.Text, "صفی نیست") {
		t.Fatalf("empty queue panel: %q", r.Text)
	}
	// /system carries the queue counts and the panel button.
	write("msg-5.json", "منتظر", now-10)
	if r := b.cmdSystem(1); !strings.Contains(r.Text, "صف پیام‌ها: 0 در حال انجام · 1 در انتظار") ||
		!hasButton(r.Inline, "sys:queue") {
		t.Fatalf("system panel: %q %v", r.Text, r.Inline)
	}
}

// TestSearchCoversNotesAndReads (v0.6.13): /search is the unified
// search (Python HELP + search_all) — notes and the read-later
// queue must match, not just tasks/transcript. The digest
// renderer already took Notes/Reads; cmdSearch never passed them.
func TestSearchCoversNotesAndReads(t *testing.T) {
	b := openTestBot(t)
	mustWrite := func(name, content string) {
		if err := os.WriteFile(filepath.Join(b.Dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite("notes.json", `{"next_id":2,"items":[{"id":1,"text":"یادداشت خرید هفتگی","created":1796133000}]}`)
	mustWrite("reads.json", `{"next_id":2,"items":[{"id":1,"text":"مقاله خرید و فروش","created":1796133000}]}`)
	r := b.Dispatch(InboxRecord{UpdateID: 1, ChatID: 1, Text: "/search خرید"})
	if r.Deferred || !strings.Contains(r.Text, "📝 یادداشت #1") || !strings.Contains(r.Text, "📖 مطالعه #1") {
		t.Fatalf("/search خرید: %q", r.Text)
	}
}

// TestQueuePanelSkipsItself (v0.6.13): the 📬 صف پیام‌ها panel
// counted itself — the tap's own claimed record showed up as
// "🔄 در حال انجام". The record being dispatched is skipped now.
func TestQueuePanelSkipsItself(t *testing.T) {
	b := openTestBot(t)
	inbox := filepath.Join(b.Dir, "inbox")
	if err := os.MkdirAll(inbox, 0o755); err != nil {
		t.Fatal(err)
	}
	now := int64(1796133000)
	write := func(name, text string, date int64) {
		if err := os.WriteFile(filepath.Join(inbox, name),
			[]byte(fmt.Sprintf(`{"update_id":1,"chat_id":1,"text":%q,"date":%d}`, text, date)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("claimed-msg-9.json", "[دکمه] sys:queue", now)
	write("msg-3.json", "یه پیام دیگه", now-30)
	r := b.Dispatch(InboxRecord{UpdateID: 9, ChatID: 1, Text: "[دکمه] sys:queue", MessageID: 50})
	if r.Deferred || !strings.Contains(r.Text, "در انتظار (1)") ||
		strings.Contains(r.Text, "در حال انجام") ||
		strings.Contains(r.Text, "[دکمه]") {
		t.Fatalf("queue panel counts itself: %q", r.Text)
	}
	// /system counts agree: the tap itself is not "working"
	// (the runner deletes the consumed tap record; simulate it).
	if err := os.Remove(filepath.Join(inbox, "claimed-msg-9.json")); err != nil {
		t.Fatal(err)
	}
	if r := b.Dispatch(InboxRecord{UpdateID: 10, ChatID: 1, Text: "/system"}); !strings.Contains(r.Text, "صف پیام‌ها: 0 در حال انجام · 1 در انتظار") {
		t.Fatalf("system counts: %q", r.Text)
	}
}

// TestDoctorPanelFullCheck (v0.6.13): /doctor is the full
// one-shot health check (Python's doctor_text) — poll freshness,
// stuck inbox/outbox, last backup, API ping, problems list —
// not the old summary of service/RAM/heartbeat only.
func TestDoctorPanelFullCheck(t *testing.T) {
	b := openTestBot(t)
	now := int64(1796133000)
	mkfile := func(path string, age int64) {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		mt := time.Unix(now-age, 0)
		if err := os.Chtimes(path, mt, mt); err != nil {
			t.Fatal(err)
		}
	}
	mkfile(filepath.Join(b.Dir, "heartbeat.txt"), 5)
	mkfile(filepath.Join(b.Dir, "poll_ok.txt"), 30)
	mkfile(filepath.Join(b.Dir, "token.txt"), 5)
	mkfile(filepath.Join(b.Dir, "inbox", "msg-1.json"), 700)
	for i := 0; i < 12; i++ {
		mkfile(filepath.Join(b.Dir, "outbox", fmt.Sprintf("reply-%d.json", i)), 5)
	}
	p := b.doctorPanel(now)
	if !strings.Contains(p.Text, "آخرین دریافت از تلگرام: ✅") ||
		!strings.Contains(p.Text, "صندوق ورودی: 1 پیام تازه، 0 در حال بررسی") ||
		!strings.Contains(p.Text, "صندوق خروجی: 12 جواب در انتظار ارسال") ||
		!strings.Contains(p.Text, "پیام خوانده‌نشده مانده") ||
		!strings.Contains(p.Text, "جواب در صف ارسال مانده") ||
		!strings.Contains(p.Text, "آخرین بک‌آپ بریج:") ||
		!strings.Contains(p.Text, "پینگ API تلگرام: نامشخص") ||
		!strings.Contains(p.Text, "مشکل پیدا شد") {
		t.Fatalf("doctor panel: %q", p.Text)
	}
	// Healthy inbox/outbox: no stuck lines.
	if err := os.Remove(filepath.Join(b.Dir, "inbox", "msg-1.json")); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(b.Dir, "outbox")); err != nil {
		t.Fatal(err)
	}
	p = b.doctorPanel(now)
	if !strings.Contains(p.Text, "صندوق ورودی: 0 پیام تازه، 0 در حال بررسی") ||
		!strings.Contains(p.Text, "صندوق خروجی: 0 جواب در انتظار ارسال") ||
		strings.Contains(p.Text, "پیام خوانده‌نشده مانده") {
		t.Fatalf("healthy doctor panel: %q", p.Text)
	}
}

// TestSystemShowsUptimeAndBackup (v0.6.13): /system carries
// uptime, the service start time and the last backup (Python's
// system_text) — it used to show neither.
func TestSystemShowsUptimeAndBackup(t *testing.T) {
	b := openTestBot(t)
	r := b.Dispatch(InboxRecord{UpdateID: 1, ChatID: 1, Text: "/system"})
	if r.Deferred || !strings.Contains(r.Text, "آپتایم:") ||
		!strings.Contains(r.Text, "از کی روشنه:") ||
		!strings.Contains(r.Text, "آخرین بک‌آپ بریج:") {
		t.Fatalf("/system: %q", r.Text)
	}
}

// TestExportPrunesOldExports (v0.6.13): /export keeps only the
// 2 newest export files (Python v7.9.1 — one export is ~1.2 MB
// and every call wrote a new one).
func TestExportPrunesOldExports(t *testing.T) {
	b := openTestBot(t)
	filesDir := filepath.Join(b.Dir, "files")
	if err := os.MkdirAll(filesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for i, age := range []int64{86400 * 3, 86400 * 2, 86400} {
		p := filepath.Join(filesDir, fmt.Sprintf("export-2026112%d-0000.txt", i))
		if err := os.WriteFile(p, []byte("old"), 0o644); err != nil {
			t.Fatal(err)
		}
		mt := time.Unix(1796133000-age, 0)
		if err := os.Chtimes(p, mt, mt); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := b.buildExport(); err != nil {
		t.Fatalf("buildExport: %v", err)
	}
	ents, err := os.ReadDir(filesDir)
	if err != nil {
		t.Fatal(err)
	}
	var exps []string
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), "export-") {
			exps = append(exps, e.Name())
		}
	}
	if len(exps) != 2 {
		t.Fatalf("exports after build = %v, want 2 (newest + new)", exps)
	}
	if _, err := os.Stat(filepath.Join(filesDir, "export-20261120-0000.txt")); err == nil {
		t.Fatalf("oldest export was not pruned: %v", exps)
	}
}

func TestDispatchHelpAndMenu(t *testing.T) {
	b := openTestBot(t)
	// /help is paginated now: page 1 of HelpPages, one message,
	// with a "بعدی" button — never the whole HelpText at once.
	if r := b.Dispatch(InboxRecord{UpdateID: 1, ChatID: 1, Text: "/help"}); r.Deferred || !strings.Contains(r.Text, "راهنمای Muse") || !strings.Contains(r.Text, "صفحه 1 از") {
		t.Fatalf("/help: deferred=%v text=%.80q", r.Deferred, r.Text)
	}
	if r := b.Dispatch(InboxRecord{UpdateID: 1, ChatID: 1, Text: "/help"}); !hasButton(r.Inline, "help:pg:1") {
		t.Fatalf("/help: no help:pg:1 button in %v", r.Inline)
	}
	if r := b.Dispatch(InboxRecord{UpdateID: 2, ChatID: 1, Text: "/menu"}); r.Deferred || !strings.Contains(r.Text, "منوی کنترل") {
		t.Fatalf("/menu: deferred=%v text=%.60q", r.Deferred, r.Text)
	}
	if r := b.Dispatch(InboxRecord{UpdateID: 3, ChatID: 1, Text: "/start"}); r.Deferred || !strings.Contains(r.Text, "آنلاینم") {
		t.Fatalf("/start: deferred=%v text=%.60q", r.Deferred, r.Text)
	}
}

func hasButton(kb [][]panels.Button, data string) bool {
	for _, row := range kb {
		for _, b := range row {
			if b.CallbackData == data {
				return true
			}
		}
	}
	return false
}

// TestHelpPages checks the paginated /help: whole sections only,
// each page under the Telegram limit, and the pages join back to
// the full HelpText.
func TestHelpPages(t *testing.T) {
	if len(HelpPages) < 2 {
		t.Fatalf("len(HelpPages) = %d, want >= 2", len(HelpPages))
	}
	for i, p := range HelpPages {
		if strings.TrimSpace(p) == "" {
			t.Fatalf("HelpPages[%d] is empty", i)
		}
		if n := utf8.RuneCountInString(p); n > helpPageMaxRunes {
			t.Fatalf("HelpPages[%d] = %d runes, want <= %d", i, n, helpPageMaxRunes)
		}
	}
	if got := strings.Join(HelpPages, "\n\n"); got != HelpText {
		t.Fatalf("join(HelpPages) != HelpText (%d vs %d runes)", utf8.RuneCountInString(got), utf8.RuneCountInString(HelpText))
	}
}

// TestHelpPageTap checks the help:pg:N buttons: a tap edits the
// tapped message in place to the requested page, clamping
// out-of-range pages.
func TestHelpPageTap(t *testing.T) {
	b := openTestBot(t)
	r := b.Dispatch(InboxRecord{UpdateID: 1, ChatID: 1, Text: "[دکمه] help:pg:1", MessageID: 99})
	if r.Deferred || r.Edit != 99 || !strings.Contains(r.Text, "صفحه 2 از") {
		t.Fatalf("help:pg:1 tap: deferred=%v edit=%d text=%.80q", r.Deferred, r.Edit, r.Text)
	}
	if !hasButton(r.Inline, "help:pg:0") || !hasButton(r.Inline, "help:pg:2") {
		t.Fatalf("help:pg:1: nav buttons missing: %v", r.Inline)
	}
	last := len(HelpPages) - 1
	r = b.Dispatch(InboxRecord{UpdateID: 2, ChatID: 1, Text: "[دکمه] help:pg:99", MessageID: 100})
	if r.Deferred || !strings.Contains(r.Text, fmt.Sprintf("صفحه %d از %d", last+1, len(HelpPages))) {
		t.Fatalf("help:pg:99 tap: deferred=%v text=%.80q", r.Deferred, r.Text)
	}
	if hasButton(r.Inline, fmt.Sprintf("help:pg:%d", last+1)) {
		t.Fatalf("last help page still has a next button: %v", r.Inline)
	}
	// The "❓ راهنما" menu button also opens page 1.
	r = b.Dispatch(InboxRecord{UpdateID: 3, ChatID: 1, Text: "[دکمه] help", MessageID: 101})
	if r.Deferred || r.Edit != 101 || !strings.Contains(r.Text, "صفحه 1 از") {
		t.Fatalf("help tap: deferred=%v edit=%d text=%.80q", r.Deferred, r.Edit, r.Text)
	}
}

func TestDispatchFreeTextDefers(t *testing.T) {
	b := openTestBot(t)
	r := b.Dispatch(InboxRecord{UpdateID: 1, ChatID: 1, Text: "هوا امروز چطوره؟"})
	if !r.Deferred || r.DeferReason != "free-text" {
		t.Fatalf("free text: deferred=%v reason=%q", r.Deferred, r.DeferReason)
	}
}

func TestDispatchGroupSessionDefers(t *testing.T) {
	b := openTestBot(t)
	r := b.Dispatch(InboxRecord{UpdateID: 1, ChatID: -100, Text: "/help", Session: "g-100"})
	if !r.Deferred || r.DeferReason != "group-session" {
		t.Fatalf("group: deferred=%v reason=%q", r.Deferred, r.DeferReason)
	}
}

func TestDispatchNewTaskAndDetail(t *testing.T) {
	b := openTestBot(t)
	r := b.Dispatch(InboxRecord{UpdateID: 1, ChatID: 1, Text: "/newtask خرید شیر"})
	if r.Deferred || !strings.Contains(r.Text, "#1") {
		t.Fatalf("/newtask: deferred=%v text=%q", r.Deferred, r.Text)
	}
	if got := b.Tasks.Get(1); got == nil || got.Text != "خرید شیر" {
		t.Fatalf("task not stored: %+v", got)
	}
	r = b.Dispatch(InboxRecord{UpdateID: 2, ChatID: 1, Text: "/task #1"})
	if r.Deferred || !strings.Contains(r.Text, "خرید شیر") {
		t.Fatalf("/task: deferred=%v text=%.80q", r.Deferred, r.Text)
	}
	r = b.Dispatch(InboxRecord{UpdateID: 3, ChatID: 1, Text: "/tasks"})
	if r.Deferred || !strings.Contains(r.Text, "خرید شیر") {
		t.Fatalf("/tasks: deferred=%v text=%.80q", r.Deferred, r.Text)
	}
	r = b.Dispatch(InboxRecord{UpdateID: 4, ChatID: 1, Text: "/task #99"})
	if r.Deferred || !strings.Contains(r.Text, "پیدا نشد") {
		t.Fatalf("/task missing: deferred=%v text=%q", r.Deferred, r.Text)
	}
}

func TestDispatchPendingNewTask(t *testing.T) {
	b := openTestBot(t)
	r := b.Dispatch(InboxRecord{UpdateID: 1, ChatID: 1, Text: "/newtask"})
	if r.Deferred || b.state.Pending() != "newtask" {
		t.Fatalf("/newtask bare: deferred=%v pending=%q", r.Deferred, b.state.Pending())
	}
	r = b.Dispatch(InboxRecord{UpdateID: 2, ChatID: 1, Text: "خرید نان"})
	if r.Deferred || !strings.Contains(r.Text, "#1") {
		t.Fatalf("pending answer: deferred=%v text=%q", r.Deferred, r.Text)
	}
	if b.state.Pending() != "" {
		t.Fatalf("pending not cleared: %q", b.state.Pending())
	}
}

func TestDispatchButtons(t *testing.T) {
	b := openTestBot(t)
	if r := b.Dispatch(InboxRecord{UpdateID: 1, ChatID: 1, Text: "[دکمه] menu"}); r.Deferred || !strings.Contains(r.Text, "منوی کنترل") {
		t.Fatalf("[دکمه] menu: deferred=%v text=%.60q", r.Deferred, r.Text)
	}
	if r := b.Dispatch(InboxRecord{UpdateID: 2, ChatID: 1, Text: "[دکمه] lib_send:7"}); r.Deferred || !strings.Contains(r.Text, "این فایل دیگه نیست") {
		t.Fatalf("lib_send stale: deferred=%v text=%q", r.Deferred, r.Text)
	}
	if r := b.Dispatch(InboxRecord{UpdateID: 3, ChatID: 1, Text: "[دکمه] goal:3"}); !r.Deferred {
		t.Fatalf("worker action should defer: %+v", r)
	}
	if r := b.Dispatch(InboxRecord{UpdateID: 4, ChatID: 1, Text: "[دکمه] tk:list"}); r.Deferred {
		t.Fatalf("tk:list should answer: reason=%q", r.DeferReason)
	}
}

func TestDispatchOpenBotGone(t *testing.T) {
	b := openTestBot(t)
	r := b.Dispatch(InboxRecord{UpdateID: 1, ChatID: 1, Text: "[به ایجنت ساز بگو سلام]"})
	if r.Deferred || r.Text != OpenBotGoneReply {
		t.Fatalf("openbot: deferred=%v text=%.60q", r.Deferred, r.Text)
	}
	// (v0.6.23): the /openbot and /agents commands are gone — the
	// dead command was removed, so typing them is now an unknown
	// command. The "[به ایجنت … بگو]" relay note above still gets
	// the OpenBot-is-gone explanation.
	for _, cmd := range []string{"/openbot", "/agents"} {
		r = b.Dispatch(InboxRecord{UpdateID: 2, ChatID: 1, Text: cmd})
		if r.Deferred || !strings.Contains(r.Text, "نمی‌شناسم") {
			t.Fatalf("%s: deferred=%v text=%.60q", cmd, r.Deferred, r.Text)
		}
	}
}

// TestDispatchRemovedProjectMoneyCommands (v0.6.26): /pbudget,
// /pexpense and /pdeadline are gone from the code entirely —
// typing one is an unknown command now, like /openbot after
// v0.6.23 (the project due date, budget and expenses went with
// them; task due dates via /due are untouched).
func TestDispatchRemovedProjectMoneyCommands(t *testing.T) {
	b := openTestBot(t)
	for _, cmd := range []string{"/pbudget 1 5000000", "/pexpense 1 120000 رنگ", "/pdeadline 1 فردا"} {
		r := b.Dispatch(InboxRecord{UpdateID: 2, ChatID: 1, Text: cmd})
		if r.Deferred || !strings.Contains(r.Text, "نمی‌شناسم") {
			t.Fatalf("%s: deferred=%v text=%.60q", cmd, r.Deferred, r.Text)
		}
	}
}

func TestDispatchMediaAndPanelsDefer(t *testing.T) {
	b := openTestBot(t)
	for _, text := range []string{
		"[photo test فایل: /tmp/x.jpg]",
		"[بازی با Muse: کوئیز] شروع کن",
		"[صف کار — تسک #3] انجام بده",
		"[کرون: x] الان اجراش کن:\nbody",
		"[پنل: goals]",
	} {
		if r := b.Dispatch(InboxRecord{UpdateID: 1, ChatID: 1, Text: text}); !r.Deferred {
			t.Fatalf("%q should defer, got text %.60q", text, r.Text)
		}
	}
}

func TestDispatchRemind(t *testing.T) {
	b := openTestBot(t)
	r := b.Dispatch(InboxRecord{UpdateID: 1, ChatID: 1, Text: "/remind 30m تماس با علی"})
	if r.Deferred || !strings.Contains(r.Text, "یادآوری") {
		t.Fatalf("/remind 30m: deferred=%v text=%q", r.Deferred, r.Text)
	}
	items, _ := b.Reminders.Load()
	if len(items) != 1 || items[0].Text != "تماس با علی" {
		t.Fatalf("reminder not stored: %+v", items)
	}
	r = b.Dispatch(InboxRecord{UpdateID: 2, ChatID: 1, Text: "/remind"})
	if r.Deferred || !strings.Contains(r.Text, "یادآوری") {
		t.Fatalf("/remind bare: deferred=%v text=%q", r.Deferred, r.Text)
	}
	r = b.Dispatch(InboxRecord{UpdateID: 3, ChatID: 1, Text: "/reminders"})
	if r.Deferred || !strings.Contains(r.Text, "تماس با علی") {
		t.Fatalf("/reminders: deferred=%v text=%.80q", r.Deferred, r.Text)
	}
}

func TestDispatchHabitProject(t *testing.T) {
	b := openTestBot(t)
	if r := b.Dispatch(InboxRecord{UpdateID: 1, ChatID: 1, Text: "/habit ورزش"}); r.Deferred || !strings.Contains(r.Text, "ورزش") {
		t.Fatalf("/habit: deferred=%v text=%q", r.Deferred, r.Text)
	}
	if r := b.Dispatch(InboxRecord{UpdateID: 2, ChatID: 1, Text: "/habits"}); r.Deferred || !strings.Contains(r.Text, "ورزش") {
		t.Fatalf("/habits: deferred=%v text=%.80q", r.Deferred, r.Text)
	}
	if r := b.Dispatch(InboxRecord{UpdateID: 4, ChatID: 1, Text: "/projectnew خانه"}); r.Deferred || !strings.Contains(r.Text, "خانه") {
		t.Fatalf("/projectnew: deferred=%v text=%q", r.Deferred, r.Text)
	}
	if r := b.Dispatch(InboxRecord{UpdateID: 5, ChatID: 1, Text: "/projects"}); r.Deferred || !strings.Contains(r.Text, "خانه") {
		t.Fatalf("/projects: deferred=%v text=%.80q", r.Deferred, r.Text)
	}
	if r := b.Dispatch(InboxRecord{UpdateID: 6, ChatID: 1, Text: "/project 1"}); r.Deferred || !strings.Contains(r.Text, "خانه") {
		t.Fatalf("/project: deferred=%v text=%.80q", r.Deferred, r.Text)
	}
}

func TestDispatchTaskEdits(t *testing.T) {
	b := openTestBot(t)
	b.Dispatch(InboxRecord{UpdateID: 1, ChatID: 1, Text: "/newtask الف"})
	if r := b.Dispatch(InboxRecord{UpdateID: 2, ChatID: 1, Text: "/priority #1 بالا"}); r.Deferred || !strings.Contains(r.Text, "بالا") {
		t.Fatalf("/priority: deferred=%v text=%q", r.Deferred, r.Text)
	}
	if r := b.Dispatch(InboxRecord{UpdateID: 3, ChatID: 1, Text: "/due #1 فردا"}); r.Deferred || !strings.Contains(r.Text, "موعد") {
		t.Fatalf("/due: deferred=%v text=%q", r.Deferred, r.Text)
	}
	if r := b.Dispatch(InboxRecord{UpdateID: 4, ChatID: 1, Text: "/sub #1 شیر"}); r.Deferred || !strings.Contains(r.Text, "شیر") {
		t.Fatalf("/sub: deferred=%v text=%.80q", r.Deferred, r.Text)
	}
	if r := b.Dispatch(InboxRecord{UpdateID: 5, ChatID: 1, Text: "/pin #1"}); r.Deferred || !strings.Contains(r.Text, "پین") {
		t.Fatalf("/pin: deferred=%v text=%q", r.Deferred, r.Text)
	}
	if r := b.Dispatch(InboxRecord{UpdateID: 6, ChatID: 1, Text: "[دکمه] tk:done:1"}); r.Deferred || !strings.Contains(r.Text, "الف") {
		t.Fatalf("tk:done: deferred=%v text=%.80q", r.Deferred, r.Text)
	}
	if got := b.Tasks.Get(1); got == nil || got.Status != "done" {
		t.Fatalf("task not done: %+v", got)
	}
}

func TestDispatchFocusAndCancel(t *testing.T) {
	b := openTestBot(t)
	if r := b.Dispatch(InboxRecord{UpdateID: 1, ChatID: 1, Text: "/focus 25"}); r.Deferred || !strings.Contains(r.Text, "25") {
		t.Fatalf("/focus: deferred=%v text=%q", r.Deferred, r.Text)
	}
	if r := b.Dispatch(InboxRecord{UpdateID: 2, ChatID: 1, Text: "/focus off"}); r.Deferred || !strings.Contains(r.Text, "لغو") {
		t.Fatalf("/focus off: deferred=%v text=%q", r.Deferred, r.Text)
	}
	// Idle /cancel says so (Python bot.py:8163): nothing was
	// pending and nothing was running.
	if r := b.Dispatch(InboxRecord{UpdateID: 3, ChatID: 1, Text: "/cancel"}); r.Deferred || !strings.Contains(r.Text, "چیزی برای لغو نیست") {
		t.Fatalf("/cancel idle: deferred=%v text=%q", r.Deferred, r.Text)
	}
}

// cancel:pending clears the pending question inline (Python
// parity): tapping ❌ لغو must not wait for a worker turn, or
// text typed meanwhile is still consumed as the pending answer.
func TestDispatchCancelPending(t *testing.T) {
	b := openTestBot(t)
	if err := b.SetPending("newtask"); err != nil {
		t.Fatalf("SetPending: %v", err)
	}
	r := b.Dispatch(InboxRecord{UpdateID: 1, ChatID: 1, Text: "[دکمه] cancel:pending"})
	if r.Deferred || !strings.Contains(r.Text, "لغو شد") {
		t.Fatalf("cancel:pending: deferred=%v text=%q", r.Deferred, r.Text)
	}
	if got := b.state.Pending(); got != "" {
		t.Fatalf("pending after cancel: %q", got)
	}
	r = b.Dispatch(InboxRecord{UpdateID: 2, ChatID: 1, Text: "[دکمه] cancel:pending"})
	if r.Deferred || !strings.Contains(r.Text, "چیزی برای لغو نیست") {
		t.Fatalf("cancel:pending idle: deferred=%v text=%q", r.Deferred, r.Text)
	}
}

// A deferred pending answer keeps its question context in the
// restored record (Python parity: "[پنل‌پاسخ: kind] text").
func TestDispatchPendingRewrite(t *testing.T) {
	b := openTestBot(t)
	if err := b.SetPending("panel:newdoc"); err != nil {
		t.Fatalf("SetPending: %v", err)
	}
	r := b.Dispatch(InboxRecord{UpdateID: 1, ChatID: 1, Text: "گزارش هفتگی"})
	if !r.Deferred || r.RewriteText != "[پنل‌پاسخ: newdoc] گزارش هفتگی" {
		t.Fatalf("pending panel answer: deferred=%v rewrite=%q", r.Deferred, r.RewriteText)
	}
	if got := b.state.Pending(); got != "" {
		t.Fatalf("pending not cleared: %q", got)
	}
}

// Panel-pending actions set pending locally at tap time (Python
// bot.py:6076; the hook prompt tells the worker "بات pending ست
// کرده"): tapping goal_rename:<id> shows the prompt at once and
// the next text is rewritten as a panel answer (v0.6.13).
func TestPanelPendingSetLocally(t *testing.T) {
	b := openTestBot(t)
	r := b.Dispatch(InboxRecord{UpdateID: 1, ChatID: 1, Text: "[دکمه] goal_rename:5", MessageID: 40})
	if r.Deferred || !strings.Contains(r.Text, "اسم جدید هدف") {
		t.Fatalf("goal_rename tap: deferred=%v text=%q", r.Deferred, r.Text)
	}
	if !hasButton(r.Inline, "cancel:pending") {
		t.Fatalf("panel prompt lacks cancel:pending: %v", r.Inline)
	}
	if got := b.state.Pending(); got != "panel:goal_rename:5" {
		t.Fatalf("pending = %q, want panel:goal_rename:5", got)
	}
	// The answer flows back as a panel answer to the worker.
	r = b.Dispatch(InboxRecord{UpdateID: 2, ChatID: 1, Text: "هدف تازه"})
	if !r.Deferred || r.RewriteText != "[پنل‌پاسخ: goal_rename:5] هدف تازه" {
		t.Fatalf("panel answer: deferred=%v rewrite=%q", r.Deferred, r.RewriteText)
	}
}

func TestDispatchPanels(t *testing.T) {
	b := openTestBot(t)
	for _, cmd := range []string{"/today", "/week", "/review", "/weekly", "/catchup", "/summary", "/summary هفته", "/queue", "/status", "/games", "/gamestats", "/focusstats", "/archive", "/search ورزش"} {
		if r := b.Dispatch(InboxRecord{UpdateID: 1, ChatID: 1, Text: cmd}); r.Deferred {
			t.Fatalf("%s should answer, deferred: %q", cmd, r.DeferReason)
		}
	}
}

func TestDispatchShortcut(t *testing.T) {
	b := openTestBot(t)
	raw := `{"items":[{"name":"صبح","text":"/today"}]}`
	if err := os.WriteFile(filepath.Join(b.Dir, "shortcuts.json"), []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	r := b.Dispatch(InboxRecord{UpdateID: 1, ChatID: 1, Text: "صبح"})
	if r.Deferred || !strings.Contains(r.Text, "امروز من") {
		t.Fatalf("shortcut: deferred=%v text=%.80q", r.Deferred, r.Text)
	}
}

func TestParseIDEmpty(t *testing.T) {
	if parseID("") != -1 || parseID("  ") != -1 || parseID("#") != -1 {
		t.Fatal("parseID must return -1 without panicking on empty input")
	}
	if parseID("#12") != 12 || parseID("7") != 7 {
		t.Fatal("parseID basic cases")
	}
}

// /remind with a Persian absolute time must store the ABSOLUTE
// epoch: ParseFaRemindTime returns seconds-from-now, and the old
// code stored that delay as the epoch (1970) — the reminder fired
// immediately with a wrong confirmation time.
func TestCmdRemindPersianAbsoluteIsAbsolute(t *testing.T) {
	b := openTestBot(t)
	now := int64(1796133000)
	r := b.Dispatch(InboxRecord{UpdateID: 1, ChatID: 1, Text: "/remind فردا ساعت ۹ صبح تماس با علی"})
	if r.Deferred {
		t.Fatalf("/remind deferred: %v", r.DeferReason)
	}
	if !strings.Contains(r.Text, "09:00") {
		t.Fatalf("confirmation text wrong: %q", r.Text)
	}
	items, _ := b.Reminders.Load()
	if len(items) != 1 {
		t.Fatalf("reminders: %d, want 1", len(items))
	}
	want := shared.TehranDayStart(now) + 86400 + 9*3600
	if items[0].At != want {
		t.Fatalf("reminder At=%d, want %d (tomorrow 09:00 Tehran)", items[0].At, want)
	}
}

// /due with an unknown token must not clear the due date.
func TestCmdDueUnknownTokenKeepsDue(t *testing.T) {
	b := openTestBot(t)
	b.Dispatch(InboxRecord{UpdateID: 1, ChatID: 1, Text: "/newtask خرید شیر"})
	b.Dispatch(InboxRecord{UpdateID: 2, ChatID: 1, Text: "/due #1 فردا"})
	got := b.Tasks.Get(1)
	if got == nil || got.Due == 0 {
		t.Fatalf("due not set: %+v", got)
	}
	r := b.Dispatch(InboxRecord{UpdateID: 3, ChatID: 1, Text: "/due #1 blahblah"})
	if !strings.Contains(r.Text, "نفهمیدم") {
		t.Fatalf("unknown due token reply: %q", r.Text)
	}
	if got := b.Tasks.Get(1); got.Due == 0 {
		t.Fatalf("unknown token cleared the due date")
	}
	// Multi-word tokens reach the parser whole.
	r = b.Dispatch(InboxRecord{UpdateID: 4, ChatID: 1, Text: "/due #1 پس فردا"})
	if strings.Contains(r.Text, "نفهمیدم") {
		t.Fatalf("multi-word due token rejected: %q", r.Text)
	}
}

// /repeat with a two-word token ("هر روز") must not turn repeat off.
func TestCmdRepeatTwoWordToken(t *testing.T) {
	b := openTestBot(t)
	b.Dispatch(InboxRecord{UpdateID: 1, ChatID: 1, Text: "/newtask خرید شیر"})
	r := b.Dispatch(InboxRecord{UpdateID: 2, ChatID: 1, Text: "/repeat #1 هر روز"})
	if strings.Contains(r.Text, "نفهمیدم") {
		t.Fatalf("two-word repeat token rejected: %q", r.Text)
	}
	if got := b.Tasks.Get(1); got.Repeat != tasks.RepeatDaily {
		t.Fatalf("repeat=%q, want %q", got.Repeat, tasks.RepeatDaily)
	}
	r = b.Dispatch(InboxRecord{UpdateID: 3, ChatID: 1, Text: "/repeat #1 خاموش"})
	if got := b.Tasks.Get(1); got.Repeat != "" {
		t.Fatalf("repeat=%q after خاموش, want empty", got.Repeat)
	}
}

// /focus bounds are Python's 5–180; bare /focus starts the
// 25-minute default when nothing runs; /focus off with no timer
// says so instead of claiming a cancel.
func TestCmdFocusBoundsAndOff(t *testing.T) {
	b := openTestBot(t)
	r := b.Dispatch(InboxRecord{UpdateID: 1, ChatID: 1, Text: "/focus 3"})
	if !strings.Contains(r.Text, "۵ تا ۱۸۰") {
		t.Fatalf("/focus 3 reply: %q", r.Text)
	}
	r = b.Dispatch(InboxRecord{UpdateID: 2, ChatID: 1, Text: "/focus 300"})
	if !strings.Contains(r.Text, "۵ تا ۱۸۰") {
		t.Fatalf("/focus 300 reply: %q", r.Text)
	}
	r = b.Dispatch(InboxRecord{UpdateID: 3, ChatID: 1, Text: "/focus off"})
	if !strings.Contains(r.Text, "تایمری فعال نیست") {
		t.Fatalf("/focus off with no timer: %q", r.Text)
	}
	r = b.Dispatch(InboxRecord{UpdateID: 4, ChatID: 1, Text: "/focus"})
	if !strings.Contains(r.Text, "25 دقیقه‌ای شروع شد") {
		t.Fatalf("bare /focus reply: %q", r.Text)
	}
	r = b.Dispatch(InboxRecord{UpdateID: 5, ChatID: 1, Text: "/focus لغو"})
	if !strings.Contains(r.Text, "لغو شد") {
		t.Fatalf("/focus لغو reply: %q", r.Text)
	}
}

// /projectnew with a duplicate name must report the error, not a
// fake "#0" success.
func TestCmdProjectNewDuplicate(t *testing.T) {
	b := openTestBot(t)
	b.Dispatch(InboxRecord{UpdateID: 1, ChatID: 1, Text: "/projectnew خانه"})
	r := b.Dispatch(InboxRecord{UpdateID: 2, ChatID: 1, Text: "/projectnew خانه"})
	if strings.Contains(r.Text, "ساخته شد") || strings.Contains(r.Text, "#0") {
		t.Fatalf("duplicate project reported success: %q", r.Text)
	}
	if !strings.Contains(r.Text, "هست") {
		t.Fatalf("duplicate project reply: %q", r.Text)
	}
}

// Bare menu buttons (today/week/dash/…) and gm:stats must render
// locally instead of waking a worker turn.
func TestDispatchButtonBareActionsLocal(t *testing.T) {
	b := openTestBot(t)
	for _, act := range []string{"today", "week", "review", "weekly", "catchup", "fl:hub", "habits", "focusstats", "ar:list", "dash", "gm:stats"} {
		r := b.dispatchButton(1, act, 0)
		if r.Deferred {
			t.Errorf("button %q deferred (%s), want local render", act, r.DeferReason)
		}
	}
}

// rem:snz snooze buttons must re-add the reminder locally.
func TestDispatchRemSnz(t *testing.T) {
	b := openTestBot(t)
	reg := &reminders.SnoozeRegistry{Path: filepath.Join(b.Dir, "snooze.json")}
	key, err := reg.Put("متن یادآوری")
	if err != nil {
		t.Fatalf("Put: %v", err)
	}
	r := b.dispatchButton(1, "rem:snz:"+key+":10", 0)
	if r.Deferred {
		t.Fatalf("rem:snz deferred: %v", r.DeferReason)
	}
	if !strings.Contains(r.Text, "دوباره یادآوری") {
		t.Fatalf("rem:snz reply: %q", r.Text)
	}
	items, _ := b.Reminders.Load()
	found := false
	for _, it := range items {
		if it.Text == "متن یادآوری" {
			found = true
		}
	}
	if !found {
		t.Fatalf("snoozed reminder not stored: %+v", items)
	}
}

// textReply carries HTML: call sites embed <code>/<b> via
// shared.Code/Esc and must not render as literal tags.
func TestTextReplyIsHTML(t *testing.T) {
	b := openTestBot(t)
	r := b.Dispatch(InboxRecord{UpdateID: 1, ChatID: 1, Text: "/priority"})
	if r.Deferred || r.ParseMode != "html" || !strings.Contains(r.Text, "<code>") {
		t.Fatalf("/priority hint: deferred=%v parse=%q text=%q", r.Deferred, r.ParseMode, r.Text)
	}
}

// A pending prompt older than 600 s must not swallow free text.
func TestDispatchPendingExpires(t *testing.T) {
	b := openTestBot(t)
	if r := b.Dispatch(InboxRecord{UpdateID: 1, ChatID: 1, Text: "/newtask"}); r.Deferred || b.state.Pending() != "newtask" {
		t.Fatalf("setup: deferred=%v pending=%q", r.Deferred, b.state.Pending())
	}
	// Age the prompt past the 600 s expiry (fixed test clock).
	if err := b.state.set("pending_ts", int64(1796133000-601)); err != nil {
		t.Fatal(err)
	}
	if err := b.SaveState(); err != nil {
		t.Fatal(err)
	}
	r := b.Dispatch(InboxRecord{UpdateID: 2, ChatID: 1, Text: "خرید نان"})
	if !r.Deferred || r.DeferReason != "free-text" {
		t.Fatalf("expired pending: deferred=%v reason=%q text=%q", r.Deferred, r.DeferReason, r.Text)
	}
	if b.state.Pending() != "" {
		t.Fatalf("expired pending not cleared: %q", b.state.Pending())
	}
	if b.Tasks.Get(1) != nil {
		t.Fatal("expired pending must not create a task")
	}
}

// cancel:<update_id> flags the turn in state.json and answers
// visibly: the old empty reply left the tap with no feedback at
// all (Python edits "❌ لغو شد" onto the tapped message).
func TestDispatchCancelID(t *testing.T) {
	b := openTestBot(t)
	r := b.Dispatch(InboxRecord{UpdateID: 1, ChatID: 1, Text: "[دکمه] cancel:123"})
	if r.Deferred || !strings.Contains(r.Text, "❌ لغو شد") || !r.NoEdit {
		t.Fatalf("cancel: deferred=%v text=%q noedit=%v", r.Deferred, r.Text, r.NoEdit)
	}
	var canc map[string]int64
	if !b.state.get("cancelled", &canc) || canc["123"] == 0 {
		t.Fatalf("cancelled not recorded: %v", canc)
	}
}

// cancel:<update_id> deletes an unclaimed inbox note outright,
// so no worker turn ever runs for it (Python bot.py:4945).
func TestDispatchCancelIDDeletesUnclaimed(t *testing.T) {
	b := openTestBot(t)
	inbox := filepath.Join(b.Dir, "inbox")
	if err := os.MkdirAll(inbox, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(inbox, "msg-777.json")
	if err := os.WriteFile(path, []byte(`{"update_id":777,"chat_id":1,"text":"سلام"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	r := b.Dispatch(InboxRecord{UpdateID: 1, ChatID: 1, Text: "[دکمه] cancel:777"})
	if r.Deferred || !strings.Contains(r.Text, "❌ لغو شد") {
		t.Fatalf("cancel:777: deferred=%v text=%q", r.Deferred, r.Text)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("unclaimed inbox note was not deleted")
	}
	var canc map[string]int64
	_ = b.state.get("cancelled", &canc)
	if canc["777"] != 0 {
		t.Fatalf("deleted note must not be flagged cancelled: %v", canc)
	}
}

// gm:noop (dead game cell) answers silently, like Python.
func TestDispatchGmNoopSilent(t *testing.T) {
	b := openTestBot(t)
	r := b.Dispatch(InboxRecord{UpdateID: 1, ChatID: 1, Text: "[دکمه] gm:noop"})
	if r.Deferred || r.Text != "" {
		t.Fatalf("gm:noop: deferred=%v text=%q", r.Deferred, r.Text)
	}
}

// /project #N <name> assigns the task; حذف unassigns.
func TestCmdProjectAssign(t *testing.T) {
	b := openTestBot(t)
	b.Dispatch(InboxRecord{UpdateID: 1, ChatID: 1, Text: "/projectnew خانه"})
	b.Dispatch(InboxRecord{UpdateID: 2, ChatID: 1, Text: "/projectnew کار"})
	b.Dispatch(InboxRecord{UpdateID: 3, ChatID: 1, Text: "/newtask خرید"})
	if got := b.Tasks.Get(1); got == nil || got.ProjectID != "1" {
		t.Fatalf("new task should auto-join active project 1: %+v", got)
	}
	r := b.Dispatch(InboxRecord{UpdateID: 4, ChatID: 1, Text: "/project #1 کار"})
	if r.Deferred || !strings.Contains(r.Text, "رفت توی پروژه") {
		t.Fatalf("assign: deferred=%v text=%q", r.Deferred, r.Text)
	}
	if got := b.Tasks.Get(1); got == nil || got.ProjectID != "2" {
		t.Fatalf("task project = %q, want 2", got.ProjectID)
	}
	r = b.Dispatch(InboxRecord{UpdateID: 5, ChatID: 1, Text: "/project #1 حذف"})
	if r.Deferred || !strings.Contains(r.Text, "جدا شد") {
		t.Fatalf("unassign: deferred=%v text=%q", r.Deferred, r.Text)
	}
	if got := b.Tasks.Get(1); got == nil || got.ProjectID != "" {
		t.Fatalf("task project = %q, want empty", got.ProjectID)
	}
	r = b.Dispatch(InboxRecord{UpdateID: 6, ChatID: 1, Text: "/project #1 نیست"})
	if r.Deferred || !strings.Contains(r.Text, "نیست") {
		t.Fatalf("unknown project: deferred=%v text=%q", r.Deferred, r.Text)
	}
	r = b.Dispatch(InboxRecord{UpdateID: 7, ChatID: 1, Text: "/project #1"})
	if r.Deferred || !strings.Contains(r.Text, "خانه") {
		t.Fatalf("detail: deferred=%v text=%.80q", r.Deferred, r.Text)
	}
}

// Archive list carries a restore button per item, and tk:restore
// brings the task back as open.
func TestDispatchArchiveRestore(t *testing.T) {
	b := openTestBot(t)
	b.Dispatch(InboxRecord{UpdateID: 1, ChatID: 1, Text: "/newtask قدیمی"})
	if _, err := b.Tasks.Complete(1, time.Unix(1796133000, 0)); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Tasks.ArchiveOld(b.Archive, time.Unix(1796133000+32*86400, 0)); err != nil {
		t.Fatal(err)
	}
	if b.Tasks.Get(1) != nil {
		t.Fatal("task must be archived, not live")
	}
	r := b.Dispatch(InboxRecord{UpdateID: 2, ChatID: 1, Text: "[دکمه] ar:list"})
	if r.Deferred {
		t.Fatalf("ar:list deferred: %q", r.DeferReason)
	}
	found := false
	for _, row := range r.Inline {
		for _, btn := range row {
			if btn.CallbackData == "tk:restore:1" {
				found = true
			}
		}
	}
	if !found {
		t.Fatalf("archive list has no restore button: %+v", r.Inline)
	}
	r = b.Dispatch(InboxRecord{UpdateID: 3, ChatID: 1, Text: "[دکمه] tk:restore:1"})
	if r.Deferred || !strings.Contains(r.Text, "بازگردانی شد") {
		t.Fatalf("restore: deferred=%v text=%q", r.Deferred, r.Text)
	}
	if got := b.Tasks.Get(1); got == nil || got.Status != tasks.StatusOpen {
		t.Fatalf("restored task wrong: %+v", got)
	}
}

// Persistent reply-keyboard labels (Python's KB_TEXT_COMMANDS)
// answer instantly, like typing the command — a tap used to
// defer to a slow worker turn.
func TestKeypadLabelsInstant(t *testing.T) {
	b := openTestBot(t)
	plain := func(text string) Reply {
		return b.Dispatch(InboxRecord{UpdateID: 1, ChatID: 1, Text: text})
	}
	for _, label := range []string{"🏠 منو", "📊 وضعیت", "📋 کارها", "📋 تسک‌ها", "🎮 بازی‌ها", "📋 صف کار", "🖥 سیستم", "⏰ یادآوری‌ها"} {
		if r := plain(label); r.Deferred {
			t.Errorf("%q deferred: %q", label, r.DeferReason)
		}
	}
	if r := plain("🏠 منو"); len(r.Inline) == 0 {
		t.Errorf("🏠 منو has no menu keyboard")
	}
	// Idle ❌ لغو says so (Python bot.py:7671).
	if r := plain("❌ لغو"); r.Deferred || !strings.Contains(r.Text, "چیزی برای لغو نیست") {
		t.Errorf("❌ لغو idle: deferred=%v text=%q", r.Deferred, r.Text)
	}
	// With a pending prompt open, ❌ لغو cancels it instead of
	// being swallowed as the answer.
	if err := b.SetPending("newtask"); err != nil {
		t.Fatal(err)
	}
	if r := plain("❌ لغو"); r.Deferred || !strings.Contains(r.Text, "لغو شد ✅") {
		t.Errorf("❌ لغو with pending: deferred=%v text=%q", r.Deferred, r.Text)
	}
	if got := b.state.Pending(); got != "" {
		t.Errorf("pending after ❌ لغو: %q", got)
	}
	// 🗂 سابقه answers instantly now (v0.6.12: /history is local —
	// historyPage renders the transcript); it used to defer to a
	// worker turn. Empty history gets the empty state, a transcript
	// shows its newest slice.
	if r := plain("🗂 سابقه"); r.Deferred || !strings.Contains(r.Text, "سابقه") {
		t.Errorf("🗂 سابقه: deferred=%v text=%q", r.Deferred, r.Text)
	}
	if err := os.WriteFile(filepath.Join(b.Dir, "transcript.md"), []byte("## test\nmarker-text\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if r := plain("🗂 سابقه"); r.Deferred || !strings.Contains(r.Text, "marker-text") {
		t.Errorf("🗂 سابقه with transcript: deferred=%v text=%q", r.Deferred, r.Text)
	}
}

// ❌ لغو flags in-flight worker notes as cancelled (Python's
// _cancel_inflight): the worker stays silent instead of landing
// its reply.
func TestKeypadCancelInflight(t *testing.T) {
	b := openTestBot(t)
	now := int64(1796133000)
	if err := b.state.set("inflight_uids", map[string]int64{"555": now, "556": now - 4000}); err != nil {
		t.Fatal(err)
	}
	if err := b.SaveState(); err != nil {
		t.Fatal(err)
	}
	r := b.Dispatch(InboxRecord{UpdateID: 1, ChatID: 1, Text: "❌ لغو"})
	if r.Deferred || !strings.Contains(r.Text, "لغو شد ✅") {
		t.Fatalf("❌ لغو: deferred=%v text=%q", r.Deferred, r.Text)
	}
	var canc map[string]int64
	if !b.state.get("cancelled", &canc) || canc["555"] == 0 {
		t.Fatalf("live inflight uid not flagged: %v", canc)
	}
	if canc["556"] != 0 {
		t.Fatalf("stale inflight uid must not be flagged: %v", canc)
	}
	var infl map[string]int64
	_ = b.state.get("inflight_uids", &infl)
	if len(infl) != 0 {
		t.Fatalf("inflight_uids not cleared: %v", infl)
	}
}

// Project reorder buttons (⬆️ بالاتر / ⬇️ پایین‌تر) swap order
// with the neighbour and re-render the projects list.
func TestProjectMoveButtons(t *testing.T) {
	b := openTestBot(t)
	b.Dispatch(InboxRecord{UpdateID: 1, ChatID: 1, Text: "/projectnew الف"})
	b.Dispatch(InboxRecord{UpdateID: 2, ChatID: 1, Text: "/projectnew ب"})
	ids := func() []int {
		ps, _ := b.Projects.Projects(false)
		out := make([]int, len(ps))
		for i, p := range ps {
			out[i] = p.ID
		}
		return out
	}
	if got := ids(); len(got) != 2 || got[0] != 1 || got[1] != 2 {
		t.Fatalf("initial order: %v", got)
	}
	if r := tap(t, b, 3, "pj:up:2"); r.Deferred {
		t.Fatalf("pj:up deferred: %q", r.DeferReason)
	}
	if got := ids(); got[0] != 2 || got[1] != 1 {
		t.Fatalf("after pj:up:2: %v", got)
	}
	if r := tap(t, b, 4, "pj:down:2"); r.Deferred {
		t.Fatalf("pj:down deferred: %q", r.DeferReason)
	}
	if got := ids(); got[0] != 1 || got[1] != 2 {
		t.Fatalf("after pj:down:2: %v", got)
	}
}

// qu:list is the queue panel (alias for qu:show), and the
// qu:clear "❌ نه" button points at qu:show (Python parity).
func TestQuListAlias(t *testing.T) {
	b := openTestBot(t)
	if r := tap(t, b, 1, "qu:list"); r.Deferred {
		t.Fatalf("qu:list deferred: %q", r.DeferReason)
	}
	r := tap(t, b, 2, "qu:clear")
	if r.Deferred {
		t.Fatalf("qu:clear deferred: %q", r.DeferReason)
	}
	found := false
	for _, row := range r.Inline {
		for _, btn := range row {
			if btn.CallbackData == "qu:show" {
				found = true
			}
			if btn.CallbackData == "qu:list" {
				t.Fatalf("qu:clear still carries the dead qu:list button")
			}
		}
	}
	if !found {
		t.Fatalf("qu:clear has no qu:show button: %v", r.Inline)
	}
}

// "▶️ اجرا" defers with the worker-shaped rewrite (Python drops
// "[تسک #N را اجرا کن] <text>"), not a bare button action.
func TestTaskRunDefersWithRewrite(t *testing.T) {
	b := openTestBot(t)
	b.Dispatch(InboxRecord{UpdateID: 1, ChatID: 1, Text: "/newtask خرید"})
	r := tap(t, b, 2, "tk:run:1")
	if !r.Deferred || r.RewriteText != "[تسک #1 را اجرا کن] خرید" {
		t.Fatalf("tk:run:1: deferred=%v rewrite=%q", r.Deferred, r.RewriteText)
	}
	r = tap(t, b, 3, "tk:run:99")
	if r.Deferred || !strings.Contains(r.Text, "تسک پیدا نشد") {
		t.Fatalf("tk:run:99: deferred=%v text=%q", r.Deferred, r.Text)
	}
}

// System buttons answer locally (Python's sys:* branches).
func TestSysButtons(t *testing.T) {
	b := openTestBot(t)
	// Restart is two-step.
	r := tap(t, b, 1, "sys:restart_bridge")
	if r.Deferred || !strings.Contains(r.Text, "ری‌استارت بشه") {
		t.Fatalf("sys:restart_bridge: deferred=%v text=%q", r.Deferred, r.Text)
	}
	found := false
	for _, row := range r.Inline {
		for _, btn := range row {
			if btn.CallbackData == "sys:restart_bridgeok" {
				found = true
			}
		}
	}
	if !found {
		t.Fatalf("restart confirm has no ok button: %v", r.Inline)
	}
	called := make(chan struct{}, 1)
	b.restartBridge = func() { called <- struct{}{} }
	r = tap(t, b, 2, "sys:restart_bridgeok")
	if r.Deferred || !strings.Contains(r.Text, "ری‌استارت می‌کنم") {
		t.Fatalf("sys:restart_bridgeok: deferred=%v text=%q", r.Deferred, r.Text)
	}
	select {
	case <-called:
	case <-time.After(5 * time.Second):
		t.Fatal("restartBridge not called")
	}
	// No backup is running: the cancel button says so.
	if r := tap(t, b, 3, "sys:backup_cancel"); r.Deferred || !strings.Contains(r.Text, "بک‌آپی در حال اجرا نیست") {
		t.Fatalf("sys:backup_cancel: deferred=%v text=%q", r.Deferred, r.Text)
	}
	// Cleanup reports sizes without touching the live bridge.
	if r := tap(t, b, 4, "sys:cleanup"); r.Deferred || !strings.Contains(r.Text, "پاکسازی") || !strings.Contains(r.Text, "آزاد شد") {
		t.Fatalf("sys:cleanup: deferred=%v text=%q", r.Deferred, r.Text)
	}
	// Speed with a stubbed ping shows the milliseconds.
	b.Ping = func() (time.Duration, error) { return 42 * time.Millisecond, nil }
	if r := tap(t, b, 5, "sys:speed"); r.Deferred || !strings.Contains(r.Text, "42 ms") || !strings.Contains(r.Text, "تست سرعت") {
		t.Fatalf("sys:speed: deferred=%v text=%q", r.Deferred, r.Text)
	}
	b.Ping = nil
	if r := tap(t, b, 6, "sys:speed"); r.Deferred || !strings.Contains(r.Text, "نامشخص") {
		t.Fatalf("sys:speed without ping: deferred=%v text=%q", r.Deferred, r.Text)
	}
	// Manual backup writes a real archive file.
	if r := tap(t, b, 7, "sys:backup"); r.Deferred || r.File == "" {
		t.Fatalf("sys:backup: deferred=%v file=%q text=%q", r.Deferred, r.File, r.Text)
	} else if _, err := os.Stat(r.File); err != nil {
		t.Fatalf("backup file missing: %v", err)
	}
	// Logs must not defer (journalctl may fail in a test env,
	// but the tap must be answered, not wake a worker).
	if r := tap(t, b, 8, "sys:logs"); r.Deferred {
		t.Fatalf("sys:logs deferred: %q", r.DeferReason)
	}
}

// app:library renders the live library list (Python's
// library_text_kb); only unknown lib_* actions say it moved.
func TestAppLibraryButton(t *testing.T) {
	b := openTestBot(t)
	r := tap(t, b, 1, "app:library")
	if r.Deferred || !strings.Contains(r.Text, "📚 کتابخانه") {
		t.Fatalf("app:library: deferred=%v text=%q", r.Deferred, r.Text)
	}
	// Unknown lib_* actions still get the stale reply.
	r = tap(t, b, 2, "lib_foo:1")
	if r.Deferred || r.Text != panels.LegacyLibraryReply {
		t.Fatalf("lib_foo: deferred=%v text=%q", r.Deferred, r.Text)
	}
}

// Library buttons work end to end: detail, send, two-step delete.
func TestLibraryButtons(t *testing.T) {
	b := openTestBot(t)
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "note.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	b.libraryRootsOverride = []string{root}
	if r := tap(t, b, 1, "lib_file:0"); r.Deferred || !strings.Contains(r.Text, "note.txt") {
		t.Fatalf("lib_file:0: deferred=%v text=%q", r.Deferred, r.Text)
	}
	if r := tap(t, b, 2, "lib_send:0"); r.Deferred || r.File == "" || !strings.HasSuffix(r.File, "note.txt") {
		t.Fatalf("lib_send:0: deferred=%v file=%q", r.Deferred, r.File)
	}
	if r := tap(t, b, 3, "lib_del:0"); r.Deferred || !strings.Contains(r.Text, "حذف بشه") {
		t.Fatalf("lib_del:0: deferred=%v text=%q", r.Deferred, r.Text)
	}
	if r := tap(t, b, 4, "lib_delok:0"); r.Deferred || !strings.Contains(r.Text, "سطل زباله رفت") {
		t.Fatalf("lib_delok:0: deferred=%v text=%q", r.Deferred, r.Text)
	}
	if _, err := os.Stat(filepath.Join(root, "note.txt")); !os.IsNotExist(err) {
		t.Fatal("library file was not moved to trash")
	}
	// Stale index after the delete: detail falls back to the list.
	if r := tap(t, b, 5, "lib_file:0"); r.Deferred || !strings.Contains(r.Text, "لیست کتابخانه عوض شده") {
		t.Fatalf("lib_file stale: deferred=%v text=%q", r.Deferred, r.Text)
	}
}

// TestDispatchWiredCommandsV0612 — v0.6.12 audit (msg 570038683):
// commands and menu buttons that used to defer to a slow worker
// turn now answer locally, and /today carries live counts.
func TestDispatchWiredCommandsV0612(t *testing.T) {
	b := openTestBot(t)
	// Hermetic roots: crons/browse/library must not touch the
	// real home tree from a unit test. The cron root keeps the
	// production layout (a dir named cron.d): scanCrons only
	// counts .md files under a cron.d/ or */crons/ path, so a
	// bare temp dir would make created crons invisible.
	tmpHome := t.TempDir()
	cronRoot := filepath.Join(tmpHome, "cron.d")
	b.cronRoots = []string{cronRoot, filepath.Join(tmpHome, "goals")}
	b.cronArchiveDir = filepath.Join(cronRoot, "_archive")
	browseRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(browseRoot, "x.txt"), []byte("hi"), 0o644); err != nil {
		t.Fatal(err)
	}
	b.browseRootOverride = browseRoot
	b.libraryRootsOverride = []string{t.TempDir()}

	// Seed: one note, one read, one alert, one file, one project.
	b.Dispatch(InboxRecord{UpdateID: 1, ChatID: 1, Text: "/note یادداشت تست #کار"})
	b.Dispatch(InboxRecord{UpdateID: 2, ChatID: 1, Text: "/read https://example.com/x"})
	if err := os.WriteFile(filepath.Join(b.Dir, "alerts.json"), []byte(`[{"ts":1796133000,"text":"هشدار تست"}]`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(b.Dir, "files"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(b.Dir, "files", "a.txt"), []byte("hi"), 0o644); err != nil {
		t.Fatal(err)
	}
	b.Dispatch(InboxRecord{UpdateID: 3, ChatID: 1, Text: "/projectnew خانه"})
	if err := os.WriteFile(filepath.Join(b.Dir, "transcript.md"), []byte("## hi\ntext\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	mustLocal := func(text string, want ...string) {
		t.Helper()
		r := b.Dispatch(InboxRecord{UpdateID: 100, ChatID: 1, Text: text})
		if r.Deferred {
			t.Fatalf("%s deferred (%q)", text, r.DeferReason)
		}
		for _, w := range want {
			if !strings.Contains(r.Text, w) && r.File == "" {
				t.Fatalf("%s: text %q lacks %q", text, r.Text, w)
			}
		}
	}
	mustLocal("/notes", "یادداشت تست")
	mustLocal("/reads", "example.com")
	mustLocal("/history", "hi")
	mustLocal("/doctor", "عیب‌یابی")
	mustLocal("/stats", "آمار")
	mustLocal("/alerts", "هشدار تست")
	mustLocal("/settings", "اعلان‌ها")
	mustLocal("/groups", "گروه")
	mustLocal("/files", "📁 فایل‌ها")
	// The received-files list itself still shows the file.
	if r := b.dispatchButton(104, "fl:list", 0); r.Deferred || !strings.Contains(r.Text, "a.txt") {
		t.Fatalf("fl:list: deferred=%v text=%.80q", r.Deferred, r.Text)
	}
	mustLocal("/chats", "چت")
	mustLocal("/weekly", "نمای هفته")
	mustLocal("/catchup", "چت‌های جانبی")
	mustLocal("/library", "کتابخانه")
	mustLocal("/crons", "زمان‌بندی")
	mustLocal("/browse", "مرور")
	// /export + /backup return a file.
	if r := b.Dispatch(InboxRecord{UpdateID: 101, ChatID: 1, Text: "/export"}); r.Deferred || r.File == "" {
		t.Fatalf("/export: deferred=%v file=%q", r.Deferred, r.File)
	}
	if r := b.Dispatch(InboxRecord{UpdateID: 102, ChatID: 1, Text: "/backup"}); r.Deferred || r.File == "" {
		t.Fatalf("/backup: deferred=%v file=%q", r.Deferred, r.File)
	}
	// /poll carries the poll, not a text answer.
	if r := b.Dispatch(InboxRecord{UpdateID: 103, ChatID: 1, Text: "/poll بریم؟ | آره | نه"}); r.Deferred || r.Poll == nil || r.Poll.Question != "بریم؟" || len(r.Poll.Options) != 2 {
		t.Fatalf("/poll: deferred=%v poll=%+v", r.Deferred, r.Poll)
	}
	// /quiet set + off round-trip through settings.json.
	mustLocal("/quiet 23:00-07:00", "ساعت سکوت تنظیم شد")
	if s := b.loadSettings(); !s.QuietEnabled || s.QuietStart != "23:00" || s.QuietEnd != "07:00" {
		t.Fatalf("/quiet 23:00-07:00: settings=%+v", s)
	}
	mustLocal("/quiet off", "خاموش شد")
	if s := b.loadSettings(); s.QuietEnabled {
		t.Fatalf("/quiet off: still enabled: %+v", s)
	}
	// Project writes.
	mustLocal("/milestone 1 رنگ کردن | فردا", "مایل‌استون #1")
	mustLocal("/pnote 1 تماس با نجار", "یادداشت #1")
	// /newchat + /newcron with args.
	mustLocal("/newchat چت تست", "چت جدید ساخته شد")
	mustLocal("/newcron گزارش | 22:00 | خلاصه بده", "کرون «گزارش» ساخته شد")

	// Buttons: notes/reads/files/export/browse/crons render locally.
	mustButton := func(action string, want string) {
		t.Helper()
		if r := tap(t, b, 200, action); r.Deferred {
			t.Fatalf("[دکمه] %s deferred (%q)", action, r.DeferReason)
		} else if want != "" && !strings.Contains(r.Text, want) && r.File == "" {
			t.Fatalf("[دکمه] %s: text %q lacks %q", action, r.Text, want)
		}
	}
	mustButton("nt:list", "یادداشت تست")
	mustButton("nt:pin:1", "یادداشت تست")
	mustButton("nt:tag:کار", "یادداشت تست")
	mustButton("rd:list", "example.com")
	mustButton("rd:done:1", "توی صف نیست")
	mustButton("fl:list", "a.txt")
	mustButton("fl:send:0", "")
	mustButton("ex:send", "")
	mustButton("br:show", "مرور")
	mustButton("br:f:0", "")
	mustButton("cr:list", "گزارش")
	mustButton("cr:show:0", "گزارش")
	// cr:run defers with the exact run-now rewrite (worker work).
	if r := tap(t, b, 201, "cr:run:0"); !r.Deferred || !strings.HasPrefix(r.RewriteText, "[کرون: ") {
		t.Fatalf("cr:run: deferred=%v rewrite=%q", r.Deferred, r.RewriteText)
	}
	// Pending answers handled locally now.
	if err := b.SetPending("newchat"); err != nil {
		t.Fatal(err)
	}
	if r := b.Dispatch(InboxRecord{UpdateID: 300, ChatID: 1, Text: "چت دوم"}); r.Deferred || !strings.Contains(r.Text, "چت جدید ساخته شد") {
		t.Fatalf("pending newchat: deferred=%v text=%q", r.Deferred, r.Text)
	}
	if err := b.SetPending("newnote"); err != nil {
		t.Fatal(err)
	}
	if r := b.Dispatch(InboxRecord{UpdateID: 301, ChatID: 1, Text: "یادداشت دوم"}); r.Deferred || !strings.Contains(r.Text, "یادداشت #") {
		t.Fatalf("pending newnote: deferred=%v text=%q", r.Deferred, r.Text)
	}
	if err := b.SetPending("newcron"); err != nil {
		t.Fatal(err)
	}
	if r := b.Dispatch(InboxRecord{UpdateID: 302, ChatID: 1, Text: "گزارش دوم | 08:00 | صبحانه"}); r.Deferred || !strings.Contains(r.Text, "ساخته شد") {
		t.Fatalf("pending newcron: deferred=%v text=%q", r.Deferred, r.Text)
	}
	// /today carries live counts: both crons run today, one
	// unread read left (the first was marked done above), two notes.
	b.Dispatch(InboxRecord{UpdateID: 303, ChatID: 1, Text: "/read دوم"})
	if r := b.Dispatch(InboxRecord{UpdateID: 400, ChatID: 1, Text: "/today"}); r.Deferred || !strings.Contains(r.Text, "کرون‌های امروز: 2") || !strings.Contains(r.Text, "صف مطالعه: <b>1</b>") || !strings.Contains(r.Text, "یادداشت‌ها: <b>2</b>") {
		t.Fatalf("/today counts: %q", r.Text)
	}
}

// ---- v0.6.12: panel-cache read, panel rewrites, games, reads ----

// TestPanelCacheRead (v0.6.12, msg 570038683 audit G1): a cached
// worker panel re-opens instantly — typed command and app: tap —
// while an uncached panel defers with the exact "[پنل: kind]"
// note instead of an opaque "[دکمه] app:<kind>".
func TestPanelCacheRead(t *testing.T) {
	b := openTestBot(t)
	cache := map[string]any{"ideas": map[string]any{
		"text": "💡 ایدهٔ تست",
		"buttons": []any{[]any{map[string]any{
			"text": "باز کردن", "action": "idea:7"}}},
		"ts": int64(1796133000),
	}}
	if err := b.state.set("panel_cache", cache); err != nil {
		t.Fatalf("set panel_cache: %v", err)
	}
	plain := func(text string) Reply {
		return b.Dispatch(InboxRecord{UpdateID: 1, ChatID: 1, Text: text})
	}
	if r := plain("/ideas"); r.Deferred || !strings.Contains(r.Text, "ایدهٔ تست") || !strings.Contains(r.Text, "از حافظه") {
		t.Fatalf("/ideas cached: deferred=%v text=%q", r.Deferred, r.Text)
	}
	if r := tap(t, b, 2, "app:ideas"); r.Deferred || !strings.Contains(r.Text, "ایدهٔ تست") {
		t.Fatalf("app:ideas cached: deferred=%v text=%q", r.Deferred, r.Text)
	}
	if r := plain("/goals"); !r.Deferred || r.RewriteText != "[پنل: goals]" {
		t.Fatalf("/goals uncached: deferred=%v rewrite=%q", r.Deferred, r.RewriteText)
	}
	if r := tap(t, b, 3, "app:subscription"); !r.Deferred || r.RewriteText != "[پنل: subscription]" {
		t.Fatalf("app:subscription: deferred=%v rewrite=%q", r.Deferred, r.RewriteText)
	}
}

// TestSummaryAliases (v0.6.18 merge): /summary is now a local
// alias — the Today panel, or the Week panel for a هفته/week
// scope — not a worker-written prose summary.
func TestSummaryAliases(t *testing.T) {
	b := openTestBot(t)
	plain := func(text string) Reply {
		return b.Dispatch(InboxRecord{UpdateID: 1, ChatID: 1, Text: text})
	}
	if r := plain("/summary"); r.Deferred || !strings.Contains(r.Text, "امروز من") {
		t.Fatalf("/summary: deferred=%v text=%.80q", r.Deferred, r.Text)
	}
	if r := plain("/summary هفته"); r.Deferred || !strings.Contains(r.Text, "نمای هفته") {
		t.Fatalf("/summary هفته: deferred=%v text=%.80q", r.Deferred, r.Text)
	}
	if r := plain("/summary week"); r.Deferred || !strings.Contains(r.Text, "نمای هفته") {
		t.Fatalf("/summary week: deferred=%v text=%.80q", r.Deferred, r.Text)
	}
	// The old aliases render the same merged panels.
	if r := plain("/review"); r.Deferred || !strings.Contains(r.Text, "امروز من") {
		t.Fatalf("/review: deferred=%v text=%.80q", r.Deferred, r.Text)
	}
	if r := plain("/weekly"); r.Deferred || !strings.Contains(r.Text, "نمای هفته") {
		t.Fatalf("/weekly: deferred=%v text=%.80q", r.Deferred, r.Text)
	}
	if r := plain("/catchup"); r.Deferred || !strings.Contains(r.Text, "نمای هفته") {
		t.Fatalf("/catchup: deferred=%v text=%.80q", r.Deferred, r.Text)
	}
}

// TestEndgameNewdocRewrites (v0.6.12, audit G2): the two
// deferred commands carry their worker trigger text instead of a
// bare slash command the hook prompt never defines.
func TestEndgameNewdocRewrites(t *testing.T) {
	b := openTestBot(t)
	plain := func(text string) Reply {
		return b.Dispatch(InboxRecord{UpdateID: 1, ChatID: 1, Text: text})
	}
	if r := plain("/endgame"); !r.Deferred || r.RewriteText != "[بازی با Muse] پایان بازی" {
		t.Fatalf("/endgame: deferred=%v rewrite=%q", r.Deferred, r.RewriteText)
	}
	if r := plain("/newdoc گزارش هفتگی"); !r.Deferred || r.RewriteText != "[پنل‌پاسخ: newdoc] گزارش هفتگی" {
		t.Fatalf("/newdoc with arg: deferred=%v rewrite=%q", r.Deferred, r.RewriteText)
	}
	if r := plain("/newdoc"); r.Deferred || b.state.Pending() != "panel:newdoc" {
		t.Fatalf("/newdoc bare: deferred=%v pending=%q", r.Deferred, b.state.Pending())
	}
}

// TestClaudeGameTapRewrite (v0.6.12, audit G3): a gm:claude:
// tap starts the game with the hook §B trigger, not an opaque
// "[دکمه] gm:claude:<game>".
func TestClaudeGameTapRewrite(t *testing.T) {
	b := openTestBot(t)
	for key, want := range map[string]string{
		"quiz": "کوئیز", "20q": "بیست سؤالی", "story": "داستان تعاملی",
		"chain": "زنجیره کلمات", "number": "حدس عدد", "riddle": "چیستان",
		"math": "ریاضی سریع",
	} {
		r := tap(t, b, 1, "gm:claude:"+key)
		if !r.Deferred || r.RewriteText != "[بازی با Muse: "+want+"] شروع کن" {
			t.Fatalf("gm:claude:%s: deferred=%v rewrite=%q", key, r.Deferred, r.RewriteText)
		}
	}
}

// TestAppfreshAndDashboard (v0.6.12, audit G5): 🔄 تازه‌سازی on a
// cacheable panel re-renders via the worker; the dashboard
// renders instantly in place.
func TestAppfreshAndDashboard(t *testing.T) {
	b := openTestBot(t)
	if r := tap(t, b, 1, "appfresh:goals"); !r.Deferred || r.RewriteText != "[پنل: goals]" {
		t.Fatalf("appfresh:goals: deferred=%v rewrite=%q", r.Deferred, r.RewriteText)
	}
	if r := tap(t, b, 2, "app:dashboard"); r.Deferred || !strings.Contains(r.Text, "داشبورد") {
		t.Fatalf("app:dashboard: deferred=%v text=%q", r.Deferred, r.Text)
	}
}

// TestReadPending (v0.6.12, audit G6): bare /read asks what to
// queue (pending newread) and the answer lands in the read queue.
func TestReadPending(t *testing.T) {
	b := openTestBot(t)
	plain := func(text string) Reply {
		return b.Dispatch(InboxRecord{UpdateID: 1, ChatID: 1, Text: text})
	}
	if r := plain("/read"); r.Deferred || b.state.Pending() != "newread" {
		t.Fatalf("/read bare: deferred=%v pending=%q", r.Deferred, b.state.Pending())
	}
	if r := plain("https://example.com/x"); r.Deferred || !strings.Contains(r.Text, "صف مطالعه اضافه شد (#1)") {
		t.Fatalf("newread answer: deferred=%v text=%q", r.Deferred, r.Text)
	}
}

// TestNotebookAlias (v0.6.12): /notebook is an alias for /notes,
// not a worker defer.
func TestNotebookAlias(t *testing.T) {
	b := openTestBot(t)
	r := b.Dispatch(InboxRecord{UpdateID: 1, ChatID: 1, Text: "/notebook"})
	if r.Deferred || !strings.Contains(r.Text, "یادداشت") {
		t.Fatalf("/notebook: deferred=%v text=%q", r.Deferred, r.Text)
	}
}

// TestSearchCoversArchive (v0.6.15): /search must find words that
// only exist in the rotated transcript history — the live file is
// capped at 200KB and its head moves to transcript-archive*.md.
func TestSearchCoversArchive(t *testing.T) {
	b := openTestBot(t)
	mustWrite := func(name, content string) {
		if err := os.WriteFile(filepath.Join(b.Dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite("transcript.md", "امروز هوا خوب بود\n")
	mustWrite("transcript-archive.md", "پارسال رفتیم کوهستان\nسفر خیلی خوب بود\n")
	r := b.Dispatch(InboxRecord{UpdateID: 1, ChatID: 1, Text: "/search کوهستان"})
	if r.Deferred || !strings.Contains(r.Text, "🗄") || !strings.Contains(r.Text, "کوهستان") {
		t.Fatalf("/search کوهستان (archive): %q", r.Text)
	}
	// A word in the live transcript still matches with 💬.
	r = b.Dispatch(InboxRecord{UpdateID: 2, ChatID: 1, Text: "/search هوا"})
	if r.Deferred || !strings.Contains(r.Text, "💬") {
		t.Fatalf("/search هوا (live): %q", r.Text)
	}
}

// TestHealthCommands (v0.6.15): /health, /failed and /backuptest
// answer instantly from live numbers — no deferral, no worker.
func TestHealthCommands(t *testing.T) {
	b := openTestBot(t)
	r := b.Dispatch(InboxRecord{UpdateID: 1, ChatID: 1, Text: "/health"})
	if r.Deferred {
		t.Fatalf("/health deferred")
	}
	for _, want := range []string{"سلامت بریج", "رم آزاد", "پیام بی‌جواب", "آخرین بک‌آپ", "صف ناموفق"} {
		if !strings.Contains(r.Text, want) {
			t.Fatalf("/health lacks %q: %q", want, r.Text)
		}
	}
	// /failed with one parked reply.
	failedDir := filepath.Join(b.Dir, "failed")
	if err := os.MkdirAll(failedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(failedDir, "reply-9.json"), []byte(`{"chat_id":1,"text":"hi"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	r = b.Dispatch(InboxRecord{UpdateID: 2, ChatID: 1, Text: "/failed"})
	if r.Deferred || !strings.Contains(r.Text, "1 فایل") || !strings.Contains(r.Text, "reply-9.json") {
		t.Fatalf("/failed: %q", r.Text)
	}
	// /backuptest against a real archive of this temp bridge dir.
	mustWrite := func(name, content string) {
		if err := os.WriteFile(filepath.Join(b.Dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite("state.json", `{"owner_chat_id": 1}`)
	mustWrite("token.txt", "123456:fake-token-for-tests-only")
	mustWrite("transcript.md", "سلام\n")
	mustWrite("tasks.json", `{"tasks": []}`)
	if err := os.MkdirAll(filepath.Join(b.Dir, "backup"), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("tar", "-czf", filepath.Join(b.Dir, "backup", "muse-bridge-go-20261202-000000.tar.gz"),
		"--exclude=backup", "-C", b.Dir, ".")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("tar fixture: %v: %s", err, out)
	}
	r = b.Dispatch(InboxRecord{UpdateID: 3, ChatID: 1, Text: "/backuptest"})
	if r.Deferred || !strings.Contains(r.Text, "سالم") || !strings.Contains(r.Text, "state.json") {
		t.Fatalf("/backuptest: %q", r.Text)
	}
	if strings.Contains(r.Text, "fake-token") {
		t.Fatalf("/backuptest leaks the token: %q", r.Text)
	}
}

// TestDigestPreview (v0.6.22): /digestpreview renders tomorrow's
// Today panel instantly (no worker turn) with a preview header —
// the "/digestpreview" footer link in the 23:00 evening digest
// must land on a real command. openTestBot's clock is 2026-12-01
// ~17:30 Tehran, so tomorrow is 2026-12-02 = 1405/09/11.
func TestDigestPreview(t *testing.T) {
	b := openTestBot(t)
	r := b.Dispatch(InboxRecord{UpdateID: 1, ChatID: 1, Text: "/digestpreview"})
	if r.Deferred {
		t.Fatalf("/digestpreview deferred a worker turn")
	}
	for _, want := range []string{"پیش‌نمایش", "2026/12/02", "1405/09/11"} {
		if !strings.Contains(r.Text, want) {
			t.Fatalf("/digestpreview lacks %q:\n%s", want, r.Text)
		}
	}
}

// TestProactiveMuteButton (v0.6.27): tapping 🔇 under a
// suggestion silences the cycle inline — no worker turn — and
// the /proactive panel then reports بی‌صدا.
func TestProactiveMuteButton(t *testing.T) {
	b := openTestBot(t)
	r := b.Dispatch(InboxRecord{UpdateID: 1, ChatID: 1, Text: "[دکمه] proactive_mute"})
	if r.Deferred {
		t.Fatal("proactive_mute deferred a worker turn")
	}
	if !strings.Contains(r.Text, "خاموش شد") {
		t.Fatalf("mute reply: %q", r.Text)
	}
	cfg, ok := proactive.Load(b.Dir)
	if !ok || !cfg.Muted {
		t.Fatalf("mute did not persist: ok=%v cfg=%+v", ok, cfg)
	}
	p := b.Dispatch(InboxRecord{UpdateID: 2, ChatID: 1, Text: "/proactive"})
	if !strings.Contains(p.Text, "بی‌صدا") {
		t.Fatalf("/proactive after mute: %q", p.Text)
	}
}

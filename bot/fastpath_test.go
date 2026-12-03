package bot

import "testing"

// TestFastReplyWhitelist (v0.6.20, proposal 1): only strictly
// read-only, local, fast commands (and their keyboard labels)
// take the runner-direct fast path; anything mutating, slow,
// or free text stays on the normal path.
func TestFastReplyWhitelist(t *testing.T) {
	b := openTestBot(t)
	for _, text := range []string{
		"/menu", "/help", "/start", "/status", "/health", "/system",
		"/ping", "/time", "/tasks", "/today", "/week", "/queue",
		"/habits", "/reminders", "/failed", "/proactive",
		"/games", "/shortcuts", "/notes", "/history",
		"/settings", "/crons", "/groups", "/files", "/chats",
		"/projects", "/task #1",
		"📊 وضعیت", "🏠 منو", "📋 کارها", "🗂 سابقه",
	} {
		reply, ok := b.FastReply(1, "main", text)
		if !ok {
			t.Errorf("FastReply(%q): ok=false, want true", text)
			continue
		}
		if reply.Deferred || reply.File != "" || reply.Text == "" {
			t.Errorf("FastReply(%q): deferred=%v file=%q text=%q — fast replies must be instant, file-less text",
				text, reply.Deferred, reply.File, reply.Text)
		}
	}
}

// TestFastReplyRejects (v0.6.20): mutating, slow, or unknown
// input never takes the fast path — the runner falls through
// to the normal inbox/dispatch path instead.
func TestFastReplyRejects(t *testing.T) {
	b := openTestBot(t)
	for _, text := range []string{
		"/backup", "/backuptest", "/export", "/search علی",
		"/note تست", "/habit ورزش", "/remind 30m تماس",
		"/focus 25", "/expense 100 غذا", "/cancel",
		"/quiet on", "/newtask انجام بده", "/unknowncmd",
		"سلام", "یادم بنداز فردا ساعت ۹ زنگ بزنم",
		"🗄 بکاپ", "💬 چت جدید", "❌ لغو",
		"", "   ",
	} {
		if _, ok := b.FastReply(1, "main", text); ok {
			t.Errorf("FastReply(%q): ok=true, want false", text)
		}
	}
}

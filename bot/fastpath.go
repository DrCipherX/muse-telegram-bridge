// Fast path (v0.6.20): the handful of simple commands the
// runner answers directly, in the update handler, without an
// inbox record, a dispatch scan, an outbox file or a worker
// wake — so they land in well under a second even when the
// dispatch queue is stuck behind a slow turn.
//
// The whitelist is deliberately narrow: strictly read-only,
// local, fast renders. Anything that changes state — /cancel,
// /backup, /export, /backuptest (slow tar extract), /search
// (slow scan), /note, /habit, /remind, /focus and
// every other mutating command — is NOT here and keeps the
// normal engine path (which already answers instantly, just
// through the inbox/outbox files). A whitelisted command that
// ever returns Deferred or a File is refused by the caller,
// so the whitelist can only grow by review, never by accident.
package bot

import (
	"strings"
)

// fastPathCommands is the fast-path whitelist, by command token
// (no leading slash). Every entry's handler only reads local
// files and renders; none of them writes state, sends, or takes
// more than a few milliseconds of local I/O.
var fastPathCommands = map[string]bool{
	"start": true, "menu": true, "help": true,
	"status": true, "health": true, "system": true,
	"ping": true, "time": true,
	"tasks": true, "task": true,
	"today": true, "week": true, "review": true, "summary": true,
	"weekly": true, "catchup": true, "digestpreview": true,
	"queue": true, "habits": true, "focusstats": true,
	"reminders": true, "failed": true, "proactive": true,
	"games": true, "gamestats": true, "shortcuts": true,
	"notes": true, "notebook": true, "reads": true,
	"history": true, "doctor": true, "stats": true,
	"alerts": true, "settings": true, "crons": true,
	"groups": true, "files": true, "browse": true,
	"library": true, "chats": true,
	"projects": true, "project": true,
}

// fastPathLabelCommands maps the persistent reply-keyboard labels
// to fast-path commands. Labels that map to a mutating command
// ("🗄 بکاپ" → /backup, "💬 چت جدید" → /newchat, "❌ لغو" →
// /cancel) are deliberately absent: tapping them keeps the
// normal path.
var fastPathLabelCommands = map[string]string{
	"🏠 منو": "menu", "🌐 اپ Muse": "menu",
	"📊 وضعیت": "status", "📋 کارها": "tasks", "📋 تسک‌ها": "tasks",
	"🖥 سیستم": "system", "⏰ یادآوری‌ها": "reminders",
	"🗂 چت‌ها": "chats", "📋 صف کار": "queue", "🎮 بازی‌ها": "games",
	"🗂 سابقه":      "history",
	"📝 یادداشت‌ها": "notes", "⏱ کرون‌ها": "crons", "📖 صف مطالعه": "reads",
	// English keypad labels (v0.6.40): the keypad follows the
	// language, so an English tap must fast-path like the
	// Persian one — "❌ Cancel" stays out like "❌ لغو".
	"🏠 Menu": "menu", "📊 Status": "status", "📋 Tasks": "tasks",
}

// FastReply answers a whitelisted simple command (or a
// keyboard label for one) with the engine's normal render.
// It returns ok=false for anything else — the caller then
// takes the normal inbox/dispatch path, so a fast-path miss
// never loses the message.
func (b *Bot) FastReply(chatID int64, session, text string) (Reply, bool) {
	t := strings.TrimSpace(text)
	if t == "" {
		return Reply{}, false
	}
	if strings.HasPrefix(t, "/") {
		cmd, _ := splitCommand(t)
		if !fastPathCommands[strings.TrimPrefix(cmd, "/")] {
			return Reply{}, false
		}
		return b.dispatchCommand(chatID, session, t), true
	}
	if cmd, ok := fastPathLabelCommands[t]; ok {
		return b.dispatchCommand(chatID, session, "/"+cmd), true
	}
	return Reply{}, false
}

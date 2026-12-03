package bot

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"musebridge/digest"
	"musebridge/habits"
	"musebridge/health"
	"musebridge/lang"
	"musebridge/panels"
	"musebridge/proactive"
	"musebridge/projects"
	"musebridge/reminders"
	"musebridge/shared"
	"musebridge/tasks"
)

// InboxRecord is one dropped inbox message (poll.InboxRecord shape).
type InboxRecord struct {
	UpdateID int64  `json:"update_id"`
	ChatID   int64  `json:"chat_id"`
	Text     string `json:"text"`
	Date     int64  `json:"date"`
	From     any    `json:"from"`
	Session  string `json:"session"`
	RelayTo  any    `json:"relay_to,omitempty"`
	// MessageID is the Telegram message_id: for typed/media
	// messages the user's message (replies thread onto it),
	// for callback_query records the tapped message (the
	// engine edits that message in place, Python's edit()).
	MessageID int64 `json:"message_id,omitempty"`
}

// kbTextCommands maps persistent reply-keyboard labels to commands
// (Python's KB_TEXT_COMMANDS, bot.py:6142): the 4-button keypad
// (🏠 منو/📊 وضعیت/📋 کارها/❌ لغو) and the older labels still on
// the user's phone. English labels too (v0.6.40): once the keypad
// follows the language, tapping it in English must route —
// otherwise an English tap would fall through to a slow worker
// turn as free text.
var kbTextCommands = map[string]string{
	"🏠 منو": "menu", "🌐 اپ Muse": "menu",
	"📊 وضعیت": "status", "📋 کارها": "tasks", "📋 تسک‌ها": "tasks",
	"🖥 سیستم": "system", "⏰ یادآوری‌ها": "reminders",
	"🗂 چت‌ها": "chats", "📋 صف کار": "queue", "🎮 بازی‌ها": "games",
	"🔔 اعلان‌ها": "settings", "🗂 سابقه": "history",
	"📝 یادداشت‌ها": "notes", "💬 چت جدید": "newchat",
	"⏱ کرون‌ها": "crons", "📖 صف مطالعه": "reads", "🗄 بکاپ": "backup",
	"❌ لغو":  "cancel",
	"🏠 Menu": "menu", "📊 Status": "status",
	"📋 Tasks": "tasks", "❌ Cancel": "cancel",
}

// cancelInflight flags every in-flight worker note as cancelled
// (Python's _cancel_inflight, bot.py:8985): the runner tracks
// deferred update_ids in state.json's inflight_uids, and the
// worker checks "cancelled" after claim and before writing its
// reply. Entries older than an hour are pruned. Returns true when
// any note was in flight.
func (b *Bot) cancelInflight() bool {
	now := b.nowUnix()
	infl := map[string]int64{}
	_ = b.state.get("inflight_uids", &infl)
	live := []string{}
	for uid, ts := range infl {
		if now-ts < 3600 {
			live = append(live, uid)
		}
	}
	if len(live) == 0 {
		return false
	}
	canc := map[string]int64{}
	_ = b.state.get("cancelled", &canc)
	if canc == nil {
		canc = map[string]int64{}
	}
	for k, v := range canc {
		if now-v >= 3600 {
			delete(canc, k)
		}
	}
	for _, uid := range live {
		canc[uid] = now
	}
	_ = b.state.set("cancelled", canc)
	_ = b.state.set("inflight_uids", map[string]int64{})
	_ = b.SaveState()
	return true
}

// cancelAll is the reply-keyboard ❌ لغو and /cancel (Python
// bot.py:7671 and :8163): it clears the pending prompt, flags
// in-flight worker notes, and says "لغو شد ✅" when anything was
// pending or running, else "چیزی برای لغو نیست."
func (b *Bot) cancelAll(chatID int64) Reply {
	had := b.state.Pending() != ""
	if had {
		_ = b.SetPending("")
	}
	running := b.cancelInflight()
	if had || running {
		return textReply(chatID, shared.RLM+lang.T(b.Lang(), "common.cancelled"))
	}
	return textReply(chatID, shared.RLM+lang.T(b.Lang(), "common.nothing_to_cancel"))
}

// Dispatch routes one inbox record to a handler and returns the reply.
// A Deferred reply means the engine cannot answer: a Muse worker turn
// is needed (free text, worker-mediated app panels, games with Muse,
// queue-task execution, media the engine cannot see).
func (b *Bot) Dispatch(rec InboxRecord) Reply {
	b.curUpdateID = rec.UpdateID
	defer func() { b.curUpdateID = 0 }()
	t := strings.TrimSpace(rec.Text)
	chatID := rec.ChatID

	// Group sessions go to Muse: the engine only serves the owner.
	if strings.HasPrefix(rec.Session, "g") {
		return deferReply(chatID, "group-session")
	}

	// The reply-keyboard ❌ لغو / ❌ Cancel: intercepted before
	// the pending handlers (Python bot.py:7671), or the label
	// would be swallowed as the pending answer. English too
	// (v0.6.40): the keypad follows the language now.
	if t == "❌ لغو" || t == "❌ Cancel" {
		return b.cancelAll(chatID)
	}

	// ✏️ follow-up arming (v0.6.14): the button under a reply
	// arms the NEXT plain-text message as a sentence for that
	// reply. Any other input means the user changed their mind
	// — disarm silently. The tap itself re-arms (handled in
	// dispatchButton), and a stale arm expires like a pending
	// prompt (600 s).
	fu := b.pendingFollowUp()
	if fu != nil && b.nowUnix()-fu.TS > followUpExpiry {
		_ = b.clearPendingFollowUp()
		fu = nil
	}
	if fu != nil && !b.isFollowUpCandidate(t) && !strings.HasPrefix(t, "[دکمه] followup:") {
		_ = b.clearPendingFollowUp()
		fu = nil
	}

	// Worker-action buttons ("[دکمه] <action>").
	if strings.HasPrefix(t, "[دکمه] ") {
		reply := b.dispatchButton(chatID, strings.TrimPrefix(t, "[دکمه] "), rec.MessageID)
		// Engine answers to a tap edit the tapped message in
		// place (Python's edit()); Deferred replies and empty
		// markers (gm:noop) send nothing to edit. NoEdit replies
		// (a new event like the dice result) stay fresh sends.
		if rec.MessageID != 0 && !reply.Deferred && reply.Text != "" && !reply.NoEdit {
			reply.Edit = rec.MessageID
		}
		return reply
	}
	// Queue dispatch, cron run-now, panels, games, media: Muse work.
	if strings.HasPrefix(t, "[صف کار") || strings.HasPrefix(t, "[کرون:") ||
		strings.HasPrefix(t, "[پنل:") || strings.HasPrefix(t, "[پنل‌پاسخ:") ||
		strings.HasPrefix(t, "[بازی با Muse") ||
		strings.HasPrefix(t, "[photo") || strings.HasPrefix(t, "[voice") ||
		strings.HasPrefix(t, "[آلبوم") || strings.HasPrefix(t, "[video") ||
		strings.HasPrefix(t, "[document") || strings.HasPrefix(t, "[sticker") {
		return deferReply(chatID, "needs-worker")
	}
	// Old OpenBot relays.
	if strings.Contains(t, "ایجنت") && (strings.HasPrefix(t, "[به ایجنت") || strings.HasPrefix(t, "[ساخت ایجنت")) {
		return textReply(chatID, shared.RLM+lang.T(b.Lang(), "common.openbot_gone"))
	}

	// Pending-input answers (bot asked a follow-up question).
	// Python expires a pending prompt after 600 s: an old prompt
	// must not swallow the user's next free-text message.
	if pend := b.state.Pending(); pend != "" {
		if ts := b.state.PendingTS(); ts > 0 && b.nowUnix()-ts > 600 {
			_ = b.SetPending("")
			pend = ""
		}
		if pend != "" && !strings.HasPrefix(t, "/") && !strings.HasPrefix(t, "[") {
			// Answering a panel question instead of the armed
			// follow-up disarms it (v0.6.14).
			_ = b.clearPendingFollowUp()
			return b.dispatchPending(chatID, rec.Session, pend, t)
		}
	}

	// Persistent reply-keyboard labels route to commands, exactly
	// like typing them (Python's KB_TEXT_COMMANDS rewrite): a tap
	// used to defer to a slow worker turn. Pending answers win
	// (above), like Python's order.
	if cmd, ok := kbTextCommands[t]; ok {
		return b.dispatchCommand(chatID, rec.Session, "/"+cmd)
	}

	// Commands.
	if strings.HasPrefix(t, "/") {
		return b.dispatchCommand(chatID, rec.Session, t)
	}

	// Plain text: shortcut expansion, else an armed follow-up,
	// else Muse.
	if sc := b.shortcut(t); sc != "" {
		return b.dispatchCommand(chatID, rec.Session, sc)
	}
	// ✏️ follow-up (v0.6.14): the sentence belongs to the tapped
	// reply, not to a new question. The runner appends it to
	// that turn when still running; otherwise the RewriteText
	// carries the "[پیام تکمیلی …]" context into a new turn.
	if fu != nil && fu.ChatID == chatID && sameSession(fu.Session, rec.Session) {
		_ = b.clearPendingFollowUp()
		return Reply{ChatID: chatID, Deferred: true,
			DeferReason: "follow-up:" + strconv.FormatInt(fu.UpdateID, 10),
			RewriteText: followUpMarker(fu.Snippet, t), FollowUpUID: fu.UpdateID}
	}
	// Instant small-talk (v0.6.20): greetings, thanks,
	// farewells and "چطوری" are answered here in under a
	// second instead of waking a worker turn. Only exact
	// short matches qualify — anything longer, or a bare
	// confirmation like "باشه" (which may answer a question
	// Muse asked in prose), stays free text for Muse.
	if reply, ok := smallTalkReply(chatID, t); ok {
		return reply
	}
	// A reminder hidden in a sentence (v0.6.20): "فردا ساعت ۹
	// بهم یادآوری کن که ..." creates the reminder at once.
	// When the sentence has no parseable time the worker
	// handles it as free text instead of a guess; when the
	// store fails the same way.
	if secs, text, ok := reminders.ParseSentenceReminder(t, b.nowUnix()); ok {
		now := b.nowUnix()
		if id, err := b.Reminders.Add(text, now+secs, 0, ""); err == nil {
			return textReply(chatID, fmt.Sprintf("%s✅ یادآوری #%d برای %s ساخته شد: %s",
				shared.RLM, id, shared.Code(shared.TehranStr(now+secs, "%H:%M")), shared.Esc(text)))
		}
	}
	return deferReply(chatID, "free-text")
}

// smallTalkReplies are the exact short phrases answered
// instantly (v0.6.20, proposal 1): no worker turn, no ⏳ card.
var smallTalkReplies = map[string]string{
	"سلام":          "سلام! 👋",
	"درود":          "درود! 👋",
	"صبح بخیر":      "صبح بخیر! ☀️",
	"ظهر بخیر":      "ظهر بخیر! ☀️",
	"عصر بخیر":      "عصر بخیر! 🌇",
	"شب بخیر":       "شب بخیر! 🌙",
	"سلام چطوری":    "سلام! خوبم، ممنون — تو چطوری؟ 😊",
	"چطوری":         "خوبم، ممنون! تو چطوری؟ 😊",
	"خوبی":          "خوبم، ممنون! 🌹",
	"مرسی":          "خواهش می‌کنم! 🌹",
	"ممنون":         "خواهش می‌کنم! 🌹",
	"ممنونم":        "خواهش می‌کنم! 🌹",
	"خیلی ممنون":    "خواهش می‌کنم! 🌹",
	"تشکر":          "خواهش می‌کنم! 🌹",
	"دستت درد نکنه": "خواهش می‌کنم! 🌹",
	"خداحافظ":       "خداحافظ! 👋",
	"بای":           "بای! 👋",
	"خدانگهدار":     "خدانگهدار! 👋",
}

// smallTalkReply matches an exact short greeting/thanks (after
// collapsing spaces and stripping trailing punctuation).
func smallTalkReply(chatID int64, t string) (Reply, bool) {
	norm := strings.Trim(strings.Join(strings.Fields(t), " "), "!؟.?…")
	if norm == "" {
		return Reply{}, false
	}
	if text, ok := smallTalkReplies[norm]; ok {
		return textReply(chatID, shared.RLM+text), true
	}
	return Reply{}, false
}

// dispatchButton handles "[دکمه] <action>" taps. msgID is the
// tapped message's id (0 for non-tap records); dispatchCallback
// needs it for the native games' mid check.
func (b *Bot) dispatchButton(chatID int64, action string, msgID int64) Reply {
	// cancel:pending clears the pending question inline
	// (Python parity, bot.py:4928): tapping ❌ لغو must not
	// wait for a worker turn, or text typed meanwhile is
	// still consumed as the pending answer.
	if action == "cancel:pending" {
		if b.state.Pending() != "" {
			_ = b.SetPending("")
			return textReply(chatID, "❌ لغو شد")
		}
		return textReply(chatID, "چیزی برای لغو نیست")
	}
	// proactive_mute silences the suggestion cycle inline
	// (v0.6.27): a tap on the mute button under a suggestion
	// (or under the cycle's own announcement) must not wait
	// for a worker turn — it is a one-line state flip.
	if action == "proactive_mute" {
		cfg, _ := proactive.Load(b.Dir)
		cfg.Muted = true
		if err := proactive.Save(b.Dir, cfg); err != nil {
			return textReply(chatID, "نتونستم خاموشش کنم — دوباره بزن.")
		}
		return textReply(chatID, "🔇 پیشنهادهای فعالانه خاموش شد — با «پیشنهادها رو روشن کن» برمی‌گرده.")
	}
	// Live library callbacks (bot-local since v7.1): a tap on a
	// fresh library panel renders/sends/trashes the file. Only
	// OTHER lib_* strings are stale worker actions.
	if strings.HasPrefix(action, "lib_file:") || strings.HasPrefix(action, "lib_send:") ||
		strings.HasPrefix(action, "lib_del:") || strings.HasPrefix(action, "lib_delok:") {
		return b.dispatchCallback(chatID, action, msgID)
	}
	// Stale library buttons (v7.1 moved the library bot-local).
	if strings.HasPrefix(action, "lib_") {
		return textReply(chatID, panels.LegacyLibraryReply)
	}
	// cancel:<update_id> cancels the in-flight worker turn
	// (Python bot.py:4945): an unclaimed inbox note is deleted
	// outright so no worker ever runs; an already-claimed one is
	// flagged in state.cancelled and the worker stays silent.
	// Either way the user sees "❌ لغو شد" as a fresh message:
	// the old code answered with an empty reply, so the tap did
	// nothing visible and flush silently deleted the ⏳ instead.
	if strings.HasPrefix(action, "cancel:") {
		if id, err := strconv.ParseInt(strings.TrimPrefix(action, "cancel:"), 10, 64); err == nil {
			uid := strconv.FormatInt(id, 10)
			// The note is no longer in flight either way.
			infl := map[string]int64{}
			_ = b.state.get("inflight_uids", &infl)
			if _, ok := infl[uid]; ok {
				delete(infl, uid)
				_ = b.state.set("inflight_uids", infl)
				_ = b.SaveState()
			}
			if err := os.Remove(filepath.Join(b.Dir, "inbox", "msg-"+uid+".json")); err == nil {
				// Unclaimed: no worker will ever run; drop any
				// stale cancelled flag for it too.
				canc := map[string]int64{}
				_ = b.state.get("cancelled", &canc)
				delete(canc, uid)
				_ = b.state.set("cancelled", canc)
				_ = b.SaveState()
			} else {
				canc := map[string]int64{}
				_ = b.state.get("cancelled", &canc)
				if canc == nil {
					canc = map[string]int64{}
				}
				canc[uid] = b.nowUnix()
				_ = b.state.set("cancelled", canc)
				_ = b.SaveState()
			}
			return Reply{ChatID: chatID, Text: shared.RLM + "❌ لغو شد", ParseMode: "html", NoEdit: true}
		}
	}
	// ✏️ اضافه کردن جمله (v0.6.14): arm the next plain-text
	// message as a follow-up to the tapped reply (see
	// followup.go). Engine-handled at once — no worker turn.
	if strings.HasPrefix(action, "followup:") {
		return b.armFollowUp(chatID, action)
	}
	// Panel-pending actions (Python bot.py:6076): tapping e.g.
	// goal_rename:<id> sets pending "panel:<action>" HERE and
	// shows the prompt at once — the hook prompt tells the worker
	// "بات pending ست کرده", and dispatchPending rewrites the
	// user's answer as "[پنل‌پاسخ: <action>] ...". Deferring the
	// tap without setting pending left the answer with nowhere
	// to go (v0.6.13).
	if panels.ParseWorkerAction(action).Pending {
		if err := b.SetPending("panel:" + action); err == nil {
			return Reply{ChatID: chatID, Text: panels.PanelPendingPrompt(action), ParseMode: "html",
				Inline: panels.PendingKB.InlineKeyboard}
		}
	}
	// Worker-mediated actions (goals/feed/spaces/ideas/options/…),
	// Go-rewrite steps and game turns all need a Muse worker turn.
	if strings.HasPrefix(action, "gorewrite:") || strings.HasPrefix(action, "goal") ||
		strings.HasPrefix(action, "feed") || strings.HasPrefix(action, "space") ||
		strings.HasPrefix(action, "idea") || strings.HasPrefix(action, "opt:") ||
		strings.HasPrefix(action, "newgoal") || strings.HasPrefix(action, "newspace") ||
		strings.HasPrefix(action, "perm_") || strings.HasPrefix(action, "topic") ||
		strings.HasPrefix(action, "relay_") || strings.HasPrefix(action, "newtopic") ||
		strings.HasPrefix(action, "persona") || strings.HasPrefix(action, "sub_") ||
		strings.HasPrefix(action, "device:") || strings.HasPrefix(action, "cancel:") {
		return deferReply(chatID, "worker-action:"+action)
	}
	// Engine-handled button actions: menu navigation + task callbacks
	// arrive here only when sent as outbox action buttons.
	// Bare menu actions (dash/today/week/…) have local cases in
	// dispatchCallback — they must be routed, or every tap wakes a
	// worker turn instead of rendering instantly.
	switch {
	case action == "menu" || action == "cat:work" || action == "cat:sys" ||
		action == "cat:work:tasks" || action == "cat:work:daily" || action == "cat:work:notes" ||
		action == "cat:sys:health" || action == "cat:sys:files" || action == "cat:sys:settings" ||
		action == "cat:chats" || action == "app:menu" || action == "gm:menu" || action == "help" ||
		action == "lang" ||
		action == "dash" || action == "today" || action == "week" || action == "review" ||
		action == "digestpreview" ||
		action == "habits" || action == "focusstats" || action == "ar:list" ||
		action == "weekly" || action == "catchup" ||
		action == "sc:list" || action == "sc:new" ||
		action == "ses:list" || action == "ses:new" ||
		action == "srch:ask" || action == "sys:show" || action == "sys:doctor" || action == "sys:health" ||
		action == "tk:new" || action == "hb:new" ||
		action == "pj:new" || action == "qu:add" || action == "qu:start" ||
		action == "qu:pause" || action == "qu:clear" || action == "qu:clearok" ||
		action == "gm:hnew" || action == "app:newdoc" || action == "hi:file" ||
		action == "fl:hub" ||
		action == "grp:list" || action == "st:show" || action == "st:alerts" ||
		action == "nt:list" || action == "nt:new" || action == "nt:reads" ||
		action == "rd:list" || action == "fl:list" || action == "ex:send" ||
		action == "cr:list" || action == "cr:arch" || action == "cr:new" ||
		action == "br:show" || action == "br:up" || action == "app:library" ||
		action == "pro:mute" || action == "pro:unmute":
		return b.dispatchCallback(chatID, action, msgID)
	case strings.HasPrefix(action, "gm:") || strings.HasPrefix(action, "tk:") || strings.HasPrefix(action, "tsub:") ||
		strings.HasPrefix(action, "hb:") ||
		strings.HasPrefix(action, "rem:") || strings.HasPrefix(action, "pj:") ||
		strings.HasPrefix(action, "qu:") || strings.HasPrefix(action, "st:") ||
		strings.HasPrefix(action, "sc:") || strings.HasPrefix(action, "ses:") ||
		strings.HasPrefix(action, "sys:") || strings.HasPrefix(action, "hi:") ||
		strings.HasPrefix(action, "grp:") || strings.HasPrefix(action, "nt:") ||
		strings.HasPrefix(action, "rd:") || strings.HasPrefix(action, "fl:") ||
		strings.HasPrefix(action, "cr:") || strings.HasPrefix(action, "br:") ||
		strings.HasPrefix(action, "help:") || strings.HasPrefix(action, "app:") || strings.HasPrefix(action, "appfresh:") || strings.HasPrefix(action, "lang:"):
		return b.dispatchCallback(chatID, action, msgID)
	}
	return deferReply(chatID, "worker-action:"+action)
}

// dispatchCallback routes engine-handled button actions: menu
// navigation and the task/habit/reminder/project callbacks
// whose panels the modules can render. Everything else was already
// deferred by dispatchButton. msgID is the tapped message's id
// (native-game moves check the game was started on it).
func (b *Bot) dispatchCallback(chatID int64, action string, msgID int64) Reply {
	cb := panels.ParseCallback(action)
	now := b.nowUnix()
	if !cb.Known {
		return deferReply(chatID, "unknown-callback")
	}
	switch cb.Kind {
	case "menu":
		return menuReplyFor(chatID, b.Lang())
	case "help":
		return htmlReply(chatID, b.helpPage(0))
	case "lang":
		// /lang picker button (menu + settings) and the
		// lang:fa / lang:en switch buttons (v0.6.39).
		if cb.ID == "fa" || cb.ID == "en" {
			l := lang.Normalize(cb.ID)
			_ = b.SetLang(l)
			return langSetReply(chatID, l)
		}
		return langPickerReply(chatID, b.Lang())
	case "cat:work":
		return Reply{ChatID: chatID, Text: shared.RLM + "<b>" + lang.T(b.Lang(), "work.title") + "</b>\n" + lang.T(b.Lang(), "work.subtitle"), ParseMode: "html", Inline: workKeyboardFor(b.Lang())}
	case "cat:work:tasks":
		return Reply{ChatID: chatID, Text: shared.RLM + "<b>" + lang.T(b.Lang(), "work.tasks") + "</b>\n" + lang.T(b.Lang(), "work.tasks_sub"), ParseMode: "html", Inline: workTasksKeyboardFor(b.Lang())}
	case "cat:work:daily":
		return Reply{ChatID: chatID, Text: shared.RLM + "<b>" + lang.T(b.Lang(), "work.daily") + "</b>\n" + lang.T(b.Lang(), "work.daily_sub"), ParseMode: "html", Inline: workDailyKeyboardFor(b.Lang())}
	case "cat:work:notes":
		return Reply{ChatID: chatID, Text: shared.RLM + "<b>" + lang.T(b.Lang(), "work.notes") + "</b>\n" + lang.T(b.Lang(), "work.notes_sub"), ParseMode: "html", Inline: workNotesKeyboardFor(b.Lang())}
	case "cat:sys":
		return Reply{ChatID: chatID, Text: shared.RLM + "<b>" + lang.T(b.Lang(), "sys.title") + "</b>\n" + lang.T(b.Lang(), "sys.subtitle"), ParseMode: "html", Inline: sysKeyboardFor(b.Lang())}
	case "cat:sys:health":
		return Reply{ChatID: chatID, Text: shared.RLM + "<b>" + lang.T(b.Lang(), "sys.health") + "</b>\n" + lang.T(b.Lang(), "sys.health_sub"), ParseMode: "html", Inline: sysHealthKeyboardFor(b.Lang())}
	case "cat:sys:files":
		return Reply{ChatID: chatID, Text: shared.RLM + "<b>" + lang.T(b.Lang(), "sys.files") + "</b>\n" + lang.T(b.Lang(), "sys.files_sub"), ParseMode: "html", Inline: sysFilesKeyboardFor(b.Lang())}
	case "cat:sys:settings":
		return Reply{ChatID: chatID, Text: shared.RLM + "<b>" + lang.T(b.Lang(), "sys.settings") + "</b>\n" + lang.T(b.Lang(), "sys.settings_sub"), ParseMode: "html", Inline: sysSettingsKeyboardFor(b.Lang())}
	case "cat:chats":
		return Reply{ChatID: chatID, Text: shared.RLM + "<b>" + lang.T(b.Lang(), "chats.title") + "</b>\n" + lang.T(b.Lang(), "chats.subtitle"), ParseMode: "html", Inline: chatsKeyboardFor(b.Lang())}
	case "app:menu":
		return Reply{ChatID: chatID, Text: shared.RLM + "<b>" + lang.T(b.Lang(), "app.title") + "</b>\n" + lang.T(b.Lang(), "app.subtitle"), ParseMode: "html", Inline: appMenuKeyboardFor(b.Lang())}
	case "app:library":
		return htmlReply(chatID, b.libraryPanel())
	case "app:goals", "app:feed", "app:spaces", "app:ideas", "app:topics", "app:permissions":
		// App-menu taps: instant from cache when present, else
		// the worker renders it (same "[پنل: kind]" note as the
		// typed command — never a bare "[دکمه] app:<kind>").
		return b.servePanel(chatID, strings.TrimPrefix(cb.Kind, "app:"))
	case "app:dashboard":
		// The live dashboard renders instantly, like /status.
		return htmlReply(chatID, panels.Panel{Text: panels.DashboardText(b.dashboardInput()), Keyboard: panels.DashKBFor(b.Lang())})
	case "app:subscription", "app:devices", "app:settings":
		// Not cacheable: worker turn with the panel note.
		kind := strings.TrimPrefix(cb.Kind, "app:")
		return Reply{ChatID: chatID, Deferred: true, DeferReason: "panel:" + kind,
			RewriteText: "[پنل: " + kind + "]"}
	case "appfresh":
		// 🔄 تازه‌سازی: cacheable kinds re-render via the worker
		// (fresh data), the dashboard renders instantly here,
		// anything else keeps the old defer.
		if panels.CacheablePanels[cb.ID] {
			return Reply{ChatID: chatID, Deferred: true, DeferReason: "panel:" + cb.ID,
				RewriteText: "[پنل: " + cb.ID + "]"}
		}
		if cb.ID == "dashboard" {
			return htmlReply(chatID, panels.Panel{Text: panels.DashboardText(b.dashboardInput()), Keyboard: panels.DashKBFor(b.Lang())})
		}
		return deferReply(chatID, "callback-needs-worker:"+cb.Kind)
	case "gm:claude":
		// "بازی با Muse" taps (Python bot.py:5996): translate to
		// the hook §B trigger instead of deferring the opaque
		// "[دکمه] gm:claude:<game>" string.
		if name, ok := claudeGames[cb.ID]; ok {
			return Reply{ChatID: chatID, Deferred: true, DeferReason: "game:" + cb.ID,
				RewriteText: "[بازی با Muse: " + name + "] شروع کن"}
		}
		return deferReply(chatID, "callback-needs-worker:"+cb.Kind)
	case "lib_file":
		if p, ok := b.libraryDetail(cb.IDInt); ok {
			return htmlReply(chatID, p)
		}
		lp := b.libraryPanel()
		return Reply{ChatID: chatID, Text: shared.RLM + "لیست کتابخانه عوض شده؛ دوباره ببین 👇", ParseMode: "html", Inline: lp.Keyboard.InlineKeyboard}
	case "lib_send":
		ents := b.libraryEntries()
		if cb.IDInt >= 0 && cb.IDInt < len(ents) && ents[cb.IDInt].Path != "" {
			return Reply{ChatID: chatID, Text: "<b>📄 " + shared.Esc(filepath.Base(ents[cb.IDInt].Path)) + "</b>", ParseMode: "html", File: ents[cb.IDInt].Path, NoEdit: true}
		}
		lp := b.libraryPanel()
		return Reply{ChatID: chatID, Text: shared.RLM + "این فایل دیگه نیست؛ لیست تازه 👇", ParseMode: "html", Inline: lp.Keyboard.InlineKeyboard}
	case "lib_del":
		ents := b.libraryEntries()
		name := "؟"
		if cb.IDInt >= 0 && cb.IDInt < len(ents) {
			name = filepath.Base(ents[cb.IDInt].Path)
		}
		return Reply{ChatID: chatID, Text: fmt.Sprintf("%sفایل %s حذف بشه؟\nمی‌ره توی سطل زبالهٔ بریج و قابل بازیابیه.", shared.RLM, shared.Code(shared.Esc(name))), ParseMode: "html",
			Inline: confirmKB("🗑 بله، حذف کن", fmt.Sprintf("lib_delok:%d", cb.IDInt), fmt.Sprintf("lib_file:%d", cb.IDInt))}
	case "lib_delok":
		note := ""
		if dest := b.libraryDelete(cb.IDInt); dest != "" {
			home, _ := os.UserHomeDir()
			note = "🗑 فایل به سطل زباله رفت:\n" + shared.Code(shared.Esc(strings.ReplaceAll(dest, home, "~"))) + "\n\n"
		} else {
			note = "⚠️ حذف ناموفق بود.\n\n"
		}
		lp := b.libraryPanel()
		return Reply{ChatID: chatID, Text: note + lp.Text, ParseMode: "html", Inline: lp.Keyboard.InlineKeyboard}
	case "dash":
		return htmlReply(chatID, panels.Panel{Text: panels.DashboardText(b.dashboardInput()), Keyboard: panels.DashKBFor(b.Lang())})
	case "today":
		return htmlReply(chatID, digest.TodayPanel(b.todayInput(now)))
	case "digestpreview":
		// Preview of tomorrow morning's digest (v0.6.22): the
		// same Today panel, a day ahead.
		p := digest.TodayPanel(b.todayInput(now + 86400))
		p.Text = "🔍 <b>پیش‌نمایش دیجست صبح فردا</b>\n" + p.Text
		return htmlReply(chatID, p)
	case "week":
		return htmlReply(chatID, digest.WeekPanel(b.weekInput(now)))
	case "review":
		// Alias (v0.6.18 merge): /review's content now lives in
		// the Today panel; the old button/command still works.
		return htmlReply(chatID, digest.TodayPanel(b.todayInput(now)))
	case "fl:hub":
		return htmlReply(chatID, b.filesHubPanel())
	case "habits":
		items, _ := b.Habits.Items()
		return htmlReply(chatID, habits.Panel(items, now))
	case "focusstats":
		sessions, _ := b.Focus.Load()
		return htmlReply(chatID, digest.FocusStatsPanel(sessions, now))
	case "ar:list":
		items := b.Archive.Items()
		kb := [][]panels.Button{}
		for _, t := range items {
			if len(kb) >= 10 {
				break
			}
			kb = append(kb, []panels.Button{{Text: fmt.Sprintf("↩️ بازگردانی #%d", t.ID), CallbackData: fmt.Sprintf("tk:restore:%d", t.ID)}})
		}
		r := textReply(chatID, b.archiveListText())
		r.Inline = kb
		return r
	case "gm:noop":
		// Dead cell / revealed minesweeper cell / already-guessed
		// hangman letter: Python answered silently — no message,
		// no worker turn.
		return Reply{ChatID: chatID}
	case "tk:restore":
		if cb.IDInt > 0 {
			if err := b.Tasks.Restore(b.Archive, cb.IDInt); err == nil {
				return textReply(chatID, fmt.Sprintf("%s✅ تسک #%d بازگردانی شد.", shared.RLM, cb.IDInt))
			}
		}
		return textReply(chatID, shared.RLM+"تسک بایگانی‌شده پیدا نشد.")
	case "qu:show", "qu:list":
		// qu:list is an alias: old clear-confirm buttons carry
		// it (Python's was qu:show; the Go button is fixed below
		// too, but stale messages still send qu:list).
		return htmlReply(chatID, digest.QueuePanel(digest.QueueInput{
			Lang:        string(b.Lang()),
			QueueActive: b.state.QueueActive(), Tasks: b.taskViews(),
			Projects: b.projectList(), Now: now,
		}))
	case "tk:list":
		return htmlReply(chatID, panels.TasksPanel(b.panelTasks(), b.projectNames(), "", b.activeProjectID(), b.state.QueueActive(), now, b.Lang()))
	case "pj:list":
		return htmlReply(chatID, projects.Panel(b.projectList(), b.activeProjectID(),
			b.progressMap(), b.runningByProject(), b.queuedByProject(), now))
	case "rem:list":
		items, _ := b.Reminders.Load()
		return htmlReply(chatID, reminders.Panel(items))
	case "gm:menu":
		return htmlReply(chatID, panels.GamesMenuPanelFor(b.gamesSummary(), b.Lang()))
	case "gm:stats":
		return htmlReply(chatID, panels.CGamesStatsPanelFor(b.Games, b.Lang()))
	case "tk:show":
		return b.cmdTaskDetail(chatID, strconv.Itoa(cb.IDInt), now)
	case "tk:done":
		if cb.IDInt > 0 {
			if _, err := b.Tasks.Complete(cb.IDInt, time.Unix(now, 0)); err == nil {
				// TaskDone on the reply lets the runner advance
				// this lane NOW (TaskDone + dispatch next);
				// without it the lane idled until the 60s
				// watchdog tick.
				r := htmlReply(chatID, panels.TasksPanel(b.panelTasks(), b.projectNames(), "", b.activeProjectID(), b.state.QueueActive(), now, b.Lang()))
				r.TaskDone = cb.IDInt
				return r
			}
		}
		return textReply(chatID, shared.RLM+"تسک پیدا نشد.")
	case "tk:pri":
		if cb.IDInt > 0 {
			pri := tasks.PriorityNormal
			switch strings.ToLower(cb.Verb) {
			case "high", "بالا":
				pri = tasks.PriorityHigh
			case "low", "کم":
				pri = tasks.PriorityLow
			}
			_ = b.Tasks.SetPriority(cb.IDInt, pri)
			return b.cmdTaskDetail(chatID, strconv.Itoa(cb.IDInt), now)
		}
	case "tk:due":
		if cb.IDInt > 0 {
			if due, tok := tasks.ParseDueToken(cb.Verb, now); tok != tasks.DueNone {
				_ = b.Tasks.SetDue(cb.IDInt, due)
				return b.cmdTaskDetail(chatID, strconv.Itoa(cb.IDInt), now)
			}
		}
	case "tk:rep":
		if cb.IDInt > 0 {
			if rep := tasks.ParseRepeatToken(cb.Verb); rep != "" {
				if rep == "clear" {
					rep = ""
				}
				_ = b.Tasks.SetRepeat(cb.IDInt, rep)
				return b.cmdTaskDetail(chatID, strconv.Itoa(cb.IDInt), now)
			}
		}
	case "tk:pin":
		if cb.IDInt > 0 {
			_, _ = b.Tasks.TogglePin(cb.IDInt)
			return b.cmdTaskDetail(chatID, strconv.Itoa(cb.IDInt), now)
		}
	case "tsub":
		if cb.IDInt > 0 && cb.VerbInt >= 0 {
			_, _ = b.Tasks.ToggleSubtask(cb.IDInt, cb.VerbInt)
			return b.cmdTaskDetail(chatID, strconv.Itoa(cb.IDInt), now)
		}
	case "hb:done":
		if cb.IDInt > 0 {
			_, _, _ = b.Habits.Toggle(cb.IDInt, now)
			items, _ := b.Habits.Items()
			return htmlReply(chatID, habits.Panel(items, now))
		}
	case "rem:snz":
		// Snooze buttons on a fired reminder (rem:snz:<key>:<mins>):
		// re-add the reminder after the delay, locally — the tap
		// used to defer to a worker turn with no handler for it.
		reg := &reminders.SnoozeRegistry{Path: filepath.Join(b.Dir, "snooze.json")}
		if id, ok, err := reminders.Snooze(b.Reminders, reg, action, now); err == nil && ok {
			_, mins, _ := reminders.ParseSnoozeCallback(action)
			return textReply(chatID, fmt.Sprintf("%s⏰ یادآوری #%d %d دقیقه دیگه دوباره یادآوری می‌شه.", shared.RLM, id, mins))
		}
		return textReply(chatID, shared.RLM+"این یادآوری دیگه برای اسنوز نیست.")
	case "pj:show":
		if cb.IDInt > 0 {
			return b.cmdProject(chatID, strconv.Itoa(cb.IDInt), now)
		}
	// --- weekly / catchup: aliases to the merged Week panel ----
	case "weekly":
		return htmlReply(chatID, digest.WeekPanel(b.weekInput(now)))
	case "catchup":
		return htmlReply(chatID, digest.WeekPanel(b.weekInput(now)))
	// --- shortcuts ----------------------------------------------------
	case "sc:list":
		return htmlReply(chatID, b.shortcutsPanel())
	case "sc:new":
		return b.pendingPrompt(chatID, "newshortcut", "<b>⚡ میان‌بر جدید</b>",
			"به این شکل بنویس و بفرست: "+shared.Code("نام متن")+"\nمثال: "+shared.Code("صبح /today"))
	case "sc:del":
		if cb.IDInt >= 0 {
			d := b.loadShortcuts()
			if cb.IDInt < len(d.Items) {
				d.Items = append(d.Items[:cb.IDInt], d.Items[cb.IDInt+1:]...)
				b.saveShortcuts(d)
			}
		}
		return htmlReply(chatID, b.shortcutsPanel())
	// --- sessions -----------------------------------------------------
	case "ses:list":
		return htmlReply(chatID, b.sessionsPanel())
	case "ses:new":
		return b.pendingPrompt(chatID, "newchat", "<b>💬 چت جدید</b>", "اسم این چت رو بنویس و بفرست 👇")
	case "ses:switch":
		d := b.loadSessions()
		for _, s := range d.Sessions {
			if s.ID == cb.ID {
				d.Current = s.ID
				break
			}
		}
		b.saveSessions(d)
		return htmlReply(chatID, b.sessionsPanel())
	case "ses:delask":
		return Reply{ChatID: chatID, Text: fmt.Sprintf("%sچت «<b>%s</b>» حذف بشه؟\nسابقه‌اش هم پاک می‌شه.", shared.RLM, shared.Esc(b.sessionTitle(cb.ID))), ParseMode: "html",
			Inline: confirmKB("🗑 بله، حذف کن", "ses:delyes:"+cb.ID, "ses:list")}
	case "ses:delyes":
		d := b.loadSessions()
		kept := make([]sessionEntry, 0, len(d.Sessions))
		for _, s := range d.Sessions {
			if s.ID != cb.ID {
				kept = append(kept, s)
			}
		}
		d.Sessions = kept
		if d.Current == cb.ID {
			d.Current = "main"
		}
		b.saveSessions(d)
		return htmlReply(chatID, b.sessionsPanel())
	case "ses:ren":
		return b.pendingPrompt(chatID, "sesren:"+cb.ID, "<b>✏️ نام تازهٔ چت</b>", "اسم جدید رو بنویس و بفرست 👇")
	// --- search / system / settings -----------------------------------
	case "srch:ask":
		return b.pendingPrompt(chatID, "search", "<b>🔎 جست‌وجو</b>", "چی رو بگردم؟ بنویس و بفرست 👇")
	case "sys:show":
		return b.cmdSystem(chatID)
	case "sys:queue":
		return b.cmdQueue(chatID)
	case "sys:doctor":
		return htmlReply(chatID, b.doctorPanel(now))
	case "sys:health":
		return htmlReply(chatID, b.healthPanel(now))
	case "pro:mute", "pro:unmute":
		// Inline toggle for the /proactive panel (v0.6.34): a
		// one-line state flip, like proactive_mute in
		// dispatchButton — no worker turn needed.
		cfg, _ := proactive.Load(b.Dir)
		cfg.Muted = cb.Kind == "pro:mute"
		if err := proactive.Save(b.Dir, cfg); err != nil {
			return textReply(chatID, "نتونستم عوضش کنم — دوباره بزن.")
		}
		return b.cmdProactive(chatID)
	case "sys:backup":
		return b.cmdBackup(chatID)
	case "sys:backup_cancel":
		// Backups run synchronously in the engine: there is no
		// in-flight backup to cancel (Python's async ack carried
		// this button; a stale tap just says so).
		return textReply(chatID, shared.RLM+"بک‌آپی در حال اجرا نیست.")
	case "sys:logs":
		return b.cmdLogs(chatID)
	case "sys:speed":
		return b.cmdSpeed(chatID)
	case "sys:cleanup":
		return b.cmdCleanup(chatID, now)
	case "sys:restart_bridge":
		// Two-step like Python (v7.10): a stray tap must not
		// restart the live process.
		return Reply{ChatID: chatID, Text: shared.RLM + "پل تلگرام ری‌استارت بشه؟ چند ثانیه قطع می‌شه و خودش برمی‌گرده.", ParseMode: "html",
			Inline: confirmKB("♻️ بله، ری‌استارت کن", "sys:restart_bridgeok", "sys:show")}
	case "sys:restart_bridgeok":
		if b.restartBridge != nil {
			// The ack edit must reach Telegram before the
			// process dies: flush runs every second, restart in 3.
			rb := b.restartBridge
			go func() {
				time.Sleep(3 * time.Second)
				rb()
			}()
		}
		return textReply(chatID, shared.RLM+"🔄 دارم پل تلگرام رو ری‌استارت می‌کنم؛ چند ثانیه دیگه برمی‌گرده…")
	case "st:show":
		return htmlReply(chatID, b.settingsPanel())
	case "st:alerts":
		return htmlReply(chatID, b.toggleAlerts())
	case "st:q":
		return htmlReply(chatID, b.setQuiet(cb.ID))
	// --- new entries (pending prompts) --------------------------------
	case "tk:new":
		return b.pendingPrompt(chatID, "newtask", "<b>📋 تسک جدید</b>", "متن تسک رو بنویس و بفرست 👇")
	case "hb:new":
		return b.pendingPrompt(chatID, "newhabit", "<b>🔁 عادت جدید</b>", "اسم عادت رو بنویس و بفرست 👇")
	case "pj:new":
		return b.pendingPrompt(chatID, "newproject", "<b>🗂 پروژهٔ جدید</b>", "اسم پروژه رو بنویس و بفرست 👇")
	case "qu:add":
		return b.pendingPrompt(chatID, "newqueue", "<b>📋 افزودن کار به صف</b>", "متن کار رو بنویس و بفرست 👇")
	case "app:newdoc":
		return b.pendingPrompt(chatID, "panel:newdoc", "<b>📄 سند جدید</b>", "چی توش بنویسم؟ بنویس و بفرست 👇")
	// --- history --------------------------------------------------------
	case "hi:file":
		tp := filepath.Join(b.Dir, "transcript.md")
		if info, err := os.Stat(tp); err == nil && info.Size() > 0 {
			return Reply{ChatID: chatID, Text: "<b>🗂 سابقه کامل این چت</b>", ParseMode: "html", File: tp}
		}
		return textReply(chatID, shared.RLM+"برای این چت هنوز سابقه‌ای ثبت نشده.")
	case "hi:page":
		return htmlReply(chatID, b.historyPage(cb.IDInt))
	case "help:pg":
		return htmlReply(chatID, b.helpPage(cb.IDInt))
	// --- tasks ----------------------------------------------------------
	case "tk:del":
		if cb.IDInt > 0 {
			text := ""
			if t := b.Tasks.Get(cb.IDInt); t != nil {
				text = t.Text
			}
			return Reply{ChatID: chatID, Text: fmt.Sprintf("%sتسک %s حذف بشه؟\n%s", shared.RLM, shared.Code(fmt.Sprintf("#%d", cb.IDInt)), shared.Esc(text)), ParseMode: "html",
				Inline: confirmKB("🗑 بله، حذف کن", fmt.Sprintf("tk:delok:%d", cb.IDInt), "tk:list")}
		}
	case "tk:delok":
		if cb.IDInt > 0 {
			_, _ = b.Tasks.Delete(cb.IDInt)
		}
		return htmlReply(chatID, panels.TasksPanel(b.panelTasks(), b.projectNames(), "", b.activeProjectID(), b.state.QueueActive(), now, b.Lang()))
	case "tk:queue":
		if cb.IDInt > 0 {
			if err := b.Tasks.Enqueue(cb.IDInt); err == nil {
				return b.queueKickReply(chatID, now)
			}
			return b.cmdTaskDetail(chatID, strconv.Itoa(cb.IDInt), now)
		}
	case "tk:run":
		// "▶️ اجرا" on a task: the worker runs it (Python drops
		// "[تسک #N را اجرا کن] <text>" and edits ⏳). The engine
		// defers with the same rewritten text so the worker sees
		// the task, not a bare button action it cannot interpret.
		if cb.IDInt > 0 {
			if t := b.Tasks.Get(cb.IDInt); t != nil {
				return Reply{ChatID: chatID, Deferred: true, DeferReason: "task-run",
					RewriteText: fmt.Sprintf("[تسک #%d را اجرا کن] %s", t.ID, t.Text)}
			}
		}
		return textReply(chatID, shared.RLM+"تسک پیدا نشد.")
	case "tk:proj":
		project := cb.ID
		if project == "all" {
			project = ""
		}
		return htmlReply(chatID, panels.TasksPanel(b.panelTasks(), b.projectNames(), project, b.activeProjectID(), b.state.QueueActive(), now, b.Lang()))
	// --- queue ----------------------------------------------------------
	case "qu:start":
		_ = b.setQueueActive(true)
		return b.queueKickReply(chatID, now)
	case "qu:pause":
		_ = b.setQueueActive(false)
		return htmlReply(chatID, b.queuePanel(now))
	case "qu:clear":
		return Reply{ChatID: chatID, Text: shared.RLM + "همهٔ تسک‌های صف‌رفته پاک بشن؟",
			ParseMode: "html", Inline: confirmKB("🗑 بله، خالی کن", "qu:clearok", "qu:show")}
	case "qu:clearok":
		_, _ = b.Tasks.ClearQueue()
		return htmlReply(chatID, b.queuePanel(now))
	case "qu:up":
		if cb.IDInt > 0 {
			_ = b.Tasks.MoveToFront(cb.IDInt)
		}
		return htmlReply(chatID, b.queuePanel(now))
	case "qu:rm":
		if cb.IDInt > 0 {
			_ = b.Tasks.RemoveFromQueue(cb.IDInt)
		}
		return htmlReply(chatID, b.queuePanel(now))
	// --- reminders / habits (delete = confirm first) -------
	case "rem:del":
		if cb.IDInt > 0 {
			label := ""
			if items, err := b.Reminders.Load(); err == nil {
				for _, r := range items {
					if r.ID == cb.IDInt {
						label = r.Text
						break
					}
				}
			}
			return Reply{ChatID: chatID, Text: fmt.Sprintf("%sیادآوری %s حذف بشه؟\n%s", shared.RLM, shared.Code(fmt.Sprintf("#%d", cb.IDInt)), shared.Esc(label)), ParseMode: "html",
				Inline: confirmKB("🗑 بله، حذف کن", fmt.Sprintf("rem:delok:%d", cb.IDInt), "rem:list")}
		}
	case "rem:delok":
		if cb.IDInt > 0 {
			_, _ = b.Reminders.Delete(cb.IDInt)
		}
		items, _ := b.Reminders.Load()
		return htmlReply(chatID, reminders.Panel(items))
	case "hb:del":
		if cb.IDInt > 0 {
			name := ""
			if items, err := b.Habits.Items(); err == nil {
				for _, h := range items {
					if h.ID == cb.IDInt {
						name = h.Name
						break
					}
				}
			}
			return Reply{ChatID: chatID, Text: fmt.Sprintf("%sعادت «<b>%s</b>» حذف بشه؟", shared.RLM, shared.Esc(name)), ParseMode: "html",
				Inline: confirmKB("🗑 بله، حذف کن", fmt.Sprintf("hb:delok:%d", cb.IDInt), "habits")}
		}
	case "hb:delok":
		if cb.IDInt > 0 {
			_, _ = b.Habits.Delete(cb.IDInt)
		}
		items, _ := b.Habits.Items()
		return htmlReply(chatID, habits.Panel(items, now))
	// --- projects -------------------------------------------------------
	case "pj:act":
		if cb.IDInt > 0 {
			_, _ = b.Projects.SetActive(cb.IDInt)
		}
		return b.projectDetail(chatID, int64(cb.IDInt), now)
	case "pj:qstart":
		if cb.IDInt > 0 {
			_, _ = b.Projects.SetQueueActive(cb.IDInt, true)
		}
		r := b.projectDetail(chatID, int64(cb.IDInt), now)
		r.QueueKick = true
		return r
	case "pj:qpause":
		if cb.IDInt > 0 {
			_, _ = b.Projects.SetQueueActive(cb.IDInt, false)
		}
		return b.projectDetail(chatID, int64(cb.IDInt), now)
	case "pj:arch":
		if cb.IDInt > 0 {
			_, _ = b.Projects.SetStatus(cb.IDInt, projects.StatusArchived)
		}
		return b.projectsPanel(chatID, now)
	case "pj:unarch":
		if cb.IDInt > 0 {
			_, _ = b.Projects.SetStatus(cb.IDInt, projects.StatusActive)
		}
		return b.projectsPanel(chatID, now)
	case "pj:del":
		if cb.IDInt > 0 {
			name := ""
			if p, err := b.Projects.ByID(cb.IDInt); err == nil && p != nil {
				name = p.Name
			}
			return Reply{ChatID: chatID, Text: fmt.Sprintf("%sپروژهٔ «<b>%s</b>» حذف بشه؟\nتسک‌هاش بی‌پروژه می‌شن.", shared.RLM, shared.Esc(name)), ParseMode: "html",
				Inline: confirmKB("🗑 بله، حذف کن", fmt.Sprintf("pj:delok:%d", cb.IDInt), fmt.Sprintf("pj:show:%d", cb.IDInt))}
		}
	case "pj:delok":
		if cb.IDInt > 0 {
			_, _ = b.Projects.Delete(cb.IDInt)
		}
		return b.projectsPanel(chatID, now)
	case "pj:msdone":
		if cb.IDInt > 0 {
			_, _ = b.Projects.ToggleMilestone(cb.IDInt, cb.VerbInt)
		}
		return b.projectDetail(chatID, int64(cb.IDInt), now)
	case "pj:msdel":
		if cb.IDInt > 0 {
			_, _ = b.Projects.DeleteMilestone(cb.IDInt, cb.VerbInt)
		}
		return b.projectDetail(chatID, int64(cb.IDInt), now)
	case "pj:ndel":
		if cb.IDInt > 0 {
			return Reply{ChatID: chatID, Text: shared.RLM + "این یادداشت حذف بشه؟",
				ParseMode: "html", Inline: confirmKB("🗑 بله، حذف کن", fmt.Sprintf("pj:ndelok:%d:%d", cb.IDInt, cb.VerbInt), fmt.Sprintf("pj:show:%d", cb.IDInt))}
		}
	case "pj:ndelok":
		if cb.IDInt > 0 {
			_, _ = b.Projects.DeleteNote(cb.IDInt, cb.VerbInt)
		}
		return b.projectDetail(chatID, int64(cb.IDInt), now)
	case "pj:ren":
		return b.pendingPrompt(chatID, fmt.Sprintf("pjren:%d", cb.IDInt), "<b>✏️ نام تازهٔ پروژه</b>", "اسم جدید رو بنویس و بفرست 👇")
	case "pj:desc":
		return b.pendingPrompt(chatID, fmt.Sprintf("pjdesc:%d", cb.IDInt), "<b>📝 توضیح پروژه</b>", "توضیح تازه رو بنویس و بفرست 👇")
	case "pj:st":
		if cb.IDInt > 0 {
			switch cb.Verb {
			case "active", "paused", "done":
				_, _ = b.Projects.SetStatus(cb.IDInt, cb.Verb)
			}
			return b.projectDetail(chatID, int64(cb.IDInt), now)
		}
	case "pj:ms":
		return b.pendingPrompt(chatID, fmt.Sprintf("pjms:%d", cb.IDInt), "<b>🎯 مایل‌استون جدید</b>", "متن مایل‌استون رو بنویس و بفرست 👇")
	case "pj:note":
		return b.pendingPrompt(chatID, fmt.Sprintf("pjnote:%d", cb.IDInt), "<b>📝 یادداشت تازه</b>", "متن یادداشت رو بنویس و بفرست 👇")
	case "pj:up":
		// "⬆️ بالاتر" / "⬇️ پایین‌تر" on the project detail panel
		// (Python's move_project): swap order with the neighbour
		// and re-render the projects list.
		if cb.IDInt > 0 {
			_, _ = b.Projects.Move(cb.IDInt, -1)
		}
		return b.projectsPanel(chatID, now)
	case "pj:down":
		if cb.IDInt > 0 {
			_, _ = b.Projects.Move(cb.IDInt, 1)
		}
		return b.projectsPanel(chatID, now)
	// --- native games: only حدس کلمه remains (v0.6.18 merge) ----
	case "gm:hnew":
		return b.hangmanNew(chatID, msgID)
	case "gm:hg":
		return b.hangmanGuess(chatID, cb.ID, cb.Verb)
	case "gm:quit":
		return b.quitGame(chatID, cb.ID)
	// --- groups ---------------------------------------------------------
	case "grp:list":
		return htmlReply(chatID, b.groupsPanel())
	case "grp:show":
		if p, ok := b.groupDetail(int64(cb.IDInt)); ok {
			return htmlReply(chatID, p)
		}
		return htmlReply(chatID, b.groupsPanel())
	case "grp:trig":
		if cb.IDInt != 0 {
			if _, ok := panels.GroupTriggers[cb.Verb]; ok {
				d := b.loadGroups()
				key := strconv.FormatInt(int64(cb.IDInt), 10)
				if g, ok := d.Groups[key]; ok {
					g.Trigger = cb.Verb
					d.Groups[key] = g
					b.saveGroups(d)
				}
			}
		}
		if p, ok := b.groupDetail(int64(cb.IDInt)); ok {
			return htmlReply(chatID, p)
		}
		return htmlReply(chatID, b.groupsPanel())
	case "grp:aud":
		if cb.IDInt != 0 {
			if _, ok := panels.GroupAudiences[cb.Verb]; ok {
				d := b.loadGroups()
				key := strconv.FormatInt(int64(cb.IDInt), 10)
				if g, ok := d.Groups[key]; ok {
					g.Audience = cb.Verb
					d.Groups[key] = g
					b.saveGroups(d)
				}
			}
		}
		if p, ok := b.groupDetail(int64(cb.IDInt)); ok {
			return htmlReply(chatID, p)
		}
		return htmlReply(chatID, b.groupsPanel())
	case "grp:toggle":
		if cb.IDInt != 0 {
			d := b.loadGroups()
			key := strconv.FormatInt(int64(cb.IDInt), 10)
			if g, ok := d.Groups[key]; ok {
				enabled := true
				if g.Enabled != nil {
					enabled = *g.Enabled
				}
				enabled = !enabled
				g.Enabled = &enabled
				d.Groups[key] = g
				b.saveGroups(d)
			}
		}
		if p, ok := b.groupDetail(int64(cb.IDInt)); ok {
			return htmlReply(chatID, p)
		}
		return htmlReply(chatID, b.groupsPanel())
	case "grp:del":
		if cb.IDInt != 0 {
			return Reply{ChatID: chatID, Text: shared.RLM + "این گروه از لیست حذف بشه؟\n(پیام‌هاش دیگه به Muse نمی‌رسه)",
				ParseMode: "html", Inline: confirmKB("🗑 بله، حذف کن", fmt.Sprintf("grp:delok:%d", cb.IDInt), fmt.Sprintf("grp:show:%d", cb.IDInt))}
		}
	case "grp:delok":
		if cb.IDInt != 0 {
			d := b.loadGroups()
			delete(d.Groups, strconv.FormatInt(int64(cb.IDInt), 10))
			b.saveGroups(d)
		}
		return htmlReply(chatID, b.groupsPanel())
	// --- notes / reads / files / export / browse / crons --------
	// v0.6.12: these panels already rendered buttons, but their
	// callbacks had no case here — every tap fell through to a
	// full worker wake ("callback-needs-worker") for work the
	// engine can answer instantly. Wired to the local panels.
	case "nt:list":
		return htmlReply(chatID, b.notesPanel(""))
	case "nt:new":
		return b.pendingPrompt(chatID, "newnote", "<b>📝 یادداشت جدید</b>", "متن یادداشت رو بنویس و بفرست 👇")
	case "nt:reads":
		return htmlReply(chatID, b.notesReadsPanel())
	case "nt:pin":
		if cb.IDInt > 0 {
			d := b.loadNotes()
			for i := range d.Items {
				if d.Items[i].ID == cb.IDInt {
					d.Items[i].Pinned = !d.Items[i].Pinned
				}
			}
			b.saveNotes(d)
		}
		return htmlReply(chatID, b.notesPanel(""))
	case "nt:del":
		if cb.IDInt > 0 {
			return Reply{ChatID: chatID, Text: fmt.Sprintf("%sیادداشت %s حذف بشه؟", shared.RLM, shared.Code(fmt.Sprintf("#%d", cb.IDInt))), ParseMode: "html",
				Inline: confirmKB("🗑 بله، حذف کن", fmt.Sprintf("nt:delok:%d", cb.IDInt), "nt:list")}
		}
	case "nt:delok":
		if cb.IDInt > 0 {
			d := b.loadNotes()
			kept := d.Items[:0]
			for _, n := range d.Items {
				if n.ID != cb.IDInt {
					kept = append(kept, n)
				}
			}
			d.Items = kept
			b.saveNotes(d)
		}
		return htmlReply(chatID, b.notesPanel(""))
	case "nt:tag":
		return htmlReply(chatID, b.notesPanel(cb.ID))
	case "rd:list":
		return htmlReply(chatID, b.readsPanel())
	case "rd:done":
		if cb.IDInt > 0 {
			d := b.loadReads()
			for i := range d.Items {
				if d.Items[i].ID == cb.IDInt {
					d.Items[i].Done = true
				}
			}
			b.saveReads(d)
		}
		return htmlReply(chatID, b.readsPanel())
	case "rd:del":
		if cb.IDInt > 0 {
			d := b.loadReads()
			kept := d.Items[:0]
			for _, r := range d.Items {
				if r.ID != cb.IDInt {
					kept = append(kept, r)
				}
			}
			d.Items = kept
			b.saveReads(d)
		}
		return htmlReply(chatID, b.readsPanel())
	case "fl:list":
		return htmlReply(chatID, b.filesPanel())
	case "fl:send":
		if name := b.fileByIndex(cbIndex(cb.ID)); name != "" {
			return Reply{ChatID: chatID, Text: "<b>📄 " + shared.Esc(name) + "</b>", ParseMode: "html",
				File: filepath.Join(b.Dir, "files", name), NoEdit: true}
		}
		return htmlReply(chatID, b.filesPanel())
	case "fl:del":
		if name := b.fileByIndex(cbIndex(cb.ID)); name != "" {
			return Reply{ChatID: chatID, Text: fmt.Sprintf("%sفایل %s حذف بشه؟\nمی‌ره توی سطل زبالهٔ بریج و قابل بازیابیه.", shared.RLM, shared.Code(shared.Esc(name))), ParseMode: "html",
				Inline: confirmKB("🗑 بله، حذف کن", fmt.Sprintf("fl:delok:%s", cb.ID), "fl:list")}
		}
	case "fl:delok":
		if name := b.fileByIndex(cbIndex(cb.ID)); name != "" {
			_ = os.MkdirAll(filepath.Join(b.Dir, "trash"), 0o755)
			_ = os.Rename(filepath.Join(b.Dir, "files", name),
				filepath.Join(b.Dir, "trash", fmt.Sprintf("%d-%s", b.nowUnix(), name)))
		}
		return htmlReply(chatID, b.filesPanel())
	case "ex:send":
		if path, err := b.buildExport(); err == nil {
			return Reply{ChatID: chatID, Text: "📤 خروجی کامل آماده شد.", ParseMode: "html", File: path, NoEdit: true}
		}
		return textReply(chatID, shared.RLM+"ساخت خروجی ناموفق بود.")
	case "br:show":
		return htmlReply(chatID, b.browsePanel(chatID))
	case "br:up":
		st := b.loadBrowseState(chatID)
		st.Path = filepath.Dir(st.Path)
		if st.Path == "." {
			st.Path = ""
		}
		st.Page = 0
		b.saveBrowseState(chatID, st)
		return htmlReply(chatID, b.browsePanel(chatID))
	case "br:pg":
		st := b.loadBrowseState(chatID)
		if cb.IDInt >= 0 {
			st.Page = cb.IDInt
		}
		b.saveBrowseState(chatID, st)
		return htmlReply(chatID, b.browsePanel(chatID))
	case "br:d":
		if p, name, isDir, ok := b.browseEntry(chatID, cb.IDInt); ok && isDir {
			_ = p
			st := b.loadBrowseState(chatID)
			if st.Path == "" {
				st.Path = name
			} else {
				st.Path = st.Path + "/" + name
			}
			st.Page = 0
			b.saveBrowseState(chatID, st)
		}
		return htmlReply(chatID, b.browsePanel(chatID))
	case "br:f":
		if p, name, isDir, ok := b.browseEntry(chatID, cb.IDInt); ok && !isDir {
			return Reply{ChatID: chatID, Text: "<b>📄 " + shared.Esc(name) + "</b>", ParseMode: "html", File: p, NoEdit: true}
		}
		return htmlReply(chatID, b.browsePanel(chatID))
	case "cr:list":
		return htmlReply(chatID, b.cronsPanel())
	case "cr:arch":
		return htmlReply(chatID, b.cronArchivePanel())
	case "cr:new":
		return b.pendingPrompt(chatID, "newcron", "<b>⏱ کرون روزانه جدید</b>", newCronHint)
	case "cr:show":
		if job := b.cronAt(cb.IDInt); job != nil {
			return htmlReply(chatID, b.cronDetailPanel(job, cb.IDInt, now))
		}
		return htmlReply(chatID, b.cronsPanel())
	case "cr:toggle":
		if job := b.cronAt(cb.IDInt); job != nil && job.Mode != "heartbeat" {
			_ = setCronEnabled(job, !job.Enabled)
		}
		if job := b.cronAt(cb.IDInt); job != nil {
			return htmlReply(chatID, b.cronDetailPanel(job, cb.IDInt, now))
		}
		return htmlReply(chatID, b.cronsPanel())
	case "cr:del":
		if job := b.cronAt(cb.IDInt); job != nil {
			return Reply{ChatID: chatID, Text: fmt.Sprintf("%sکرون «<b>%s</b>» حذف (آرشیو) بشه؟", shared.RLM, shared.Esc(job.Title)), ParseMode: "html",
				Inline: confirmKB("🗑 بله، حذف کن", fmt.Sprintf("cr:delok:%d", cb.IDInt), fmt.Sprintf("cr:show:%d", cb.IDInt))}
		}
	case "cr:delok":
		if job := b.cronAt(cb.IDInt); job != nil {
			_ = b.archiveCron(job)
		}
		return htmlReply(chatID, b.cronsPanel())
	case "cr:run":
		// Run-now is worker work (hook §C): defer with the exact
		// run-now text so the worker executes the cron body.
		if job := b.cronAt(cb.IDInt); job != nil {
			return Reply{ChatID: chatID, Deferred: true, DeferReason: "cron-run",
				RewriteText: fmt.Sprintf("[کرون: %s] الان اجراش کن:\n%s", job.ID, job.Body)}
		}
		return htmlReply(chatID, b.cronsPanel())
	case "cr:rest":
		note := ""
		if arch := b.scanCronArchive(); cb.IDInt >= 0 && cb.IDInt < len(arch) {
			if ok, msg := b.restoreCron(arch[cb.IDInt]); !ok {
				note = "⚠️ " + msg + "\n\n"
			} else {
				note = "✅ کرون برگردونده شد.\n\n"
			}
		}
		p := b.cronArchivePanel()
		p.Text = note + p.Text
		return htmlReply(chatID, p)
	}
	return deferReply(chatID, "callback-needs-worker:"+cb.Kind)
}

// progressMap builds per-project progress for the projects panel.
func (b *Bot) progressMap() projects.ProgressMap {
	refs := b.taskRefs()
	prog := projects.ProgressMap{}
	for _, p := range b.projectList() {
		d, t, sd, st, pct := projects.Progress(p.ID, refs)
		prog[p.ID] = [5]int{d, t, sd, st, pct}
	}
	return prog
}

// runningByProject / queuedByProject count lanes for the panel.
func (b *Bot) runningByProject() map[int]int {
	m := map[int]int{}
	for _, t := range b.Tasks.All() {
		if t.Status != tasks.StatusRunning {
			continue
		}
		if pid, err := strconv.Atoi(t.ProjectID); err == nil {
			m[pid]++
		}
	}
	return m
}

func (b *Bot) queuedByProject() map[int]int {
	m := map[int]int{}
	for _, t := range b.Tasks.All() {
		if t.Status != tasks.StatusQueued {
			continue
		}
		if pid, err := strconv.Atoi(t.ProjectID); err == nil {
			m[pid]++
		}
	}
	return m
}

// archiveListText renders the /archive list (read-only: unlike
// cmdArchive it never moves tasks).
func (b *Bot) archiveListText() string {
	items := b.Archive.Items()
	lines := []string{shared.RLM + "<b>🗂 بایگانی</b>", ""}
	if len(items) == 0 {
		lines = append(lines, "هنوز چیزی بایگانی نشده.")
	} else {
		lines = append(lines, fmt.Sprintf("%d تسک بایگانی شده.", len(items)))
		for i, t := range items {
			if i >= 10 {
				break
			}
			lines = append(lines, fmt.Sprintf("• #%d %s", t.ID, shared.Esc(t.Text)))
		}
	}
	return strings.Join(lines, "\n")
}

// dispatchPending answers a pending-input prompt. Prompts the
// engine can close locally (new task/habit/project/
// shortcut/queue entry, search, session rename, project edits)
// are answered here, like Python's pending branches; the rest
// (panel answers, chats, goals, crons, notes, reads) rewrite
// the record and defer to a Muse worker turn.
func (b *Bot) dispatchPending(chatID int64, session, pend, text string) Reply {
	// The worker turn needs the question, not just the bare
	// answer: rewrite the restored record's text (Python parity
	// — bot.py drops "[پنل‌پاسخ: kind] text" for panel answers).
	// The engine clears pending first, like Python's
	// set_pending(state, None) before handling the answer.
	rewrite := ""
	if strings.HasPrefix(pend, "panel:") {
		rewrite = "[پنل‌پاسخ: " + strings.TrimPrefix(pend, "panel:") + "] " + text
	} else {
		rewrite = "[پاسخ «" + pend + "»] " + text
	}
	deferPending := func() Reply {
		return Reply{ChatID: chatID, Deferred: true, DeferReason: "pending:" + pend, RewriteText: rewrite}
	}
	now := b.nowUnix()
	clearPending := func() { _ = b.SetPending("") }
	switch {
	case pend == "newtask":
		clearPending()
		return b.createTask(chatID, text)
	case pend == "newhabit":
		clearPending()
		name := shared.Truncate(strings.TrimSpace(text), 60)
		h, err := b.Habits.Add(name, now)
		if err != nil {
			return textReply(chatID, shared.RLM+"خطا در ساخت عادت: "+err.Error())
		}
		return Reply{ChatID: chatID, Text: fmt.Sprintf("%s🔁 <b>عادت «%s» ساخته شد (#%d).</b>", shared.RLM, shared.Esc(h.Name), h.ID),
			ParseMode: "html", Inline: panels.Foot(panels.Keyboard{}, "habits").InlineKeyboard}
	case pend == "newproject":
		clearPending()
		id, errMsg := b.Projects.Create(strings.TrimSpace(text), "", now)
		if errMsg != "" {
			return textReply(chatID, shared.RLM+shared.Esc(errMsg))
		}
		return b.cmdProject(chatID, strconv.Itoa(id), now)
	case pend == "newshortcut":
		clearPending()
		return b.createShortcut(chatID, text)
	case pend == "newnote":
		clearPending()
		id := b.addNote(text)
		return textReply(chatID, fmt.Sprintf("%s📝 <b>یادداشت #%d ذخیره شد.</b>", shared.RLM, id))
	case pend == "newread":
		clearPending()
		id := b.addRead(text)
		return textReply(chatID, fmt.Sprintf("%s📖 <b>به صف مطالعه اضافه شد (#%d).</b>", shared.RLM, id))
	case pend == "newcron":
		clearPending()
		return b.handleNewCronText(chatID, text)
	case pend == "newchat":
		// Python created the session locally (bot.py:7947):
		// it used to defer to a worker turn here.
		clearPending()
		b.createSession(text)
		return textReply(chatID, fmt.Sprintf("%s💬 <b>چت جدید ساخته شد: «%s»</b>\nپیام‌هات از اینجا جدا میاد. با /chats جابه‌جا شو.", shared.RLM, shared.Esc(shared.Truncate(strings.TrimSpace(text), 60))))
	case pend == "newqueue":
		clearPending()
		projID := ""
		if id := b.activeProjectID(); id != 0 {
			projID = strconv.Itoa(id)
		}
		t, err := b.Tasks.Add(text, projID, "telegram", time.Unix(now, 0))
		if err != nil {
			return textReply(chatID, shared.RLM+"خطا در ساخت تسک: "+err.Error())
		}
		_ = b.Tasks.Enqueue(t.ID)
		return b.queueKickReply(chatID, now)
	case pend == "search":
		clearPending()
		return b.cmdSearch(chatID, session, text)
	case strings.HasPrefix(pend, "sesren:"):
		clearPending()
		sid := strings.TrimPrefix(pend, "sesren:")
		d := b.loadSessions()
		for i := range d.Sessions {
			if d.Sessions[i].ID == sid {
				d.Sessions[i].Title = strings.TrimSpace(text)
				break
			}
		}
		b.saveSessions(d)
		return htmlReply(chatID, b.sessionsPanel())
	case strings.HasPrefix(pend, "pjren:"):
		clearPending()
		if pid, err := strconv.Atoi(strings.TrimPrefix(pend, "pjren:")); err == nil {
			if _, msg := b.Projects.SetName(pid, text); msg != "" {
				return textReply(chatID, shared.RLM+shared.Esc(msg))
			}
			return b.projectDetail(chatID, int64(pid), now)
		}
	case strings.HasPrefix(pend, "pjdesc:"):
		clearPending()
		if pid, err := strconv.Atoi(strings.TrimPrefix(pend, "pjdesc:")); err == nil {
			_, _ = b.Projects.SetDesc(pid, text)
			return b.projectDetail(chatID, int64(pid), now)
		}
	case strings.HasPrefix(pend, "pjms:"):
		clearPending()
		if pid, err := strconv.Atoi(strings.TrimPrefix(pend, "pjms:")); err == nil {
			_, _ = b.Projects.AddMilestone(pid, text, now)
			return b.projectDetail(chatID, int64(pid), now)
		}
	case strings.HasPrefix(pend, "pjnote:"):
		clearPending()
		if pid, err := strconv.Atoi(strings.TrimPrefix(pend, "pjnote:")); err == nil {
			_, _ = b.Projects.AddNote(pid, text, now)
			return b.projectDetail(chatID, int64(pid), now)
		}
	case strings.HasPrefix(pend, "goal_") || strings.HasPrefix(pend, "panel:"):
		// These need a worker turn (goals, panel answers)
		// or a module that does not exist yet in Go.
		clearPending()
		return deferPending()
	}
	clearPending()
	return deferPending()
}

// cbIndex parses a callback index ("12" → 12, anything else → -1).
func cbIndex(s string) int {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil {
		return -1
	}
	return n
}

// splitCommand splits "/cmd arg…" into (cmd, arg).
func splitCommand(t string) (string, string) {
	t = strings.TrimSpace(t)
	if i := strings.IndexAny(t, " \t\n"); i >= 0 {
		return stripBotMention(t[:i]), strings.TrimSpace(t[i+1:])
	}
	return stripBotMention(t), ""
}

// stripBotMention drops a trailing @BotName from a command
// ("/status@your-bot" in groups): without it the command
// missed every case and fell through to the worker turn.
func stripBotMention(cmd string) string {
	if i := strings.Index(cmd, "@"); i >= 0 {
		return cmd[:i]
	}
	return cmd
}

// parseID parses "#N" or "N" into an int, or -1.
func parseID(arg string) int {
	arg = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(arg), "#"))
	fields := strings.Fields(arg)
	if len(fields) == 0 {
		return -1
	}
	n, err := strconv.Atoi(fields[0])
	if err != nil {
		return -1
	}
	return n
}

// dispatchCommand routes "/cmd …" text.
// claudeGames are the "بازی با Muse" names (Python's CLAUDE_GAMES):
// a gm:claude:<key> tap starts that game with a worker turn.
var claudeGames = map[string]string{
	"quiz": "کوئیز", "20q": "بیست سؤالی", "story": "داستان تعاملی",
	"chain": "زنجیره کلمات", "number": "حدس عدد", "riddle": "چیستان",
	"math": "ریاضی سریع",
}

// cachedPanel renders a worker panel from state.panel_cache
// (Python's _panel_cache_get): an instant re-open with no worker
// wake. False when there is no usable cached render.
func (b *Bot) cachedPanel(kind string) (panels.Panel, bool) {
	var cache map[string]struct {
		Text    string           `json:"text"`
		Buttons [][]ActionButton `json:"buttons"`
		Ts      int64            `json:"ts"`
	}
	if !b.state.get("panel_cache", &cache) {
		return panels.Panel{}, false
	}
	entry, ok := cache[kind]
	if !ok {
		return panels.Panel{}, false
	}
	btns := make([][]panels.Button, 0, len(entry.Buttons))
	for _, row := range entry.Buttons {
		r := make([]panels.Button, 0, len(row))
		for _, ab := range row {
			r = append(r, panels.Button{Text: ab.Text, CallbackData: ab.Action})
		}
		btns = append(btns, r)
	}
	return panels.CachePanelRender(kind, entry.Text, btns, entry.Ts)
}

// servePanel answers an app-panel request (typed /goals … or a
// tapped app:<kind> button): instantly from the panel cache when
// present, otherwise a worker turn carrying the exact "[پنل: kind]"
// note so the worker renders it instead of improvising from a
// bare "[دکمه] app:<kind>".
func (b *Bot) servePanel(chatID int64, kind string) Reply {
	if p, ok := b.cachedPanel(kind); ok {
		return htmlReply(chatID, p)
	}
	return Reply{ChatID: chatID, Deferred: true, DeferReason: "panel:" + kind,
		RewriteText: "[پنل: " + kind + "]"}
}

func (b *Bot) dispatchCommand(chatID int64, session, t string) Reply {
	cmd, arg := splitCommand(t)
	now := b.nowUnix()
	switch cmd {
	case "/start":
		p := b.helpPage(0)
		return Reply{ChatID: chatID, Text: lang.T(b.Lang(), "common.online") + "\n\n" + p.Text, ParseMode: "html", Inline: p.Keyboard.InlineKeyboard}
	case "/lang":
		// /lang fa | /lang en switches at once; bare /lang
		// opens the picker panel.
		if arg := strings.ToLower(strings.TrimSpace(arg)); lang.Valid(arg) {
			l := lang.Normalize(arg)
			_ = b.SetLang(l)
			return langSetReply(chatID, l)
		}
		return langPickerReply(chatID, b.Lang())
	case "/menu":
		return menuReplyFor(chatID, b.Lang())
	case "/help":
		return htmlReply(chatID, b.helpPage(0))
	case "/status":
		p := panels.DashboardText(b.dashboardInput())
		return Reply{ChatID: chatID, Text: p, ParseMode: "html", Inline: panels.DashKBFor(b.Lang()).InlineKeyboard}
	case "/system":
		return b.cmdSystem(chatID)
	case "/health":
		return b.cmdHealth(chatID)
	case "/ping":
		return b.cmdPing(chatID)
	case "/time":
		return b.cmdTime(chatID)
	case "/backuptest":
		return b.cmdBackupTest(chatID)
	case "/failed":
		return b.cmdFailed(chatID)
	case "/proactive":
		return b.cmdProactive(chatID)
	case "/tasks":
		return htmlReply(chatID, panels.TasksPanel(b.panelTasks(), b.projectNames(), "", b.activeProjectID(), b.state.QueueActive(), now, b.Lang()))
	case "/task":
		return b.cmdTaskDetail(chatID, arg, now)
	case "/today":
		return htmlReply(chatID, digest.TodayPanel(b.todayInput(now)))
	case "/digestpreview":
		// Preview of tomorrow morning's digest (v0.6.22): the
		// same Today panel, a day ahead, so the "/digestpreview"
		// footer link in the 23:00 evening digest lands
		// somewhere real instead of waking a worker turn.
		p := digest.TodayPanel(b.todayInput(now + 86400))
		p.Text = "🔍 <b>پیش‌نمایش دیجست صبح فردا</b>\n" + p.Text
		return htmlReply(chatID, p)
	case "/week":
		return htmlReply(chatID, digest.WeekPanel(b.weekInput(now)))
	case "/review":
		// Hidden alias (v0.6.18 merge, v0.6.23 cleanup): /review
		// still opens the Today panel when typed; /today is
		// canonical and the only one in the BotFather list.
		return htmlReply(chatID, digest.TodayPanel(b.todayInput(now)))
	case "/queue":
		return htmlReply(chatID, digest.QueuePanel(digest.QueueInput{
			Lang:        string(b.Lang()),
			QueueActive: b.state.QueueActive(), Tasks: b.taskViews(),
			Projects: b.projectList(), Now: now,
		}))
	case "/habits":
		items, _ := b.Habits.Items()
		return htmlReply(chatID, habits.Panel(items, now))
	case "/habit":
		return b.cmdHabitAdd(chatID, arg, now)
	case "/habitdel":
		return b.cmdHabitDel(chatID, arg)
	case "/focusstats":
		sessions, _ := b.Focus.Load()
		return htmlReply(chatID, digest.FocusStatsPanel(sessions, now))
	case "/focus":
		return b.cmdFocus(chatID, arg, now)
	case "/projects":
		return b.cmdProjects(chatID)
	case "/project":
		return b.cmdProject(chatID, arg, now)
	case "/projectnew":
		return b.cmdProjectNew(chatID, arg, now)
	case "/active":
		return b.cmdActive(chatID, arg)
	case "/search":
		return b.cmdSearch(chatID, session, arg)
	case "/reminders":
		items, _ := b.Reminders.Load()
		return htmlReply(chatID, reminders.Panel(items))
	case "/remind":
		return b.cmdRemind(chatID, arg, now)
	case "/archive":
		return b.cmdArchive(chatID, now)
	case "/pin":
		return b.cmdPin(chatID, arg)
	case "/priority":
		return b.cmdPriority(chatID, arg)
	case "/due":
		return b.cmdDue(chatID, arg, now)
	case "/repeat":
		return b.cmdRepeat(chatID, arg)
	case "/sub":
		return b.cmdSub(chatID, arg)
	case "/newtask":
		if arg == "" {
			_ = b.SetPending("newtask")
			return Reply{ChatID: chatID, Text: shared.RLM + "متن تسک رو بنویس:", ParseMode: "html",
				Inline: [][]panels.Button{{{Text: "❌ لغو", CallbackData: "cancel:pending"}}}}
		}
		return b.createTask(chatID, arg)
	case "/cancel":
		return b.cancelAll(chatID)
	case "/games":
		return htmlReply(chatID, panels.GamesMenuPanelFor(b.gamesSummary(), b.Lang()))
	case "/gamestats":
		return htmlReply(chatID, panels.CGamesStatsPanelFor(b.Games, b.Lang()))
	case "/shortcuts":
		return b.cmdShortcuts(chatID)
	case "/notes":
		return htmlReply(chatID, b.notesPanel(""))
	case "/note":
		if arg == "" {
			return b.pendingPrompt(chatID, "newnote", "<b>📝 یادداشت جدید</b>", "متن یادداشت رو بنویس و بفرست 👇")
		}
		id := b.addNote(arg)
		return textReply(chatID, fmt.Sprintf("%s📝 <b>یادداشت #%d ذخیره شد.</b>", shared.RLM, id))
	case "/reads":
		return htmlReply(chatID, b.readsPanel())
	case "/read":
		if arg == "" {
			// Python asked what to queue (pending newread) instead
			// of just printing the format hint.
			return b.pendingPrompt(chatID, "newread", "<b>📖 صف مطالعه</b>", "چی رو بذارم توی صف مطالعه؟ لینک یا متن رو بفرست 📖")
		}
		id := b.addRead(arg)
		return textReply(chatID, fmt.Sprintf("%s📖 <b>به صف مطالعه اضافه شد (#%d).</b>", shared.RLM, id))
	case "/history":
		return htmlReply(chatID, b.historyPage(0))
	case "/doctor":
		return htmlReply(chatID, b.doctorPanel(now))
	case "/stats":
		return b.cmdStats(chatID)
	case "/alerts":
		return b.cmdAlerts(chatID)
	case "/quiet":
		return b.cmdQuiet(chatID, arg)
	case "/settings":
		return htmlReply(chatID, b.settingsPanel())
	case "/backup":
		return b.cmdBackup(chatID)
	case "/crons":
		return htmlReply(chatID, b.cronsPanel())
	case "/newcron":
		if arg == "" {
			return b.pendingPrompt(chatID, "newcron", "<b>⏱ کرون روزانه جدید</b>", newCronHint)
		}
		return b.handleNewCronText(chatID, arg)
	case "/poll":
		return b.cmdPoll(chatID, arg)
	case "/groups":
		return htmlReply(chatID, b.groupsPanel())
	case "/files":
		return htmlReply(chatID, b.filesHubPanel())
	case "/export":
		if path, err := b.buildExport(); err == nil {
			return Reply{ChatID: chatID, Text: "📤 خروجی کامل آماده شد.", ParseMode: "html", File: path, NoEdit: true}
		}
		return textReply(chatID, shared.RLM+"ساخت خروجی ناموفق بود.")
	case "/browse":
		return htmlReply(chatID, b.browsePanel(chatID))
	case "/shortcut":
		if arg == "" {
			return b.pendingPrompt(chatID, "newshortcut", "<b>⚡ میان‌بر جدید</b>", "به این شکل بنویس و بفرست: "+shared.Code("نام متن")+"\nمثال: "+shared.Code("صبح /today"))
		}
		return b.createShortcut(chatID, arg)
	case "/milestone":
		return b.cmdMilestone(chatID, arg, now)
	case "/pnote":
		return b.cmdPNote(chatID, arg, now)
	case "/chats":
		return htmlReply(chatID, b.sessionsPanel())
	case "/newchat":
		if arg == "" {
			return b.pendingPrompt(chatID, "newchat", "<b>💬 چت جدید</b>", "اسم این چت رو بنویس و بفرست 👇")
		}
		b.createSession(arg)
		return textReply(chatID, fmt.Sprintf("%s💬 <b>چت جدید ساخته شد: «%s»</b>\nپیام‌هات از اینجا جدا میاد. با /chats جابه‌جا شو.", shared.RLM, shared.Esc(shared.Truncate(strings.TrimSpace(arg), 60))))
	case "/weekly":
		// Hidden alias (v0.6.18 merge, v0.6.23 cleanup): /weekly
		// still opens the Week panel when typed, but it is no
		// longer in the BotFather list — /week is canonical.
		return htmlReply(chatID, digest.WeekPanel(b.weekInput(now)))
	case "/catchup":
		// Hidden alias (v0.6.18 merge, v0.6.23 cleanup): same as
		// /weekly — Week panel; /week is canonical.
		return htmlReply(chatID, digest.WeekPanel(b.weekInput(now)))
	case "/library":
		return htmlReply(chatID, b.libraryPanel())
	// NOTE (v0.6.23): /agents and /openbot are gone — the dead
	// command was removed, so typing them now gets the unknown
	// command reply. The "[به ایجنت … بگو]" relay note still
	// gets OpenBotGoneReply (handled above).
	case "/goals", "/feed", "/spaces", "/ideas", "/topics", "/permissions":
		// App panels (hook §F): instant from cache when a worker
		// render is cached, otherwise a worker turn with the exact
		// "[پنل: kind]" note.
		return b.servePanel(chatID, strings.TrimPrefix(cmd, "/"))
	case "/subscription", "/devices":
		// Not cacheable: straight to the worker, with the panel
		// note so it renders instead of improvising.
		kind := strings.TrimPrefix(cmd, "/")
		return Reply{ChatID: chatID, Deferred: true, DeferReason: "panel:" + kind,
			RewriteText: "[پنل: " + kind + "]"}
	case "/summary":
		// Hidden alias (v0.6.18 merge, v0.6.23 cleanup): the
		// summary is now the merged Today panel — or the Week
		// panel for a هفته/week scope. Still works when typed;
		// /today is canonical. The old worker-written prose
		// summary is gone with the six overlapping reports.
		switch strings.ToLower(strings.TrimSpace(arg)) {
		case "هفته", "week":
			return htmlReply(chatID, digest.WeekPanel(b.weekInput(now)))
		default:
			return htmlReply(chatID, digest.TodayPanel(b.todayInput(now)))
		}
	case "/endgame":
		return Reply{ChatID: chatID, Deferred: true, DeferReason: "endgame",
			RewriteText: "[بازی با Muse] پایان بازی"}
	case "/newdoc":
		if arg == "" {
			return b.pendingPrompt(chatID, "panel:newdoc", "<b>📄 سند جدید</b>", "چی توش بنویسم؟ بنویس و بفرست 👇")
		}
		return Reply{ChatID: chatID, Deferred: true, DeferReason: "panel:newdoc",
			RewriteText: "[پنل‌پاسخ: newdoc] " + arg}
	case "/notebook":
		// Alias for /notes (Python normalized it; Go had no case
		// and deferred it as free text).
		return htmlReply(chatID, b.notesPanel(""))
	}
	// Everything above is handled; what reaches here is an
	// unknown /command (the worker-mediated panels and /endgame
	// return earlier). It is answered instantly instead of
	// waking a worker turn for a typo (v0.6.20, instant
	// simple commands).
	return textReply(chatID, shared.RLM+lang.T(b.Lang(), "common.unknown_command"))
}

// ---- small helpers -------------------------------------------------

// projectNames returns project names in id order for the task list.
func (b *Bot) projectNames() []string {
	names := []string{}
	for _, p := range b.projectList() {
		names = append(names, p.Name)
	}
	return names
}

// taskRefs converts task views to projects.TaskRef values.
func (b *Bot) taskRefs() []projects.TaskRef {
	out := []projects.TaskRef{}
	for _, v := range b.taskViews() {
		out = append(out, projects.TaskRef{
			ID: v.ID, Text: v.Text, Status: v.Status, Priority: v.Priority,
			Due: v.Due, ProjectID: v.ProjectID, DoneAt: v.DoneAt,
			SubDone: v.SubDone, SubTotal: v.SubTotal, QPos: v.QPos, Pinned: v.Pinned,
		})
	}
	return out
}

// gamesSummary builds the one-line stats summary for the games menu.
func (b *Bot) gamesSummary() string {
	if b.Games == nil {
		return ""
	}
	played, wins := 0, 0
	for _, st := range b.Games.Stats {
		played += st.Played
		wins += st.Wins
	}
	if played == 0 {
		return ""
	}
	return fmt.Sprintf("تا حالا %d بازی، %d برد", played, wins)
}

// shortcut looks up a personal shortcut by exact name.
func (b *Bot) shortcut(name string) string {
	raw, err := os.ReadFile(filepath.Join(b.Dir, "shortcuts.json"))
	if err != nil {
		return ""
	}
	var d struct {
		Items []struct {
			Name string `json:"name"`
			Text string `json:"text"`
		} `json:"items"`
	}
	if json.Unmarshal(raw, &d) != nil {
		return ""
	}
	for _, it := range d.Items {
		if it.Name == name {
			return it.Text
		}
	}
	return ""
}

// createTask adds a task (active project when set) and confirms.
func (b *Bot) createTask(chatID int64, text string) Reply {
	projID := ""
	if id := b.activeProjectID(); id != 0 {
		projID = strconv.Itoa(id)
	}
	t, err := b.Tasks.Add(text, projID, "telegram", time.Unix(b.nowUnix(), 0))
	if err != nil {
		return textReply(chatID, shared.RLM+"خطا در ساخت تسک: "+err.Error())
	}
	return textReply(chatID, fmt.Sprintf("%s✅ تسک #%d ساخته شد: %s", shared.RLM, t.ID, shared.Esc(text)))
}

// cmdTaskDetail renders /task #N.
func (b *Bot) cmdTaskDetail(chatID int64, arg string, now int64) Reply {
	id := parseID(arg)
	t := b.Tasks.Get(id)
	if t == nil {
		return textReply(chatID, fmt.Sprintf("%sتسک #%s پیدا نشد.", shared.RLM, shared.Esc(arg)))
	}
	pt := panels.Task{}
	for _, cand := range b.panelTasks() {
		if cand.ID == id {
			pt = cand
		}
	}
	p, ok := panels.TaskDetailPanel(pt, now)
	if !ok {
		return textReply(chatID, fmt.Sprintf("%sتسک #%d پیدا نشد.", shared.RLM, id))
	}
	return htmlReply(chatID, p)
}

// todayInput builds the /today panel input with live counts
// (v0.6.12: crons/reads/notes used to be zero — the panel
// supports them but dispatch never filled them in).
func (b *Bot) todayInput(now int64) digest.TodayInput {
	return digest.TodayInput{
		Lang:  string(b.Lang()),
		Tasks: b.taskViews(), Reminders: b.reminderViews(),
		Projects: b.projectList(), ActiveID: b.activeProjectID(),
		Crons: b.todayCrons(), Reads: b.countUnreadReads(),
		Notes: b.countNotes(), Now: now,
	}
}

// weekInput builds the /week panel input: the 7-day-ahead view
// plus the merged-in 7-day-past report and side-chat section.
func (b *Bot) weekInput(now int64) digest.WeekInput {
	return digest.WeekInput{
		Lang:  string(b.Lang()),
		Tasks: b.taskViews(), Reminders: b.reminderViews(),
		Projects:        b.projectList(),
		TranscriptLines: b.transcriptLines("main"),
		Catchup:         b.catchupSessions(),
		FocusMinutes:    b.focusMinutesWeek(now),
		Now:             now,
	}
}

// todayCrons converts live enabled jobs to digest.CronJob values.
func (b *Bot) todayCrons() []digest.CronJob {
	out := []digest.CronJob{}
	for _, j := range b.scanCrons() {
		if !j.Enabled {
			continue
		}
		kind := j.Kind
		if kind == "" {
			kind = "daily"
		}
		out = append(out, digest.CronJob{ID: j.ID, Title: j.Title, Kind: kind, Time: j.Time, Dow: j.Dow})
	}
	return out
}

// cmdStats renders /stats (Python's stats_text): transcript
// messages, open/done tasks, active reminders, notes, received
// files + size, server uptime, free memory.
func (b *Bot) cmdStats(chatID int64) Reply {
	msgs := 0
	for _, ln := range b.transcriptLines("main") {
		if strings.HasPrefix(ln, "## ") {
			msgs++
		}
	}
	openN, doneN := 0, 0
	for _, t := range b.Tasks.All() {
		if t.Status == tasks.StatusDone {
			doneN++
		} else {
			openN++
		}
	}
	rems, _ := b.Reminders.Load()
	names := b.filesSorted()
	var fsize int64
	for _, n := range names {
		if info, err := os.Stat(filepath.Join(b.Dir, "files", n)); err == nil {
			fsize += info.Size()
		}
	}
	up := "؟"
	if out, err := exec.Command("uptime", "-p").Output(); err == nil {
		if s := strings.TrimSpace(string(out)); s != "" {
			up = s
		}
	}
	freeMem, _, _ := systemInfo()
	text := fmt.Sprintf("%s<b>📈 آمار</b>\n💬 پیام‌های ثبت‌شده: <b>%d</b>\n📋 تسک‌ها: باز <b>%d</b> · انجام‌شده <b>%d</b>\n⏰ یادآوری‌های فعال: <b>%d</b>\n📝 یادداشت‌ها: <b>%d</b>\n📁 فایل‌های دریافتی: <b>%d</b> (%s)\n⏱ آپتایم سرور: %s\n🧠 حافظه آزاد: %s MB",
		shared.RLM, msgs, openN, doneN, len(rems), b.countNotes(), len(names),
		shared.Code(fmt.Sprintf("%.1f MB", float64(fsize)/1e6)),
		shared.Code(up), shared.Code(freeMem))
	return Reply{ChatID: chatID, Text: text, ParseMode: "html"}
}

// cmdAlerts renders /alerts (Python's alerts list): the last 10
// entries of alerts.json, oldest first.
func (b *Bot) cmdAlerts(chatID int64) Reply {
	var alerts []struct {
		TS   int64  `json:"ts"`
		Text string `json:"text"`
	}
	shared.LoadJSON(filepath.Join(b.Dir, "alerts.json"), &alerts)
	if len(alerts) == 0 {
		return textReply(chatID, shared.RLM+"🔕 هشداری ثبت نشده.")
	}
	lines := []string{shared.RLM + "🚨 <b>هشدارهای اخیر:</b>"}
	start := 0
	if len(alerts) > 10 {
		start = len(alerts) - 10
	}
	for _, a := range alerts[start:] {
		lines = append(lines, fmt.Sprintf("• <code>%s</code> %s",
			shared.Esc(shared.TehranStr(a.TS, "%m/%d %H:%M")), shared.Esc(a.Text)))
	}
	return Reply{ChatID: chatID, Text: strings.Join(lines, "\n"), ParseMode: "html"}
}

var quietRangeRe = regexp.MustCompile(`^(\d{1,2}):(\d{2})\s*-\s*(\d{1,2}):(\d{2})$`)

// cmdQuiet handles /quiet (Python bot.py:8716): "off" disables,
// "HH:MM-HH:MM" sets the window, anything else shows the
// settings panel with the format hint.
func (b *Bot) cmdQuiet(chatID int64, arg string) Reply {
	body := strings.ToLower(strings.TrimSpace(arg))
	if body == "off" {
		s := b.loadSettings()
		s.QuietEnabled = false
		b.saveSettings(s)
		return textReply(chatID, "🌙 ساعت سکوت خاموش شد.")
	}
	if m := quietRangeRe.FindStringSubmatch(body); m != nil {
		h1, _ := strconv.Atoi(m[1])
		mi1, _ := strconv.Atoi(m[2])
		h2, _ := strconv.Atoi(m[3])
		mi2, _ := strconv.Atoi(m[4])
		if h1 < 24 && h2 < 24 && mi1 < 60 && mi2 < 60 {
			s := b.loadSettings()
			s.QuietEnabled = true
			s.QuietStart = fmt.Sprintf("%02d:%02d", h1, mi1)
			s.QuietEnd = fmt.Sprintf("%02d:%02d", h2, mi2)
			b.saveSettings(s)
			return textReply(chatID, fmt.Sprintf("🌙 ساعت سکوت تنظیم شد: %s (تهران). یادآوری‌ها و جواب‌ها همچنان می‌رسن؛ فقط هشدارها عقب می‌افتن.", shared.Code(s.QuietStart+" تا "+s.QuietEnd)))
		}
	}
	p := b.settingsPanel()
	return Reply{ChatID: chatID, Text: "فرمت: " + shared.Code("/quiet 23:00-07:00") + " یا " + shared.Code("/quiet off") + "\n\n" + p.Text, ParseMode: "html", Inline: p.Keyboard.InlineKeyboard}
}

// cmdPoll handles /poll سوال | گزینه | گزینه (2–10 options,
// single choice). The reply carries Poll; the runner writes it
// to the outbox file and the flusher sendPolls it (registering
// the poll so votes come back as "[نظرسنجی]" notes).
func (b *Bot) cmdPoll(chatID int64, arg string) Reply {
	parts := strings.Split(arg, "|")
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	if len(parts) < 3 || parts[0] == "" {
		return textReply(chatID, shared.RLM+"فرمت: "+shared.Code("/poll سوال | گزینه | گزینه"))
	}
	opts := []string{}
	for _, o := range parts[1:] {
		if o != "" {
			opts = append(opts, o)
		}
	}
	if len(opts) < 2 || len(opts) > 10 {
		return textReply(chatID, shared.RLM+"نظرسنجی باید ۲ تا ۱۰ گزینه داشته باشه.")
	}
	return Reply{ChatID: chatID, Poll: &PollRequest{Question: parts[0], Options: opts}}
}

// cmdMilestone handles /milestone <id> متن | موعد (Python
// bot.py:8438): the "| موعد" part is optional.
func (b *Bot) cmdMilestone(chatID int64, arg string, now int64) Reply {
	hint := textReply(chatID, shared.RLM+"فرمت: "+shared.Code("/milestone <id> متن | فردا"))
	fields := strings.Fields(arg)
	if len(fields) < 2 {
		return hint
	}
	pid := parseID(fields[0])
	rest := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(arg), fields[0]))
	if pid <= 0 || rest == "" {
		return hint
	}
	text, due := rest, int64(0)
	if i := strings.Index(rest, "|"); i >= 0 {
		text = strings.TrimSpace(rest[:i])
		if d, tok := tasks.ParseDueToken(strings.TrimSpace(rest[i+1:]), now); tok != tasks.DueNone {
			due = d
		}
	}
	if text == "" {
		return hint
	}
	p, err := b.Projects.ByID(pid)
	if err != nil || p == nil {
		return textReply(chatID, fmt.Sprintf("%sپروژهٔ #%d پیدا نشد.", shared.RLM, pid))
	}
	mid, ok, err := b.Projects.AddMilestoneDue(pid, text, due, now)
	if err != nil || !ok {
		return textReply(chatID, shared.RLM+"مایل‌استون اضافه نشد.")
	}
	suffix := ""
	if due != 0 {
		suffix = " — موعد " + shared.Code(shared.JalaliStr(due, "%Y/%m/%d"))
	}
	return Reply{ChatID: chatID, Text: fmt.Sprintf("🎯 <b>مایل‌استون #%d به پروژهٔ «%s» اضافه شد</b>%s.", mid, shared.Esc(p.Name), suffix), ParseMode: "html"}
}

// cmdPNote handles /pnote <id> متن (Python bot.py:8460).
func (b *Bot) cmdPNote(chatID int64, arg string, now int64) Reply {
	hint := textReply(chatID, shared.RLM+"فرمت: "+shared.Code("/pnote <id> متن"))
	fields := strings.Fields(arg)
	if len(fields) < 2 {
		return hint
	}
	pid := parseID(fields[0])
	rest := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(arg), fields[0]))
	if pid <= 0 || rest == "" {
		return hint
	}
	p, err := b.Projects.ByID(pid)
	if err != nil || p == nil {
		return textReply(chatID, fmt.Sprintf("%sپروژهٔ #%d پیدا نشد.", shared.RLM, pid))
	}
	nid := len(p.Notes) + 1
	if ok, err := b.Projects.AddNote(pid, rest, now); err != nil || !ok {
		return textReply(chatID, shared.RLM+"یادداشت ذخیره نشد.")
	}
	return Reply{ChatID: chatID, Text: fmt.Sprintf("📝 <b>یادداشت #%d برای پروژهٔ «%s» ذخیره شد.</b>", nid, shared.Esc(p.Name)), ParseMode: "html"}
}

// systemStatusText renders the 🖥 وضعیت سیستم lines (live machine
// numbers). Shared by /system and the merged 🩺 سلامت بریج panel
// (v0.6.26).
func (b *Bot) systemStatusText() string {
	freeMem, active, diskFree := systemInfo()
	status := lang.T(b.Lang(), "sys.inactive")
	if active {
		status = lang.T(b.Lang(), "sys.active")
	}
	waiting, working := 0, 0
	for _, e := range b.inboxQueue() {
		if e.working {
			working++
		} else {
			waiting++
		}
	}
	// Uptime + service start + last backup (Python's
	// system_text): /system used to show neither (v0.6.13).
	// Every probe is best-effort — a failure yields "؟".
	uptime := "؟"
	if out, err := exec.Command("uptime", "-p").Output(); err == nil {
		if s := strings.TrimSpace(string(out)); s != "" {
			uptime = s
		}
	}
	since := "؟"
	if out, err := exec.Command("systemctl", "show", "telegram-bridge-go.service",
		"-p", "ActiveEnterTimestamp", "--value").Output(); err == nil {
		if s := strings.TrimSpace(string(out)); s != "" {
			since = s
		}
	}
	l := b.Lang()
	tr := func(key string, args ...any) string {
		if len(args) == 0 {
			return lang.T(l, key)
		}
		return fmt.Sprintf(lang.T(l, key), args...)
	}
	return fmt.Sprintf("%s<b>%s</b>\n\n%s\n%s\n%s\n%s\n%s\n%s\n%s",
		shared.RLM, tr("sys.status_title"),
		tr("sys.bridge", status),
		tr("sys.uptime", shared.Esc(uptime)),
		tr("sys.since", shared.Esc(since)),
		tr("sys.freemem", shared.Esc(freeMem)),
		tr("sys.diskfree", shared.Esc(diskFree)),
		tr("sys.last_backup", shared.Esc(lastBackupLabel(b.Dir, l))),
		tr("sys.msgqueue", working, waiting))
}

// cmdSystem renders /system from live machine numbers.
func (b *Bot) cmdSystem(chatID int64) Reply {
	return Reply{ChatID: chatID, Text: b.systemStatusText(), ParseMode: "html",
		Inline: panels.Foot(panels.Keyboard{InlineKeyboard: [][]panels.Button{
			{{Text: lang.T(b.Lang(), "sys.queue"), CallbackData: "sys:queue"}},
		}}, "cat:sys:health").InlineKeyboard,
	}
}

// inboxQueueEntry is one message waiting for, or in, a Muse
// turn ("کدوم پیام؟", v0.6.5): the queue panel shows which
// messages are being worked on and which are still waiting,
// with a snippet of each so they are recognisable.
type inboxQueueEntry struct {
	updateID int64
	text     string
	date     int64
	working  bool
}

// inboxQueue lists inbox messages: claimed-* are in a worker
// turn now, msg-* are still waiting for a wake. Oldest first in
// each group; unreadable files are skipped, never fatal.
func (b *Bot) inboxQueue() []inboxQueueEntry {
	ents, err := os.ReadDir(filepath.Join(b.Dir, "inbox"))
	if err != nil {
		return nil
	}
	var out []inboxQueueEntry
	for _, e := range ents {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".json") {
			continue
		}
		working := false
		rest := name
		if strings.HasPrefix(name, "claimed-msg-") {
			working = true
			rest = strings.TrimPrefix(name, "claimed-")
		}
		if !strings.HasPrefix(rest, "msg-") {
			continue
		}
		id, err := strconv.ParseInt(strings.TrimSuffix(strings.TrimPrefix(rest, "msg-"), ".json"), 10, 64)
		if err != nil {
			continue
		}
		// The record being dispatched right now (this panel's own
		// tap or /queue command) is not a message waiting for an
		// answer: skip it, or the panel counts itself (v0.6.13).
		if id == b.curUpdateID {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(b.Dir, "inbox", name))
		if err != nil {
			continue
		}
		var rec struct {
			Text string `json:"text"`
			Date int64  `json:"date"`
		}
		if err := json.Unmarshal(raw, &rec); err != nil {
			continue
		}
		out = append(out, inboxQueueEntry{updateID: id, text: rec.Text, date: rec.Date, working: working})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].working != out[j].working {
			return out[i].working // working first
		}
		return out[i].date < out[j].date
	})
	return out
}

// queueAge renders an inbox entry's age in Persian.
func queueAge(now, date int64) string {
	secs := now - date
	if secs < 0 {
		secs = 0
	}
	switch {
	case secs < 60:
		return fmt.Sprintf("%d ثانیه پیش", secs)
	case secs < 3600:
		return fmt.Sprintf("%d دقیقه پیش", secs/60)
	default:
		return fmt.Sprintf("%d ساعت پیش", secs/3600)
	}
}

// queueSnippet is the one-line excerpt of an inbox entry's
// text (button taps and panel notes keep their action text).
func queueSnippet(s string) string {
	if i := strings.Index(s, "\n"); i >= 0 {
		s = s[:i]
	}
	r := []rune(strings.TrimSpace(s))
	if len(r) > 60 {
		r = r[:60]
	}
	return string(r)
}

// cmdQueue renders the 📬 صف پیام‌ها panel: which messages a
// worker is on right now and which are still waiting, each with
// a snippet and its age — the answer to "which message are you
// working on, and where is its answer". Replies thread onto
// their own message (reply_to) and the ⏳ card names its
// message, so the panel, the card and the reply all point at
// the same question.
func (b *Bot) cmdQueue(chatID int64) Reply {
	now := b.nowUnix()
	var working, waiting []inboxQueueEntry
	for _, e := range b.inboxQueue() {
		if e.working {
			working = append(working, e)
		} else {
			waiting = append(waiting, e)
		}
	}
	var sb strings.Builder
	sb.WriteString(shared.RLM)
	sb.WriteString("<b>📬 صف پیام‌ها</b>\n")
	if len(working) == 0 && len(waiting) == 0 {
		sb.WriteString("\nصفی نیست — همهٔ پیام‌ها جواب داده شده‌اند ✅")
	}
	if len(working) > 0 {
		fmt.Fprintf(&sb, "\n🔄 در حال انجام (%d):\n", len(working))
		for _, e := range working {
			fmt.Fprintf(&sb, "• «%s» — %s\n", shared.Esc(queueSnippet(e.text)), queueAge(now, e.date))
		}
	}
	if len(waiting) > 0 {
		fmt.Fprintf(&sb, "\n⏳ در انتظار (%d):\n", len(waiting))
		for _, e := range waiting {
			fmt.Fprintf(&sb, "• «%s» — %s\n", shared.Esc(queueSnippet(e.text)), queueAge(now, e.date))
		}
	}
	sb.WriteString("\nهر جواب به پیام خودش چسبیده می‌شود و کارت ⏳ هم اسم پیام را نشان می‌دهد.")
	return Reply{ChatID: chatID, Text: sb.String(), ParseMode: "html",
		Inline: panels.Foot(panels.Keyboard{InlineKeyboard: [][]panels.Button{
			{{Text: "🔄 تازه‌سازی", CallbackData: "sys:queue"}, {Text: "🖥 وضعیت سیستم", CallbackData: "sys:show"}},
		}}, "cat:sys:health").InlineKeyboard,
	}
}

// cmdLogs renders sys:logs (Python's sys:logs): the Go runner
// unit's recent journal as a file (a file cannot be edited into
// the tapped panel, so it always sends fresh).
func (b *Bot) cmdLogs(chatID int64) Reply {
	out, err := exec.Command("journalctl", "-u", "telegram-bridge-go.service", "-n", "80", "--no-pager").Output()
	if err != nil {
		return textReply(chatID, shared.RLM+"خواندن لاگ ناموفق بود: "+shared.Esc(err.Error()))
	}
	if err := os.MkdirAll(filepath.Join(b.Dir, "files"), 0o755); err != nil {
		return textReply(chatID, shared.RLM+"ساخت پوشهٔ فایل ناموفق بود.")
	}
	path := filepath.Join(b.Dir, "files", "bridge-logs.txt")
	if err := os.WriteFile(path, out, 0o644); err != nil {
		return textReply(chatID, shared.RLM+"نوشتن فایل لاگ ناموفق بود.")
	}
	return Reply{ChatID: chatID, Text: "<b>📜 لاگ‌های اخیر بریج تلگرام</b>", ParseMode: "html", File: path}
}

// cmdSpeed renders sys:speed (Python's speed_text): a live API
// ping through the runner's client plus this process's RSS.
func (b *Bot) cmdSpeed(chatID int64) Reply {
	ping := "نامشخص"
	if b.Ping != nil {
		if ms, err := b.Ping(); err == nil {
			ping = fmt.Sprintf("%d ms", ms.Milliseconds())
		} else {
			ping = "خطا"
		}
	}
	rssMB := int64(0)
	if raw, err := os.ReadFile("/proc/self/statm"); err == nil {
		var pages int64
		if _, err := fmt.Sscanf(string(raw), "%d", &pages); err == nil {
			rssMB = pages * int64(os.Getpagesize()) / 1000000
		}
	}
	return textReply(chatID, fmt.Sprintf("%s<b>🚀 تست سرعت</b>\n📡 پینگ API تلگرام (از مسیر پروکسی): %s\n🧠 رم خود بریج: %s\nℹ️ بیشترین تأخیر معمولاً از پروکسی خروجی و صف پیام Muse میاد، نه از خود بریج.",
		shared.RLM, shared.Code(ping), shared.Code(fmt.Sprintf("%d MB", rssMB))))
}

// cmdCleanup renders sys:cleanup (Python's sys:cleanup): prune
// delivered outbox copies older than 7 days and report sizes.
func (b *Bot) cmdCleanup(chatID int64, now int64) Reply {
	freed := cleanupSent(b.Dir, now)
	sSz, sN := dirSize(filepath.Join(b.Dir, "sent"))
	bSz, bN := dirSize(filepath.Join(b.Dir, "backup"))
	return textReply(chatID, fmt.Sprintf("%s<b>🧹 پاکسازی</b>\nآزاد شد: %s (فایل‌های ارسال‌شده‌ی قدیمی‌تر از ۷ روز)\n📤 پوشه sent: %s\n🗄 بک‌آپ‌ها: %s",
		shared.RLM, shared.Code(fmt.Sprintf("%.2f MB", float64(freed)/1e6)),
		shared.Code(fmt.Sprintf("%d فایل، %.2f MB", sN, float64(sSz)/1e6)),
		shared.Code(fmt.Sprintf("%d فایل، %.2f MB", bN, float64(bSz)/1e6))))
}

// cleanupSent deletes delivered outbox copies older than 7 days
// (Python's cleanup_sent) and returns the freed bytes.
func cleanupSent(dir string, now int64) int64 {
	cutoff := now - 7*86400
	var freed int64
	ents, err := os.ReadDir(filepath.Join(dir, "sent"))
	if err != nil {
		return 0
	}
	for _, e := range ents {
		if e.IsDir() {
			continue
		}
		p := filepath.Join(dir, "sent", e.Name())
		info, err := e.Info()
		if err != nil || info.ModTime().Unix() >= cutoff {
			continue
		}
		freed += info.Size()
		_ = os.Remove(p)
	}
	return freed
}

// dirSize returns a directory's total file size and file count.
func dirSize(dir string) (int64, int) {
	var size int64
	n := 0
	ents, err := os.ReadDir(dir)
	if err != nil {
		return 0, 0
	}
	for _, e := range ents {
		if e.IsDir() {
			continue
		}
		if info, err := e.Info(); err == nil {
			size += info.Size()
			n++
		}
	}
	return size, n
}

// cmdBackup runs a manual bridge backup (Python's run_backup /
// make_bridge_backup) and sends the archive as a file.
// Synchronous: tar of the brain takes well under a second.
func (b *Bot) cmdBackup(chatID int64) Reply {
	path, mb, err := b.makeBackup()
	if err != nil {
		return textReply(chatID, shared.RLM+"بک‌آپ ناموفق بود: "+shared.Esc(err.Error()))
	}
	return Reply{ChatID: chatID, Text: fmt.Sprintf("💾 بک‌آپ آماده شد: %s", shared.Code(fmt.Sprintf("%.2f MB", mb))), ParseMode: "html", File: path}
}

// makeBackup tars the bridge's brain into backup/ (Python's
// _make_bridge_backup_locked): the whole bridge dir minus user
// media and transient queues (files/, inbox/, outbox/, sent/,
// failed/, trash/, backup/), like the auto-backup. It keeps the
// newest 7 telegram-bridge-*.tar.gz archives (BACKUP_KEEP) and
// stamps last_backup_sent.txt. Returns the path and size in MB.
func (b *Bot) makeBackup() (string, float64, error) {
	backupDir := filepath.Join(b.Dir, "backup")
	if err := os.MkdirAll(backupDir, 0o755); err != nil {
		return "", 0, err
	}
	stamp := shared.TehranStr(b.nowUnix(), "%Y%m%d-%H%M%S")
	name := fmt.Sprintf("telegram-bridge-%s.tar.gz", stamp)
	path := filepath.Join(backupDir, name)
	tmp := fmt.Sprintf("%s.tmp-%d", path, os.Getpid())
	cmd := exec.Command("tar", "-czf", tmp,
		"--exclude=backup", "--exclude=__pycache__",
		"--exclude=files", "--exclude=inbox", "--exclude=outbox",
		"--exclude=sent", "--exclude=failed", "--exclude=trash",
		"-C", b.Dir, ".")
	if err := cmd.Run(); err != nil {
		_ = os.Remove(tmp)
		return "", 0, err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return "", 0, err
	}
	_ = os.Chmod(path, 0o600)
	_ = os.WriteFile(filepath.Join(b.Dir, "last_backup_sent.txt"),
		[]byte(strconv.FormatInt(b.nowUnix(), 10)), 0o644)
	// Prune to the newest 7 manual archives (Python's keep).
	ents, _ := os.ReadDir(backupDir)
	type arch struct {
		name string
		mod  int64
	}
	var all []arch
	for _, e := range ents {
		if e.IsDir() || !strings.HasPrefix(e.Name(), "telegram-bridge-") ||
			!strings.HasSuffix(e.Name(), ".tar.gz") {
			continue
		}
		if info, err := e.Info(); err == nil {
			all = append(all, arch{e.Name(), info.ModTime().Unix()})
		}
	}
	if len(all) > 7 {
		sort.Slice(all, func(i, j int) bool { return all[i].mod < all[j].mod })
		for _, a := range all[:len(all)-7] {
			_ = os.Remove(filepath.Join(backupDir, a.name))
		}
	}
	info, err := os.Stat(path)
	if err != nil {
		return "", 0, err
	}
	return path, float64(info.Size()) / 1e6, nil
}

// cmdHabitAdd implements /habit <name>.
func (b *Bot) cmdHabitAdd(chatID int64, arg string, now int64) Reply {
	if strings.TrimSpace(arg) == "" {
		return textReply(chatID, shared.RLM+"نام عادت رو بنویس؛ مثلاً: "+shared.Code("/habit ورزش"))
	}
	h, err := b.Habits.Add(strings.TrimSpace(arg), now)
	if err != nil {
		return textReply(chatID, shared.RLM+"خطا در ساخت عادت: "+err.Error())
	}
	return Reply{ChatID: chatID, Text: fmt.Sprintf("%s✅ عادت «%s» ساخته شد (#%d). هر روز با /habits تیک بزن.", shared.RLM, shared.Esc(h.Name), h.ID),
		ParseMode: "html", Inline: panels.Foot(panels.Keyboard{}, "habits").InlineKeyboard}
}

// cmdHabitDel implements /habitdel #N (or by name).
func (b *Bot) cmdHabitDel(chatID int64, arg string) Reply {
	arg = strings.TrimSpace(arg)
	if id := parseID(arg); id > 0 {
		if ok, _ := b.Habits.Delete(id); ok {
			return textReply(chatID, fmt.Sprintf("%s🗑 عادت #%d حذف شد.", shared.RLM, id))
		}
		return textReply(chatID, fmt.Sprintf("%sعادت #%d پیدا نشد.", shared.RLM, id))
	}
	items, _ := b.Habits.Items()
	for _, h := range items {
		if h.Name == arg {
			_, _ = b.Habits.Delete(h.ID)
			return textReply(chatID, fmt.Sprintf("%s🗑 عادت «%s» حذف شد.", shared.RLM, shared.Esc(h.Name)))
		}
	}
	return textReply(chatID, shared.RLM+"عادت رو با شماره بگو؛ مثلاً: "+shared.Code("/habitdel #2"))
}

// cmdFocus implements /focus [25|off]. Bounds are Python's 5–180
// (FocusMin/MaxMinutes); a bare /focus starts the 25-minute
// default when nothing runs (Python parity), and /focus off with
// no timer says so instead of claiming a cancel.
func (b *Bot) cmdFocus(chatID int64, arg string, now int64) Reply {
	arg = strings.TrimSpace(arg)
	switch strings.ToLower(arg) {
	case "off", "خاموش", "لغو", "cancel":
		gone, err := reminders.FocusCancel(b.Reminders, b.Focus, now)
		if err != nil {
			return textReply(chatID, shared.RLM+"خطا در لغو تمرکز: "+err.Error())
		}
		if gone == 0 {
			return textReply(chatID, shared.RLM+"تایمری فعال نیست.")
		}
		return textReply(chatID, shared.RLM+"⏱ تمرکز لغو شد.")
	case "":
		sessions, _ := b.Focus.Load()
		for _, s := range sessions {
			if !s.Done {
				return textReply(chatID, fmt.Sprintf("%s⏱ تمرکز %d دقیقه‌ای در جریانه (شروع %s). لغو: %s",
					shared.RLM, s.Minutes, shared.TehranStr(s.Started, "%H:%M"), shared.Code("/focus off")))
			}
		}
		if _, _, err := reminders.FocusStart(b.Reminders, b.Focus, 25, now); err != nil {
			return textReply(chatID, shared.RLM+"خطا در شروع تمرکز: "+err.Error())
		}
		return textReply(chatID, fmt.Sprintf("%s⏱ تمرکز %d دقیقه‌ای شروع شد. پایانش یادآوری می‌شه. 🎯", shared.RLM, 25))
	default:
		mins, err := strconv.Atoi(shared.TranslateFaDigits(arg))
		if err != nil || mins < reminders.FocusMinMinutes || mins > reminders.FocusMaxMinutes {
			return textReply(chatID, shared.RLM+"دقیقه رو درست بگو (۵ تا ۱۸۰)؛ مثلاً: "+shared.Code("/focus 25"))
		}
		if _, _, err := reminders.FocusStart(b.Reminders, b.Focus, mins, now); err != nil {
			return textReply(chatID, shared.RLM+"خطا در شروع تمرکز: "+err.Error())
		}
		return textReply(chatID, fmt.Sprintf("%s⏱ تمرکز %d دقیقه‌ای شروع شد. پایانش یادآوری می‌شه. 🎯", shared.RLM, mins))
	}
}

// cmdProjects renders /projects with the tested projects.Panel
// builder (same text and buttons as the Python panel).
func (b *Bot) cmdProjects(chatID int64) Reply {
	return htmlReply(chatID, projects.Panel(b.projectList(), b.activeProjectID(),
		b.progressMap(), b.runningByProject(), b.queuedByProject(), b.nowUnix()))
}

// cmdProject renders /project <id> with projects.DetailPanel, or
// assigns a task with /project #N <name> ("حذف" unassigns).
func (b *Bot) cmdProject(chatID int64, arg string, now int64) Reply {
	fields := strings.Fields(arg)
	id := parseID(arg)
	if len(fields) > 1 {
		rest := strings.Join(fields[1:], " ")
		if rest == "حذف" || rest == "none" || rest == "-" {
			if err := b.Tasks.SetProject(id, ""); err != nil {
				return textReply(chatID, fmt.Sprintf("%sتسک #%d پیدا نشد.", shared.RLM, id))
			}
			return textReply(chatID, fmt.Sprintf("%s✅ تسک #%d از پروژه جدا شد.", shared.RLM, id))
		}
		pid := 0
		pname := ""
		if ps, err := b.Projects.Projects(true); err == nil {
			for _, pr := range ps {
				if pr.Name == rest {
					pid, pname = pr.ID, pr.Name
					break
				}
			}
		}
		if pid == 0 {
			return textReply(chatID, fmt.Sprintf("%sپروژه‌ای به اسم «%s» نیست.", shared.RLM, shared.Esc(rest)))
		}
		if err := b.Tasks.SetProject(id, strconv.Itoa(pid)); err != nil {
			return textReply(chatID, fmt.Sprintf("%sتسک #%d پیدا نشد.", shared.RLM, id))
		}
		return textReply(chatID, fmt.Sprintf("%s✅ تسک #%d رفت توی پروژهٔ «%s».", shared.RLM, id, shared.Esc(pname)))
	}
	p, err := b.Projects.ByID(id)
	if err != nil || p == nil {
		return textReply(chatID, fmt.Sprintf("%sپروژهٔ #%s پیدا نشد.", shared.RLM, shared.Esc(arg)))
	}
	return htmlReply(chatID, projects.DetailPanel(projects.DetailInput{
		Project: *p, ActiveID: b.activeProjectID(),
		// QueueOn is the master switch AND this project's own
		// switch — a project with queue_active=false used to
		// show as "▶️ فعال".
		Tasks: b.taskRefs(), QueueOn: b.state.QueueActive() && p.QueueActive, Now: now,
		Next: projects.SuggestNext(b.projectList(), b.taskRefs(), p.ID),
	}))
}

// cmdProjectNew implements /projectnew <name>.
func (b *Bot) cmdProjectNew(chatID int64, arg string, now int64) Reply {
	name := strings.TrimSpace(arg)
	if name == "" {
		return textReply(chatID, shared.RLM+"نام پروژه رو بنویس؛ مثلاً: "+shared.Code("/projectnew خانه"))
	}
	id, errMsg := b.Projects.Create(name, "", now)
	if errMsg != "" {
		return textReply(chatID, shared.RLM+shared.Esc(errMsg))
	}
	return textReply(chatID, fmt.Sprintf("%s✅ پروژهٔ «%s» ساخته شد (#%d).", shared.RLM, shared.Esc(name), id))
}

// cmdActive implements /active <id>.
func (b *Bot) cmdActive(chatID int64, arg string) Reply {
	id := parseID(arg)
	if ok, _ := b.Projects.SetActive(id); !ok {
		return textReply(chatID, fmt.Sprintf("%sپروژهٔ #%s پیدا نشد.", shared.RLM, shared.Esc(arg)))
	}
	return textReply(chatID, fmt.Sprintf("%s✅ پروژهٔ #%d فعال شد؛ تسک‌های تازه خودکار می‌رن توش.", shared.RLM, id))
}

// cmdSearch implements /search <query> over transcript, tasks,
// projects, reminders and habits (notes/reads need the
// notes module, which does not exist in Go yet).
func (b *Bot) cmdSearch(chatID int64, session, arg string) Reply {
	q := strings.TrimSpace(arg)
	if q == "" {
		return textReply(chatID, shared.RLM+"چی رو جستجو کنم؟ مثلاً: "+shared.Code("/search ورزش"))
	}
	habitViews := []digest.HabitView{}
	if items, err := b.Habits.Items(); err == nil {
		for _, h := range items {
			habitViews = append(habitViews, digest.HabitView{ID: h.ID, Name: h.Name})
		}
	}
	// Notes and read-later are part of the unified search (Python
	// HELP + search_all): the renderer already takes them — the
	// caller just never passed them (v0.6.13).
	noteViews := []digest.NoteView{}
	for _, n := range b.loadNotes().Items {
		noteViews = append(noteViews, digest.NoteView{ID: n.ID, Text: n.Text})
	}
	readViews := []digest.NoteView{}
	for _, rd := range b.loadReads().Items {
		readViews = append(readViews, digest.NoteView{ID: rd.ID, Text: rd.Text, Done: rd.Done})
	}
	text := digest.Search(digest.SearchInput{
		Query: q, TranscriptLines: b.transcriptLines(session),
		ArchiveLines: b.archiveTranscriptLines(),
		Tasks:        b.taskViews(), Projects: b.projectList(),
		Notes: noteViews, Reminders: b.reminderViews(), Habits: habitViews,
		Reads: readViews,
	})
	return textReply(chatID, text)
}

// cmdHealth implements /health: a live one-shot health snapshot
// (service, uptime, RAM, disk, unanswered messages, last backup,
// failed queue) — the same numbers the morning digest reports,
// on demand (v0.6.15).
func (b *Bot) cmdHealth(chatID int64) Reply {
	return Reply{ChatID: chatID, Text: health.Report(b.Dir, b.nowUnix()).Render(), ParseMode: "html"}
}

// cmdPing implements /ping (v0.6.20, instant simple commands):
// a pong plus the live Telegram API round-trip when the runner
// wired b.Ping — no worker turn, answered in under a second.
func (b *Bot) cmdPing(chatID int64) Reply {
	if b.Ping != nil {
		if ms, err := b.Ping(); err == nil {
			return textReply(chatID, shared.RLM+fmt.Sprintf(lang.T(b.Lang(), "ping.ms"), ms.Milliseconds()))
		}
		return textReply(chatID, shared.RLM+lang.T(b.Lang(), "ping.noapi"))
	}
	return textReply(chatID, shared.RLM+lang.T(b.Lang(), "ping.ok"))
}

// cmdTime implements /time (v0.6.20, instant simple commands):
// Tehran wall-clock time, Jalali date and Persian weekday.
func (b *Bot) cmdTime(chatID int64) Reply {
	now := b.nowUnix()
	if b.Lang() == lang.EN {
		return textReply(chatID, fmt.Sprintf("%s🕐 <b>%s</b>\n📅 %s — %s",
			shared.RLM,
			shared.Esc(shared.TehranStr(now, "%H:%M:%S")),
			shared.Esc(shared.TehranStr(now, "%Y/%m/%d")),
			shared.Esc(shared.TehranWeekdayEN(now))))
	}
	return textReply(chatID, fmt.Sprintf("%s🕐 <b>%s</b>\n📅 %s — %s",
		shared.RLM,
		shared.Esc(shared.TehranStr(now, "%H:%M:%S")),
		shared.Esc(shared.JalaliStr(now, "%Y/%m/%d")),
		shared.Esc(shared.WeekdayName(shared.TehranDayStart(now)))))
}

// cmdBackupTest implements /backuptest: a dry-run restore of the
// newest bridge archive into a temp dir, verifying the files a
// live bridge needs (v0.6.15). Synchronous — a ~1MB tar extracts
// in well under a second — and it never touches the live dir.
func (b *Bot) cmdBackupTest(chatID int64) Reply {
	return Reply{ChatID: chatID, Text: health.RenderBackupReport(health.TestBackup(b.Dir)), ParseMode: "html"}
}

// cmdFailed implements /failed: the parked-outbox queue with its
// automatic-retry state (v0.6.15).
func (b *Bot) cmdFailed(chatID int64) Reply {
	return Reply{ChatID: chatID, Text: health.FailedStatusText(b.Dir, b.nowUnix()), ParseMode: "html"}
}

// cmdProactive implements /proactive: the suggestion cycle's live
// status — state, slots, next slot, sent/skipped counters
// (v0.6.27). The mute/unmute toggle is a real button here
// (v0.6.34): the help text promises "از همون‌جا خاموش یا
// روشنش کن", so the panel must actually offer it — muting used
// to require typing the sentence to a worker turn.
func (b *Bot) cmdProactive(chatID int64) Reply {
	cfg, _ := proactive.Load(b.Dir)
	toggle := panels.Button{Text: lang.T(b.Lang(), "pro.mute"), CallbackData: "pro:mute"}
	if cfg.Muted {
		toggle = panels.Button{Text: lang.T(b.Lang(), "pro.unmute"), CallbackData: "pro:unmute"}
	}
	return Reply{ChatID: chatID, Text: proactive.StatusText(cfg, b.nowUnix()), ParseMode: "html",
		Inline: panels.Foot(panels.Keyboard{InlineKeyboard: [][]panels.Button{
			{toggle},
		}}, "").InlineKeyboard,
	}
}

// cmdRemind implements /remind <delay|time|fa> <text>.
func (b *Bot) cmdRemind(chatID int64, arg string, now int64) Reply {
	body := strings.TrimSpace(arg)
	if body == "" {
		return textReply(chatID, shared.RLM+"یادآوری چی و کی؟ مثلاً: "+shared.Code("/remind 30m تماس با علی"))
	}
	// Repeat prefix: "daily 08:30 text" / "روزانه 08:30 text".
	if every, rest := reminders.ParseRepeatPrefix(body); every > 0 {
		fields := strings.Fields(rest)
		if len(fields) == 0 {
			return textReply(chatID, shared.RLM+"ساعت و متن یادآوری رو هم بگو.")
		}
		delay, ok := reminders.ParseRemindDelay(fields[0], now)
		if !ok {
			return textReply(chatID, shared.RLM+"ساعت رو درست بگو؛ مثلاً: "+shared.Code("/remind daily 08:30 بیدار شدن"))
		}
		text := strings.TrimSpace(strings.TrimPrefix(rest, fields[0]))
		id, err := b.Reminders.Add(text, now+delay, every, "")
		if err != nil {
			return textReply(chatID, shared.RLM+"خطا در ساخت یادآوری: "+err.Error())
		}
		return textReply(chatID, fmt.Sprintf("%s✅ یادآوری #%d ساخته شد (تکرار %s).", shared.RLM, id, reminders.RepeatLabel(every)))
	}
	// Persian natural language: "فردا ساعت ۹ صبح …", "۱۰ دقیقه دیگه …".
	// ParseFaRemindTime returns SECONDS FROM NOW (all four branches),
	// so the absolute fire time is now+at — passing at directly
	// stored an epoch of 1970 and fired immediately (live bug).
	if at, text, ok := reminders.ParseFaRemindTime(body, now); ok {
		id, err := b.Reminders.Add(text, now+at, 0, "")
		if err != nil {
			return textReply(chatID, shared.RLM+"خطا در ساخت یادآوری: "+err.Error())
		}
		return textReply(chatID, fmt.Sprintf("%s✅ یادآوری #%d برای %s ساخته شد.", shared.RLM, id, shared.Code(shared.TehranStr(now+at, "%H:%M"))))
	}
	// Relative delay or clock time: first token is the when, rest is text.
	fields := strings.Fields(body)
	delay, ok := reminders.ParseRemindDelay(fields[0], now)
	if !ok || len(fields) < 2 {
		return textReply(chatID, shared.RLM+"زمان رو نفهمیدم؛ مثلاً: "+shared.Code("/remind 30m تماس با علی")+" یا "+shared.Code("/remind 08:30 بیدار شدن"))
	}
	text := strings.TrimSpace(strings.TrimPrefix(body, fields[0]))
	id, err := b.Reminders.Add(text, now+delay, 0, "")
	if err != nil {
		return textReply(chatID, shared.RLM+"خطا در ساخت یادآوری: "+err.Error())
	}
	return textReply(chatID, fmt.Sprintf("%s✅ یادآوری #%d ساخته شد.", shared.RLM, id))
}

// cmdArchive implements /archive: moves done tasks older than 30 days.
func (b *Bot) cmdArchive(chatID int64, now int64) Reply {
	n, err := b.Tasks.ArchiveOld(b.Archive, time.Unix(now, 0))
	if err != nil {
		return textReply(chatID, shared.RLM+"خطا در بایگانی: "+err.Error())
	}
	return textReply(chatID, fmt.Sprintf("%s🗂 %d تسک قدیمی بایگانی شد. بایگانی الان %d تسک داره.", shared.RLM, n, b.Archive.Len()))
}

// cmdPin implements /pin #N (task). Note pins need the notes module.
func (b *Bot) cmdPin(chatID int64, arg string) Reply {
	if strings.HasPrefix(strings.TrimSpace(arg), "note") {
		return deferReply(chatID, "no-module:/pin-note")
	}
	id := parseID(arg)
	if id <= 0 {
		return deferReply(chatID, "no-module:/pin-dashboard")
	}
	pinned, err := b.Tasks.TogglePin(id)
	if err != nil {
		return textReply(chatID, fmt.Sprintf("%sتسک #%d پیدا نشد.", shared.RLM, id))
	}
	if pinned {
		return textReply(chatID, fmt.Sprintf("%s📌 تسک #%d پین شد.", shared.RLM, id))
	}
	return textReply(chatID, fmt.Sprintf("%s📌 پین تسک #%d برداشته شد.", shared.RLM, id))
}

// cmdPriority implements /priority #N <بالا|معمولی|کم>.
func (b *Bot) cmdPriority(chatID int64, arg string) Reply {
	fields := strings.Fields(arg)
	if len(fields) < 2 {
		return textReply(chatID, shared.RLM+"اولویت رو هم بگو؛ مثلاً: "+shared.Code("/priority #3 بالا"))
	}
	id := parseID(fields[0])
	pri := tasks.PriorityNormal
	switch fields[1] {
	case "بالا", "high", "زیاد":
		pri = tasks.PriorityHigh
	case "کم", "low":
		pri = tasks.PriorityLow
	case "معمولی", "normal", "متوسط":
		pri = tasks.PriorityNormal
	default:
		return textReply(chatID, shared.RLM+"اولویت باید بالا، معمولی یا کم باشه.")
	}
	if err := b.Tasks.SetPriority(id, pri); err != nil {
		return textReply(chatID, fmt.Sprintf("%sتسک #%d پیدا نشد.", shared.RLM, id))
	}
	return textReply(chatID, fmt.Sprintf("%s✅ اولویت تسک #%d شد «%s».", shared.RLM, id, fields[1]))
}

// cmdDue implements /due #N <token>.
func (b *Bot) cmdDue(chatID int64, arg string, now int64) Reply {
	fields := strings.Fields(arg)
	if len(fields) < 2 {
		return textReply(chatID, shared.RLM+"موعد رو هم بگو؛ مثلاً: "+shared.Code("/due #3 فردا"))
	}
	id := parseID(fields[0])
	// Join the rest: multi-word tokens ("پس فردا", "3 روز") must
	// reach the parser whole — fields[1] alone ("پس", "3") parsed
	// as DueNone and silently CLEARED the due date.
	due, tok := tasks.ParseDueToken(strings.Join(fields[1:], " "), now)
	if tok == tasks.DueNone {
		return textReply(chatID, shared.RLM+"موعد رو نفهمیدم؛ مثلاً: "+shared.Code("/due #3 فردا"))
	}
	if err := b.Tasks.SetDue(id, due); err != nil {
		return textReply(chatID, fmt.Sprintf("%sتسک #%d پیدا نشد.", shared.RLM, id))
	}
	if due == 0 {
		return textReply(chatID, fmt.Sprintf("%s✅ موعد تسک #%d برداشته شد.", shared.RLM, id))
	}
	return textReply(chatID, fmt.Sprintf("%s✅ موعد تسک #%d شد %s.", shared.RLM, id, shared.Code(shared.JalaliStr(due, "%Y/%m/%d"))))
}

// cmdRepeat implements /repeat #N <روزانه|هفتگی|ماهانه|خاموش>.
func (b *Bot) cmdRepeat(chatID int64, arg string) Reply {
	fields := strings.Fields(arg)
	if len(fields) < 2 {
		return textReply(chatID, shared.RLM+"تکرار رو هم بگو؛ مثلاً: "+shared.Code("/repeat #3 روزانه"))
	}
	id := parseID(fields[0])
	// Join the rest: "هر روز" is one token — fields[1] alone
	// ("هر") parsed as "" and silently turned repeat OFF.
	rep := tasks.ParseRepeatToken(strings.Join(fields[1:], " "))
	if rep == "" {
		return textReply(chatID, shared.RLM+"تکرار رو نفهمیدم؛ مثلاً: "+shared.Code("/repeat #3 روزانه"))
	}
	if rep == "clear" {
		rep = ""
	}
	if err := b.Tasks.SetRepeat(id, rep); err != nil {
		return textReply(chatID, fmt.Sprintf("%sتسک #%d پیدا نشد.", shared.RLM, id))
	}
	if rep == "" {
		return textReply(chatID, fmt.Sprintf("%s✅ تکرار تسک #%d خاموش شد.", shared.RLM, id))
	}
	return textReply(chatID, fmt.Sprintf("%s✅ تسک #%d تکرارشونده شد (%s).", shared.RLM, id, tasks.RepeatLabel(rep)))
}

// cmdSub implements /sub #N <text>.
func (b *Bot) cmdSub(chatID int64, arg string) Reply {
	fields := strings.Fields(arg)
	if len(fields) < 2 {
		return textReply(chatID, shared.RLM+"متن زیروظیفه رو هم بگو؛ مثلاً: "+shared.Code("/sub #3 خرید شیر"))
	}
	id := parseID(fields[0])
	text := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(arg), fields[0]))
	if _, err := b.Tasks.AddSubtask(id, text); err != nil {
		return textReply(chatID, fmt.Sprintf("%sتسک #%d پیدا نشد.", shared.RLM, id))
	}
	return textReply(chatID, fmt.Sprintf("%s✅ زیروظیفه به تسک #%d اضافه شد: %s", shared.RLM, id, shared.Esc(text)))
}

// cmdShortcuts renders /shortcuts from shortcuts.json.
func (b *Bot) cmdShortcuts(chatID int64) Reply {
	raw, err := os.ReadFile(filepath.Join(b.Dir, "shortcuts.json"))
	if err != nil {
		return textReply(chatID, shared.RLM+"⚡ هنوز میان‌بری نداری. ساخت: "+shared.Code("/shortcut نام متن"))
	}
	var d struct {
		Items []struct {
			Name string `json:"name"`
			Text string `json:"text"`
		} `json:"items"`
	}
	if json.Unmarshal(raw, &d) != nil || len(d.Items) == 0 {
		return textReply(chatID, shared.RLM+"⚡ هنوز میان‌بری نداری. ساخت: "+shared.Code("/shortcut نام متن"))
	}
	lines := []string{shared.RLM + "<b>⚡ میان‌برها</b>"}
	for _, it := range d.Items {
		lines = append(lines, fmt.Sprintf("• <b>%s</b> — %s", shared.Esc(it.Name), shared.Esc(it.Text)))
	}
	return textReply(chatID, strings.Join(lines, "\n"))
}

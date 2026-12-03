// Package bot is the runtime engine of the Go bridge: the wiring layer
// that was missing after step 4.
//
// Steps 1–4 built pure, parity-tested modules (poll, gateway, outbox,
// tasks, reminders, panels, games, habits, projects, digest).
// This package connects them into a working bot:
//
//   - Bot opens the bridge directory's state files on a snapshot-safe
//     basis (every store tolerates a missing file, like the Python bot
//     which creates tasks.json lazily).
//   - Dispatch routes one inbox record to a handler: bot-local commands
//     are answered here from the modules; free text and worker-mediated
//     panels (goals/feed/spaces/ideas/…) are Deferred — they still need
//     a Muse worker turn, exactly as in the Python bridge where the bot
//     drops inbox and wakes Muse.
//   - RunOnce is the live loop (poll → claim → dispatch → outbox +
//     flush); RunShadow replays a snapshot inbox into a shadow outbox
//     without touching the network, the token, or any live file.
//
// Shadow mode is the cutover gate: the engine must prove itself on
// recorded traffic before the systemd service ever switches to Go.
//
// Design note (سایفر's standing directive, msg 570038570): clean Go,
// not a line-by-line port. Only user-facing behavior is preserved —
// the same commands, callback_data strings, panel texts and button
// layouts — while internals are idiomatic Go.
package bot

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"musebridge/digest"
	"musebridge/games"
	"musebridge/habits"
	"musebridge/lang"
	"musebridge/panels"
	"musebridge/projects"
	"musebridge/reminders"
	"musebridge/shared"
	"musebridge/tasks"
)

// defaultRestartBridge restarts the live Go runner service.
// The caller (sys:restart_bridgeok) waits a few seconds first so
// its ack edit is sent before the process dies.
func defaultRestartBridge() {
	cmd := exec.Command("systemctl", "restart", "telegram-bridge-go.service")
	_ = cmd.Run()
}

// ActionButton is one outbox-style button: tapping it sends the action
// back as a "[دکمه] <action>" message.
type ActionButton struct {
	Text   string `json:"text"`
	Action string `json:"action"`
}

// Reply is one engine answer. Inline carries the Telegram inline
// keyboard (callback_data buttons, as the Python bot sends); Actions
// carries outbox-style worker-action buttons. A Reply with Deferred
// set means the engine cannot answer — a Muse worker turn is needed
// (free text, or a worker-mediated app panel).
// PollRequest is a sendPoll request carried by a Reply (/poll):
// the runner writes it into the outbox file as "poll" and the
// flusher sends it with SendPoll (which registers the poll so
// votes come back as "[نظرسنجی]" notes).
type PollRequest struct {
	Question string   `json:"question"`
	Options  []string `json:"options"`
	Multi    bool     `json:"multi"`
}

type Reply struct {
	ChatID    int64             `json:"chat_id"`
	Text      string            `json:"text"`
	ParseMode string            `json:"parse_mode,omitempty"`
	Inline    [][]panels.Button `json:"inline_keyboard,omitempty"`
	Actions   [][]ActionButton  `json:"buttons,omitempty"`
	File      string            `json:"file,omitempty"`
	Poll      *PollRequest      `json:"poll,omitempty"`
	TaskDone  int               `json:"task_done,omitempty"`
	// ReplyKB is a persistent reply keyboard (Telegram
	// ReplyKeyboardMarkup: the phone's keypad) to send with
	// this reply — used by the language switch (v0.6.40):
	// unlike inline keyboards, a reply keyboard only changes
	// on the phone when the bot SENDS it, so switching
	// language must re-send the keypad in the new language.
	// A reply carries either an inline keyboard or a reply
	// keyboard, never both (one reply_markup per message).
	ReplyKB     map[string]any `json:"reply_keyboard,omitempty"`
	Deferred    bool           `json:"-"`
	DeferReason string         `json:"-"`
	// Edit is the message to edit in place instead of sending
	// a new one (Python's edit() on the tapped panel message).
	// Set by Dispatch for button taps, from the record's
	// MessageID; zero means send a new message.
	Edit int64 `json:"-"`
	// QueueKick asks the runner to dispatch the next queued task
	// of every idle lane right after this reply (qu:start).
	QueueKick bool `json:"-"`
	// NoEdit keeps this reply a fresh message even when it
	// answers a tap (a new event, not a panel update — the
	// dice duel result).
	NoEdit bool `json:"-"`
	// RewriteText, when set on a Deferred reply, replaces the
	// restored inbox record's text: a pending answer keeps its
	// question context for the worker (Python parity: the bot
	// rewrites the record as "[پنل‌پاسخ: kind] text" instead of
	// leaving a bare answer with no record of what was asked).
	RewriteText string `json:"-"`
	// FollowUpUID, when set on a Deferred reply, says the text
	// belongs to the turn with that update_id (v0.6.14, the ✏️
	// button under a reply or on the ⏳ card): the runner first
	// tries to append it to that turn's claimed record, and
	// only when that turn is already finished does the
	// RewriteText path run. Since v0.6.29 the ✏️ is only on the
	// ⏳ card — delivered replies carry no follow-up button.
	FollowUpUID int64 `json:"-"`
}

// htmlReply builds a parsed-HTML reply from a rendered panel.
func htmlReply(chatID int64, p panels.Panel) Reply {
	return Reply{ChatID: chatID, Text: p.Text, ParseMode: "html", Inline: p.Keyboard.InlineKeyboard}
}

// textReply builds an HTML reply. Call sites embed <code>/<b>
// markup via shared.Code/Esc and were written as if the reply
// were HTML — sending them as plain text showed literal tags.
// User content is Esc'd at the call sites; a malformed tag falls
// back to stripped plain text in the sender (400 → stripTags).
func textReply(chatID int64, text string) Reply {
	return Reply{ChatID: chatID, Text: text, ParseMode: "html"}
}

// confirmKB is the keyboard for a two-step destructive confirm
// (v0.6.34): [🗑 بله …] [❌ نه → parent] plus the standard home
// row, so a confirm panel is never a dead end — every panel has
// a way back to its parent and to the main menu.
func confirmKB(yesText, yesCB, noCB string) [][]panels.Button {
	return [][]panels.Button{
		{{Text: yesText, CallbackData: yesCB}, {Text: "❌ نه", CallbackData: noCB}},
		{{Text: "🏠 منوی اصلی", CallbackData: "menu"}},
	}
}

// deferReply marks a record as needing a Muse worker turn.
func deferReply(chatID int64, reason string) Reply {
	return Reply{ChatID: chatID, Deferred: true, DeferReason: reason}
}

// State is the slice of state.json the engine reads and writes.
// Unknown keys are preserved verbatim on save. dirty tracks only
// the keys this engine changed since Open, so SaveState merges
// those onto a fresh read instead of writing back a stale copy
// that would clobber the offset or keys the poll loop and the
// runner wrote meanwhile (all three take shared.StateJSONMu).
type State struct {
	raw   map[string]json.RawMessage
	dirty map[string]bool
}

// get decodes one known key into v; false when absent or unparsable.
func (s *State) get(key string, v any) bool {
	b, ok := s.raw[key]
	if !ok {
		return false
	}
	return json.Unmarshal(b, v) == nil
}

// set encodes one known key and marks it dirty for SaveState.
func (s *State) set(key string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	s.raw[key] = b
	if s.dirty == nil {
		s.dirty = map[string]bool{}
	}
	s.dirty[key] = true
	return nil
}

// Pending returns the pending-input kind ("newtask", "newnote", …) or "".
func (s *State) Pending() string {
	var p any
	if !s.get("pending", &p) || p == nil {
		return ""
	}
	if str, ok := p.(string); ok {
		return str
	}
	return ""
}

// PendingTS returns the unix time the pending prompt was set (0
// when cleared or never set).
func (s *State) PendingTS() int64 {
	var ts int64
	if !s.get("pending_ts", &ts) {
		return 0
	}
	return ts
}

// Lang returns the owner's UI language from state.json ("lang").
// No stored choice means Persian: the current install predates
// i18n, and a fresh install writes "en" via install.sh instead.
func (b *Bot) Lang() lang.Lang {
	var s string
	if b.state != nil && b.state.get("lang", &s) && s != "" {
		return lang.Normalize(s)
	}
	return lang.Default
}

// SetLang persists the owner's UI language ("fa" | "en").
func (b *Bot) SetLang(l lang.Lang) error {
	if err := b.state.set("lang", string(lang.Normalize(string(l)))); err != nil {
		return err
	}
	return b.SaveState()
}

// QueueActive reports the master queue switch (default false).
func (s *State) QueueActive() bool {
	var b bool
	s.get("queue_active", &b)
	return b
}

// SystemName returns the bridge display name (default "Muse Bridge").
func (s *State) SystemName() string {
	var name string
	if s.get("system_name", &name) && name != "" {
		return name
	}
	return "Muse Bridge"
}

// Bot is the engine over one bridge directory. In shadow mode Dir is
// a snapshot copy, so handler writes can never reach live state.
type Bot struct {
	Dir string
	Now func() int64 // unix seconds; defaults to time.Now

	// Ping measures the Telegram API round-trip for sys:speed
	// (🚀 تست سرعت): set by the runner from its live client;
	// nil means no live check is available.
	Ping func() (time.Duration, error)
	// restartBridge restarts the live runner service (sys:
	// restart_bridgeok). Set in Open; tests override it so a
	// test never restarts the real service.
	restartBridge func()

	Tasks     *tasks.Store
	Reminders *reminders.Store
	Focus     *reminders.FocusStore
	Habits    *habits.Store
	Projects  *projects.Store
	Archive   *tasks.Archive
	Games     *games.Store
	state     *State

	// curUpdateID is the update_id of the record currently being
	// dispatched (0 outside Dispatch): inboxQueue skips it, so
	// the 📬 صف پیام‌ها panel and /system never count the very
	// message that opened them (v0.6.13 — the tap's own claimed
	// record used to show up as "🔄 در حال انجام").
	curUpdateID int64

	// Test/location overrides (empty = the Python defaults under
	// ~: browse root ~/workspace, library roots
	// ~/workspace/your_files + ~/workspace/goals/*/files, cron
	// roots ~/workspace/cron.d + ~/workspace/goals/**/crons,
	// cron archive ~/workspace/cron.d/_archive). Tests point
	// them at temp dirs so no real user file is ever read.
	browseRootOverride   string
	libraryRootsOverride []string
	cronRoots            []string
	cronArchiveDir       string
}

// Open loads every store in dir, tolerating missing files (the Python
// bot creates tasks.json, habits.json, … lazily, so absence is normal).
func Open(dir string, now func() int64) (*Bot, error) {
	if now == nil {
		now = func() int64 { return time.Now().Unix() }
	}
	// A corrupt store file must not brick the bridge (systemd
	// restart loop): Python tolerated corrupt stores with a
	// default. Quarantine the file aside and start empty.
	for _, name := range []string{"tasks.json", "habits.json",
		"projects.json", "archive.json", "state.json", "claude_games.json",
		"reminders.json", "focus.json", "snooze.json"} {
		quarantineCorrupt(filepath.Join(dir, name))
	}
	b := &Bot{Dir: dir, Now: now, restartBridge: defaultRestartBridge}
	var err error
	if b.Tasks, err = tasks.Open(filepath.Join(dir, "tasks.json")); err != nil {
		return nil, fmt.Errorf("tasks: %w", err)
	}
	b.Reminders = &reminders.Store{Path: filepath.Join(dir, "reminders.json")}
	b.Focus = &reminders.FocusStore{Path: filepath.Join(dir, "focus.json")}
	if b.Habits, err = habits.Open(filepath.Join(dir, "habits.json")); err != nil {
		return nil, fmt.Errorf("habits: %w", err)
	}
	if b.Projects, err = projects.Open(filepath.Join(dir, "projects.json")); err != nil {
		return nil, fmt.Errorf("projects: %w", err)
	}
	if b.Archive, err = tasks.OpenArchive(filepath.Join(dir, "archive.json")); err != nil {
		return nil, fmt.Errorf("archive: %w", err)
	}
	if b.Games, err = games.Load(filepath.Join(dir, "claude_games.json")); err != nil {
		return nil, fmt.Errorf("games: %w", err)
	}
	if err := b.loadState(); err != nil {
		return nil, err
	}
	return b, nil
}

// quarantineCorrupt moves a present-but-invalid JSON store file
// aside (never deleting user data) so Open can start empty.
// A missing or empty file is left alone; a literal "null" is
// valid JSON and handled by the nil-map guards instead.
func quarantineCorrupt(path string) {
	b, err := os.ReadFile(path)
	if err != nil {
		return
	}
	shared.QuarantineCorrupt(path, b)
}

func (b *Bot) loadState() error {
	b.state = &State{raw: map[string]json.RawMessage{}, dirty: map[string]bool{}}
	raw, err := os.ReadFile(filepath.Join(b.Dir, "state.json"))
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("state: %w", err)
	}
	if len(raw) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, &b.state.raw); err != nil {
		// A corrupt state.json must not take the engine down; the
		// Python bot would fail the same way, but the shadow engine
		// reports it instead of guessing.
		return fmt.Errorf("state: corrupt %s: %w", filepath.Join(b.Dir, "state.json"), err)
	}
	// A literal "null" unmarshals to a nil map; State.set on it
	// would panic.
	if b.state.raw == nil {
		b.state.raw = map[string]json.RawMessage{}
	}
	return nil
}

// SaveState merges only the keys this engine changed onto a fresh
// read of state.json and writes it atomically, under the
// process-wide state lock. A blind write of the Open-time copy
// would regress the offset and drop keys written since.
func (b *Bot) SaveState() error {
	if len(b.state.dirty) == 0 {
		return nil
	}
	shared.StateJSONMu.Lock()
	defer shared.StateJSONMu.Unlock()
	path := filepath.Join(b.Dir, "state.json")
	cur := map[string]json.RawMessage{}
	if raw, err := os.ReadFile(path); err == nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, &cur); err != nil {
			return fmt.Errorf("state: %w", err)
		}
		if cur == nil {
			cur = map[string]json.RawMessage{}
		}
	} else if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("state: %w", err)
	}
	for k := range b.state.dirty {
		cur[k] = b.state.raw[k]
	}
	if err := shared.SaveJSON(path, cur); err != nil {
		return err
	}
	b.state.dirty = map[string]bool{}
	return nil
}

// SetPending records (or clears, with "") the pending-input kind.
// Clearing stamps pending_ts = 0 (not now): a cleared pending must
// never look fresh once the expiry check runs.
func (b *Bot) SetPending(kind string) error {
	var v any
	if kind != "" {
		v = kind
	}
	if err := b.state.set("pending", v); err != nil {
		return err
	}
	ts := b.Now()
	if kind == "" {
		ts = 0
	}
	if err := b.state.set("pending_ts", ts); err != nil {
		return err
	}
	return b.SaveState()
}

// nowUnix returns the engine clock.
func (b *Bot) nowUnix() int64 {
	if b.Now != nil {
		return b.Now()
	}
	return time.Now().Unix()
}

// ---- conversions from stores to the renderers' view types ----------

// panelTasks converts the task store to panels.Task values.
func (b *Bot) panelTasks() []panels.Task {
	out := []panels.Task{}
	projNames := map[int]string{}
	if b.Projects != nil {
		if ps, err := b.Projects.Projects(true); err == nil {
			for _, p := range ps {
				projNames[p.ID] = p.Name
			}
		}
	}
	for _, t := range b.Tasks.All() {
		pt := panels.Task{
			ID: t.ID, Text: t.Text, Status: string(t.Status),
			Due: t.Due, Pinned: t.Pinned, Repeat: t.Repeat, QPos: t.Qpos,
		}
		switch t.Priority {
		case tasks.PriorityHigh:
			pt.Priority = "high"
		case tasks.PriorityLow:
			pt.Priority = "low"
		default:
			pt.Priority = "normal"
		}
		if pid, err := strconv.Atoi(t.ProjectID); err == nil && pid != 0 {
			pt.ProjectID = pid
			pt.Project = projNames[pid]
		} else if t.ProjectID != "" {
			pt.Project = t.ProjectID
		}
		for i, st := range t.Subtasks {
			done := i < len(t.SubtasksDone) && t.SubtasksDone[i]
			pt.Subs = append(pt.Subs, panels.Subtask{Text: st, Done: done})
		}
		out = append(out, pt)
	}
	return out
}

// taskViews converts the task store to digest.TaskView values.
func (b *Bot) taskViews() []digest.TaskView {
	out := []digest.TaskView{}
	projNames := map[int]string{}
	if b.Projects != nil {
		if ps, err := b.Projects.Projects(true); err == nil {
			for _, p := range ps {
				projNames[p.ID] = p.Name
			}
		}
	}
	for _, t := range b.Tasks.All() {
		v := digest.TaskView{
			ID: t.ID, Text: t.Text, Status: string(t.Status),
			Due: t.Due, DoneAt: t.DoneAt, QPos: t.Qpos, Pinned: t.Pinned,
		}
		switch t.Priority {
		case tasks.PriorityHigh:
			v.Priority = "high"
		case tasks.PriorityLow:
			v.Priority = "low"
		default:
			v.Priority = "normal"
		}
		if pid, err := strconv.Atoi(t.ProjectID); err == nil && pid != 0 {
			v.ProjectID = pid
			v.Project = projNames[pid]
		} else if t.ProjectID != "" {
			v.Project = t.ProjectID
		}
		for i := range t.Subtasks {
			v.SubTotal++
			if i < len(t.SubtasksDone) && t.SubtasksDone[i] {
				v.SubDone++
			}
		}
		out = append(out, v)
	}
	return out
}

// reminderViews converts the reminder store to digest.ReminderView values.
func (b *Bot) reminderViews() []digest.ReminderView {
	items, err := b.Reminders.Load()
	if err != nil {
		return nil
	}
	out := []digest.ReminderView{}
	for _, r := range items {
		out = append(out, digest.ReminderView{ID: r.ID, Text: r.Text, At: r.At, Every: r.Every})
	}
	return out
}

// projectList returns all projects (including archived) for panels.
func (b *Bot) projectList() []projects.Project {
	if b.Projects == nil {
		return nil
	}
	ps, err := b.Projects.Projects(true)
	if err != nil {
		return nil
	}
	return ps
}

// activeProjectID returns the active project id, or 0.
func (b *Bot) activeProjectID() int {
	if b.Projects == nil {
		return 0
	}
	id, err := b.Projects.ActiveID()
	if err != nil {
		return 0
	}
	return id
}

// ---- best-effort live counters for /status -------------------------

// countJSONItems counts the items array of a {"items": [...]} or
// {"<key>": [...]} file; 0 when the file is missing or unparsable.
func countJSONItems(path string) int {
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) == 0 {
		return 0
	}
	var d map[string]json.RawMessage
	if err := json.Unmarshal(raw, &d); err != nil {
		return 0
	}
	for _, v := range d {
		var arr []json.RawMessage
		if err := json.Unmarshal(v, &arr); err == nil {
			return len(arr)
		}
	}
	var arr []json.RawMessage
	if err := json.Unmarshal(raw, &arr); err == nil {
		return len(arr)
	}
	return 0
}

// systemInfo gathers live machine numbers for /status and /system.
// Every probe is best-effort: a failed probe yields "؟" rather than
// taking the reply down.
func systemInfo() (freeMem string, bridgeActive bool, diskFree string) {
	freeMem = "؟"
	if b, err := os.ReadFile("/proc/meminfo"); err == nil {
		var total, avail int64
		for _, ln := range strings.Split(string(b), "\n") {
			f := strings.Fields(ln)
			if len(f) < 2 {
				continue
			}
			n, err := strconv.ParseInt(f[1], 10, 64)
			if err != nil {
				continue
			}
			switch f[0] {
			case "MemTotal:":
				total = n / 1024
			case "MemAvailable:":
				avail = n / 1024
			}
		}
		if total > 0 {
			freeMem = fmt.Sprintf("%d از %d", avail, total)
		}
	}
	// Either runner counts: after the Go cutover the Python
	// service is permanently inactive, so checking only it
	// made /status and /system report the bridge as down.
	for _, svc := range []string{"telegram-bridge-go.service", "telegram-bridge.service"} {
		if out, err := exec.Command("systemctl", "is-active", svc).Output(); err == nil && strings.TrimSpace(string(out)) == "active" {
			bridgeActive = true
			break
		}
	}
	var st syscall.Statfs_t
	if err := syscall.Statfs("/", &st); err == nil {
		free := st.Bavail * uint64(st.Bsize) / (1024 * 1024)
		diskFree = fmt.Sprintf("%d MB", free)
	} else {
		diskFree = "؟"
	}
	return freeMem, bridgeActive, diskFree
}

// dashboardInput builds the /status panel input from live state.
func (b *Bot) dashboardInput() panels.DashboardInput {
	freeMem, active, _ := systemInfo()
	now := b.nowUnix()
	_ = now
	open := 0
	for _, t := range b.Tasks.All() {
		if t.Status != tasks.StatusDone {
			open++
		}
	}
	rems, _ := b.Reminders.Load()
	return panels.DashboardInput{
		Lang:         string(b.Lang()),
		BridgeActive: active,
		BridgeStatus: map[bool]string{true: "active", false: "inactive"}[active],
		RelayLabel:   "چت اصلی",
		FreeMem:      freeMem,
		OpenTasks:    open,
		Notes:        countJSONItems(filepath.Join(b.Dir, "notes.json")),
		Reminders:    len(rems),
		EnabledCrons: countJSONItems(filepath.Join(b.Dir, "crons.json")),
		LastBackup:   lastBackupLabel(b.Dir, b.Lang()),
	}
}

// lastBackupLabel reports the newest backup file's age, like the
// Python dashboard ("هنوز گرفته نشده" when there is none).
func lastBackupLabel(dir string, l lang.Lang) string {
	noBackup := lang.T(l, "dash.no_backup")
	ents, err := os.ReadDir(filepath.Join(dir, "backup"))
	if err != nil || len(ents) == 0 {
		return noBackup
	}
	var newest time.Time
	for _, e := range ents {
		if info, err := e.Info(); err == nil && info.ModTime().After(newest) {
			newest = info.ModTime()
		}
	}
	if newest.IsZero() {
		return noBackup
	}
	d := time.Since(newest)
	if l == lang.EN {
		switch {
		case d < time.Hour:
			return fmt.Sprintf("%d min ago", int(d.Minutes())+1)
		case d < 24*time.Hour:
			return fmt.Sprintf("%d hours ago", int(d.Hours())+1)
		default:
			return fmt.Sprintf("%d days ago", int(d.Hours()/24)+1)
		}
	}
	switch {
	case d < time.Hour:
		return fmt.Sprintf("%d دقیقه پیش", int(d.Minutes())+1)
	case d < 24*time.Hour:
		return fmt.Sprintf("%d ساعت پیش", int(d.Hours())+1)
	default:
		return fmt.Sprintf("%d روز پیش", int(d.Hours()/24)+1)
	}
}

// transcriptLines reads the session transcript for /search context.
func (b *Bot) transcriptLines(session string) []string {
	name := "transcript.md"
	if session != "" && session != "main" {
		name = "transcript-" + session + ".md"
	}
	raw, err := os.ReadFile(filepath.Join(b.Dir, name))
	if err != nil || len(raw) == 0 {
		return nil
	}
	return strings.Split(string(raw), "\n")
}

// archiveTranscriptLines reads the rotated transcript history
// (transcript-archive*.md) for /search: the live transcript is
// capped at 200KB and its head moves here, so a search of the
// live file alone misses everything older than the last rotation
// (v0.6.15). Newest archive first, so recent history outranks
// old history when the hit cap is reached.
func (b *Bot) archiveTranscriptLines() []string {
	ents, err := os.ReadDir(b.Dir)
	if err != nil {
		return nil
	}
	type arch struct {
		name string
		mod  time.Time
	}
	var all []arch
	for _, e := range ents {
		if e.IsDir() || !strings.HasPrefix(e.Name(), "transcript-archive") ||
			!strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		if info, err := e.Info(); err == nil {
			all = append(all, arch{e.Name(), info.ModTime()})
		}
	}
	sort.Slice(all, func(i, j int) bool { return all[i].mod.After(all[j].mod) })
	var lines []string
	for _, a := range all {
		raw, err := os.ReadFile(filepath.Join(b.Dir, a.name))
		if err != nil || len(raw) == 0 {
			continue
		}
		lines = append(lines, strings.Split(string(raw), "\n")...)
	}
	return lines
}

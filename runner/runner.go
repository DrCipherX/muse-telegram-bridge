// Package runner is the live Go runner for Muse Bridge (step 6).
//
// It wires the pieces built in steps 1–5 into a running bot:
//
//	poll.Poller long-poll  →  poll.MessageHandler (inbox records)
//	                       →  dispatch loop (bot.Dispatch; instant
//	                          answers to outbox, Deferred restored
//	                          for the Muse hook)
//	                       →  outbox.Flusher + TelegramSender
//	                       →  heartbeat.txt + graceful shutdown
//
// Safety (the reason this package exists as a separate step):
//   - It refuses to start while the Python service
//     (telegram-bridge.service) is active: two long-polls on one
//     token race on the getUpdates offset and split updates.
//   - It takes an exclusive flock on <live-dir>/go-runner.lock so
//     two Go runners cannot run either.
//   - It never answers a Deferred record itself: the record is
//     restored to msg-<id>.json for the existing telegram-inbox
//     hook, exactly as the Python bot leaves it.
//   - A Deferred record is claimed at most once per process
//     lifetime (seen set): without that, the dispatch loop would
//     re-claim the restored record every second and the hook
//     (10s poll) would never win it.
//   - The token is read once at startup and never logged.
//   - It never sends a typing indicator: the live progress card
//     is the only activity signal (typing… stayed up for whole
//     worker turns and the user asked it removed, 2026-12-02).
//
// What it deliberately does NOT do (see RUNNER.md): no inline
// message edits for button taps (dispatch answers arrive as new
// messages). Alert quiet-hours gating IS done (flush.go,
// alertDeferred — settings.json).
//
// What it DOES do beyond poll → dispatch → flush: the owner
// pairing flow and the per-group trigger/audience gate
// (gate.go), due reminders, the queue watchdog, live progress
// rendering into the ⏳ placeholder, hourly auto-backup and
// transcript rotation (jobs.go).
package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"musebridge/bot"
	"musebridge/health"
	"musebridge/outbox"
	"musebridge/poll"
	"musebridge/tg"
)

// Version of the runner (bumped with main.go's version string).
const Version = "0.6.41-runner"

// DefaultScanInterval is how often the dispatch and flush loops
// scan their directories (Python's bg loop flushes every 1s).
const DefaultScanInterval = time.Second

// DefaultHeartbeatInterval is how often heartbeat.txt is rewritten.
// Python's bg loop writes it every 1s; 2s keeps the guard happy
// during a 25s long-poll with half the writes.
const DefaultHeartbeatInterval = 2 * time.Second

// ErrPythonActive is returned when the Python bridge service is
// still running: starting a second poller would split updates.
var ErrPythonActive = errors.New("runner: telegram-bridge.service is still active; stop it before starting the Go runner")

// ErrNoToken is returned when token.txt is missing or empty.
var ErrNoToken = errors.New("runner: token.txt is missing or empty")

// Config wires the runner. Zero values pick live defaults;
// tests override the injectable fields.
type Config struct {
	LiveDir string // bridge directory (default ~/workspace/telegram-bridge)
	DryRun  bool   // validate config, build the client, exit without polling

	// Now is the clock (unix seconds); defaults to time.Now.
	Now func() int64
	// Sleep pauses the runner (typing flash before a reply,
	// v0.6.19); defaults to time.Sleep. Tests inject a recorder.
	Sleep func(time.Duration)
	// Log receives human-readable lines; nil means silent.
	Log func(format string, args ...any)

	// PythonActive reports whether the Python service is running.
	// Default: `systemctl is-active telegram-bridge.service`.
	PythonActive func() bool
	// Dispatch answers one inbox record. Default opens a fresh
	// bot engine on the live dir per record (fresh stores, like
	// Python's load-per-call), then calls Dispatch.
	Dispatch func(ctx context.Context, rec bot.InboxRecord) (bot.Reply, error)
	// Sender delivers outbox files. Default: TelegramSender over
	// the live tg.Client (built in Run from the token).
	Sender Sender
	// Client is the Telegram client; when nil Run builds one
	// from the token. Tests inject a client pointed at a fake
	// server (or leave it nil and inject Sender + Updates).
	Client *tg.Client
	// Updates is the getUpdates source; when nil Run uses Client.
	Updates poll.UpdatesAPI
	// Media is the media downloader; when nil Run uses Client.
	Media poll.MediaDownloader
	// Admins lists a group's admin ids (audience "admins").
	// Default: getChatAdministrators over the live client.
	Admins func(ctx context.Context, chatID int64) ([]int64, error)
	// ScanInterval overrides the dispatch/flush scan cadence.
	// FreeMem reports MemAvailable in MB for the low-RAM watchdog
	// (v0.6.15). Default: health.FreeMemMB (/proc/meminfo); tests
	// inject a fixed reading.
	FreeMem func() int64
	// DiskFree reports free disk in MB for the low-disk watchdog
	// (v0.6.20). Default: health.DiskFreeMB on the bridge dir;
	// tests inject a fixed reading.
	DiskFree     func() int64
	ScanInterval time.Duration
	// HeartbeatInterval overrides the heartbeat write cadence.
	HeartbeatInterval time.Duration
}

// Runner is one live run: poll → dispatch → flush.
type Runner struct {
	cfg Config
	dir string

	client   *tg.Client
	sender   Sender
	flusher  *outbox.Flusher
	registry *outbox.Registry
	poller   *poll.Poller
	handler  *poll.MessageHandler

	botID       int64
	botUsername string
	// idMu guards botID/botUsername: fetchIdentity writes them
	// from the background startup goroutine (v0.6.22) while the
	// poll loop reads them for the group gate — plain fields
	// would race. Use setIdentity/identity, never the fields.
	idMu sync.RWMutex
	// identityReady closes once the bot id/username are known
	// (fetchIdentity). The poll loop waits on it briefly, then
	// proceeds without identity rather than stalling forever.
	identityReady chan struct{}
	identityOnce  sync.Once

	// adminCache caches group admin lists for the gate
	// (gate.go, 10 minutes).
	adminMu    sync.Mutex
	adminCache map[int64]adminCacheEntry

	// seen remembers Deferred update_ids already claimed once
	// this process lifetime, so the dispatch loop never steals
	// a restored record back from the hook.
	seenMu sync.Mutex
	seen   map[int64]bool

	// replyTo remembers, per in-flight update_id, the Telegram
	// message_id the turn's answer threads onto (v0.6.9):
	// a worker-written outbox reply that forgets "reply_to"
	// still lands as a reply instead of a plain send — the
	// "ریپلای کار نمی‌کنه" gap (msg 570038677): v0.6.5's
	// worker-written replies depended on the worker
	// remembering reply_to, and some (e.g. sent/reply-570038674)
	// went out without it.
	replyMu sync.Mutex
	replyTo map[int64]int64

	// placeholder tracks the single static ⏳ message (one per
	// process, like Python's PLACEHOLDER): sent as a reply to
	// the record's message when a record defers, deleted when
	// that turn's own reply-<id> is sent — an instant menu
	// answer must not clear a live card (v0.6.8). jobs.go
	// re-renders it live from the turn's progress-<uid>.json
	// file (spinner + elapsed clock + step checklist, Python's
	// _apply_progress).
	phMu         sync.Mutex
	phChatID     int64
	phMsgID      int64
	phSince      int64
	phThread     int64
	phText       string // last rendered placeholder text (jobs.go edits it live)
	phFrame      int    // spinner frame of the last render
	phLastRender int64  // unix of the last placeholder edit
	// phEditBlockedUntil pauses card edits until this unix time
	// after Telegram 429s an edit (v0.6.16): retrying every
	// tick hammers the closed door and prolongs the flood limit.
	phEditBlockedUntil int64
	phProgTs           int64 // ts of the last adopted per-turn progress file
	phProg             progressDoc
	phHasProg          bool
	phKB               map[string]any // cancel keyboard of the showing ⏳ (re-sent on every re-render)
	phUpdateID         int64          // update_id the ⏳ cancel button cancels (persisted with the card)
	// phWakeSecs is how long the wake took for the showing card
	// (claim ctime - card creation, v0.6.35): the card renders
	// it as a done "بیدار شدن Muse" step once worker progress
	// arrives, so the user sees the wake duration instead of
	// wondering why the clock ran so long before any step moved.
	// 0 = not measured yet (claim not seen) or not applicable.
	phWakeSecs int64

	// lastTyping is gone: a standing typing indicator was
	// removed 2026-12-02 (the user asked: typing… stayed up
	// for whole worker turns; the live progress card signals
	// activity). v0.6.19 brings typing back in a narrow form
	// only: a brief flash right before a waited-for reply
	// lands (flush.go showTypingBeforeReply), never during
	// the turn — the user asked for "typing" to show when
	// the answer is about to arrive (msg 570038761).
	// queueSeq disambiguates synthetic queue update_ids.
	queueSeq int64
	// dispatchWake / flushWake wake the scan loops at once when
	// a new inbox record lands or an instant reply is written:
	// without them a tap waited up to two 1s scan ticks before
	// its answer was even sent (2026-12-02 button slowness).
	// Buffered (1) + non-blocking send: a wake is a hint, the
	// 1s ticker stays the fallback.
	dispatchWake chan struct{}
	flushWake    chan struct{}
	// pythonPaused stops polling while the Python bridge is
	// (re)started mid-run; set by pythonWatchLoop, read by
	// pollLoop. Exiting on it would systemd-restart-loop
	// against the startup gate, so the runner pauses and
	// resumes instead.
	pythonPaused atomic.Bool
}

// New builds a Runner from cfg, filling live defaults. It does no
// I/O and never touches the token.
func New(cfg Config) *Runner {
	if cfg.LiveDir == "" {
		home, _ := os.UserHomeDir()
		cfg.LiveDir = filepath.Join(home, "workspace", "telegram-bridge")
	}
	if cfg.Now == nil {
		cfg.Now = func() int64 { return time.Now().Unix() }
	}
	if cfg.Sleep == nil {
		cfg.Sleep = time.Sleep
	}
	if cfg.FreeMem == nil {
		cfg.FreeMem = health.FreeMemMB
	}
	if cfg.DiskFree == nil {
		dir := cfg.LiveDir
		cfg.DiskFree = func() int64 { return health.DiskFreeMB(dir) }
	}
	if cfg.PythonActive == nil {
		cfg.PythonActive = pythonActive
	}
	if cfg.ScanInterval <= 0 {
		cfg.ScanInterval = DefaultScanInterval
	}
	if cfg.HeartbeatInterval <= 0 {
		cfg.HeartbeatInterval = DefaultHeartbeatInterval
	}
	r := &Runner{cfg: cfg, dir: cfg.LiveDir, seen: map[int64]bool{}, replyTo: map[int64]int64{}, adminCache: map[int64]adminCacheEntry{},
		dispatchWake: make(chan struct{}, 1), flushWake: make(chan struct{}, 1), identityReady: make(chan struct{})}
	if r.cfg.Dispatch == nil {
		// The per-record engine gets the live ping (sys:speed)
		// through the runner: the client is built in Run, after
		// New, so the closure reads r.client lazily.
		r.cfg.Dispatch = defaultDispatch(cfg.LiveDir, r.ping)
	}
	return r
}

// ping measures the Telegram API round-trip via the live client
// (sys:speed); before Run builds the client there is none.
func (r *Runner) ping() (time.Duration, error) {
	if r.client == nil {
		return 0, errors.New("runner: no telegram client yet")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	start := time.Now()
	if _, err := r.client.GetMe(ctx); err != nil {
		return 0, err
	}
	return time.Since(start), nil
}

func (r *Runner) now() int64 {
	if r.cfg.Now != nil {
		return r.cfg.Now()
	}
	return time.Now().Unix()
}

// sleep pauses the runner; cfg.Sleep is time.Sleep live and a
// test recorder in tests (v0.6.19 typing flash).
func (r *Runner) sleep(d time.Duration) {
	if r.cfg.Sleep != nil {
		r.cfg.Sleep(d)
		return
	}
	time.Sleep(d)
}

func (r *Runner) logf(format string, args ...any) {
	if r.cfg.Log != nil {
		r.cfg.Log(format, args...)
	}
}

// pythonActive reports whether the Python bridge service runs
// (or is mid-start: "activating" would otherwise slip past the
// gate and both pollers would split updates). The systemctl call
// has a 5s timeout (v0.6.22): without one a stalled D-Bus call
// blocked startup silently, with zero journal output, for as
// long as systemctl hung — one of the silent startup stalls
// behind the flush delay. On any error it reports false, as
// before.
func pythonActive() bool {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "systemctl", "is-active", "telegram-bridge.service").Output()
	if err != nil {
		return false
	}
	switch strings.TrimSpace(string(out)) {
	case "active", "activating":
		return true
	}
	return false
}

// defaultDispatch opens a fresh engine per record: stores are
// re-read from disk every time, so a Muse worker editing
// tasks.json concurrently is never overwritten from a stale copy
// (the same reason Python loads tasks per call). ping, when
// non-nil, wires the engine's live API check (sys:speed).
func defaultDispatch(dir string, ping func() (time.Duration, error)) func(ctx context.Context, rec bot.InboxRecord) (bot.Reply, error) {
	return func(ctx context.Context, rec bot.InboxRecord) (bot.Reply, error) {
		engine, err := bot.Open(dir, nil)
		if err != nil {
			return bot.Reply{}, err
		}
		engine.Ping = ping
		return engine.Dispatch(rec), nil
	}
}

// Validate checks the live directory, the token file (existence
// and non-emptiness only — the value is never logged), and that
// the engine stores load. It performs no network I/O.
func (r *Runner) Validate() (token string, err error) {
	if st, err := os.Stat(r.dir); err != nil || !st.IsDir() {
		return "", fmt.Errorf("runner: live dir %s: %w", r.dir, err)
	}
	raw, err := os.ReadFile(filepath.Join(r.dir, "token.txt"))
	if err != nil {
		if os.IsNotExist(err) {
			return "", ErrNoToken
		}
		return "", fmt.Errorf("runner: read token.txt: %w", err)
	}
	token = strings.TrimSpace(string(raw))
	if token == "" {
		return "", ErrNoToken
	}
	if _, err := bot.Open(r.dir, nil); err != nil {
		return "", fmt.Errorf("runner: open engine: %w", err)
	}
	return token, nil
}

// Run starts the live loop and blocks until ctx is done, then
// shuts down gracefully (in-flight send finishes, polling stops
// cleanly). With DryRun it validates, builds the client, reports
// the guard state, and returns without polling or sending.
func (r *Runner) Run(ctx context.Context) error {
	token, err := r.Validate()
	if err != nil {
		return err
	}
	if r.cfg.Client != nil {
		r.client = r.cfg.Client
	} else {
		r.client = &tg.Client{Token: token}
	}
	if r.cfg.Sender != nil {
		r.sender = r.cfg.Sender
	} else {
		r.sender = NewSender(r.client, r.dir)
	}
	if r.cfg.Admins == nil {
		r.cfg.Admins = r.liveAdmins
	}

	if r.cfg.DryRun {
		r.logf("runner: dry-run ok (live-dir %s, client built, python-active=%v)", r.dir, r.cfg.PythonActive())
		return nil
	}

	// Single-instance guard: never poll while Python is live.
	if r.cfg.PythonActive() {
		return ErrPythonActive
	}
	// Second guard: exclusive flock, held for the whole run.
	unlock, err := lockRunner(r.dir)
	if err != nil {
		return err
	}
	defer unlock()

	// Registry: corrupt file proceeds with an empty one (the
	// LoadRegistry contract) but the operator hears about it.
	reg, regErr := outbox.LoadRegistry(filepath.Join(r.dir, "sent_registry.json"))
	if regErr != nil {
		r.logf("runner: registry: %v (continuing with an empty registry)", regErr)
	}
	r.registry = reg
	r.flusher = outbox.NewFlusher(
		filepath.Join(r.dir, "outbox"),
		filepath.Join(r.dir, "sent"),
		filepath.Join(r.dir, "failed"),
		filepath.Join(r.dir, "trash"),
		reg, cancelledIDs(r.dir))
	r.flusher.Now = r.now
	r.flusher.Log = func(format string, args ...any) { r.logf("outbox: "+format, args...) }

	updates := r.cfg.Updates
	if updates == nil {
		updates = r.client
	}
	media := r.cfg.Media
	if media == nil {
		media = r.client
	}
	r.handler = &poll.MessageHandler{
		Base:       r.dir,
		Downloader: media,
		Now:        r.now,
		Log:        func(a ...any) { r.logf("poll: %v", a) },
		// Media reacts once its download finishes (Python's
		// react() in _handle_media); text reacts in update.go.
		React: func(chatID, messageID int64) { go r.reactToMessage(chatID, messageID) },
	}
	r.poller = &poll.Poller{
		Client:     updates,
		Store:      &poll.StateFile{Path: filepath.Join(r.dir, "state.json")},
		Handler:    r.handleUpdate,
		PollOKPath: filepath.Join(r.dir, "poll_ok.txt"),
		Now:        r.now,
		Log:        func(a ...any) { r.logf("poll: %v", a) },
	}

	// The loops start FIRST (v0.6.22): everything that used to
	// run before them — getMe, setMyCommands, placeholder
	// recovery — needs the network, and a flaky proxy after a
	// restart used to hold the whole runner (including the 1s
	// flush scan) behind an unbounded getMe retry loop: four
	// failed attempts at the 30s timeout plus backoff is ~3.5
	// minutes of outbox files sitting unflushed with (almost)
	// no journal activity — the v0.6.17/v0.6.20 flush delay.
	// The flush loop needs no bot identity at all, so it must
	// never wait for getMe. Bot identity, the command list and
	// the placeholder now resolve in the background
	// (startupTasks); the poll loop waits for identity only
	// briefly (awaitIdentity) and then polls anyway.
	r.writeHeartbeat()
	var wg sync.WaitGroup
	wg.Add(7)
	go func() { defer wg.Done(); r.pollLoop(ctx) }()
	go func() { defer wg.Done(); r.dispatchLoop(ctx) }()
	go func() { defer wg.Done(); r.flushLoop(ctx) }()
	go func() { defer wg.Done(); r.heartbeatLoop(ctx) }()
	go func() { defer wg.Done(); r.jobsLoop(ctx) }()
	go func() { defer wg.Done(); r.pythonWatchLoop(ctx) }()
	go func() { defer wg.Done(); r.startupTasks(ctx) }()
	r.logf("runner: loops started (go %s)", Version)
	<-ctx.Done()
	wg.Wait()
	r.logf("runner: stopped cleanly")
	return nil
}

// setIdentity records the bot id/username (fetchIdentity) under
// the identity mutex; identity reads them the same way.
func (r *Runner) setIdentity(id int64, username string) {
	r.idMu.Lock()
	r.botID, r.botUsername = id, username
	r.idMu.Unlock()
}

// identity returns the known bot id/username (0/"" until
// fetchIdentity succeeds).
func (r *Runner) identity() (int64, string) {
	r.idMu.RLock()
	defer r.idMu.RUnlock()
	return r.botID, r.botUsername
}

// startupTasks runs the network-at-startup steps in the
// background, after the loops are already live (v0.6.22): adopt
// (or delete) the ⏳ card a previous process left on disk,
// register the BotFather commands, then keep fetching the bot
// identity until it succeeds. None of these may delay flushing.
func (r *Runner) startupTasks(ctx context.Context) {
	// Adopt (or delete) the ⏳ card a previous process left on
	// disk: without this a restart orphans the card forever
	// (2026-12-02). Best effort, 15s per call at most.
	r.recoverPlaceholder(ctx)

	// Register the BotFather commands (76, same list as Python's
	// BOT_COMMANDS). Best effort: a stale command list is not a
	// reason to refuse to run.
	if _, err := r.client.Call(ctx, "setMyCommands",
		map[string]any{"commands": botCommands}, 30*time.Second); err != nil {
		r.logf("runner: setMyCommands failed (continuing): %v", err)
	} else {
		r.logf("runner: commands registered")
	}

	r.fetchIdentity(ctx)
}

// identityWaitMax bounds how long the poll loop waits for the
// bot identity before polling without it (v0.6.22): group
// mention/reply triggers degrade until getMe succeeds, but
// private chats (which never need the identity) and the flush
// loop never wait on the network.
const identityWaitMax = 30 * time.Second

// awaitIdentity waits for the bot identity, briefly: until
// fetchIdentity closes identityReady, the bound above, or ctx
// ends. False means "proceed without identity".
func (r *Runner) awaitIdentity(ctx context.Context) bool {
	select {
	case <-r.identityReady:
		return true
	case <-time.After(identityWaitMax):
		r.logf("runner: polling without bot identity (group mention/reply triggers degraded until getMe succeeds)")
		return false
	case <-ctx.Done():
		return false
	}
}

// fetchIdentity retries getMe with exponential backoff until it
// succeeds or ctx ends, and records the bot id/username for the
// group gate and the mention trigger. It runs in the background
// (startupTasks): a transient proxy failure must not crash the
// process into a systemd restart loop, and — since v0.6.22 —
// must not hold the flush loop behind it either. Each attempt
// is capped at 10s (tg.GetMe), so one hung attempt can no
// longer eat 30s of startup.
func (r *Runner) fetchIdentity(ctx context.Context) {
	delay := 5 * time.Second
	for {
		me, err := r.client.GetMe(ctx)
		if err == nil {
			if result, ok := me["result"].(map[string]any); ok {
				id, _ := toInt64(result["id"])
				username, _ := result["username"].(string)
				if id != 0 {
					r.setIdentity(id, username)
					r.identityOnce.Do(func() { close(r.identityReady) })
					_, user := r.identity()
					r.logf("runner: bot online: @%s (go %s)", user, Version)
					return
				}
				// A getMe reply without an id would silently
				// break the group gate (mention/reply
				// detection needs it): retry like a failure.
				err = errors.New("runner: getMe returned no bot id")
			} else {
				err = errors.New("runner: getMe returned no result")
			}
		}
		r.logf("runner: getMe failed, retrying in %s: %v", delay, err)
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
		if delay < 60*time.Second {
			delay *= 2
			if delay > 60*time.Second {
				delay = 60 * time.Second
			}
		}
	}
}

// liveAdmins lists a group's admin ids via getChatAdministrators.
func (r *Runner) liveAdmins(ctx context.Context, chatID int64) ([]int64, error) {
	res, err := r.client.Call(ctx, "getChatAdministrators", map[string]any{"chat_id": chatID}, 30*time.Second)
	if err != nil {
		return nil, err
	}
	raw, _ := res["result"].([]any)
	var ids []int64
	for _, item := range raw {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if user, ok := m["user"].(map[string]any); ok {
			if id, ok := toInt64(user["id"]); ok {
				ids = append(ids, id)
			}
		}
	}
	return ids, nil
}

// pollLoop runs getUpdates cycles until ctx ends, sleeping the
// backoff PollOnce asks for (0 = poll at once: an empty long-poll
// already waited 25s server-side). It waits briefly for the bot
// identity first (awaitIdentity): group mention/reply triggers
// need it, but a slow getMe must never stall polling for
// minutes — after the bound it polls without identity.
func (r *Runner) pollLoop(ctx context.Context) {
	if !r.awaitIdentity(ctx) && ctx.Err() != nil {
		return
	}
	for {
		if ctx.Err() != nil {
			return
		}
		if r.pythonPaused.Load() {
			// Python took over polling (guard self-heal,
			// restore, operator error): wait it out instead
			// of splitting updates with it.
			select {
			case <-ctx.Done():
				return
			case <-time.After(5 * time.Second):
			}
			continue
		}
		res := r.poller.PollOnce(ctx)
		if ctx.Err() != nil {
			return
		}
		if res.Backoff > 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(res.Backoff):
			}
		}
	}
}

// pythonWatchLoop re-checks the Python gate every 30s: the
// startup check alone lets a later (re)start of the Python
// bridge run alongside Go for the rest of the process. While
// Python is live the poll loop pauses (one in-flight long-poll
// may still finish); it resumes automatically when Python
// stops. Dispatch/flush keep running — no new updates arrive,
// and the outbox still drains.
func (r *Runner) pythonWatchLoop(ctx context.Context) {
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			active := r.cfg.PythonActive()
			if active && !r.pythonPaused.Load() {
				r.logf("runner: python bridge became active — pausing poll")
				r.pythonPaused.Store(true)
			} else if !active && r.pythonPaused.Load() {
				r.logf("runner: python bridge stopped — resuming poll")
				r.pythonPaused.Store(false)
			}
		}
	}
}

// wakeDispatch nudges the dispatch loop to scan at once (a tap
// or message just landed in the inbox). wakeFlush does the same
// for the flush loop (an instant reply was just written to the
// outbox). Both are nil-safe and never block: the 1s ticker
// stays the fallback, so a lost wake only costs one tick.
func (r *Runner) wakeDispatch() { wakeChan(r.dispatchWake) }
func (r *Runner) wakeFlush()    { wakeChan(r.flushWake) }

func wakeChan(ch chan struct{}) {
	if ch == nil {
		return
	}
	select {
	case ch <- struct{}{}:
	default: // a wake is already pending
	}
}

// dispatchLoop scans the inbox every ScanInterval and answers
// what the engine can answer locally.
func (r *Runner) dispatchLoop(ctx context.Context) {
	r.dispatchScan(ctx)
	t := time.NewTicker(r.cfg.ScanInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			r.dispatchScan(ctx)
		case <-r.dispatchWake:
			r.dispatchScan(ctx)
		}
	}
}

// flushLoop flushes the outbox every ScanInterval.
func (r *Runner) flushLoop(ctx context.Context) {
	r.flushScan(ctx)
	t := time.NewTicker(r.cfg.ScanInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			r.flushScan(ctx)
		case <-r.flushWake:
			r.flushScan(ctx)
		}
	}
}

// heartbeatLoop rewrites heartbeat.txt (plain unix seconds,
// like Python's bg loop) so the guard sees a live process even
// while a 25s long-poll is in flight.
func (r *Runner) heartbeatLoop(ctx context.Context) {
	t := time.NewTicker(r.cfg.HeartbeatInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			r.writeHeartbeat()
		}
	}
}

// writeHeartbeat writes the current unix time to heartbeat.txt.
// A failure is logged, never fatal: a missed beat is better
// than a dead runner.
func (r *Runner) writeHeartbeat() {
	if err := os.WriteFile(filepath.Join(r.dir, "heartbeat.txt"),
		[]byte(fmt.Sprintf("%d", r.now())), 0o644); err != nil {
		r.logf("runner: heartbeat write failed: %v", err)
	}
}

// lockRunner takes an exclusive non-blocking flock on
// <dir>/go-runner.lock and returns its release func. The lock
// file itself is harmless litter: it only ever holds the flock.
func lockRunner(dir string) (func(), error) {
	path := filepath.Join(dir, "go-runner.lock")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, fmt.Errorf("runner: lock file: %w", err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("runner: another Go runner holds %s: %w", path, err)
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
	}, nil
}

// toInt64 decodes a JSON number (json.Number from tg's decoder,
// or float64/int from a hand-built map) as int64.
func toInt64(v any) (int64, bool) {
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
	default:
		return 0, false
	}
}

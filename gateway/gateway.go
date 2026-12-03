// Package gateway is the routing core of the bridge: which
// inbox messages deserve a wake, and when.
//
// Design (clean Go, not a line-by-line port): the decision is
// split into layers with one job each —
//   - state (state.go): the wake-state registry on disk;
//   - route (route.go): the pure per-message decision;
//   - scan (scan.go): reading the inbox directory and reconciling
//     the registry against it;
//   - wake (wake.go): the pass policy — fast-path vs burst
//     coalescing — and the payload;
//   - latency (latency.go): the read-only timing report.
//
// It never polls Telegram itself (that is package poll) and never
// touches the live bridge: callers pass a base directory, and
// tests use temp dirs.
//
// Observable behaviour preserved: the same constants (rewake
// after 30s, max 2 rewakes, 1800s backoff, 2s settle, 15s cap,
// 10s quiet, 120s stale-claim recovery, 45s progress liveness),
// the same wake/skip actions, the same file formats, the same
// dedup by update_id, the same fast-path. (v0.6.32: the mirror
// had drifted -- rewake 300s and settle 5s -- while live Python
// moved to 60s and 2s; the constants now match live again.)
// (v0.6.35: live Python tightened the first re-wake 60s -> 30s;
// this mirror now says 30s too -- rewake and recovery both
// reconciled, msg 570038920.)
// (v0.6.37, msg 570038923): recovery has a fast path now -- a
// claim older than 15s whose worker never wrote progress after
// the claim time is dead at claim time (the atomic mv+progress
// protocol puts a live worker's first write in the same command
// as the mv); the 120s floor still guards a claim whose worker
// wrote once and then went quiet in its read phase.
//
// (v0.6.38, msg 570038945): the singleton progress.json is
// gone — each turn owns progress-<uid>.json, so concurrent
// turns never overwrite each other's liveness or card steps
// and the multi-claim update_ids list is obsolete (a worker
// holding several claims writes one file per claim). The
// shared progress.json is still read as a fallback for
// workers on the pre-0.6.38 hook prompt, and only when it
// names the turn in question.
//
// v0.6.31 (2026-12-03, msgs 570038898/570038899): recovery was
// 240s/120s here (300s/300s in live Python) and the user ordered
// recovery in under a minute; both windows are now 45s. Liveness
// is per-turn (WorkerAliveForUID): progress freshness only
// counts for the claim's own turn, so another turn's fresh
// frame never blocks recovery of a dead turn.
//
// v0.6.35 (2026-12-03, msg 570038920): the 45s recovery window
// only fits the between-refresh gap, never the claim ->
// first-progress gap -- a live worker's claim was recovered
// mid-turn after ~77s of file reads, the message went back to
// plain and a duplicate worker spawned for the same turn.
// RecoverAfterSecs is 120s now (ProgressLiveSecs stays 45s):
// the first write (normally 45-120s) lands before recovery can
// fire; a truly dead claim still recovers in ~2 min. The
// 2026-12-02 msg-570038678 hole (live claim stolen after a
// 2.5-min silent build) stays guarded by the 30s refresh rule +
// per-turn liveness, which post-date it.
//
// v0.6.32 (2026-12-03, msg 570038901): first rewake 300s -> 60s
// here (Python live was 120s, now 60s too -- the Go constant had
// drifted from the live value since the 2026-12-02 tightening;
// parity restored). v0.6.35 (msg 570038920): first rewake 60s ->
// 30s, matching live Python again -- an unclaimed message gets
// its backstop wake after 30s, not a minute. Claim race fixed: a uid with BOTH a plain and
// a claimed file is skip-claimed (the claim wins) -- a redelivered
// update used to re-create the plain file and wake a second
// worker, whose mv overwrote the first worker's claimed file.
// Multi-claim (v0.6.32, superseded v0.6.38): progress.json used
// to carry update_ids (the list of live turns) alongside
// update_id; WorkerAliveForUID checked list membership, so a
// worker holding several claims kept them all alive. Each turn
// now has its own progress-<uid>.json file, so no list is
// needed; the list is still honoured on the legacy shared-file
// fallback only.
//
// One bug fixed from the step-2 port: the coalescing watch could
// spin forever when its clock never advanced (a frozen test
// clock once spun a test binary for ~3 minutes at 69% CPU).
// The watch now also breaks when the clock stalls, and has a
// hard iteration cap — a loop that cannot observe time passing
// must not be trusted to terminate on time alone.
package gateway

// Constants for the wake policy (unchanged observable values).
const (
	MaxWakePerPass    = 5
	RewakeAfterSecs   = 30.0
	RewakeMax         = 2
	RewakeBackoffSecs = 1800.0
	SettleSecs        = 2.0
	CapSecs           = 15.0
	QuietSecs         = 10.0
	RecoverAfterSecs  = 120.0
	ProgressLiveSecs  = 45.0
	// NoProgressRecoverSecs is the fast dead-claim recovery
	// (v0.6.37, msg 570038923): a claim this old whose worker
	// never wrote progress after the claim time is dead at
	// claim time -- see claimNeverGotProgress in scan.go.
	NoProgressRecoverSecs = 15.0
)

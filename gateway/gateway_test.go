// Parity tests for package gateway, mirroring the Python suites
// gateway/test_rewake_cap.py and gateway/test_recovery.py check for
// check, plus fast-path / coalescing / scan coverage. All tests use
// temp dirs; nothing touches the live bridge.
package gateway

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const t0 = 1796110000.0

func makeBase(t *testing.T) string {
	t.Helper()
	base := t.TempDir()
	for _, d := range []string{"inbox", "sent", "outbox", "gateway"} {
		if err := os.MkdirAll(filepath.Join(base, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return base
}

func writeMsg(t *testing.T, base, uid, text string) {
	t.Helper()
	rec := map[string]interface{}{
		"update_id": 570038000, "chat_id": 1, "text": text,
		"from": "OWNER", "session": "main", "date": 1796110000,
	}
	if n, err := parseUID(uid); err == nil {
		rec["update_id"] = n
	}
	b, _ := json.Marshal(rec)
	if err := os.WriteFile(filepath.Join(base, "inbox", "msg-"+uid+".json"), b, 0o644); err != nil {
		t.Fatal(err)
	}
}

func parseUID(uid string) (int64, error) {
	var n int64
	_, err := fmt.Sscanf(uid, "%d", &n)
	return n, err
}

func writeClaim(t *testing.T, base, uid string) {
	t.Helper()
	rec := map[string]interface{}{
		"update_id": 570038000, "chat_id": 1, "text": "hi",
		"from": "OWNER", "session": "main", "date": 1796110000,
	}
	b, _ := json.Marshal(rec)
	if err := os.WriteFile(filepath.Join(base, "inbox", "claimed-msg-"+uid+".json"), b, 0o644); err != nil {
		t.Fatal(err)
	}
}

func writeReply(t *testing.T, base, uid string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(base, "sent", "reply-"+uid+".json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// writeProgress writes the legacy shared progress.json,
// untagged (no update_id): the fallback still treats it as
// belonging to every turn.
func writeProgress(t *testing.T, base string, mtime time.Time) {
	t.Helper()
	p := filepath.Join(base, "progress.json")
	if err := os.WriteFile(p, []byte(`{"text":"working"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(p, mtime, mtime); err != nil {
		t.Fatal(err)
	}
}

// writeProgressUID writes a per-turn progress-<uid>.json file
// (v0.6.38: each turn owns its progress file).
func writeProgressUID(t *testing.T, base string, mtime time.Time, uid string) {
	t.Helper()
	p := filepath.Join(base, "progress-"+uid+".json")
	body := `{"text":"working","update_id":` + uid + `}`
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(p, mtime, mtime); err != nil {
		t.Fatal(err)
	}
}

// writeLegacyProgressUID writes the legacy shared progress.json
// tagged with uid (pre-0.6.38 workers): the gateway/runner
// still honour it as a fallback, only for the turn it names.
func writeLegacyProgressUID(t *testing.T, base string, mtime time.Time, uid string) {
	t.Helper()
	p := filepath.Join(base, "progress.json")
	body := `{"text":"working","update_id":` + uid + `}`
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(p, mtime, mtime); err != nil {
		t.Fatal(err)
	}
}

// writeProgressList writes a progress.json with an update_ids
// list (v0.6.32 multi-claim format) plus an optional primary
// update_id.
func writeProgressList(t *testing.T, base string, mtime time.Time, uids []string, primary string) {
	t.Helper()
	p := filepath.Join(base, "progress.json")
	doc := map[string]any{"text": "working", "update_ids": uids}
	if primary != "" {
		var n int64
		if _, err := fmt.Sscanf(primary, "%d", &n); err == nil {
			doc["update_id"] = n
		} else {
			doc["update_id"] = primary
		}
	}
	b, _ := json.Marshal(doc)
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(p, mtime, mtime); err != nil {
		t.Fatal(err)
	}
}

// route loads the inbox record like the Python test helper and
// routes it.
func route(t *testing.T, base string, state *WakeState, uid string, now float64) Decision {
	t.Helper()
	rec, err := decodeRecord(filepath.Join(base, "inbox", "msg-"+uid+".json"))
	if err != nil {
		t.Fatal(err)
	}
	return RouteMessage(base, uid, rec, state, now)
}

func fptr(f float64) *float64 { return &f }

// --- rewake cap (mirrors test_rewake_cap.py) ---

func TestRewakeCap(t *testing.T) {
	base := makeBase(t)
	writeMsg(t, base, "1001", "hi")
	state := &WakeState{Seen: map[string]*SeenEntry{}, Sessions: map[string]*SessionRec{}}

	// 1. fresh message wakes, rewakes counter stays 0
	d := route(t, base, state, "1001", t0)
	if d.Action != "wake" {
		t.Fatalf("1 fresh wakes: got %s (%s)", d.Action, d.Reason)
	}
	RecordWake(state, []Decision{d}, t0)
	if got := state.Seen["1001"].Rewakes; got != 0 {
		t.Fatalf("1 rewakes after fresh wake: got %d", got)
	}

	// 2. within 30s -> skip-duplicate
	d = route(t, base, state, "1001", t0+29)
	if d.Action != "skip-duplicate" {
		t.Fatalf("2 29s later: got %s", d.Action)
	}

	// 3. at 31s -> first rewake, counter becomes 1
	d = route(t, base, state, "1001", t0+31)
	if d.Action != "wake" || !d.Rewake {
		t.Fatalf("3 31s later: got %s rewake=%v", d.Action, d.Rewake)
	}
	RecordWake(state, []Decision{d}, t0+31)
	if got := state.Seen["1001"].Rewakes; got != 1 {
		t.Fatalf("3 rewakes counter: got %d", got)
	}

	// 4. 31s after the first rewake -> still skip (backoff 1800)
	d = route(t, base, state, "1001", t0+31+31)
	if d.Action != "skip-duplicate" {
		t.Fatalf("4 backoff: got %s", d.Action)
	}

	// 5. 1801s after the first rewake -> second rewake, counter 2
	d = route(t, base, state, "1001", t0+31+1801)
	if d.Action != "wake" || !d.Rewake {
		t.Fatalf("5 second rewake: got %s rewake=%v", d.Action, d.Rewake)
	}
	RecordWake(state, []Decision{d}, t0+31+1801)
	if got := state.Seen["1001"].Rewakes; got != 2 {
		t.Fatalf("5 rewakes counter: got %d", got)
	}

	// 6. budget exhausted: even 1801s later, no more wakes
	d = route(t, base, state, "1001", t0+31+1801+1801)
	if d.Action != "skip-duplicate" || !strings.Contains(d.Reason, "budget exhausted") {
		t.Fatalf("6 budget exhausted: got %s (%s)", d.Action, d.Reason)
	}
	d = route(t, base, state, "1001", t0+999999)
	if d.Action != "skip-duplicate" {
		t.Fatalf("6 far future: got %s", d.Action)
	}

	// 7. answered message never wakes, even with budget exhausted
	writeReply(t, base, "1001")
	d = route(t, base, state, "1001", t0+999999)
	if d.Action != "skip-answered" {
		t.Fatalf("7 answered: got %s", d.Action)
	}
}

func TestRewakeOldFormatEntry(t *testing.T) {
	// 8. old-format seen entry (no rewakes key) behaves as 0 rewakes
	base := makeBase(t)
	writeMsg(t, base, "1002", "hi")
	state := &WakeState{
		Seen: map[string]*SeenEntry{
			"1002": {TS: fptr(t0), Session: "main", FirstSeen: fptr(t0), WakeIssued: fptr(t0)},
		},
		Sessions: map[string]*SessionRec{},
	}
	d := route(t, base, state, "1002", t0+61)
	if d.Action != "wake" || !d.Rewake {
		t.Fatalf("8 old-format first rewake: got %s rewake=%v", d.Action, d.Rewake)
	}
}

func TestRewakeEndToEnd(t *testing.T) {
	// 9. end-to-end: wake_decision honours the cap across passes
	base := makeBase(t)
	writeMsg(t, base, "1003", "hi")
	statePath := filepath.Join(base, "gateway", "wake-state.json")
	if err := os.WriteFile(statePath, []byte(`{"seen": {}, "sessions": {}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	livePass := func(now float64) WakePayload {
		return WakeDecision(base, &WakeConfig{
			Now:   func() float64 { return now },
			Clock: func() float64 { return now },
			Sleep: func(time.Duration) {},
		})
	}
	r := livePass(t0)
	if len(r.Messages) != 1 || !strings.HasSuffix(r.Messages[0].File, "msg-1003.json") {
		t.Fatalf("9 pass1 wakes fresh: %+v", r.Messages)
	}
	r = livePass(t0 + 61)
	if len(r.Messages) != 1 {
		t.Fatalf("9 pass2 re-wakes once: %+v", r.Messages)
	}
	r = livePass(t0 + 61 + 61)
	if len(r.Messages) != 0 {
		t.Fatalf("9 pass3 silent (backoff): %+v", r.Messages)
	}
	r = livePass(t0 + 61 + 1801)
	if len(r.Messages) != 1 {
		t.Fatalf("9 pass4 re-wakes 2nd time: %+v", r.Messages)
	}
	r = livePass(t0 + 61 + 1801 + 1801)
	if len(r.Messages) != 0 {
		t.Fatalf("9 pass5 silent, budget exhausted: %+v", r.Messages)
	}
	st := LoadState(statePath)
	if got := st.Seen["1003"].Rewakes; got != 2 {
		t.Fatalf("9 persisted rewakes: got %d", got)
	}
}

// --- stale-claim recovery (mirrors test_recovery.py) ---

func TestRecovery(t *testing.T) {
	// 1+2. young claim not recovered; stale claim recovered
	base := makeBase(t)
	writeClaim(t, base, "2001")
	now := time.Now()
	if got := RecoverStaleClaims(base, float64(now.Unix())+10); len(got) != 0 {
		t.Fatalf("1 young claim recovered: %v", got)
	}
	if _, err := os.Stat(filepath.Join(base, "inbox", "claimed-msg-2001.json")); err != nil {
		t.Fatalf("1 young claim file gone")
	}
	if got := RecoverStaleClaims(base, float64(now.Unix())+150); len(got) != 1 || got[0] != "2001" {
		t.Fatalf("2 stale claim not recovered: %v", got)
	}
	if _, err := os.Stat(filepath.Join(base, "inbox", "msg-2001.json")); err != nil {
		t.Fatalf("2 recovered file not plain")
	}

	// 3. stale claim, worker alive (fresh per-turn progress
	// file) -> NOT recovered
	base2 := makeBase(t)
	writeClaim(t, base2, "2002")
	t1 := time.Now()
	writeProgress(t, base2, t1.Add(60*time.Second))
	if got := RecoverStaleClaims(base2, float64(t1.Unix())+60); len(got) != 0 {
		t.Fatalf("3 worker alive but recovered: %v", got)
	}
	if _, err := os.Stat(filepath.Join(base2, "inbox", "claimed-msg-2002.json")); err != nil {
		t.Fatalf("3 claim gone while worker alive")
	}

	// 4. stale claim, progress stale (>120s) -> recovered
	base3 := makeBase(t)
	writeClaim(t, base3, "2003")
	t2 := time.Now()
	writeProgress(t, base3, t2)
	if got := RecoverStaleClaims(base3, float64(t2.Unix())+150); len(got) != 1 || got[0] != "2003" {
		t.Fatalf("4 stale progress not recovered: %v", got)
	}

	// 5. answered claim is never recovered, however old
	base4 := makeBase(t)
	writeClaim(t, base4, "2004")
	writeReply(t, base4, "2004")
	t3 := time.Now()
	if got := RecoverStaleClaims(base4, float64(t3.Unix())+99999); len(got) != 0 {
		t.Fatalf("5 answered claim recovered: %v", got)
	}

	// 6. _worker_alive: missing -> false; fresh -> true; old -> false
	base5 := makeBase(t)
	nowF := float64(time.Now().Unix())
	if WorkerAlive(base5, nowF) {
		t.Fatalf("6 no progress file: alive")
	}
	writeProgress(t, base5, time.Now())
	if !WorkerAlive(base5, nowF) {
		t.Fatalf("6 fresh progress: not alive")
	}
	writeProgress(t, base5, time.Now().Add(-1000*time.Second))
	if WorkerAlive(base5, nowF) {
		t.Fatalf("6 old progress: alive")
	}

	// 7. the 430 incident, replayed
	base6 := makeBase(t)
	writeClaim(t, base6, "570038430")
	t4 := time.Now()
	if got := RecoverStaleClaims(base6, float64(t4.Unix())+150); len(got) != 1 || got[0] != "570038430" {
		t.Fatalf("7 430 replay: %v", got)
	}

	// 8. per-turn liveness (v0.6.31, msg 570038898): fresh progress
	// for ANOTHER turn must NOT block recovery of this claim.
	base7 := makeBase(t)
	writeClaim(t, base7, "2007")
	t5 := time.Now()
	writeProgressUID(t, base7, t5.Add(60*time.Second), "2008")
	if got := RecoverStaleClaims(base7, float64(t5.Unix())+150); len(got) != 1 || got[0] != "2007" {
		t.Fatalf("8 other turn's progress blocked recovery: %v", got)
	}

	// 9. fresh progress for THIS turn still blocks recovery.
	base8 := makeBase(t)
	writeClaim(t, base8, "2009")
	t6 := time.Now()
	writeProgressUID(t, base8, t6.Add(60*time.Second), "2009")
	if got := RecoverStaleClaims(base8, float64(t6.Unix())+60); len(got) != 0 {
		t.Fatalf("9 own turn's progress did not block: %v", got)
	}
	if _, err := os.Stat(filepath.Join(base8, "inbox", "claimed-msg-2009.json")); err != nil {
		t.Fatalf("9 claim gone while own worker alive")
	}

	// 10. stale progress for THIS turn -> recovered.
	base9 := makeBase(t)
	writeClaim(t, base9, "2010")
	t7 := time.Now()
	writeProgressUID(t, base9, t7, "2010")
	if got := RecoverStaleClaims(base9, float64(t7.Unix())+150); len(got) != 1 || got[0] != "2010" {
		t.Fatalf("10 own turn's stale progress not recovered: %v", got)
	}

	// 11. untagged (legacy) fresh progress conservatively blocks.
	base10 := makeBase(t)
	writeClaim(t, base10, "2011")
	t8 := time.Now()
	writeProgress(t, base10, t8.Add(60*time.Second))
	if got := RecoverStaleClaims(base10, float64(t8.Unix())+60); len(got) != 0 {
		t.Fatalf("11 untagged progress did not block: %v", got)
	}

	// 12. multi-claim (v0.6.38, msg 570038945): a worker holding
	// two claims writes TWO per-turn files, one per uid; the
	// first claim must not be recovered just because the
	// worker's other turn also reported.
	base11 := makeBase(t)
	writeClaim(t, base11, "2012")
	writeClaim(t, base11, "2013")
	t9 := time.Now()
	writeProgressUID(t, base11, t9.Add(60*time.Second), "2012")
	writeProgressUID(t, base11, t9.Add(60*time.Second), "2013")
	if got := RecoverStaleClaims(base11, float64(t9.Unix())+60); len(got) != 0 {
		t.Fatalf("12 multi-claim turn recovered: %v", got)
	}
	if _, err := os.Stat(filepath.Join(base11, "inbox", "claimed-msg-2012.json")); err != nil {
		t.Fatalf("12 claim gone while worker alive")
	}

	// 13. only the OTHER turn's per-turn file exists: this
	// claim is dead (the old single-file bug: progress tagged
	// with the other turn's uid recovered this claim into a
	// duplicate worker).
	base12 := makeBase(t)
	writeClaim(t, base12, "2014")
	t10 := time.Now()
	writeProgressUID(t, base12, t10.Add(60*time.Second), "2015")
	if got := RecoverStaleClaims(base12, float64(t10.Unix())+150); len(got) != 1 || got[0] != "2014" {
		t.Fatalf("13 other turn's file blocked recovery: %v", got)
	}

	// 14. legacy fallback: a shared progress.json with
	// update_ids listing this claim's uid still blocks
	// recovery (pre-0.6.38 workers), even when its primary
	// update_id names the other turn.
	base13 := makeBase(t)
	writeClaim(t, base13, "2016")
	t11 := time.Now()
	writeProgressList(t, base13, t11.Add(60*time.Second), []string{"2016"}, "2017")
	if got := RecoverStaleClaims(base13, float64(t11.Unix())+60); len(got) != 0 {
		t.Fatalf("14 legacy list member recovered: %v", got)
	}

	// 15. plain+claimed with a DEAD worker (v0.6.32, audit #10):
	// the plain file used to block recovery outright, so the
	// message stranded forever. Now the stale claim is deleted
	// and the plain file stays routable.
	base14 := makeBase(t)
	writeMsg(t, base14, "2018", "hi")
	writeClaim(t, base14, "2018")
	t12 := time.Now()
	if got := RecoverStaleClaims(base14, float64(t12.Unix())+150); len(got) != 1 || got[0] != "2018" {
		t.Fatalf("15 plain+claimed dead worker not recovered: %v", got)
	}
	if _, err := os.Stat(filepath.Join(base14, "inbox", "claimed-msg-2018.json")); !os.IsNotExist(err) {
		t.Fatalf("15 stale claim not deleted")
	}
	if _, err := os.Stat(filepath.Join(base14, "inbox", "msg-2018.json")); err != nil {
		t.Fatalf("15 plain file must survive for routing")
	}

	// 16. same coexistence with a LIVE worker: the claim stays.
	base15 := makeBase(t)
	writeMsg(t, base15, "2019", "hi")
	writeClaim(t, base15, "2019")
	t13 := time.Now()
	writeProgressUID(t, base15, t13.Add(60*time.Second), "2019")
	if got := RecoverStaleClaims(base15, float64(t13.Unix())+60); len(got) != 0 {
		t.Fatalf("16 plain+claimed live worker recovered: %v", got)
	}

	// 17. the 920 regression (v0.6.35, msg 570038920): a LIVE
	// worker's claim 77s old with no progress written yet (still
	// reading its record/transcript/brief) must NOT be recovered
	// -- at 45s it was, and a duplicate worker spawned.
	// (Kept as the safety net: with no progress.json at all the
	// fast path does not fire -- the worker may have claimed
	// without writing on a stale prompt.)
	base16 := makeBase(t)
	writeClaim(t, base16, "2021")
	t14 := time.Now()
	if got := RecoverStaleClaims(base16, float64(t14.Unix())+77); len(got) != 0 {
		t.Fatalf("17 920 replay: 77s-old claim recovered: %v", got)
	}
	if _, err := os.Stat(filepath.Join(base16, "inbox", "claimed-msg-2021.json")); err != nil {
		t.Fatalf("17 920 replay: claim gone while worker reads")
	}

	// 18. fast recovery (v0.6.37, msg 570038923): a claim 20s
	// old whose only progress is the runner's seed frame from
	// BEFORE the claim (mtime predates the claim ctime) is
	// dead -- the worker never did its atomic mv+progress
	// write -- and recovers at ~20s, not 120s.
	base17 := makeBase(t)
	t15 := time.Now()
	writeProgressUID(t, base17, t15.Add(-60*time.Second), "2022")
	writeClaim(t, base17, "2022")
	if got := RecoverStaleClaims(base17, float64(t15.Unix())+20); len(got) != 1 || got[0] != "2022" {
		t.Fatalf("18 no-progress claim not recovered fast: %v", got)
	}
	if _, err := os.Stat(filepath.Join(base17, "inbox", "msg-2022.json")); err != nil {
		t.Fatalf("18 fast-recovered file not plain")
	}

	// 19. same setup, but the claim is too young (< 15s).
	base18 := makeBase(t)
	t16 := time.Now()
	writeProgressUID(t, base18, t16.Add(-60*time.Second), "2023")
	writeClaim(t, base18, "2023")
	if got := RecoverStaleClaims(base18, float64(t16.Unix())+10); len(got) != 0 {
		t.Fatalf("19 young no-progress claim recovered: %v", got)
	}
	if _, err := os.Stat(filepath.Join(base18, "inbox", "claimed-msg-2023.json")); err != nil {
		t.Fatalf("19 young no-progress claim gone")
	}

	// 20. the worker DID write after claiming (progress mtime
	// after the claim ctime) but then went quiet: the fast
	// path must not fire -- the claim waits the full 120s
	// (the 920 read phase: a live worker reads for 45-120s
	// after its first write).
	base19 := makeBase(t)
	writeClaim(t, base19, "2024")
	t17 := time.Now()
	writeProgressUID(t, base19, t17.Add(5*time.Second), "2024")
	if got := RecoverStaleClaims(base19, float64(t17.Unix())+70); len(got) != 0 {
		t.Fatalf("20 wrote-then-quiet claim recovered early: %v", got)
	}
	if _, err := os.Stat(filepath.Join(base19, "inbox", "claimed-msg-2024.json")); err != nil {
		t.Fatalf("20 wrote-then-quiet claim gone at 70s")
	}

	// 21. a FRESH seed must not block the fast path: the seed
	// names this uid and is fresh (30s old), so per-turn
	// liveness alone would call the worker alive -- but the
	// seed predates the claim, so the worker never started
	// and the claim recovers.
	base20 := makeBase(t)
	t18 := time.Now()
	writeProgressUID(t, base20, t18.Add(-10*time.Second), "2025")
	writeClaim(t, base20, "2025")
	if got := RecoverStaleClaims(base20, float64(t18.Unix())+20); len(got) != 1 || got[0] != "2025" {
		t.Fatalf("21 fresh seed blocked fast recovery: %v", got)
	}
}

// --- scan / fast-path / coalescing ---

// v0.6.38 (msg 570038945): per-turn progress files are fully
// independent — a fresh file for one turn says nothing about
// another, and two live turns keep each other alive without
// sharing a file.
func TestPerTurnProgressIsolation(t *testing.T) {
	base := makeBase(t)
	writeClaim(t, base, "2101")
	writeClaim(t, base, "2102")
	now := time.Now()
	// Only turn 2101 reported: 2101 stays, 2102 recovers.
	writeProgressUID(t, base, now.Add(60*time.Second), "2101")
	if !WorkerAliveForUID(base, "2101", float64(now.Unix())+60) {
		t.Fatalf("2101 with fresh own file: not alive")
	}
	if WorkerAliveForUID(base, "2102", float64(now.Unix())+60) {
		t.Fatalf("2102 with no own file: alive on 2101's file")
	}
	if !WorkerAlive(base, float64(now.Unix())+60) {
		t.Fatalf("global: no worker alive with a fresh per-turn file")
	}
	// Refresh 2101's file so it stays live at +150s; 2102
	// (no own file) must recover while 2101 stays.
	writeProgressUID(t, base, now.Add(150*time.Second), "2101")
	if got := RecoverStaleClaims(base, float64(now.Unix())+150); len(got) != 1 || got[0] != "2102" {
		t.Fatalf("2102 not recovered while 2101 live: %v", got)
	}
	if _, err := os.Stat(filepath.Join(base, "inbox", "claimed-msg-2101.json")); err != nil {
		t.Fatalf("2101 recovered alongside 2102")
	}
	// Legacy fallback: a shared file naming 2102 keeps it alive.
	writeClaim(t, base, "2102")
	writeLegacyProgressUID(t, base, now.Add(150*time.Second), "2102")
	if !WorkerAliveForUID(base, "2102", float64(now.Unix())+150) {
		t.Fatalf("2102 with legacy file naming it: not alive")
	}
	// ... but a legacy file naming another turn does not.
	writeLegacyProgressUID(t, base, now.Add(150*time.Second), "2101")
	if WorkerAliveForUID(base, "2102", float64(now.Unix())+150) {
		t.Fatalf("2102 alive on legacy file naming 2101")
	}
	// At +200s 2102 (dead: no own file, legacy names 2101)
	// recovers while 2101 (fresh own file) stays.
	writeProgressUID(t, base, now.Add(200*time.Second), "2101")
	if got := RecoverStaleClaims(base, float64(now.Unix())+200); len(got) != 1 || got[0] != "2102" {
		t.Fatalf("2102 not recovered with legacy file naming 2101: %v", got)
	}
}

func TestScanShadow(t *testing.T) {
	base := makeBase(t)
	writeMsg(t, base, "3001", "fresh")
	writeClaim(t, base, "3002")
	// malformed plain file
	if err := os.WriteFile(filepath.Join(base, "inbox", "msg-3003.json"), []byte("{broken"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeMsg(t, base, "3004", "answered")
	writeReply(t, base, "3004")
	// both plain and claimed for the same uid: the claim wins
	// (v0.6.32 claim race — a redelivered update re-creates the
	// plain file while the worker still holds the claim)
	writeMsg(t, base, "3005", "both")
	writeClaim(t, base, "3005")
	// non-JSON record (a list): malformed via route
	if err := os.WriteFile(filepath.Join(base, "inbox", "msg-3006.json"), []byte(`[1,2]`), 0o644); err != nil {
		t.Fatal(err)
	}

	state := &WakeState{Seen: map[string]*SeenEntry{}, Sessions: map[string]*SessionRec{}}
	decisions, summary := ScanShadow(base, state, t0)
	byUID := map[string]Decision{}
	for _, d := range decisions {
		byUID[d.UpdateID] = d
	}
	if byUID["3001"].Action != "wake" {
		t.Fatalf("3001: got %s", byUID["3001"].Action)
	}
	if byUID["3002"].Action != "skip-claimed" {
		t.Fatalf("3002: got %s", byUID["3002"].Action)
	}
	if byUID["3003"].Action != "skip-malformed" {
		t.Fatalf("3003: got %s", byUID["3003"].Action)
	}
	if byUID["3004"].Action != "skip-answered" {
		t.Fatalf("3004: got %s", byUID["3004"].Action)
	}
	if byUID["3005"].Action != "skip-claimed" {
		t.Fatalf("3005 plain+claimed: got %s", byUID["3005"].Action)
	}
	if byUID["3006"].Action != "skip-malformed" {
		t.Fatalf("3006 non-object: got %s", byUID["3006"].Action)
	}
	if summary["wake"] != 1 || summary["skip-claimed"] != 2 || summary["skip-malformed"] != 2 || summary["skip-answered"] != 1 {
		t.Fatalf("summary: %v", summary)
	}
}

func TestWakeDecisionFastPath(t *testing.T) {
	base := makeBase(t)
	writeMsg(t, base, "4001", "lone")
	sleeps := 0
	r := WakeDecision(base, &WakeConfig{
		Now:   func() float64 { return t0 },
		Clock: func() float64 { return t0 },
		Sleep: func(time.Duration) { sleeps++ },
	})
	if len(r.Messages) != 1 || !strings.HasSuffix(r.Messages[0].File, "msg-4001.json") {
		t.Fatalf("fast-path: %+v", r.Messages)
	}
	if sleeps != 0 {
		t.Fatalf("fast-path must not sleep, slept %d times", sleeps)
	}
	// Second pass: duplicate, silent.
	r = WakeDecision(base, &WakeConfig{Now: func() float64 { return t0 + 10 }})
	if len(r.Messages) != 0 {
		t.Fatalf("second pass must be silent: %+v", r.Messages)
	}
}

func TestWakeDecisionCoalesce(t *testing.T) {
	base := makeBase(t)
	writeMsg(t, base, "5001", "one")
	writeMsg(t, base, "5002", "two")
	// Fake clock: each sleep advances it by 1s, compressing the
	// 5s settle watch.
	fake := t0
	r := WakeDecision(base, &WakeConfig{
		Now:   func() float64 { return fake },
		Clock: func() float64 { return fake },
		Sleep: func(d time.Duration) { fake += d.Seconds() },
	})
	if len(r.Messages) != 2 {
		t.Fatalf("coalesce: expected 2 messages, got %+v", r.Messages)
	}
	if !strings.HasSuffix(r.Messages[0].File, "msg-5001.json") || !strings.HasSuffix(r.Messages[1].File, "msg-5002.json") {
		t.Fatalf("coalesce order: %+v", r.Messages)
	}
	// The watch ran: fake clock advanced past the 5s settle.
	if fake < t0+SettleSecs {
		t.Fatalf("coalesce watch did not run: fake=%v", fake)
	}
}

func TestWakeDecisionMaxCap(t *testing.T) {
	base := makeBase(t)
	for i := 1; i <= 6; i++ {
		writeMsg(t, base, fmt.Sprintf("600%d", i), fmt.Sprintf("m%d", i))
	}
	// Fake clock must advance on sleep or the coalesce watch (6
	// messages -> burst path) would spin forever.
	fake := t0
	cfg := &WakeConfig{
		Now:   func() float64 { return fake },
		Clock: func() float64 { return fake },
		Sleep: func(d time.Duration) { fake += d.Seconds() },
	}
	r := WakeDecision(base, cfg)
	if len(r.Messages) != MaxWakePerPass {
		t.Fatalf("cap: expected %d, got %d", MaxWakePerPass, len(r.Messages))
	}
	// The 6th message was NOT marked woken: it has a seen entry
	// (NoteFirstSeen records first_seen for every candidate, as
	// Python's _note_first_seen does) but no "ts".
	st := LoadState(filepath.Join(base, "gateway", "wake-state.json"))
	if e, ok := st.Seen["6006"]; !ok || e.TS != nil {
		t.Fatalf("6th message must not be marked woken: %+v", st.Seen["6006"])
	}
	fake = t0 + 10
	r = WakeDecision(base, cfg)
	if len(r.Messages) != 1 || !strings.HasSuffix(r.Messages[0].File, "msg-6006.json") {
		t.Fatalf("next pass wakes the 6th: %+v", r.Messages)
	}
}

func TestWakeDecisionDryRun(t *testing.T) {
	base := makeBase(t)
	writeMsg(t, base, "7001", "dry")
	r := WakeDecision(base, &WakeConfig{
		Now: func() float64 { return t0 },
		Dry: true,
	})
	if len(r.Messages) != 1 {
		t.Fatalf("dry run still computes payload: %+v", r.Messages)
	}
	if _, err := os.Stat(filepath.Join(base, "gateway", "wake-state.json")); !os.IsNotExist(err) {
		t.Fatalf("dry run must not persist state")
	}
}

func TestReconcileAndPrune(t *testing.T) {
	base := makeBase(t)
	writeMsg(t, base, "8001", "gone soon")
	state := &WakeState{
		Seen: map[string]*SeenEntry{
			"8001": {TS: fptr(t0), Session: "main", Claimed: true},
			"8002": {TS: fptr(t0), Session: "main"},
		},
		Sessions: map[string]*SessionRec{},
	}
	// 8001 answered on disk but registry says claimed+unanswered:
	// reconcile marks answered and clears the stale claimed flag.
	writeReply(t, base, "8001")
	ReconcileSeen(base, state)
	if !state.Seen["8001"].Answered || state.Seen["8001"].Claimed {
		t.Fatalf("reconcile 8001: %+v", state.Seen["8001"])
	}
	// 8002 is fully gone (no inbox file): prune drops it.
	PruneSeen(base, state, t0+100)
	if _, ok := state.Seen["8002"]; ok {
		t.Fatalf("prune must drop 8002")
	}
	if _, ok := state.Seen["8001"]; !ok {
		t.Fatalf("prune must keep 8001 (plain file exists)")
	}
	// v0.6.32 latency retention: 8001's reply is on disk and its
	// claim is gone, but the seen entry (first_seen/wake_issued)
	// survives 24h so the latency report still measures it --
	// before this fix every latency row showed n/a.
	_ = os.Remove(filepath.Join(base, "inbox", "msg-8001.json"))
	PruneSeen(base, state, t0+100)
	if _, ok := state.Seen["8001"]; !ok {
		t.Fatalf("prune must keep answered 8001 for 24h")
	}
	PruneSeen(base, state, t0+90000)
	if _, ok := state.Seen["8001"]; ok {
		t.Fatalf("prune must drop answered 8001 after 24h")
	}
}

// TestWakePayloadCarriesNoText (v0.6.34, msg 570038904): the
// claim-skip hole — a worker worked a turn WITHOUT claiming by
// reading the message text straight from the wake payload
// (msg 570038903). The payload must carry no text at all: the
// only way to learn what the user said is to claim the inbox
// file first and read the record. The marshalled payload must
// not even contain a "text" key.
func TestWakePayloadCarriesNoText(t *testing.T) {
	base := makeBase(t)
	writeMsg(t, base, "9501", "secret task text")
	r := WakeDecision(base, &WakeConfig{
		Now:   func() float64 { return t0 },
		Clock: func() float64 { return t0 },
		Sleep: func(time.Duration) {},
	})
	if len(r.Messages) != 1 {
		t.Fatalf("expected 1 message, got %+v", r.Messages)
	}
	b, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string][]map[string]any
	if err := json.Unmarshal(b, &decoded); err != nil {
		t.Fatal(err)
	}
	for _, m := range decoded["messages"] {
		if _, ok := m["text"]; ok {
			t.Fatalf("wake payload must not carry text: %s", b)
		}
		if strings.Contains(string(b), "secret task text") {
			t.Fatalf("wake payload leaks message text: %s", b)
		}
	}
}

func TestRouteMessageTextTruncation(t *testing.T) {
	base := makeBase(t)
	long := strings.Repeat("ا", 2500)
	writeMsg(t, base, "9001", long)
	state := &WakeState{Seen: map[string]*SeenEntry{}, Sessions: map[string]*SessionRec{}}
	d := route(t, base, state, "9001", t0)
	if d.Action != "wake" {
		t.Fatalf("got %s", d.Action)
	}
	if len([]rune(d.Text)) != 2000 {
		t.Fatalf("text must truncate to 2000 runes, got %d", len([]rune(d.Text)))
	}
}

func TestRouteFile(t *testing.T) {
	base := makeBase(t)
	writeMsg(t, base, "9101", "hi")
	writeClaim(t, base, "9102")
	d := RouteFile(base, filepath.Join(base, "inbox", "msg-9101.json"))
	if d.Action != "wake" {
		t.Fatalf("route file fresh: %s", d.Action)
	}
	d = RouteFile(base, filepath.Join(base, "inbox", "claimed-msg-9102.json"))
	if d.Action != "skip-claimed" {
		t.Fatalf("route file claimed: %s", d.Action)
	}
	d = RouteFile(base, filepath.Join(base, "inbox", "other.txt"))
	if d.Action != "skip-malformed" {
		t.Fatalf("route file bad name: %s", d.Action)
	}
}

func TestLatencyReport(t *testing.T) {
	base := makeBase(t)
	writeMsg(t, base, "9201", "hi")
	state := &WakeState{Seen: map[string]*SeenEntry{}, Sessions: map[string]*SessionRec{}}
	d := route(t, base, state, "9201", t0)
	RecordWake(state, []Decision{d}, t0+5)
	st := state
	st.Save(filepath.Join(base, "gateway", "wake-state.json"))
	// Reply file with a controlled mtime (wake at t0+5, reply t0+65).
	rp := filepath.Join(base, "sent", "reply-9201.json")
	if err := os.WriteFile(rp, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	rt := time.Unix(int64(t0+65), 0)
	if err := os.Chtimes(rp, rt, rt); err != nil {
		t.Fatal(err)
	}
	rows, avg := LatencyReport(base, 20)
	if len(rows) != 1 {
		t.Fatalf("rows: %d", len(rows))
	}
	if rows[0].RecvToWakeS == nil || *rows[0].RecvToWakeS != 5 {
		t.Fatalf("recv->wake: %+v", rows[0].RecvToWakeS)
	}
	if rows[0].WakeToReplyS == nil || *rows[0].WakeToReplyS != 60 {
		t.Fatalf("wake->reply: %+v", rows[0].WakeToReplyS)
	}
	if avg.N != 1 || avg.AvgRecvToWakeS == nil || *avg.AvgRecvToWakeS != 5 {
		t.Fatalf("avg: %+v", avg)
	}
}

func TestCoalesceFrozenClockTerminates(t *testing.T) {
	// Regression test for the step-2 flake: a frozen clock once
	// spun the coalesce watch for ~3 minutes. The watch must
	// give up quickly when time never advances.
	base := makeBase(t)
	writeMsg(t, base, "9501", "one")
	writeMsg(t, base, "9502", "two")
	sleeps := 0
	done := make(chan struct{})
	var r WakePayload
	go func() {
		defer close(done)
		r = WakeDecision(base, &WakeConfig{
			Now:   func() float64 { return t0 },
			Clock: func() float64 { return t0 }, // frozen
			Sleep: func(time.Duration) { sleeps++ },
		})
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("WakeDecision did not terminate with a frozen clock")
	}
	if len(r.Messages) != 2 {
		t.Fatalf("frozen clock must still return both messages: %+v", r.Messages)
	}
	if sleeps > int(CapSecs)+2 {
		t.Fatalf("frozen clock must not spin: slept %d times", sleeps)
	}
}

func TestRouteMessageNilState(t *testing.T) {
	base := makeBase(t)
	writeMsg(t, base, "9601", "hi")
	rec, err := decodeRecord(filepath.Join(base, "inbox", "msg-9601.json"))
	if err != nil {
		t.Fatal(err)
	}
	d := RouteMessage(base, "9601", rec, nil, t0)
	if d.Action != "wake" {
		t.Fatalf("nil state must route as fresh: %s", d.Action)
	}
	d = RouteMessage(base, "9601", nil, nil, t0)
	if d.Action != "skip-malformed" {
		t.Fatalf("nil record: got %s", d.Action)
	}
	d = RouteMessage(base, "9601", []any{1}, nil, t0)
	if d.Action != "skip-malformed" {
		t.Fatalf("non-object record: got %s", d.Action)
	}
}

func TestLatencyReportEmpty(t *testing.T) {
	base := makeBase(t)
	rows, avg := LatencyReport(base, 20)
	if len(rows) != 0 || avg.N != 0 || avg.AvgRecvToWakeS != nil || avg.AvgWakeToReplyS != nil {
		t.Fatalf("empty report: rows=%v avg=%+v", rows, avg)
	}
}

func TestWakeDecisionEmptyInbox(t *testing.T) {
	base := makeBase(t)
	r := WakeDecision(base, &WakeConfig{Now: func() float64 { return t0 }})
	if len(r.Messages) != 0 {
		t.Fatalf("empty inbox: %+v", r.Messages)
	}
	st := LoadState(filepath.Join(base, "gateway", "wake-state.json"))
	if st.LastPassTS == nil || *st.LastPassTS != t0 {
		t.Fatalf("empty pass must still record last_pass_ts: %+v", st.LastPassTS)
	}
}

// ReconcileSeen must not panic when the reply is already delivered
// but the inbox file is gone: scan[uid] is nil, and reading
// .Claimed on it used to panic on every gateway pass.
func TestReconcileSeenMissingInboxNoPanic(t *testing.T) {
	base := makeBase(t)
	if err := os.WriteFile(filepath.Join(base, "sent", "reply-123.json"), []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}
	st := &WakeState{Seen: map[string]*SeenEntry{"123": {Claimed: true}}}
	out := ReconcileSeen(base, st)
	if out.Seen["123"].Claimed {
		t.Fatalf("claimed not cleared for answered uid")
	}
	if !out.Seen["123"].Answered {
		t.Fatalf("answered not set for delivered reply")
	}
}

// LoadState/Save must round-trip keys they do not recognise
// (Python keeps the whole dict; Go used to drop them).
func TestWakeStatePreservesUnknownKeys(t *testing.T) {
	base := makeBase(t)
	path := filepath.Join(base, "gateway", "wake-state.json")
	if err := os.WriteFile(path, []byte(`{"seen":{},"sessions":{},"future_key":{"x":1}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	st := LoadState(path)
	if err := st.Save(path); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "future_key") {
		t.Fatalf("unknown key dropped on save: %s", b)
	}
}

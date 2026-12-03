package gateway

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"syscall"
)

var (
	msgRe = regexp.MustCompile(`^msg-(\d+)\.json$`)
	clmRe = regexp.MustCompile(`^claimed-msg-(\d+)\.json$`)
)

// fileTimes returns (mtime, ctime) unix seconds for a path.
func fileTimes(path string) (mtime, ctime float64, ok bool) {
	fi, err := os.Stat(path)
	if err != nil {
		return 0, 0, false
	}
	mtime = float64(fi.ModTime().UnixNano()) / 1e9
	ctime = mtime
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		ctime = float64(st.Ctim.Sec) + float64(st.Ctim.Nsec)/1e9
	}
	return mtime, ctime, true
}

// InboxEntry is one uid's presence in inbox/.
type InboxEntry struct {
	Plain   bool
	Claimed bool
}

// ScanInbox reads {uid: {plain, claimed}} from the directory
// listing. One readdir; no file is opened.
func ScanInbox(inboxDir string) map[string]*InboxEntry {
	st := map[string]*InboxEntry{}
	ents, err := os.ReadDir(inboxDir)
	if err != nil {
		return st
	}
	for _, e := range ents {
		name := e.Name()
		var uid string
		claimed := false
		if m := msgRe.FindStringSubmatch(name); m != nil {
			uid = m[1]
		} else if m := clmRe.FindStringSubmatch(name); m != nil {
			uid = m[1]
			claimed = true
		} else {
			continue
		}
		en, ok := st[uid]
		if !ok {
			en = &InboxEntry{}
			st[uid] = en
		}
		if claimed {
			en.Claimed = true
		} else {
			en.Plain = true
		}
	}
	return st
}

// InboxSignature is the sorted (name, mtime) of plain inbox
// files; the burst watch compares it to detect new arrivals.
func InboxSignature(inboxDir string) [][2]string {
	var sig [][2]string
	ents, err := os.ReadDir(inboxDir)
	if err != nil {
		return sig
	}
	names := []string{}
	for _, e := range ents {
		if msgRe.MatchString(e.Name()) {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	for _, name := range names {
		mt, _, ok := fileTimes(filepath.Join(inboxDir, name))
		if !ok {
			continue
		}
		sig = append(sig, [2]string{name, strconv.FormatFloat(mt, 'f', -1, 64)})
	}
	return sig
}

func sigEqual(a, b [][2]string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// RecentOtherActivity reports whether any inbox file OTHER than
// msg-<exclude>.json shows activity in the last QuietSecs (mtime
// for plain files, ctime for claims — mv updates ctime).
func RecentOtherActivity(base, excludeUID string, now float64) bool {
	inboxDir := filepath.Join(base, "inbox")
	ents, err := os.ReadDir(inboxDir)
	if err != nil {
		return false
	}
	for _, e := range ents {
		name := e.Name()
		if !msgRe.MatchString(name) && !clmRe.MatchString(name) {
			continue
		}
		if name == "msg-"+excludeUID+".json" {
			continue
		}
		mt, ct, ok := fileTimes(filepath.Join(inboxDir, name))
		if !ok {
			continue
		}
		ts := mt
		if strings.HasPrefix(name, "claimed-") {
			ts = ct
		}
		if now-ts < QuietSecs {
			return true
		}
	}
	return false
}

// progressPath is the per-turn progress file for uid (v0.6.38,
// msg 570038945): each turn owns progress-<uid>.json, so two
// concurrent turns never overwrite each other's liveness or
// card steps. The legacy shared progress.json is only a read
// fallback for workers still on the pre-0.6.38 hook prompt.
func progressPath(base, uid string) string {
	return filepath.Join(base, "progress-"+uid+".json")
}

func legacyProgressPath(base string) string {
	return filepath.Join(base, "progress.json")
}

// progressOwners parses a progress doc at path: (mtime, uids
// named). ok=false when the file is missing/unreadable.
// owners==nil means untagged (no update_id/update_ids fields)
// — legacy behaviour treats it as belonging to every turn.
// Uids are normalized to plain integers ("570038898.0" ->
// "570038898") so float and string forms match the claim
// filename.
func progressOwners(path string) (mtime float64, owners []string, ok bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, nil, false
	}
	mt, _, ok := fileTimes(path)
	if !ok {
		return 0, nil, false
	}
	var doc struct {
		UpdateID  any   `json:"update_id"`
		UpdateIDs []any `json:"update_ids"`
	}
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.UseNumber()
	// A progress doc may carry update_id as a number; decode
	// leniently and fall back to untagged on any shape error.
	if err := dec.Decode(&doc); err != nil {
		return mt, nil, true
	}
	seen := map[string]bool{}
	add := func(v any) {
		if v == nil {
			return
		}
		switch n := v.(type) {
		case json.Number:
			if f, err := n.Float64(); err == nil {
				// Normalize integral floats ("570038898.0")
				// to the plain integer form the claim
				// filename uses.
				seen[strconv.FormatInt(int64(f), 10)] = true
				return
			}
			seen[n.String()] = true
		case string:
			seen[n] = true
		}
	}
	for _, v := range doc.UpdateIDs {
		add(v)
	}
	add(doc.UpdateID)
	if len(seen) == 0 {
		return mt, nil, true
	}
	for u := range seen {
		owners = append(owners, u)
	}
	sort.Strings(owners)
	return mt, owners, true
}

// progressNamesUID reports whether an owners list (nil =
// untagged: every turn) covers uid.
func progressNamesUID(owners []string, uid string) bool {
	if owners == nil {
		return true
	}
	for _, u := range owners {
		if u == uid {
			return true
		}
	}
	return false
}

// WorkerAlive reports whether some worker reported progress
// recently (any progress-<uid>.json, or the legacy shared
// progress.json, with mtime within ProgressLiveSecs). Kept
// for the global question ("is anyone working?"); stale-claim
// recovery uses the per-turn WorkerAliveForUID below.
func WorkerAlive(base string, now float64) bool {
	ents, err := os.ReadDir(base)
	if err == nil {
		for _, e := range ents {
			name := e.Name()
			if !strings.HasPrefix(name, "progress-") ||
				!strings.HasSuffix(name, ".json") {
				continue
			}
			if mt, _, ok := fileTimes(filepath.Join(base, name)); ok &&
				now-mt < ProgressLiveSecs {
				return true
			}
		}
	}
	if mt, _, ok := fileTimes(legacyProgressPath(base)); ok {
		return now-mt < ProgressLiveSecs
	}
	return false
}

// WorkerAliveForUID reports whether the worker for THIS
// update_id reported progress recently: its own
// progress-<uid>.json is fresh, or (legacy fallback) the
// shared progress.json is fresh and names this uid (or is
// untagged). A fresh file for a different uid — another
// turn's steps — says nothing about this turn and does not
// block its recovery. Each turn has its own file now, so the
// multi-claim update_ids list (v0.6.32) is only honoured on
// the legacy fallback path: a worker holding several claims
// writes one file per claim.
func WorkerAliveForUID(base, uid string, now float64) bool {
	if mt, _, ok := progressOwners(progressPath(base, uid)); ok &&
		now-mt < ProgressLiveSecs {
		return true
	}
	if mt, owners, ok := progressOwners(legacyProgressPath(base)); ok &&
		now-mt < ProgressLiveSecs && progressNamesUID(owners, uid) {
		return true
	}
	return false
}

// claimNeverGotProgress reports whether no progress write
// happened at/after the claim time: this turn's
// progress-<uid>.json exists and its mtime predates the claim
// file's ctime. With the atomic mv+progress protocol (v0.6.37,
// msg 570038923) a live worker writes its per-turn progress
// file in the same shell command as the mv claim, so 15s
// later this means the worker died at claim time -- its only
// progress, if any, is the runner's seed frame from card
// creation, which predates the claim. Legacy fallback: the
// shared progress.json counts only when it names this uid
// (or is untagged). A missing per-turn file returns false --
// the 920 safety net (msg 570038920): a claim with no
// progress file at all still waits the full
// RecoverAfterSecs, in case a worker claimed without writing
// anything (stale prompt, failed write).
func claimNeverGotProgress(base, uid string, claimCTime float64) bool {
	if mt, _, ok := fileTimes(progressPath(base, uid)); ok {
		return mt < claimCTime
	}
	if mt, owners, ok := progressOwners(legacyProgressPath(base)); ok &&
		progressNamesUID(owners, uid) {
		return mt < claimCTime
	}
	return false
}

// RecoverStaleClaims renames claimed files whose worker is
// presumed dead back to plain so they become wakeable again.
// Liveness is checked per claim, not once for the whole bridge:
// a fresh progress file for another turn never blocks recovery
// of this claim (v0.6.31, msg 570038898; v0.6.38: each turn
// has its own progress-<uid>.json, so there is no shared file
// to misattribute at all). Fast path (v0.6.37,
// msg 570038923): a claim older than NoProgressRecoverSecs
// whose worker never wrote progress after claiming is dead at
// claim time and recovers at once -- checked BEFORE liveness,
// because a fresh runner seed (written at card creation, before
// the claim) names this uid and would otherwise block it. The
// 120s floor still guards a claim whose worker wrote once and
// then went quiet (the 920 read phase). When the plain file
// already exists beside the claim (redelivery while claimed,
// v0.6.32), the stale claim is DELETED instead of renamed --
// the plain file is the routable copy, and leaving the claim in
// place would strand the message forever (neither recovered nor
// woken). Returns the recovered uids, sorted.
func RecoverStaleClaims(base string, now float64) []string {
	inboxDir := filepath.Join(base, "inbox")
	recovered := []string{}
	ents, err := os.ReadDir(inboxDir)
	if err != nil {
		return recovered
	}
	for _, e := range ents {
		m := clmRe.FindStringSubmatch(e.Name())
		if m == nil {
			continue
		}
		uid := m[1]
		path := filepath.Join(inboxDir, e.Name())
		orig := filepath.Join(inboxDir, "msg-"+uid+".json")
		plainExists := false
		if _, err := os.Stat(orig); err == nil {
			plainExists = true
		}
		if Answered(base, uid) {
			continue
		}
		_, ct, ok := fileTimes(path)
		if !ok {
			continue
		}
		age := now - ct
		// Fast path (v0.6.37, msg 570038923): the worker never
		// wrote progress after claiming, so it died at claim
		// time -- recover at once, before the liveness check
		// (a fresh runner seed predates the claim and would
		// otherwise block it). Otherwise the 120s floor +
		// per-turn liveness still apply (a worker that wrote
		// once and then went quiet in its read phase is alive
		// -- msg 570038920).
		neverGotProgress := age >= NoProgressRecoverSecs &&
			claimNeverGotProgress(base, uid, ct)
		if !neverGotProgress {
			if WorkerAliveForUID(base, uid, now) {
				continue
			}
			if age < RecoverAfterSecs {
				continue
			}
		}
		if plainExists {
			if err := os.Remove(path); err != nil {
				continue
			}
		} else if err := os.Rename(path, orig); err != nil {
			continue
		}
		recovered = append(recovered, uid)
	}
	sort.Strings(recovered)
	return recovered
}

// ReconcileSeen marks any seen entry whose reply already exists
// in sent/ or outbox/ as answered; a claimed flag is cleared when
// the claimed file is gone.
func ReconcileSeen(base string, state *WakeState) *WakeState {
	if len(state.Seen) == 0 {
		return state
	}
	scan := ScanInbox(filepath.Join(base, "inbox"))
	for uid, e := range state.Seen {
		if e == nil {
			continue
		}
		if Answered(base, uid) {
			e.Answered = true
			// scan[uid] is nil when the inbox file is gone;
			// reading .Claimed on it panics (every gateway pass).
			if e.Claimed {
				if en, ok := scan[uid]; !ok || !en.Claimed {
					e.Claimed = false
				}
			}
		}
	}
	return state
}

// ScanShadow is one read-only pass. Decisions cover every uid in
// inbox/: plain files are routed, claimed files are
// skip-claimed, malformed files skip-malformed. A uid with BOTH a
// plain and a claimed file is skip-claimed too: the claim wins
// (v0.6.32 claim race — a redelivered update re-creates the plain
// file while the worker still holds the claim; routing the plain
// file would wake a second worker for the same turn). Nothing on
// disk is moved, claimed or deleted.
func ScanShadow(base string, state *WakeState, now float64) ([]Decision, map[string]int) {
	inbox := filepath.Join(base, "inbox")
	st := ScanInbox(inbox)
	uids := make([]string, 0, len(st))
	for uid := range st {
		uids = append(uids, uid)
	}
	sort.Slice(uids, func(i, j int) bool {
		a, _ := strconv.Atoi(uids[i])
		b, _ := strconv.Atoi(uids[j])
		return a < b
	})
	decisions := []Decision{}
	for _, uid := range uids {
		entry := st[uid]
		if entry.Claimed {
			decisions = append(decisions, Decision{UpdateID: uid, Action: "skip-claimed",
				Reason: "claimed by another worker"})
			continue
		}
		rec, err := decodeRecord(filepath.Join(inbox, "msg-"+uid+".json"))
		if err != nil {
			decisions = append(decisions, Decision{UpdateID: uid, Action: "skip-malformed",
				Reason: "unreadable or invalid JSON"})
			continue
		}
		decisions = append(decisions, RouteMessage(base, uid, rec, state, now))
	}
	summary := map[string]int{}
	for _, d := range decisions {
		summary[d.Action]++
	}
	return decisions, summary
}

// ApplyShadowDecisions records wake decisions in shadow state
// (seen update_ids and per-session last routing).
func ApplyShadowDecisions(state *WakeState, decisions []Decision, now float64) *WakeState {
	if state.Seen == nil {
		state.Seen = map[string]*SeenEntry{}
	}
	if state.Sessions == nil {
		state.Sessions = map[string]*SessionRec{}
	}
	for _, d := range decisions {
		if d.Action == "wake" {
			ts := now
			state.Seen[d.UpdateID] = &SeenEntry{TS: &ts, Session: d.Session}
			state.Sessions[d.Session] = &SessionRec{LastUpdateID: d.UpdateID, LastTS: now}
		}
	}
	state.LastPassTS = &now
	return state
}

// RecordWake marks the returned wake decisions as seen, with
// latency timestamps (first_seen from the inbox record's "date",
// wake_issued now). Only messages actually returned are marked.
func RecordWake(state *WakeState, decisions []Decision, now float64) *WakeState {
	if state.Seen == nil {
		state.Seen = map[string]*SeenEntry{}
	}
	if state.Sessions == nil {
		state.Sessions = map[string]*SessionRec{}
	}
	for _, d := range decisions {
		uid := d.UpdateID
		e, ok := state.Seen[uid]
		if !ok || e == nil {
			e = &SeenEntry{}
			state.Seen[uid] = e
		}
		e.Session = d.Session
		ts := now
		e.TS = &ts
		wi := now
		e.WakeIssued = &wi
		if d.Rewake {
			e.Rewakes++
		}
		if e.FirstSeen == nil {
			fs := firstSeenFrom(d)
			if fs == 0 {
				fs = now // no "date" in the record: the wake itself is the receive time
			}
			e.FirstSeen = &fs
		}
		state.Sessions[d.Session] = &SessionRec{LastUpdateID: uid, LastTS: now}
	}
	return state
}

// firstSeenFrom reads the inbox record's "date" (json.Number or
// float64) as the receive time; 0 means "no date present" and the
// caller picks its own fallback.
func firstSeenFrom(d Decision) float64 {
	if d.Date != nil {
		if n, ok := d.Date.(json.Number); ok {
			if f, err := n.Float64(); err == nil {
				return f
			}
		} else if f, ok := d.Date.(float64); ok {
			return f
		}
	}
	return 0 // caller replaces with now when 0; see NoteFirstSeen
}

// NoteFirstSeen records first_seen for candidates not yet
// returned (they may be coalesced, not woken this pass). Never
// overwrites an existing first_seen.
func NoteFirstSeen(base string, state *WakeState, decisions []Decision) *WakeState {
	inboxDir := filepath.Join(base, "inbox")
	if state.Seen == nil {
		state.Seen = map[string]*SeenEntry{}
	}
	for _, d := range decisions {
		uid := d.UpdateID
		e, ok := state.Seen[uid]
		if !ok || e == nil {
			e = &SeenEntry{}
			state.Seen[uid] = e
		}
		if e.FirstSeen != nil {
			continue
		}
		if fs := firstSeenFrom(d); fs != 0 {
			e.FirstSeen = &fs
			continue
		}
		if mt, _, ok := fileTimes(filepath.Join(inboxDir, "msg-"+uid+".json")); ok {
			e.FirstSeen = &mt
		}
	}
	return state
}

// PruneSeen drops seen entries whose message is fully gone
// (neither plain nor claimed on disk) -- EXCEPT answered ones,
// kept 24h so the latency report can still measure receive->wake
// and wake->reply after the worker deletes the claimed file
// (v0.6.32, msg 570038901: before this fix every row showed n/a,
// because pruning ran on the same pass the claim vanished and the
// seen entry -- the only copy of first_seen and wake_issued -- was
// dropped with it). Keeping an answered entry cannot re-wake
// anything: routing checks the reply file first (skip-answered)
// and ScanShadow only iterates uids present in inbox/.
func PruneSeen(base string, state *WakeState, now float64) *WakeState {
	inboxDir := filepath.Join(base, "inbox")
	keep := map[string]*SeenEntry{}
	for uid, e := range state.Seen {
		if _, err := os.Stat(filepath.Join(inboxDir, "msg-"+uid+".json")); err == nil {
			keep[uid] = e
			continue
		}
		if _, err := os.Stat(filepath.Join(inboxDir, "claimed-msg-"+uid+".json")); err == nil {
			keep[uid] = e
			continue
		}
		if e != nil && Answered(base, uid) {
			var ts float64
			switch {
			case e.WakeIssued != nil:
				ts = *e.WakeIssued
			case e.TS != nil:
				ts = *e.TS
			case e.FirstSeen != nil:
				ts = *e.FirstSeen
			default:
				continue
			}
			if now-ts < 86400 {
				keep[uid] = e
			}
		}
	}
	state.Seen = keep
	return state
}

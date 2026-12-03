package shadow

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"musebridge/bot"
	"musebridge/gateway"
	"musebridge/panels"
	"musebridge/shared"
)

// Run performs one bounded shadow pass: snapshot → route → dispatch
// (on the snapshot) → compare → logs. It never touches the live
// bridge directory for writing, never polls Telegram, never sends.
//
// Comparison is two-phase, because a live snapshot can never hold
// both an unclaimed inbox record and Python's reply to it (Python
// deletes the inbox file once it answers): a pass records Go's
// would-be replies in <root>/pending/, and a later pass compares
// them with Python's sent/ replies once they appear. Entries older
// than PendingMaxAge with no Python reply are reported as
// go-answered-python-silent and dropped.
func Run(opts Options) (*Summary, error) {
	started := opts.now()
	runDir := filepath.Join(opts.Root, opts.runID())
	snapDir := filepath.Join(runDir, "snapshot")
	outDir := filepath.Join(runDir, "outbox")
	pendingDir := filepath.Join(opts.Root, "pending")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(pendingDir, 0o755); err != nil {
		return nil, err
	}
	opts.logf("shadow: run %s (live=%s)", opts.runID(), opts.LiveDir)

	if err := Snapshot(opts.LiveDir, snapDir); err != nil {
		return nil, err
	}
	opts.logf("shadow: snapshot copied to %s", snapDir)

	state := gateway.LoadState(filepath.Join(snapDir, "gateway", "wake-state.json"))
	pyReplies := LoadPythonReplies(filepath.Join(snapDir, "sent"))

	sum := &Summary{
		RunID:          opts.runID(),
		Started:        started,
		Decisions:      map[string]int{},
		ClaimedSkipped: CountClaimed(opts.LiveDir),
		RunDir:         runDir,
	}
	var decisions []gateway.Decision
	var diffs []DiffEntry
	var logLines []string
	logf := func(format string, args ...any) {
		line := fmt.Sprintf(format, args...)
		logLines = append(logLines, line)
		opts.logf("%s", line)
	}

	// Phase 1: resolve pending would-be replies against Python's
	// sent/ replies that have appeared since the earlier pass.
	resolved, err := resolvePending(pendingDir, pyReplies, opts)
	if err != nil {
		return nil, err
	}
	for _, d := range resolved {
		diffs = append(diffs, d)
		sum.note(d)
		switch d.Kind {
		case KindMatch:
			logf("pending %s: MATCH", d.UpdateID)
		case KindMismatch:
			logf("pending %s: MISMATCH %s", d.UpdateID, d.Detail)
		default:
			logf("pending %s: %s", d.UpdateID, d.Kind)
		}
	}

	// Phase 2: fresh inbox records.
	records, err := listInboxRecords(filepath.Join(snapDir, "inbox"))
	if err != nil {
		return nil, err
	}
	if opts.Limit > 0 && len(records) > opts.Limit {
		records = records[:opts.Limit]
	}

	engine, err := bot.Open(snapDir, func() int64 { return opts.now() })
	if err != nil {
		return nil, errf("shadow: open engine on snapshot: %w", err)
	}

	nowFloat := float64(opts.now())
	for _, rec := range records {
		uidStr := strconv.FormatInt(rec.UpdateID, 10)
		raw, err := decodeInboxRecord(rec.Path)
		if err != nil {
			d := DiffEntry{UpdateID: uidStr, Kind: KindUnparsable, Detail: err.Error()}
			diffs = append(diffs, d)
			sum.note(d)
			sum.Decisions["skip-malformed"]++
			logf("msg %s: unparsable (%v)", uidStr, err)
			continue
		}
		dec := gateway.RouteMessage(snapDir, uidStr, raw, state, nowFloat)
		decisions = append(decisions, dec)
		sum.Decisions[dec.Action]++
		sum.Records++

		if dec.Action != "wake" {
			if py, ok := pyReplies[uidStr]; ok {
				d := DiffEntry{UpdateID: uidStr, Kind: KindGoSkippedPythonAnswered,
					Decision: dec.Action, Detail: "gateway would skip (" + dec.Reason + ") but python replied",
					PyText: truncateRunes(Normalize(py.Text), 200)}
				diffs = append(diffs, d)
				sum.note(d)
				logf("msg %s: MISMATCH-ROUTE gateway=%s but python answered", uidStr, dec.Action)
			} else {
				logf("msg %s: skip (%s)", uidStr, dec.Action)
			}
			continue
		}

		reply := engine.Dispatch(bot.InboxRecord{
			UpdateID: rec.UpdateID, ChatID: rec.ChatID,
			Text: rec.Text, Session: rec.Session,
		})
		if reply.Deferred {
			d := DiffEntry{UpdateID: uidStr, Kind: KindGoDeferred,
				Decision: dec.Action, GoReason: reply.DeferReason}
			if py, ok := pyReplies[uidStr]; ok {
				d.PyText = truncateRunes(Normalize(py.Text), 200)
			}
			diffs = append(diffs, d)
			sum.note(d)
			logf("msg %s: deferred (%s)", uidStr, reply.DeferReason)
			continue
		}

		if err := writeWouldBeReply(outDir, uidStr, reply); err != nil {
			return nil, errf("shadow: write would-be reply %s: %w", uidStr, err)
		}
		if py, ok := pyReplies[uidStr]; ok {
			// Python already replied (snapshot race): compare now.
			d := Compare(uidStr, reply, py, true)
			d.Decision = dec.Action
			diffs = append(diffs, d)
			sum.note(d)
			logf("msg %s: %s", uidStr, d.Kind)
			continue
		}
		if err := writePendingReply(pendingDir, uidStr, reply, opts.now()); err != nil {
			return nil, err
		}
		d := DiffEntry{UpdateID: uidStr, Kind: KindAwaitingPython,
			Decision: dec.Action, GoText: truncateRunes(Normalize(reply.Text), 200),
			Detail: "go answered; waiting for python's reply in a later pass"}
		diffs = append(diffs, d)
		sum.note(d)
		logf("msg %s: answered, awaiting python", uidStr)
	}

	sum.Finished = opts.now()
	if err := writeJSONL(filepath.Join(runDir, "decisions.jsonl"), decisions); err != nil {
		return nil, err
	}
	if err := writeJSONL(filepath.Join(runDir, "diffs.jsonl"), diffs); err != nil {
		return nil, err
	}
	if err := shared.SaveJSON(filepath.Join(runDir, "summary.json"), sum); err != nil {
		return nil, err
	}
	logLines = append(logLines, fmt.Sprintf("summary: records=%d matched=%d mismatched=%d deferred=%d awaiting=%d go-answered-python-silent=%d go-skipped-python-answered=%d unparsable=%d",
		sum.Records, sum.Matched, sum.Mismatched, sum.Deferred, sum.Awaiting, sum.GoAnsweredPythonSilent, sum.GoSkippedPythonAnswered, sum.Unparsable))
	if err := os.WriteFile(filepath.Join(runDir, "shadow.log"), []byte(strings.Join(logLines, "\n")+"\n"), 0o644); err != nil {
		return nil, err
	}
	return sum, nil
}

// RunWatch runs up to passes bounded shadow passes, sleeping
// interval between them. passes <= 1 means a single pass.
func RunWatch(opts Options, passes int, interval time.Duration) ([]*Summary, error) {
	if passes <= 1 {
		s, err := Run(opts)
		if err != nil {
			return nil, err
		}
		return []*Summary{s}, nil
	}
	var out []*Summary
	for i := 0; i < passes; i++ {
		o := opts
		o.RunID = opts.runID() + "-p" + strconv.Itoa(i+1)
		s, err := Run(o)
		if err != nil {
			return out, err
		}
		out = append(out, s)
		if i+1 < passes && interval > 0 {
			time.Sleep(interval)
		}
	}
	return out, nil
}

// ---- pending would-be replies ------------------------------------

// pendingReply is a stored Go would-be reply awaiting Python's reply.
type pendingReply struct {
	UpdateID    string               `json:"update_id"`
	ChatID      int64                `json:"chat_id"`
	Text        string               `json:"text"`
	ParseMode   string               `json:"parse_mode,omitempty"`
	Inline      [][]panels.Button    `json:"inline_keyboard,omitempty"`
	Actions     [][]bot.ActionButton `json:"buttons,omitempty"`
	File        string               `json:"file,omitempty"`
	TaskDone    int                  `json:"task_done,omitempty"`
	CreatedUnix int64                `json:"created_unix"`
}

func writePendingReply(pendingDir, uidStr string, r bot.Reply, now int64) error {
	p := pendingReply{
		UpdateID: uidStr, ChatID: r.ChatID, Text: r.Text,
		ParseMode: r.ParseMode, Inline: r.Inline, Actions: r.Actions,
		File: r.File, TaskDone: r.TaskDone, CreatedUnix: now,
	}
	b, err := json.Marshal(p)
	if err != nil {
		return err
	}
	return shared.WriteFileAtomic(filepath.Join(pendingDir, "reply-"+uidStr+".json"), b, 0o644)
}

// resolvePending compares every stored would-be reply with Python's
// current sent/ replies. Resolved entries are removed from the
// pending dir; entries older than PendingMaxAge with no Python
// reply are reported as go-answered-python-silent and removed.
func resolvePending(pendingDir string, pyReplies map[string]PythonReply, opts Options) ([]DiffEntry, error) {
	maxAge := opts.pendingMaxAge()
	ents, err := os.ReadDir(pendingDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []DiffEntry
	for _, e := range ents {
		if e.IsDir() || !strings.HasPrefix(e.Name(), "reply-") || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		path := filepath.Join(pendingDir, e.Name())
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var p pendingReply
		if json.Unmarshal(raw, &p) != nil {
			continue
		}
		uid := p.UpdateID
		if uid == "" {
			uid = strings.TrimSuffix(strings.TrimPrefix(e.Name(), "reply-"), ".json")
		}
		if py, ok := pyReplies[uid]; ok {
			d := Compare(uid, bot.Reply{
				ChatID: p.ChatID, Text: p.Text, ParseMode: p.ParseMode,
				Inline: p.Inline, Actions: p.Actions, File: p.File, TaskDone: p.TaskDone,
			}, py, true)
			out = append(out, d)
			_ = os.Remove(path)
			continue
		}
		if opts.now()-p.CreatedUnix > int64(maxAge.Seconds()) {
			d := DiffEntry{UpdateID: uid, Kind: KindGoAnsweredPythonSilent,
				GoText: truncateRunes(Normalize(p.Text), 200),
				Detail: "go answered, python never replied within " + maxAge.String()}
			out = append(out, d)
			_ = os.Remove(path)
		}
	}
	return out, nil
}

// ---- inbox records ------------------------------------------------

// inboxRecord is one snapshot inbox file, decoded enough to route.
type inboxRecord struct {
	Path     string
	UpdateID int64
	ChatID   int64
	Text     string
	Session  string
}

// listInboxRecords returns unclaimed msg-*.json records sorted by
// update_id. Chat/text/session come from the file when readable;
// files that fail to parse still list (with zero fields) so the
// run can record them as unparsable.
func listInboxRecords(inboxDir string) ([]inboxRecord, error) {
	ents, err := os.ReadDir(inboxDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []inboxRecord
	for _, e := range ents {
		if e.IsDir() || !strings.HasPrefix(e.Name(), "msg-") || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		idStr := strings.TrimSuffix(strings.TrimPrefix(e.Name(), "msg-"), ".json")
		id, err := strconv.ParseInt(idStr, 10, 64)
		if err != nil {
			continue
		}
		rec := inboxRecord{Path: filepath.Join(inboxDir, e.Name()), UpdateID: id}
		if raw, err := decodeInboxRecord(rec.Path); err == nil {
			if m, ok := raw.(map[string]any); ok {
				rec.ChatID = toInt64(m["chat_id"])
				rec.Text, _ = m["text"].(string)
				rec.Session, _ = m["session"].(string)
			}
		}
		out = append(out, rec)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UpdateID < out[j].UpdateID })
	return out, nil
}

// decodeInboxRecord parses an inbox file with numbers preserved.
func decodeInboxRecord(path string) (any, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	return v, nil
}

func toInt64(v any) int64 {
	switch n := v.(type) {
	case json.Number:
		i, _ := n.Int64()
		return i
	case float64:
		return int64(n)
	case int64:
		return n
	}
	return 0
}

// writeWouldBeReply writes one Go reply in Python outbox shape.
func writeWouldBeReply(outDir, uidStr string, r bot.Reply) error {
	doc := map[string]any{"chat_id": r.ChatID, "text": r.Text}
	if r.ParseMode != "" {
		doc["parse_mode"] = r.ParseMode
	}
	if len(r.Inline) > 0 {
		doc["inline_keyboard"] = r.Inline
	}
	if len(r.Actions) > 0 {
		doc["buttons"] = r.Actions
	}
	if r.File != "" {
		doc["file"] = r.File
	}
	if r.TaskDone != 0 {
		doc["task_done"] = r.TaskDone
	}
	b, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	return shared.WriteFileAtomic(filepath.Join(outDir, "reply-"+uidStr+".json"), b, 0o644)
}

// writeJSONL writes one JSON object per line.
func writeJSONL(path string, items any) error {
	var buf bytes.Buffer
	marshal := func(v any) error {
		b, err := json.Marshal(v)
		if err != nil {
			return err
		}
		buf.Write(b)
		buf.WriteByte('\n')
		return nil
	}
	switch list := items.(type) {
	case []gateway.Decision:
		for _, d := range list {
			if err := marshal(d); err != nil {
				return err
			}
		}
	case []DiffEntry:
		for _, d := range list {
			if err := marshal(d); err != nil {
				return err
			}
		}
	default:
		return errf("shadow: writeJSONL: unsupported type %T", items)
	}
	return shared.WriteFileAtomic(path, buf.Bytes(), 0o644)
}

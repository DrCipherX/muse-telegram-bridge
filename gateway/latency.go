package gateway

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"time"
)

// replyFileRe matches sent/reply-<uid>.json. Compiled once at
// package level: the old code compiled it on every LatencyReport
// call, once per reply file.
var replyFileRe = regexp.MustCompile(`^reply-(\d+)\.json$`)

// LatencyRow is one row of the latency report.
type LatencyRow struct {
	UpdateID     string   `json:"update_id"`
	FirstSeen    *float64 `json:"first_seen"`
	WakeIssued   *float64 `json:"wake_issued"`
	ReplyTS      float64  `json:"reply_ts"`
	RecvToWakeS  *float64 `json:"recv_to_wake_s"`
	WakeToReplyS *float64 `json:"wake_to_reply_s"`
}

// LatencyAvg summarises the report.
type LatencyAvg struct {
	N               int      `json:"n"`
	NRecvToWake     int      `json:"n_recv_to_wake"`
	AvgRecvToWakeS  *float64 `json:"avg_recv_to_wake_s"`
	NWakeToReply    int      `json:"n_wake_to_reply"`
	AvgWakeToReplyS *float64 `json:"avg_wake_to_reply_s"`
	LastPassTS      *float64 `json:"last_pass_ts"`
	LastPassAgeS    *float64 `json:"last_pass_age_s"`
}

// LatencyReport reports read-only timings for the last `limit`
// answered messages (by reply mtime, newest first). limit <= 0
// means no limit.
func LatencyReport(base string, limit int) ([]LatencyRow, LatencyAvg) {
	statePath := filepath.Join(base, "gateway", "wake-state.json")
	state := LoadState(statePath)
	now := float64(time.Now().UnixNano()) / 1e9
	sentDir := filepath.Join(base, "sent")
	type reply struct {
		uid string
		ts  float64
	}
	var replies []reply
	if ents, err := os.ReadDir(sentDir); err == nil {
		for _, e := range ents {
			m := replyFileRe.FindStringSubmatch(e.Name())
			if m == nil {
				continue
			}
			if mt, _, ok := fileTimes(filepath.Join(sentDir, e.Name())); ok {
				replies = append(replies, reply{uid: m[1], ts: mt})
			}
		}
	}
	sort.Slice(replies, func(i, j int) bool { return replies[i].ts > replies[j].ts })
	if limit > 0 && len(replies) > limit {
		replies = replies[:limit]
	}
	rows := []LatencyRow{}
	for _, r := range replies {
		e := state.Seen[r.uid]
		var fs, wi *float64
		if e != nil {
			fs = e.FirstSeen
			wi = e.WakeIssued
			if wi == nil {
				wi = e.TS
			}
		}
		row := LatencyRow{UpdateID: r.uid, FirstSeen: fs, WakeIssued: wi, ReplyTS: r.ts}
		if fs != nil && wi != nil {
			v := *wi - *fs
			row.RecvToWakeS = &v
		}
		if wi != nil {
			v := r.ts - *wi
			row.WakeToReplyS = &v
		}
		rows = append(rows, row)
	}
	avg := LatencyAvg{N: len(rows), LastPassTS: state.LastPassTS}
	if state.LastPassTS != nil {
		v := now - *state.LastPassTS
		avg.LastPassAgeS = &v
	}
	var recvSum, wrSum float64
	for _, r := range rows {
		if r.RecvToWakeS != nil {
			recvSum += *r.RecvToWakeS
			avg.NRecvToWake++
		}
		if r.WakeToReplyS != nil {
			wrSum += *r.WakeToReplyS
			avg.NWakeToReply++
		}
	}
	if avg.NRecvToWake > 0 {
		v := recvSum / float64(avg.NRecvToWake)
		avg.AvgRecvToWakeS = &v
	}
	if avg.NWakeToReply > 0 {
		v := wrSum / float64(avg.NWakeToReply)
		avg.AvgWakeToReplyS = &v
	}
	return rows, avg
}

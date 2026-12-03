package shadow

import (
	"encoding/json"
	"html"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"musebridge/bot"
)

// PythonReply is one sent/reply-<update_id>.json file: what Python
// actually sent for that update.
type PythonReply struct {
	UpdateID string
	ChatID   int64  `json:"chat_id"`
	Text     string `json:"text"`
	Buttons  [][]struct {
		Text   string `json:"text"`
		Action string `json:"action"`
	} `json:"buttons,omitempty"`
	File string `json:"file,omitempty"`
}

// LoadPythonReplies reads sent/reply-*.json under dir into a map
// keyed by update_id string.
func LoadPythonReplies(sentDir string) map[string]PythonReply {
	out := map[string]PythonReply{}
	ents, err := os.ReadDir(sentDir)
	if err != nil {
		return out
	}
	for _, e := range ents {
		if e.IsDir() || !strings.HasPrefix(e.Name(), "reply-") || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(sentDir, e.Name()))
		if err != nil {
			continue
		}
		var r PythonReply
		if json.Unmarshal(raw, &r) != nil {
			continue
		}
		id := strings.TrimSuffix(strings.TrimPrefix(e.Name(), "reply-"), ".json")
		r.UpdateID = id
		out[id] = r
	}
	return out
}

var (
	tagRe = regexp.MustCompile(`<[^>]*>`)
	wsRe  = regexp.MustCompile(`\s+`)
)

// Normalize makes two reply texts comparable: strip Telegram HTML
// tags, decode entities, drop the RLM mark, collapse whitespace.
func Normalize(text string) string {
	text = tagRe.ReplaceAllString(text, "")
	text = html.UnescapeString(text)
	text = strings.ReplaceAll(text, "\u200f", "")
	text = wsRe.ReplaceAllString(text, " ")
	return strings.TrimSpace(text)
}

// ButtonActions collects the action strings of a Go reply (inline
// callback_data + outbox action buttons), sorted.
func ButtonActions(r bot.Reply) []string {
	var out []string
	for _, row := range r.Inline {
		for _, b := range row {
			out = append(out, b.CallbackData)
		}
	}
	for _, row := range r.Actions {
		for _, b := range row {
			out = append(out, b.Action)
		}
	}
	sort.Strings(out)
	return out
}

// pythonActions collects the action strings of a Python sent reply.
func pythonActions(r PythonReply) []string {
	var out []string
	for _, row := range r.Buttons {
		for _, b := range row {
			out = append(out, b.Action)
		}
	}
	sort.Strings(out)
	return out
}

func actionsEqual(a, b []string) bool {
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

// firstDiff returns a one-line summary of where two normalized
// texts first differ (or "" when equal).
func firstDiff(a, b string) string {
	if a == b {
		return ""
	}
	la, lb := strings.Split(a, "\n"), strings.Split(b, "\n")
	for i := 0; i < len(la) && i < len(lb); i++ {
		if la[i] != lb[i] {
			return "line " + itoa(i+1) + ": go=" + truncateRunes(strings.TrimSpace(la[i]), 100) +
				" | py=" + truncateRunes(strings.TrimSpace(lb[i]), 100)
		}
	}
	return "lengths differ: go=" + itoa(len([]rune(a))) + " runes, py=" + itoa(len([]rune(b))) + " runes"
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

// Compare diffs one Go would-be reply against Python's sent reply.
// pyOK is false when Python has no sent reply for this update.
func Compare(updateID string, goReply bot.Reply, py PythonReply, pyOK bool) DiffEntry {
	e := DiffEntry{UpdateID: updateID, GoText: truncateRunes(Normalize(goReply.Text), 200)}
	if !pyOK {
		e.Kind = KindGoAnsweredPythonSilent
		e.Detail = "go answered, no sent/reply-" + updateID + ".json from python (yet)"
		return e
	}
	e.PyText = truncateRunes(Normalize(py.Text), 200)
	gn, pn := Normalize(goReply.Text), Normalize(py.Text)
	// sent/ never records inline keyboards (panels go out as
	// edits with reply_markup), so button actions are only
	// comparable when Python's reply actually carries buttons.
	pyActs := pythonActions(py)
	buttonsOK := len(pyActs) == 0 || actionsEqual(ButtonActions(goReply), pyActs)
	if gn == pn && buttonsOK {
		e.Kind = KindMatch
		return e
	}
	e.Kind = KindMismatch
	parts := []string{}
	if d := firstDiff(gn, pn); d != "" {
		parts = append(parts, "text: "+d)
	}
	if !buttonsOK {
		parts = append(parts, "buttons: go="+strings.Join(ButtonActions(goReply), ",")+
			" py="+strings.Join(pyActs, ","))
	}
	e.Detail = strings.Join(parts, "; ")
	return e
}

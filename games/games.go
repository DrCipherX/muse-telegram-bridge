// Package games implements the "بازی با Muse" (play with Muse) game
// state machines in Go, step 3 of the phased Go rewrite.
//
// Design directive (سایفر, msg 570038570): from step 3 onward the Go
// bridge is built from clean Go design, not by porting Python logic
// line-by-line. Only user-facing behaviour is preserved — the same
// game names, setup lists, rules, scoring, win conditions, buttons
// and status lines the user sees. The behaviour spec is
// hook-prompt-v7.1.txt section B plus the claude_games.json shapes
// (active/stats) and panel texts in bot.py v7.10; there is no Python
// game logic to port, because bot.py holds no game logic for these
// games — the Muse worker is the game master and only the state
// (active) and the result (stats) live in claude_games.json.
//
// Scope: pure state-machine logic + score/status lines. Content
// (quiz questions, story scenes, riddles) comes from Muse at runtime;
// this package models state transitions, validation, scoring and end
// conditions only. It never polls Telegram and never sends anything.
//
// This file holds the shared registry, the claude_games.json store
// (active + per-game stats), the finish/win rules and the protocol
// strings. The four state machines live in quiz.go, twenty.go,
// story.go and chain.go.
package games

import (
	"encoding/json"
	"fmt"
	"os"

	"musebridge/shared"
)

// Game keys, mirrored from CLAUDE_GAMES in bot.py. Only quiz, 20q,
// story and chain have state machines in this package; number,
// riddle and math share the same active/stats shapes and finish
// rules, so their keys and win rules are registered here too.
const (
	GameQuiz   = "quiz"
	GameTwenty = "20q"
	GameStory  = "story"
	GameChain  = "chain"
	GameNumber = "number"
	GameRiddle = "riddle"
	GameMath   = "math"
)

// Names maps each game key to its Persian display name, exactly
// CLAUDE_GAMES in bot.py.
var Names = map[string]string{
	GameQuiz:   "کوئیز",
	GameTwenty: "بیست سؤالی",
	GameStory:  "داستان تعاملی",
	GameChain:  "زنجیره کلمات",
	GameNumber: "حدس عدد",
	GameRiddle: "چیستان",
	GameMath:   "ریاضی سریع",
}

// Name returns the Persian display name for a game key, falling back
// to the key itself for unknown keys — like
// CLAUDE_GAMES.get(act['game'], act['game']) in bot.py.
func Name(key string) string {
	if n, ok := Names[key]; ok {
		return n
	}
	return key
}

// Active is one live game, the "active" key of claude_games.json:
// {"game", "started", "score", "round", "data"}. The per-game
// session structs (Quiz, Twenty, Story, Chain) serialise into Data.
type Active struct {
	Game    string         `json:"game"`
	Started int64          `json:"started"` // unix seconds
	Score   int            `json:"score"`
	Round   int            `json:"round"`
	Data    map[string]any `json:"data"`
}

// Stats is one game's persistent record in claude_games.json:
// {"played", "wins", "best", "total"}.
type Stats struct {
	Played int `json:"played"`
	Wins   int `json:"wins"`
	Best   int `json:"best"`
	Total  int `json:"total"`
}

// Store is the whole claude_games.json file: per-game stats plus the
// live game under "active". Extras preserves any top-level keys
// outside CLAUDE_GAMES/"active" so a load/save round-trip is lossless.
type Store struct {
	Stats  map[string]Stats
	Active *Active
	Extras map[string]json.RawMessage
}

// Load reads a claude_games.json file. A missing or unparsable file
// yields an empty store: claude_games.json is created lazily by the
// worker, so absence is the normal never-played state, and a corrupt
// file must not take the games menu down with it.
func Load(path string) (*Store, error) {
	s := &Store{Stats: map[string]Stats{}, Extras: map[string]json.RawMessage{}}
	raw, err := os.ReadFile(path)
	if err != nil {
		return s, nil
	}
	// Quarantine a corrupt file before returning empty: the next
	// Save would otherwise overwrite (destroy) the old content.
	if len(raw) > 0 && !json.Valid(raw) {
		shared.QuarantineCorrupt(path, raw)
		return s, nil
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil {
		return s, nil
	}
	for k, v := range top {
		switch {
		case k == "active":
			var a Active
			if err := json.Unmarshal(v, &a); err == nil && a.Game != "" {
				s.Active = &a
			}
		case Names[k] != "":
			var st Stats
			if err := json.Unmarshal(v, &st); err == nil {
				s.Stats[k] = st
			}
		default:
			s.Extras[k] = v
		}
	}
	return s, nil
}

// Save writes the store atomically (temp file + rename), the same
// crash-safe pattern the Python side uses.
func (s *Store) Save(path string) error {
	top := map[string]any{}
	for k, v := range s.Extras {
		top[k] = v
	}
	for k, st := range s.Stats {
		top[k] = st
	}
	if s.Active != nil {
		top["active"] = s.Active
	}
	data, err := json.Marshal(top)
	if err != nil {
		return err
	}
	// Unique temp name per call: a fixed "<path>.tmp" let
	// concurrent writers of the same file interleave and
	// publish corrupt JSON (shared.WriteFileAtomic).
	return shared.WriteFileAtomic(path, data, 0o644)
}

// Start begins a game: replaces any live game with a fresh active
// entry. The Python side drops the "[بازی با Muse: <نام>] شروع کن"
// note and the worker writes active; nothing here forbids starting
// over a live game, because the bridge doesn't either.
func (s *Store) Start(game string, started int64) (*Active, error) {
	if Names[game] == "" {
		return nil, fmt.Errorf("games: unknown game %q", game)
	}
	a := &Active{Game: game, Started: started, Data: map[string]any{}}
	s.Active = a
	return a, nil
}

// Finish ends the live game: removes "active" and rolls the result
// into the game's stats — played +1, wins +1 if won, best = max,
// total += score — exactly the §B finish rule. It reports whether a
// game was actually live.
func (s *Store) Finish(won bool) (Stats, bool) {
	if s.Active == nil {
		return Stats{}, false
	}
	st := s.Stats[s.Active.Game]
	st.Played++
	if won {
		st.Wins++
	}
	if s.Active.Score > st.Best {
		st.Best = s.Active.Score
	}
	st.Total += s.Active.Score
	s.Stats[s.Active.Game] = st
	s.Active = nil
	return st, true
}

// TotalFor returns the fixed question count a game is scored out of
// (10 for quiz/math, 5 for riddle); 0 when the game has no fixed
// total (20q, story, chain, number).
func TotalFor(game string) int {
	switch game {
	case GameQuiz, GameMath:
		return 10
	case GameRiddle:
		return 5
	default:
		return 0
	}
}

// IsWin applies the §B win rules. "found" is the outcome flag for
// the guessing games (number: the number was found; 20q: the guess
// was right); it is ignored for the scored games.
//   - quiz / math / riddle: score >= half of the total
//     (quiz/math >= 5 of 10, riddle >= 3 of 5 — score is an int, so
//     score*2 >= total)
//   - number: the number was found
//   - 20q: the guess was right
//   - chain: chain length (score) >= 10
//   - story: never a win — only played is counted
func IsWin(game string, score int, found bool) bool {
	switch game {
	case GameQuiz, GameMath, GameRiddle:
		return score*2 >= TotalFor(game)
	case GameNumber, GameTwenty:
		return found
	case GameChain:
		return score >= 10
	default: // story and unknown keys: no win
		return false
	}
}

// StartNote is the inbox note the bot drops to start a game
// (gm:claude: branch in bot.py): "[بازی با Muse: <نام>] شروع کن".
func StartNote(game string) string {
	return "[بازی با Muse: " + Name(game) + "] شروع کن"
}

// EndNote is the inbox note /endgame drops: "[بازی با Muse] پایان بازی".
const EndNote = "[بازی با Muse] پایان بازی"

// TranscriptLine is the one compact transcript line §B asks for on
// finish, e.g. "[بازی کوئیز — امتیاز: ۷ از ۱۰]". Games with no fixed
// total omit the " از N" part.
func TranscriptLine(game string, score int) string {
	if total := TotalFor(game); total > 0 {
		return fmt.Sprintf("[بازی %s — امتیاز: %d از %d]", Name(game), score, total)
	}
	return fmt.Sprintf("[بازی %s — امتیاز: %d]", Name(game), score)
}

// Summary is the one-line stats summary for the /games menu — the
// same text the user sees today, including the never-played line and
// the live-game suffix.
func (s *Store) Summary() string {
	played := 0
	for k, st := range s.Stats {
		if k != "active" {
			played += st.Played
		}
	}
	if played == 0 {
		return "🏆 هنوز با Muse بازی نکردی — اولین بازی رو شروع کن!"
	}
	// Fixed CLAUDE_GAMES order, like the Python loop.
	bests := []string{}
	for _, key := range []string{GameQuiz, GameTwenty, GameStory, GameChain, GameNumber, GameRiddle, GameMath} {
		if st, ok := s.Stats[key]; ok && st.Played > 0 {
			bests = append(bests, fmt.Sprintf("%s %d بازی، بهترین %d", Names[key], st.Played, st.Best))
		}
	}
	line := "🏆 "
	for i, b := range bests {
		if i > 0 {
			line += "؛ "
		}
		line += b
	}
	if s.Active != nil && s.Active.Game != "" {
		line += fmt.Sprintf("\n🎮 بازیِ در جریان: %s — امتیاز %d", Name(s.Active.Game), s.Active.Score)
	}
	return line
}

// Panel is the full stats panel text for /gamestats and the gm:stats
// button — the same text the user sees today (the keyboard is the
// caller's job). The leading \u200f is the RLM the heading carries.
func (s *Store) Panel() string {
	lines := []string{"\u200f<b>📊 آمار بازی‌های با Muse</b>", ""}
	anyPlayed := false
	for _, key := range []string{GameQuiz, GameTwenty, GameStory, GameChain, GameNumber, GameRiddle, GameMath} {
		if st, ok := s.Stats[key]; ok && st.Played > 0 {
			anyPlayed = true
			lines = append(lines, fmt.Sprintf("• <b>%s</b>: %d بازی، %d برد، بهترین %d، مجموع %d",
				Names[key], st.Played, st.Wins, st.Best, st.Total))
		}
	}
	if !anyPlayed {
		lines = append(lines, "هنوز بازی‌ای ثبت نشده — از /games شروع کن 🎮")
	}
	if s.Active != nil && s.Active.Game != "" {
		lines = append(lines, "")
		lines = append(lines, fmt.Sprintf("🎮 در جریان: %s — دور %d، امتیاز %d",
			Name(s.Active.Game), s.Active.Round, s.Active.Score))
	}
	out := ""
	for i, l := range lines {
		if i > 0 {
			out += "\n"
		}
		out += l
	}
	return out
}

// encodeData serialises a session struct into the Active.Data map.
func encodeData(v any) (map[string]any, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, err
	}
	return m, nil
}

// decodeData restores a session struct from an Active.Data map.
func decodeData(data map[string]any, v any) error {
	raw, err := json.Marshal(data)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, v)
}

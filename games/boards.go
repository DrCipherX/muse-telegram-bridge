// Native (button-board) game: hangman. Python kept these boards
// in games.json (hangman/hangman_active); this store owns exactly
// those keys and preserves every other top-level key untouched,
// so a load/save round-trip never eats the Muse-game stats.
//
// The classic boards (ttt/ms/dice) were removed in v0.6.18
// (menu merge); their stale keys are dropped on load.
//
// Behaviour mirrors bot.py: a guess on a missing board, or on a
// board whose chat differs, is stale; an already-guessed letter
// is a no-op; a finished board is dropped.
package games

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"time"

	"musebridge/shared"
)

// HangmanWords and HangmanLives live in native.go (same words
// and 6 lives as Python's HANGMAN_WORDS / HANGMAN_LIVES).

// HangmanBoard is one live hangman game.
type HangmanBoard struct {
	Word    string   `json:"word"`
	Guessed []string `json:"guessed"`
	Wrong   []string `json:"wrong"`
	Mid     int64    `json:"mid"`
	ChatID  int64    `json:"chat_id"`
}

// Boards is the native-games slice of games.json.
type Boards struct {
	Hangman       map[string]HangmanBoard `json:"-"`
	HangmanActive map[string]string       `json:"-"`
	Extras        map[string]json.RawMessage
}

// NewGID mints an 8-hex-char game id (Python's uuid4 hex[:8]).
func NewGID() string {
	b := make([]byte, 4)
	if _, err := rand.Read(b); err != nil {
		// crypto/rand failing is not a reason to refuse a game:
		// fall back to a time-based id.
		return fmt.Sprintf("%08x", time.Now().UnixNano()&0xffffffff)
	}
	return hex.EncodeToString(b)
}

// LoadBoards reads the native-game keys of games.json. A missing
// or corrupt file yields an empty board set (a corrupt file is
// quarantined first, like the stats store does).
func LoadBoards(path string) (*Boards, error) {
	b := &Boards{
		Hangman: map[string]HangmanBoard{}, HangmanActive: map[string]string{},
		Extras: map[string]json.RawMessage{},
	}
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) == 0 {
		return b, nil
	}
	if !json.Valid(raw) {
		shared.QuarantineCorrupt(path, raw)
		return b, nil
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil {
		return b, nil
	}
	for k, v := range top {
		switch k {
		case "hangman":
			_ = json.Unmarshal(v, &b.Hangman)
		case "hangman_active":
			_ = json.Unmarshal(v, &b.HangmanActive)
		case "ttt", "ms", "dice":
			// Removed games (v0.6.18): drop their stale boards
			// instead of preserving them in Extras.
		default:
			b.Extras[k] = v
		}
	}
	if b.Hangman == nil {
		b.Hangman = map[string]HangmanBoard{}
	}
	if b.HangmanActive == nil {
		b.HangmanActive = map[string]string{}
	}
	return b, nil
}

// Save writes the boards back, preserving unrelated keys.
func (b *Boards) Save(path string) error {
	top := map[string]any{}
	for k, v := range b.Extras {
		top[k] = v
	}
	if len(b.Hangman) > 0 {
		top["hangman"] = b.Hangman
	}
	if len(b.HangmanActive) > 0 {
		top["hangman_active"] = b.HangmanActive
	}
	data, err := json.Marshal(top)
	if err != nil {
		return err
	}
	return shared.WriteFileAtomic(path, data, 0o644)
}

// HangmanGuess applies one letter. Returns "ok"/"stale"/"noop"
// plus the over text when the game ended. A finished board is
// dropped (and the chat's active pointer cleared).
func (b *Boards) HangmanGuess(gid string, chatID int64, letter string) (string, HangmanState, *string) {
	st, ok := b.Hangman[gid]
	if !ok || (chatID != 0 && st.ChatID != chatID) {
		return "stale", HangmanState{}, nil
	}
	letter = NormFa(letter)
	if len([]rune(letter)) != 1 {
		return "noop", hangmanStateOf(st), nil
	}
	for _, g := range st.Guessed {
		if g == letter {
			return "noop", hangmanStateOf(st), nil
		}
	}
	st.Guessed = append(st.Guessed, letter)
	if !containsRune(st.Word, letter) {
		st.Wrong = append(st.Wrong, letter)
	}
	var over *string
	if hangmanWon(st) {
		s := fmt.Sprintf("🎉 <b>بردی!</b> کلمه «%s» بود 👏", st.Word)
		over = &s
	} else if len(st.Wrong) >= HangmanLives {
		s := fmt.Sprintf("💀 <b>باختی!</b> کلمه «%s» بود.", st.Word)
		over = &s
	}
	state := hangmanStateOf(st)
	if over != nil {
		delete(b.Hangman, gid)
		if b.HangmanActive[fmt.Sprintf("%d", chatID)] == gid {
			delete(b.HangmanActive, fmt.Sprintf("%d", chatID))
		}
	} else {
		b.Hangman[gid] = st
	}
	return "ok", state, over
}

func hangmanStateOf(st HangmanBoard) HangmanState {
	return HangmanState{Word: st.Word, Guessed: st.Guessed, Wrong: st.Wrong}
}

func hangmanWon(st HangmanBoard) bool {
	guessed := map[rune]bool{}
	for _, g := range st.Guessed {
		for _, r := range g {
			guessed[r] = true
		}
	}
	for _, r := range st.Word {
		if r == '‌' {
			continue
		}
		if !guessed[r] {
			return false
		}
	}
	return true
}

func containsRune(word, letter string) bool {
	for _, r := range word {
		if string(r) == letter {
			return true
		}
	}
	return false
}

// Quit drops the hangman board with this gid, like Python's
// gm:quit: branch. Returns true when a board was found (else
// the tap is stale).
func (b *Boards) Quit(gid string) bool {
	found := false
	if _, ok := b.Hangman[gid]; ok {
		delete(b.Hangman, gid)
		found = true
	}
	for chat, g := range b.HangmanActive {
		if g == gid {
			delete(b.HangmanActive, chat)
		}
	}
	return found
}

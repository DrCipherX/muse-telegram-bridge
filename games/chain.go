package games

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// Persian word chain (🔤 زنجیره کلمات), §B rules: a Persian word,
// at least 2 letters, must start with the last letter of the
// previous word (normalisation: ی→ی، ك→ک، ة→ه); no repeats; an
// invalid word is rejected with a reason and the turn is kept
// (the round does not advance); score = chain length; the game ends
// after 3 consecutive rejects or on «پایان بازی». Win (via IsWin)
// is a chain of >= 10.
const (
	// ChainMinLen is the minimum word length in letters.
	ChainMinLen = 2
	// ChainWinLen is the chain length that counts as a win.
	ChainWinLen = 10
	// ChainMaxRejects is the consecutive-reject count that ends the game.
	ChainMaxRejects = 3
)

// wordNormaliser maps the Arabic forms §B lists to their Persian
// forms. The prompt renders the first mapping as "ی→ی": read as
// Arabic Yeh U+064A → Persian Yeh U+06CC (the standard pairing with
// ك→ک and ة→ه).
var wordNormaliser = strings.NewReplacer(
	"ي", "ی", // U+064A → U+06CC
	"ك", "ک", // U+0643 → U+06A9
	"ة", "ه", // U+0629 → U+0647
)

// NormalizeWord trims surrounding space and applies the §B
// normalisation. It is the comparison form; the stored word keeps
// the user's spelling.
func NormalizeWord(s string) string {
	return wordNormaliser.Replace(strings.TrimSpace(s))
}

// FirstLetter returns the first letter of a word in normalised form.
func FirstLetter(word string) string {
	n := NormalizeWord(word)
	for _, r := range n {
		return string(r)
	}
	return ""
}

// LastLetter returns the last letter of a word in normalised form.
func LastLetter(word string) string {
	n := NormalizeWord(word)
	last := ""
	for _, r := range n {
		last = string(r)
	}
	return last
}

// Chain is the live word-chain session.
type Chain struct {
	Words   []string `json:"words"`
	Rejects int      `json:"rejects"`
	Over    bool     `json:"over"`
}

// Score is the chain length — the §B score.
func (c *Chain) Score() int { return len(c.Words) }

// Round is the chain length (the Active.Round value for a chain).
func (c *Chain) Round() int { return len(c.Words) }

// Submit offers a word. It returns whether the word was accepted, a
// Persian reason when it was not, and whether the game just ended.
// Checks run in this order: too short, wrong starting letter, repeat.
// A rejected word keeps the turn: the chain is unchanged and only
// the consecutive-reject count grows; 3 consecutive rejects end the
// game. An accepted word resets the reject count.
func (c *Chain) Submit(word string) (accepted bool, reason string, over bool) {
	if c.Over {
		return false, "بازی تمام شده", true
	}
	norm := NormalizeWord(word)
	reject := func(r string) (bool, string, bool) {
		c.Rejects++
		if c.Rejects >= ChainMaxRejects {
			c.Over = true
			return false, r, true
		}
		return false, r, false
	}
	if utf8.RuneCountInString(norm) < ChainMinLen {
		return reject("کلمه باید حداقل ۲ حرف باشد")
	}
	if len(c.Words) > 0 {
		want := LastLetter(c.Words[len(c.Words)-1])
		if FirstLetter(norm) != want {
			return reject(fmt.Sprintf("کلمه باید با حرف «%s» شروع شود", want))
		}
		for _, w := range c.Words {
			if NormalizeWord(w) == norm {
				return reject("این کلمه قبلاً گفته شده")
			}
		}
	}
	c.Words = append(c.Words, strings.TrimSpace(word))
	c.Rejects = 0
	return true, "", false
}

// End closes the chain early — «پایان بازی».
func (c *Chain) End() {
	c.Over = true
}

// ToActive snapshots the session into an Active entry.
func (c *Chain) ToActive(started int64) (*Active, error) {
	data, err := encodeData(c)
	if err != nil {
		return nil, err
	}
	return &Active{Game: GameChain, Started: started, Score: c.Score(), Round: c.Round(), Data: data}, nil
}

// ChainFromActive restores a session from an Active entry.
func ChainFromActive(a *Active) (*Chain, error) {
	if a == nil || a.Game != GameChain {
		return nil, fmt.Errorf("games: not a chain active entry")
	}
	var c Chain
	if err := decodeData(a.Data, &c); err != nil {
		return nil, err
	}
	return &c, nil
}

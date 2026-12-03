package games

import (
	"fmt"
	"strings"
)

// Twenty questions (❓ بیست سؤالی), §B rules: the user thinks of
// something; at most 20 yes/no questions with the buttons
// «✅ بله» / «❌ نه» / «🤷 نمی‌دونم»; every turn states the question
// number ("سؤال ۳ از ۲۰"); after at most 20 questions, or whenever
// confident, Muse guesses; if the guess is wrong, the user states
// the correct answer and the game ends. Win (via IsWin) is a correct
// guess.
//
// The source sets no minimum question count before guessing, so none
// is enforced here.
const (
	// TwentyMax is the question cap.
	TwentyMax = 20
)

// TwentyAnswer is one of the three §B answer buttons.
type TwentyAnswer int

const (
	// AnswerYes is «✅ بله».
	AnswerYes TwentyAnswer = iota
	// AnswerNo is «❌ نه».
	AnswerNo
	// AnswerUnknown is «🤷 نمی‌دونم».
	AnswerUnknown
)

// Label returns the exact §B button text for the answer.
func (a TwentyAnswer) Label() string {
	switch a {
	case AnswerYes:
		return "✅ بله"
	case AnswerNo:
		return "❌ نه"
	case AnswerUnknown:
		return "🤷 نمی‌دونم"
	default:
		return ""
	}
}

// TwentyQA is one asked question and its answer.
type TwentyQA struct {
	Question string       `json:"question"`
	Answer   TwentyAnswer `json:"answer"`
	Answered bool         `json:"answered"`
}

// Twenty is the live 20-questions session.
type Twenty struct {
	Asked  []TwentyQA `json:"asked"`
	Guess  string     `json:"guess,omitempty"`
	Actual string     `json:"actual,omitempty"`
	Won    bool       `json:"won"`
	Over   bool       `json:"over"`
}

// Round is the number of questions asked so far (the Active.Round
// value for a 20q game).
func (t *Twenty) Round() int { return len(t.Asked) }

// QuestionLabel is the §B per-turn counter for the next question,
// e.g. "سؤال ۳ از ۲۰" — Persian digits, as written in the spec.
func (t *Twenty) QuestionLabel() string {
	return "سؤال " + faDigits(len(t.Asked)+1) + " از " + faDigits(TwentyMax)
}

// faDigits renders a small non-negative integer with Persian digits.
func faDigits(n int) string {
	const digits = "۰۱۲۳۴۵۶۷۸۹"
	if n == 0 {
		return "۰"
	}
	out := ""
	for n > 0 {
		out = string([]rune(digits)[n%10]) + out
		n /= 10
	}
	return out
}

// Ask records the next question. It rejects asking while a question
// is still unanswered, after a guess has been made, after the game
// is over, or once 20 questions are already asked.
func (t *Twenty) Ask(q string) error {
	if t.Over {
		return fmt.Errorf("games: 20q game already over")
	}
	if t.Guess != "" {
		return fmt.Errorf("games: guess already made")
	}
	if len(t.Asked) > 0 && !t.Asked[len(t.Asked)-1].Answered {
		return fmt.Errorf("games: previous question unanswered")
	}
	if len(t.Asked) >= TwentyMax {
		return fmt.Errorf("games: 20 questions already asked")
	}
	if strings.TrimSpace(q) == "" {
		return fmt.Errorf("games: empty question")
	}
	t.Asked = append(t.Asked, TwentyQA{Question: q})
	return nil
}

// Respond answers the pending question with one of the three §B
// buttons.
func (t *Twenty) Respond(a TwentyAnswer) error {
	if t.Over {
		return fmt.Errorf("games: 20q game already over")
	}
	if len(t.Asked) == 0 || t.Asked[len(t.Asked)-1].Answered {
		return fmt.Errorf("games: no pending question")
	}
	if a != AnswerYes && a != AnswerNo && a != AnswerUnknown {
		return fmt.Errorf("games: invalid answer %d", int(a))
	}
	t.Asked[len(t.Asked)-1].Answer = a
	t.Asked[len(t.Asked)-1].Answered = true
	return nil
}

// MakeGuess records Muse's guess. Allowed after any number of
// questions ("بعد از حداکثر ۲۰ سؤال یا وقتی مطمئن شدی حدس بزن").
// A pending unanswered question must be answered first.
func (t *Twenty) MakeGuess(g string) error {
	if t.Over {
		return fmt.Errorf("games: 20q game already over")
	}
	if t.Guess != "" {
		return fmt.Errorf("games: guess already made")
	}
	if len(t.Asked) > 0 && !t.Asked[len(t.Asked)-1].Answered {
		return fmt.Errorf("games: previous question unanswered")
	}
	if strings.TrimSpace(g) == "" {
		return fmt.Errorf("games: empty guess")
	}
	t.Guess = g
	return nil
}

// Resolve closes the game after the guess. A correct guess wins; a
// wrong guess ends the game too, with the user-stated correct answer
// recorded in Actual (§B: "اگر غلط بود، کاربر جواب درست را می‌گوید
// و بازی تمام می‌شود").
func (t *Twenty) Resolve(correct bool, actual string) error {
	if t.Guess == "" {
		return fmt.Errorf("games: no guess to resolve")
	}
	if t.Over {
		return fmt.Errorf("games: 20q game already over")
	}
	t.Won = correct
	if !correct {
		t.Actual = actual
	}
	t.Over = true
	return nil
}

// ToActive snapshots the session into an Active entry. Score is 1
// for a won game, 0 otherwise — the value Finish rolls into stats.
func (t *Twenty) ToActive(started int64) (*Active, error) {
	data, err := encodeData(t)
	if err != nil {
		return nil, err
	}
	score := 0
	if t.Won {
		score = 1
	}
	return &Active{Game: GameTwenty, Started: started, Score: score, Round: t.Round(), Data: data}, nil
}

// TwentyFromActive restores a session from an Active entry.
func TwentyFromActive(a *Active) (*Twenty, error) {
	if a == nil || a.Game != GameTwenty {
		return nil, fmt.Errorf("games: not a 20q active entry")
	}
	var t Twenty
	if err := decodeData(a.Data, &t); err != nil {
		return nil, err
	}
	return &t, nil
}

package games

import (
	"fmt"
	"strings"
)

// Quiz (🎓 کوئیز), §B rules: first ask the category
// (عمومی/علمی/تاریخ/جغرافیا) and difficulty (آسان/متوسط/سخت) via
// buttons, then 10 questions, each with 4 options as buttons; every
// correct answer is 1 point; at the end: score out of 10 + record.
// Win (via IsWin) is score >= 5.
//
// Content comes from Muse at runtime: the caller feeds each question
// in with SetQuestion and each tap with Answer. This type only tracks
// the state machine — setup, question uniqueness ("سؤال‌ها را تکرار
// نکن"), option validation, scoring and the 10-question end.
const (
	// QuizTotal is the fixed question count.
	QuizTotal = 10
	// QuizOptions is the fixed option count per question.
	QuizOptions = 4
)

// QuizCategories are the setup categories, in §B order.
var QuizCategories = []string{"عمومی", "علمی", "تاریخ", "جغرافیا"}

// QuizDifficulties are the setup difficulties, in §B order.
var QuizDifficulties = []string{"آسان", "متوسط", "سخت"}

// QuizQuestion is one question: text, exactly 4 options, and the
// index (0-based) of the correct option.
type QuizQuestion struct {
	Text    string    `json:"text"`
	Options [4]string `json:"options"`
	Correct int       `json:"correct"`
}

// QuizAnswer is one answered question.
type QuizAnswer struct {
	Question QuizQuestion `json:"question"`
	Picked   int          `json:"picked"`
	Correct  bool         `json:"correct"`
}

// Quiz is the live quiz session.
type Quiz struct {
	Category   string        `json:"category"`
	Difficulty string        `json:"difficulty"`
	Asked      []QuizAnswer  `json:"asked"`
	Current    *QuizQuestion `json:"current,omitempty"`
	Score      int           `json:"score"`
}

// NewQuiz validates the setup picks against the §B lists.
func NewQuiz(category, difficulty string) (*Quiz, error) {
	okCat := false
	for _, c := range QuizCategories {
		if c == category {
			okCat = true
		}
	}
	if !okCat {
		return nil, fmt.Errorf("games: unknown quiz category %q", category)
	}
	okDif := false
	for _, d := range QuizDifficulties {
		if d == difficulty {
			okDif = true
		}
	}
	if !okDif {
		return nil, fmt.Errorf("games: unknown quiz difficulty %q", difficulty)
	}
	return &Quiz{Category: category, Difficulty: difficulty}, nil
}

// Round is the number of questions answered so far (the Active.Round
// value for a quiz).
func (q *Quiz) Round() int { return len(q.Asked) }

// Finished reports whether all 10 questions are answered.
func (q *Quiz) Finished() bool { return len(q.Asked) >= QuizTotal }

// SetQuestion offers the next question. It rejects a question while
// one is still pending, after the quiz is over, with an empty text or
// option, with a correct index outside 0..3, or with text already
// asked ("سؤال‌ها را تکرار نکن").
func (q *Quiz) SetQuestion(qq QuizQuestion) error {
	if q.Finished() {
		return fmt.Errorf("games: quiz already finished")
	}
	if q.Current != nil {
		return fmt.Errorf("games: a question is still pending")
	}
	if strings.TrimSpace(qq.Text) == "" {
		return fmt.Errorf("games: empty question")
	}
	for i, opt := range qq.Options {
		if strings.TrimSpace(opt) == "" {
			return fmt.Errorf("games: option %d is empty", i)
		}
	}
	if qq.Correct < 0 || qq.Correct >= QuizOptions {
		return fmt.Errorf("games: correct index %d out of range", qq.Correct)
	}
	for _, a := range q.Asked {
		if strings.TrimSpace(a.Question.Text) == strings.TrimSpace(qq.Text) {
			return fmt.Errorf("games: question already asked")
		}
	}
	q.Current = &qq
	return nil
}

// Answer records the tapped option (0-based). It returns whether the
// pick was correct and whether the quiz just ended (10th answer).
func (q *Quiz) Answer(idx int) (correct bool, finished bool, err error) {
	if q.Current == nil {
		return false, false, fmt.Errorf("games: no pending question")
	}
	if idx < 0 || idx >= QuizOptions {
		return false, false, fmt.Errorf("games: option index %d out of range", idx)
	}
	correct = idx == q.Current.Correct
	q.Asked = append(q.Asked, QuizAnswer{Question: *q.Current, Picked: idx, Correct: correct})
	if correct {
		q.Score++
	}
	q.Current = nil
	return correct, q.Finished(), nil
}

// ToActive snapshots the session into an Active entry.
func (q *Quiz) ToActive(started int64) (*Active, error) {
	data, err := encodeData(q)
	if err != nil {
		return nil, err
	}
	return &Active{Game: GameQuiz, Started: started, Score: q.Score, Round: q.Round(), Data: data}, nil
}

// QuizFromActive restores a session from an Active entry.
func QuizFromActive(a *Active) (*Quiz, error) {
	if a == nil || a.Game != GameQuiz {
		return nil, fmt.Errorf("games: not a quiz active entry")
	}
	var q Quiz
	if err := decodeData(a.Data, &q); err != nil {
		return nil, err
	}
	return &q, nil
}

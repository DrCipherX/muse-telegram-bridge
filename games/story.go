package games

import (
	"fmt"
)

// Interactive story (📖 داستان تعاملی), §B rules: first ask the
// genre (ماجراجویی/علمی‌تخیلی/ترسناک/طنز) via buttons; each turn a
// short scene + 2–3 choices as buttons; after ~10 choices, or when
// the user taps «پایان داستان», give a short ending. A story has no
// win — IsWin always returns false for it and Finish only counts
// played.
//
// Scenes and choices are Muse's content at runtime; this type only
// tracks the genre, the choice count and the end condition. The
// "~۱۰" in the source is approximate; 10 is used as the threshold.
const (
	// StoryChoices is the choice count after which the story ends.
	StoryChoices = 10
	// StoryMinChoices / StoryMaxChoices are the per-turn choice
	// counts (2–3).
	StoryMinChoices = 2
	StoryMaxChoices = 3
)

// StoryGenres are the setup genres, in §B order.
var StoryGenres = []string{"ماجراجویی", "علمی‌تخیلی", "ترسناک", "طنز"}

// Story is the live interactive-story session.
type Story struct {
	Genre   string `json:"genre"`
	Choices int    `json:"choices"`
	Over    bool   `json:"over"`
}

// NewStory validates the genre pick against the §B list.
func NewStory(genre string) (*Story, error) {
	for _, g := range StoryGenres {
		if g == genre {
			return &Story{Genre: genre}, nil
		}
	}
	return nil, fmt.Errorf("games: unknown story genre %q", genre)
}

// Round is the number of choices made so far (the Active.Round
// value for a story).
func (s *Story) Round() int { return s.Choices }

// Choose records the user's pick for one turn: nChoices is how many
// buttons this turn offered (2–3 per §B) and idx is the tapped one
// (0-based). It returns whether the story just ended (10th choice).
func (s *Story) Choose(nChoices, idx int) (finished bool, err error) {
	if s.Over {
		return false, fmt.Errorf("games: story already over")
	}
	if nChoices < StoryMinChoices || nChoices > StoryMaxChoices {
		return false, fmt.Errorf("games: %d choices, want 2–3", nChoices)
	}
	if idx < 0 || idx >= nChoices {
		return false, fmt.Errorf("games: choice index %d out of range", idx)
	}
	s.Choices++
	if s.Choices >= StoryChoices {
		s.Over = true
		return true, nil
	}
	return false, nil
}

// End closes the story early — the user tapped «پایان داستان».
func (s *Story) End() {
	s.Over = true
}

// ToActive snapshots the session into an Active entry.
func (s *Story) ToActive(started int64) (*Active, error) {
	data, err := encodeData(s)
	if err != nil {
		return nil, err
	}
	return &Active{Game: GameStory, Started: started, Score: 0, Round: s.Round(), Data: data}, nil
}

// StoryFromActive restores a session from an Active entry.
func StoryFromActive(a *Active) (*Story, error) {
	if a == nil || a.Game != GameStory {
		return nil, fmt.Errorf("games: not a story active entry")
	}
	var s Story
	if err := decodeData(a.Data, &s); err != nil {
		return nil, err
	}
	return &s, nil
}

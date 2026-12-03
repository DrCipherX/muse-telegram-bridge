package games

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func mustQuizQ(text string, correct int) QuizQuestion {
	return QuizQuestion{Text: text, Options: [4]string{"الف", "ب", "ج", "د"}, Correct: correct}
}

// --- store: load/save/finish (mirrors load_json_cached + save_json) ---

func TestLoadMissingFileIsEmpty(t *testing.T) {
	s, err := Load(filepath.Join(t.TempDir(), "nope.json"))
	if err != nil {
		t.Fatalf("Load missing: %v", err)
	}
	if s.Active != nil || len(s.Stats) != 0 {
		t.Fatalf("missing file should give empty store, got %+v", s)
	}
}

func TestLoadCorruptFileIsEmpty(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "claude_games.json")
	if err := os.WriteFile(p, []byte("{broken"), 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := Load(p)
	if err != nil {
		t.Fatalf("Load corrupt: %v", err)
	}
	if s.Active != nil || len(s.Stats) != 0 {
		t.Fatalf("corrupt file should give empty store, got %+v", s)
	}
}

func TestStoreRoundTrip(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "claude_games.json")
	s, _ := Load(p)
	s.Stats[GameQuiz] = Stats{Played: 3, Wins: 2, Best: 8, Total: 19}
	a, err := s.Start(GameChain, 1700000000)
	if err != nil {
		t.Fatal(err)
	}
	a.Score = 4
	a.Round = 4
	a.Data = map[string]any{"words": []any{"مادر", "رود"}}
	if err := s.Save(p); err != nil {
		t.Fatalf("Save: %v", err)
	}
	// No .tmp left behind (atomic rename).
	if _, err := os.Stat(p + ".tmp"); !os.IsNotExist(err) {
		t.Fatalf(".tmp left behind")
	}
	s2, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if got := s2.Stats[GameQuiz]; got != (Stats{Played: 3, Wins: 2, Best: 8, Total: 19}) {
		t.Fatalf("stats mismatch: %+v", got)
	}
	if s2.Active == nil || s2.Active.Game != GameChain || s2.Active.Score != 4 || s2.Active.Started != 1700000000 {
		t.Fatalf("active mismatch: %+v", s2.Active)
	}
}

func TestStorePreservesUnknownKeys(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "claude_games.json")
	if err := os.WriteFile(p, []byte(`{"quiz":{"played":1,"wins":0,"best":5,"total":5},"futuregame":{"x":1}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Save(p); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(p)
	if !strings.Contains(string(raw), "futuregame") {
		t.Fatalf("unknown top-level key lost on round-trip: %s", raw)
	}
}

func TestStartUnknownGame(t *testing.T) {
	s, _ := Load(filepath.Join(t.TempDir(), "x.json"))
	if _, err := s.Start("nope", 0); err == nil {
		t.Fatalf("unknown game should error")
	}
}

func TestFinishRollsStats(t *testing.T) {
	s, _ := Load(filepath.Join(t.TempDir(), "x.json"))
	if _, ok := s.Finish(true); ok {
		t.Fatalf("Finish with no active game should report false")
	}
	s.Stats[GameQuiz] = Stats{Played: 2, Wins: 1, Best: 6, Total: 11}
	a, _ := s.Start(GameQuiz, 1700000000)
	a.Score = 7
	st, ok := s.Finish(true)
	if !ok {
		t.Fatalf("Finish should report true")
	}
	if want := (Stats{Played: 3, Wins: 2, Best: 7, Total: 18}); st != want {
		t.Fatalf("stats after win: got %+v want %+v", st, want)
	}
	if s.Active != nil {
		t.Fatalf("active should be cleared on finish")
	}
	// A loss keeps played/best/total but not wins.
	a, _ = s.Start(GameQuiz, 1700000001)
	a.Score = 4
	st, _ = s.Finish(false)
	if want := (Stats{Played: 4, Wins: 2, Best: 7, Total: 22}); st != want {
		t.Fatalf("stats after loss: got %+v want %+v", st, want)
	}
}

// --- win rules (§B) ---

func TestIsWin(t *testing.T) {
	cases := []struct {
		game  string
		score int
		found bool
		want  bool
	}{
		{GameQuiz, 5, false, true}, {GameQuiz, 4, false, false}, {GameQuiz, 10, false, true},
		{GameMath, 5, false, true}, {GameMath, 4, false, false},
		{GameRiddle, 3, false, true}, {GameRiddle, 2, false, false}, // half of 5, int score
		{GameNumber, 0, true, true}, {GameNumber, 0, false, false},
		{GameTwenty, 0, true, true}, {GameTwenty, 0, false, false},
		{GameChain, 10, false, true}, {GameChain, 9, false, false},
		{GameStory, 10, false, false}, {GameStory, 0, true, false}, // story: never a win
		{"nope", 99, true, false},
	}
	for _, c := range cases {
		if got := IsWin(c.game, c.score, c.found); got != c.want {
			t.Errorf("IsWin(%s,%d,%v)=%v want %v", c.game, c.score, c.found, got, c.want)
		}
	}
}

// --- stats text: exact strings from cgames_stats_text/panel ---

func TestSummaryNeverPlayed(t *testing.T) {
	s, _ := Load(filepath.Join(t.TempDir(), "x.json"))
	if got := s.Summary(); got != "🏆 هنوز با Muse بازی نکردی — اولین بازی رو شروع کن!" {
		t.Fatalf("got %q", got)
	}
}

func TestSummaryAndPanel(t *testing.T) {
	s, _ := Load(filepath.Join(t.TempDir(), "x.json"))
	s.Stats[GameQuiz] = Stats{Played: 2, Wins: 1, Best: 7, Total: 12}
	s.Stats[GameChain] = Stats{Played: 1, Wins: 0, Best: 12, Total: 12}
	a, _ := s.Start(GameTwenty, 1700000000)
	a.Score = 0
	a.Round = 3
	wantSummary := "🏆 کوئیز 2 بازی، بهترین 7؛ زنجیره کلمات 1 بازی، بهترین 12\n🎮 بازیِ در جریان: بیست سؤالی — امتیاز 0"
	if got := s.Summary(); got != wantSummary {
		t.Fatalf("Summary:\n got %q\nwant %q", got, wantSummary)
	}
	wantPanel := "\u200f<b>📊 آمار بازی‌های با Muse</b>\n\n" +
		"• <b>کوئیز</b>: 2 بازی، 1 برد، بهترین 7، مجموع 12\n" +
		"• <b>زنجیره کلمات</b>: 1 بازی، 0 برد، بهترین 12، مجموع 12\n" +
		"\n🎮 در جریان: بیست سؤالی — دور 3، امتیاز 0"
	if got := s.Panel(); got != wantPanel {
		t.Fatalf("Panel:\n got %q\nwant %q", got, wantPanel)
	}
}

func TestPanelNeverPlayed(t *testing.T) {
	s, _ := Load(filepath.Join(t.TempDir(), "x.json"))
	if got := s.Panel(); !strings.Contains(got, "هنوز بازی‌ای ثبت نشده — از /games شروع کن 🎮") {
		t.Fatalf("panel should carry the never-played line, got %q", got)
	}
}

func TestProtocolStrings(t *testing.T) {
	if got := StartNote(GameQuiz); got != "[بازی با Muse: کوئیز] شروع کن" {
		t.Fatalf("StartNote: %q", got)
	}
	if EndNote != "[بازی با Muse] پایان بازی" {
		t.Fatalf("EndNote: %q", EndNote)
	}
	if got := TranscriptLine(GameQuiz, 7); got != "[بازی کوئیز — امتیاز: 7 از 10]" {
		t.Fatalf("TranscriptLine quiz: %q", got)
	}
	if got := TranscriptLine(GameChain, 12); got != "[بازی زنجیره کلمات — امتیاز: 12]" {
		t.Fatalf("TranscriptLine chain: %q", got)
	}
	if Name("nope") != "nope" {
		t.Fatalf("Name should fall back to the key itself")
	}
}

// --- quiz ---

func TestQuizSetupValidation(t *testing.T) {
	if _, err := NewQuiz("عمومی", "آسان"); err != nil {
		t.Fatalf("valid setup: %v", err)
	}
	if _, err := NewQuiz("ورزشی", "آسان"); err == nil {
		t.Fatalf("unknown category should error")
	}
	if _, err := NewQuiz("عمومی", "خیلی سخت"); err == nil {
		t.Fatalf("unknown difficulty should error")
	}
}

func TestQuizFullGame(t *testing.T) {
	q, err := NewQuiz("علمی", "متوسط")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := q.Answer(0); err == nil {
		t.Fatalf("answering with no pending question should error")
	}
	// 10 questions, 7 correct (correct index alternates 0/1).
	for i := 0; i < 10; i++ {
		correct := i % 2
		if err := q.SetQuestion(mustQuizQ(fmt.Sprintf("سؤال %d", i), correct)); err != nil {
			t.Fatalf("q%d SetQuestion: %v", i, err)
		}
		if err := q.SetQuestion(mustQuizQ("دیگر", 0)); err == nil {
			t.Fatalf("second pending question should error")
		}
		pick := 0
		if i%2 == 1 {
			pick = 1
		}
		// Even i: correct=0, pick 0 → right; odd i: correct=1, pick 1 → right.
		// To get exactly 7 right, answer wrong on i=7,8,9.
		if i >= 7 {
			pick = (correct + 1) % 4
		}
		ok, fin, err := q.Answer(pick)
		if err != nil {
			t.Fatalf("q%d Answer: %v", i, err)
		}
		if want := i < 7; ok != want {
			t.Fatalf("q%d correct=%v want %v", i, ok, want)
		}
		if fin != (i == 9) {
			t.Fatalf("q%d finished=%v", i, fin)
		}
	}
	if q.Score != 7 || !q.Finished() || q.Round() != 10 {
		t.Fatalf("end state: score=%d finished=%v round=%d", q.Score, q.Finished(), q.Round())
	}
	if !IsWin(GameQuiz, q.Score, false) {
		t.Fatalf("7/10 should be a quiz win")
	}
	if err := q.SetQuestion(mustQuizQ("یازدهم", 0)); err == nil {
		t.Fatalf("11th question should error")
	}
}

func TestQuizRepeatAndBadOption(t *testing.T) {
	q, _ := NewQuiz("عمومی", "آسان")
	if err := q.SetQuestion(mustQuizQ("تکراری؟", 0)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := q.Answer(4); err == nil {
		t.Fatalf("option index 4 should error")
	}
	if _, _, err := q.Answer(-1); err == nil {
		t.Fatalf("option index -1 should error")
	}
	if _, _, err := q.Answer(0); err != nil {
		t.Fatal(err)
	}
	if err := q.SetQuestion(mustQuizQ("تکراری؟", 1)); err == nil {
		t.Fatalf("repeated question text should error")
	}
	if err := q.SetQuestion(QuizQuestion{Text: "x", Options: [4]string{"a", "b", "c", "d"}, Correct: 4}); err == nil {
		t.Fatalf("correct index 4 should error")
	}
}

func TestQuizActiveRoundTrip(t *testing.T) {
	q, _ := NewQuiz("تاریخ", "سخت")
	_ = q.SetQuestion(mustQuizQ("س۱", 2))
	_, _, _ = q.Answer(2)
	a, err := q.ToActive(1700000000)
	if err != nil {
		t.Fatal(err)
	}
	if a.Game != GameQuiz || a.Score != 1 || a.Round != 1 {
		t.Fatalf("active snapshot: %+v", a)
	}
	q2, err := QuizFromActive(a)
	if err != nil {
		t.Fatal(err)
	}
	if q2.Category != "تاریخ" || q2.Score != 1 || len(q2.Asked) != 1 {
		t.Fatalf("restored quiz mismatch: %+v", q2)
	}
	if _, err := QuizFromActive(&Active{Game: GameChain}); err == nil {
		t.Fatalf("wrong-game active should error")
	}
}

// --- 20 questions ---

func TestTwentyAnswerLabels(t *testing.T) {
	if AnswerYes.Label() != "✅ بله" || AnswerNo.Label() != "❌ نه" || AnswerUnknown.Label() != "🤷 نمی‌دونم" {
		t.Fatalf("labels: %q %q %q", AnswerYes.Label(), AnswerNo.Label(), AnswerUnknown.Label())
	}
}

func TestTwentyFlowAndGuess(t *testing.T) {
	var g Twenty
	if g.QuestionLabel() != "سؤال ۱ از ۲۰" {
		t.Fatalf("label: %q", g.QuestionLabel())
	}
	if err := g.Respond(AnswerYes); err == nil {
		t.Fatalf("respond with no pending question should error")
	}
	// 3 questions, then a correct guess.
	labels := []string{"سؤال ۱ از ۲۰", "سؤال ۲ از ۲۰", "سؤال ۳ از ۲۰"}
	for i, a := range []TwentyAnswer{AnswerYes, AnswerNo, AnswerUnknown} {
		if g.QuestionLabel() != labels[i] {
			t.Fatalf("label before q%d: got %q want %q", i+1, g.QuestionLabel(), labels[i])
		}
		if err := g.Ask("سؤال؟"); err != nil {
			t.Fatal(err)
		}
		if err := g.Respond(a); err != nil {
			t.Fatal(err)
		}
	}
	if g.Round() != 3 {
		t.Fatalf("round=%d want 3", g.Round())
	}
	if err := g.MakeGuess("فیل"); err != nil {
		t.Fatal(err)
	}
	if err := g.Ask("بعدی؟"); err == nil {
		t.Fatalf("asking after a guess should error")
	}
	if err := g.Resolve(true, ""); err != nil {
		t.Fatal(err)
	}
	if !g.Over || !g.Won {
		t.Fatalf("correct guess should end won, got %+v", g)
	}
	if !IsWin(GameTwenty, 0, g.Won) {
		t.Fatalf("correct 20q guess should be a win")
	}
}

func TestTwentyWrongGuessEndsGame(t *testing.T) {
	var g Twenty
	_ = g.Ask("زنده است؟")
	_ = g.Respond(AnswerYes)
	_ = g.MakeGuess("سگ")
	if err := g.Resolve(false, "گربه"); err != nil {
		t.Fatal(err)
	}
	if !g.Over || g.Won || g.Actual != "گربه" {
		t.Fatalf("wrong guess should end lost with actual recorded: %+v", g)
	}
	if err := g.Resolve(true, ""); err == nil {
		t.Fatalf("resolving twice should error")
	}
}

func TestTwentyCapAt20(t *testing.T) {
	var g Twenty
	for i := 0; i < TwentyMax; i++ {
		if err := g.Ask("س؟"); err != nil {
			t.Fatalf("q%d: %v", i, err)
		}
		if err := g.Respond(AnswerNo); err != nil {
			t.Fatal(err)
		}
		if i == 8 && g.QuestionLabel() != "سؤال ۱۰ از ۲۰" {
			t.Fatalf("two-digit label: %q", g.QuestionLabel())
		}
	}
	if err := g.Ask("۲۱؟"); err == nil {
		t.Fatalf("21st question should error")
	}
	// After 20 questions a guess is still allowed.
	if err := g.MakeGuess("حدس"); err != nil {
		t.Fatalf("guess after 20 questions: %v", err)
	}
}

func TestTwentyActiveRoundTrip(t *testing.T) {
	var g Twenty
	_ = g.Ask("س؟")
	_ = g.Respond(AnswerYes)
	_ = g.MakeGuess("فیل")
	_ = g.Resolve(true, "")
	a, err := g.ToActive(1700000000)
	if err != nil {
		t.Fatal(err)
	}
	if a.Score != 1 || a.Round != 1 {
		t.Fatalf("active snapshot: %+v", a)
	}
	g2, err := TwentyFromActive(a)
	if err != nil {
		t.Fatal(err)
	}
	if !g2.Won || g2.Guess != "فیل" || len(g2.Asked) != 1 {
		t.Fatalf("restored 20q mismatch: %+v", g2)
	}
}

// --- story ---

func TestStoryFlow(t *testing.T) {
	s, err := NewStory("ترسناک")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := NewStory("عاشقانه"); err == nil {
		t.Fatalf("unknown genre should error")
	}
	if _, err := s.Choose(1, 0); err == nil {
		t.Fatalf("1 choice should error (want 2–3)")
	}
	if _, err := s.Choose(4, 0); err == nil {
		t.Fatalf("4 choices should error (want 2–3)")
	}
	if _, err := s.Choose(3, 3); err == nil {
		t.Fatalf("choice index 3 of 3 should error")
	}
	for i := 0; i < 9; i++ {
		fin, err := s.Choose(2, 0)
		if err != nil {
			t.Fatal(err)
		}
		if fin {
			t.Fatalf("choice %d should not finish", i+1)
		}
	}
	fin, err := s.Choose(3, 2)
	if err != nil || !fin || !s.Over {
		t.Fatalf("10th choice should finish: fin=%v err=%v over=%v", fin, err, s.Over)
	}
	if _, err := s.Choose(2, 0); err == nil {
		t.Fatalf("choosing after the end should error")
	}
	if IsWin(GameStory, 0, true) {
		t.Fatalf("story must never be a win")
	}
}

func TestStoryEarlyEnd(t *testing.T) {
	s, _ := NewStory("طنز")
	_, _ = s.Choose(2, 1)
	s.End()
	if !s.Over || s.Round() != 1 {
		t.Fatalf("early end: %+v", s)
	}
	a, err := s.ToActive(1700000000)
	if err != nil {
		t.Fatal(err)
	}
	s2, err := StoryFromActive(a)
	if err != nil {
		t.Fatal(err)
	}
	if s2.Genre != "طنز" || s2.Choices != 1 {
		t.Fatalf("restored story mismatch: %+v", s2)
	}
}

// --- word chain ---

func TestChainNormalization(t *testing.T) {
	// Arabic Yeh/Kaf/Teh-marbuta normalise to Persian forms.
	if got := NormalizeWord("كتاب"); got != "کتاب" {
		t.Fatalf("ك→ک: %q", got)
	}
	if got := NormalizeWord("مدرسه"); got != "مدرسه" {
		t.Fatalf("ة→ه: %q", got)
	}
	if got := NormalizeWord("علي"); got != "علی" {
		t.Fatalf("ي→ی: %q", got)
	}
	if got := LastLetter("مادر"); got != "ر" {
		t.Fatalf("last letter: %q", got)
	}
	if got := FirstLetter("رود"); got != "ر" {
		t.Fatalf("first letter: %q", got)
	}
}

func TestChainLetterRule(t *testing.T) {
	var c Chain
	ok, _, over := c.Submit("مادر") // first word: no constraint
	if !ok || over {
		t.Fatalf("first word should be accepted")
	}
	ok, reason, _ := c.Submit("کتاب") // must start with ر
	if ok || reason == "" {
		t.Fatalf("wrong starting letter should be rejected with a reason")
	}
	if c.Score() != 1 || c.Round() != 1 {
		t.Fatalf("rejected word must keep the turn: score=%d", c.Score())
	}
	// Strict rune linking: مادر→رود→دریا→اسب→باغ→غذا→اردک.
	// (آسمان would NOT follow دریا: آ U+0622 ≠ ا U+0627 — the
	// source normalises only ي/ك/ة, so no آ→ا folding is done.)
	for _, w := range []string{"رود", "دریا", "اسب", "باغ", "غذا", "اردک"} {
		if ok, reason, _ := c.Submit(w); !ok {
			t.Fatalf("%q rejected: %s", w, reason)
		}
	}
	// Arabic ك in the new word still counts (ك→ک): اردک ends in ک.
	ok, _, _ = c.Submit("كتاب")
	if !ok {
		t.Fatalf("كتاب (Arabic kaf) should follow اردک")
	}
}

func TestChainTooShortAndRepeat(t *testing.T) {
	var c Chain
	if ok, reason, _ := c.Submit("ا"); ok || reason == "" {
		t.Fatalf("1-letter word should be rejected with a reason, got ok=%v reason=%q", ok, reason)
	}
	_, _, _ = c.Submit("مادر")
	_, _, _ = c.Submit("رود")
	// Repeat of مادر: fails the letter rule first (م ≠ د), so the
	// repeat check is only reachable when the letter also matches.
	if ok, _, _ := c.Submit("مادر"); ok {
		t.Fatalf("repeat must be rejected")
	}
	// Build to ببر (ends in ر); رود starts with ر and was used.
	for _, w := range []string{"دریا", "اسب", "باغ", "غذا", "اردک", "کتاب", "ببر"} {
		if ok, reason, _ := c.Submit(w); !ok {
			t.Fatalf("submit %q rejected: %s", w, reason)
		}
	}
	if ok, reason, _ := c.Submit("رود"); ok || !strings.Contains(reason, "قبلاً") {
		t.Fatalf("repeat with matching letter should be rejected as repeat, got ok=%v reason=%q", ok, reason)
	}
}

func TestChainThreeRejectsEndGame(t *testing.T) {
	var c Chain
	_, _, _ = c.Submit("مادر")
	// Three wrong-letter rejects in a row.
	for i := 0; i < 2; i++ {
		if _, _, over := c.Submit("کتاب"); over {
			t.Fatalf("reject %d should not end the game", i+1)
		}
	}
	if _, _, over := c.Submit("کتاب"); !over || !c.Over {
		t.Fatalf("3rd consecutive reject should end the game")
	}
	if _, _, over := c.Submit("رود"); !over {
		t.Fatalf("submitting after the end should report over")
	}
	if c.Score() != 1 {
		t.Fatalf("score after rejects: %d", c.Score())
	}
}

func TestChainRejectResetsOnAccept(t *testing.T) {
	var c Chain
	_, _, _ = c.Submit("مادر")
	_, _, _ = c.Submit("کتاب") // reject 1
	_, _, _ = c.Submit("کتاب") // reject 2
	if ok, _, over := c.Submit("رود"); !ok || over {
		t.Fatalf("accept after 2 rejects should work")
	}
	if c.Rejects != 0 {
		t.Fatalf("accept should reset the reject count, got %d", c.Rejects)
	}
}

func TestChainWinAtTen(t *testing.T) {
	var c Chain
	// 10-word chain with strict rune linking:
	// مادر/رود/دریا/اسب/باغ/غذا/اردک/کتاب/ببر/رنگ
	words := []string{"مادر", "رود", "دریا", "اسب", "باغ", "غذا", "اردک", "کتاب", "ببر", "رنگ"}
	for _, w := range words {
		if ok, reason, _ := c.Submit(w); !ok {
			t.Fatalf("submit %q rejected: %s", w, reason)
		}
	}
	if c.Score() != 10 || !IsWin(GameChain, c.Score(), false) {
		t.Fatalf("10-word chain should win: score=%d", c.Score())
	}
	a, err := c.ToActive(1700000000)
	if err != nil {
		t.Fatal(err)
	}
	if a.Score != 10 || a.Round != 10 {
		t.Fatalf("active snapshot: %+v", a)
	}
	c2, err := ChainFromActive(a)
	if err != nil {
		t.Fatal(err)
	}
	if len(c2.Words) != 10 || c2.Words[0] != "مادر" {
		t.Fatalf("restored chain mismatch: %+v", c2)
	}
}

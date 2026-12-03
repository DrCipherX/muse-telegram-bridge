package games

import (
	"strings"
	"testing"
)

func strptr(s string) *string { return &s }

func TestNormFaAndMask(t *testing.T) {
	if got := NormFa("كتاب"); got != "کتاب" {
		t.Errorf("NormFa(كتاب) = %q", got)
	}
	if got := NormFa("  سیب "); got != "سیب" {
		t.Errorf("NormFa trim = %q", got)
	}
	guessed := map[rune]bool{'س': true, 'ب': true}
	if got := HangmanMask("سیب", guessed); got != "س _ ب" {
		t.Errorf("mask = %q, want %q", got, "س _ ب")
	}
	if got := HangmanMask("سیب", map[rune]bool{}); got != "_ _ _" {
		t.Errorf("empty mask = %q", got)
	}
}

func TestHangmanRender(t *testing.T) {
	st := HangmanState{Word: "سیب", Guessed: []string{"س", "x"}, Wrong: []string{"x"}}
	text, kb := HangmanRender("h1", st, nil)
	if !strings.Contains(text, "<code>س _ _</code>") {
		t.Errorf("mask line missing: %q", text)
	}
	if !strings.Contains(text, "❤️ جان باقی‌مونده: <b>5</b>") {
		t.Errorf("lives line wrong: %q", text)
	}
	if !strings.Contains(text, "❌ حدس‌های اشتباه: x") {
		t.Errorf("wrong line missing: %q", text)
	}
	// 32 letters in rows of 8 -> 4 rows, plus quit row.
	if len(kb) != 5 || len(kb[0]) != 8 {
		t.Fatalf("keyboard shape: %d rows", len(kb))
	}
	// "س" is letter index 14 -> row 1, position 6.
	if kb[1][6].Text != "✅س" || kb[1][6].CallbackData != "gm:noop" {
		t.Errorf("guessed letter = %+v", kb[1][6])
	}
	if kb[0][0].Text != "ا" || kb[0][0].CallbackData != "gm:hg:h1:ا" {
		t.Errorf("unguessed letter = %+v", kb[0][0])
	}
	if kb[4][0].CallbackData != "gm:quit:h1" {
		t.Errorf("quit row = %+v", kb[4][0])
	}
	over := "🎉 <b>بردی!</b> کلمه «سیب» بود 👏"
	text, kb = HangmanRender("h1", st, strptr(over))
	if !strings.HasSuffix(text, over) {
		t.Errorf("over text wrong: %q", text)
	}
	if kb[0][0].CallbackData != "gm:hnew" {
		t.Errorf("replay row = %+v", kb[0])
	}
}

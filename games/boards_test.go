package games

import (
	"os"
	"path/filepath"
	"testing"
)

func TestBoardsRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "games.json")
	b, err := LoadBoards(path)
	if err != nil {
		t.Fatal(err)
	}
	gid := NewGID()
	if gid == "" {
		t.Fatal("empty gid")
	}
	b.Hangman[gid] = HangmanBoard{Word: "سیب", Guessed: []string{"س"}, Wrong: []string{}, ChatID: 1}
	b.HangmanActive["1"] = gid
	if err := b.Save(path); err != nil {
		t.Fatal(err)
	}
	b2, err := LoadBoards(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := b2.Hangman[gid]; got.Word != "سیب" || len(got.Guessed) != 1 {
		t.Fatalf("round trip lost board: %+v", got)
	}
	if b2.HangmanActive["1"] != gid {
		t.Fatalf("round trip lost active pointer: %+v", b2.HangmanActive)
	}
	// Stale boards of the removed games (ttt/ms/dice) are dropped
	// on load, not preserved.
	raw := `{"hangman":{},"ttt":{"x":{"board":["X","","","","","","","",""],"mid":7,"chat_id":1}},"ms":{},"dice":{"1":{"user":2,"bot":1}}}`
	if err := os.WriteFile(path, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	b3, err := LoadBoards(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(b3.Extras) != 0 {
		t.Fatalf("removed-game keys preserved in Extras: %+v", b3.Extras)
	}
	if err := b3.Save(path); err != nil {
		t.Fatal(err)
	}
	b4, _ := LoadBoards(path)
	if len(b4.Extras) != 0 {
		t.Fatalf("removed-game keys survived a save: %+v", b4.Extras)
	}
}

func TestBoardsHangmanGuess(t *testing.T) {
	path := filepath.Join(t.TempDir(), "games.json")
	b, _ := LoadBoards(path)
	gid := NewGID()
	b.Hangman[gid] = HangmanBoard{Word: "سیب", Guessed: []string{}, Wrong: []string{}, ChatID: 1}
	st, hst, _ := b.HangmanGuess(gid, 1, "س")
	if st != "ok" || len(hst.Wrong) != 0 {
		t.Fatalf("correct guess: %q %+v", st, hst)
	}
	st, hst, _ = b.HangmanGuess(gid, 1, "ز")
	if st != "ok" || len(hst.Wrong) != 1 {
		t.Fatalf("wrong guess: %q %+v", st, hst)
	}
	// Same letter twice is a no-op; wrong chat is stale.
	if st, _, _ = b.HangmanGuess(gid, 1, "ز"); st != "noop" {
		t.Fatalf("repeat guess: %q", st)
	}
	if st, _, _ = b.HangmanGuess(gid, 2, "س"); st != "stale" {
		t.Fatalf("wrong chat: %q", st)
	}
	if b.Quit(gid) != true {
		t.Fatal("Quit should report the game existed")
	}
	if b.Quit(gid) {
		t.Fatal("Quit twice should report missing")
	}
}

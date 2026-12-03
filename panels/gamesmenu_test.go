package panels

import (
	"strings"
	"testing"

	"musebridge/games"
)

func TestGamesMenuPanel(t *testing.T) {
	summary := "🏆 کوئیز 3 بازی، بهترین 8؛ بیست سؤالی 1 بازی، بهترین 0\n🎮 بازیِ در جریان: کوئیز — امتیاز 4"
	p := GamesMenuPanel(summary)
	wantText := "\u200f<b>🎮 بازی‌ها</b>\n" +
		"بازی خودکار (منطق ربات) 👇\n\n" +
		"<b>🤖 بازی با Muse</b> — اینا رو خودِ Muse نوبتی باهات بازی می‌کنه و باهاش رقابت می‌کنی 👇\n" +
		"<i>وسط بازی با Muse، نوشتن «پایان بازی» یا <code>/endgame</code> بازی رو تموم می‌کنه؛ بازی حدس کلمه هم دکمهٔ «❌ پایان بازی» داره.</i>\n\n" +
		summary
	if p.Text != wantText {
		t.Fatalf("menu text wrong:\n%q\nwant:\n%q", p.Text, wantText)
	}
	rows := p.Keyboard.InlineKeyboard
	if len(rows) != 6 {
		t.Fatalf("menu rows = %d, want 6", len(rows))
	}
	// Only hangman remains of the native games (v0.6.18 merge);
	// no دوز / بمب‌یاب / تاس buttons anywhere.
	if len(rows[0]) != 1 || rows[0][0].CallbackData != "gm:hnew" {
		t.Errorf("native row = %+v", rows[0])
	}
	for _, row := range rows {
		for _, b := range row {
			if b.CallbackData == "gm:tnew" || b.CallbackData == "gm:mnew" || b.CallbackData == "gm:dice" {
				t.Errorf("removed classic game button still present: %q", b.CallbackData)
			}
		}
	}
	if rows[4][1].CallbackData != "gm:stats" {
		t.Errorf("stats button = %+v", rows[4][1])
	}
	if len(rows[5]) != 1 || rows[5][0].CallbackData != "menu" {
		t.Errorf("footer row = %+v", rows[5])
	}
	// The never-played summary is embedded verbatim.
	p2 := GamesMenuPanel("🏆 هنوز با Muse بازی نکردی — اولین بازی رو شروع کن!")
	if !strings.Contains(p2.Text, "هنوز با Muse بازی نکردی") {
		t.Errorf("never-played summary missing: %q", p2.Text)
	}
}

func TestCGamesStatsPanel(t *testing.T) {
	gs := &games.Store{
		Stats: map[string]games.Stats{
			"quiz": {Played: 3, Wins: 2, Best: 8, Total: 21},
			"20q":  {Played: 1, Wins: 1, Best: 0, Total: 0},
		},
		Active: &games.Active{Game: "quiz", Started: 1796113200, Score: 4, Round: 5},
	}
	p := CGamesStatsPanel(gs)
	wantText := "\u200f<b>📊 آمار بازی‌های با Muse</b>\n\n" +
		"• <b>کوئیز</b>: 3 بازی، 2 برد، بهترین 8، مجموع 21\n" +
		"• <b>بیست سؤالی</b>: 1 بازی، 1 برد، بهترین 0، مجموع 0\n\n" +
		"🎮 در جریان: کوئیز — دور 5، امتیاز 4"
	if p.Text != wantText {
		t.Fatalf("stats text wrong:\n%q\nwant:\n%q", p.Text, wantText)
	}
	rows := p.Keyboard.InlineKeyboard
	if len(rows) != 2 || len(rows[0]) != 1 || rows[0][0].CallbackData != "gm:menu" {
		t.Fatalf("stats keyboard = %+v", rows)
	}
	if len(rows[1]) != 1 || rows[1][0].CallbackData != "menu" {
		t.Fatalf("stats footer = %+v", rows[1])
	}
	// Empty store: the never-played line.
	empty := CGamesStatsPanel(&games.Store{Stats: map[string]games.Stats{}})
	if !strings.Contains(empty.Text, "هنوز بازی‌ای ثبت نشده") {
		t.Errorf("empty stats text = %q", empty.Text)
	}
}

// Native bot game: حدس کلمه (hangman), the one game whose
// logic lives in the bot itself (the "بازی خودکار" half of the
// /games menu). Unlike the "بازی با Muse" games in games.go,
// where Muse is the game master, here the bot is the opponent
// and every rule is local.
//
// The classic games (دوز، بمب‌یاب، نبرد تاس) were removed in
// v0.6.18 (menu merge); only hangman remains.
//
// Clean Go design, not a port: the same board, rules, texts and
// callback_data the user sees today. Nothing here touches
// Telegram or the live bridge files.
package games

import (
	"fmt"
	"strings"
)

// RLM is the right-to-left mark that keeps Persian lines anchored.
const rlmNative = "\u200f"

// InlineButton is one button of a bot-game keyboard, addressed by
// its Telegram callback_data (gm:hg:...).
type InlineButton struct {
	Text         string `json:"text"`
	CallbackData string `json:"callback_data"`
}

func escNative(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch r {
		case '&':
			b.WriteString("&amp;")
		case '<':
			b.WriteString("&lt;")
		case '>':
			b.WriteString("&gt;")
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// ---------------------------------------------------------------- حدس کلمه

// HangmanWords is the word list for حدس کلمه.
var HangmanWords = []string{"سیب", "کتاب", "مدرسه", "خورشید", "ستاره", "باران",
	"دریا", "جنگل", "پرنده", "ماهی", "قهوه", "موبایل",
	"دوچرخه", "هواپیما", "قطار", "گل", "برف", "ابر",
	"ماه", "زمین", "آسمان", "دوست", "خانواده", "بازار",
	"نان", "شیرینی", "موسیقی", "فوتبال", "کامپیوتر", "باغ"}

// FaLetters is the Persian letter keyboard, in order.
const FaLetters = "ابپتثجچحخدذرزژسشصضطظعغفقکگلمنهوی"

// HangmanLives is the number of wrong guesses allowed.
const HangmanLives = 6

// NormFa unifies Arabic ي/ك to Persian ی/ک and trims spaces.
func NormFa(s string) string {
	r := strings.NewReplacer("ي", "ی", "ك", "ک")
	return strings.TrimSpace(r.Replace(s))
}

// HangmanMask renders the word with unguessed letters as "_"
// (joined with spaces); ZWNJ inside a word is always shown.
func HangmanMask(word string, guessed map[rune]bool) string {
	parts := []string{}
	for _, ch := range word {
		if guessed[ch] || ch == '‌' {
			parts = append(parts, string(ch))
		} else {
			parts = append(parts, "_")
		}
	}
	return strings.Join(parts, " ")
}

// HangmanState is a live hangman game.
type HangmanState struct {
	Word    string
	Guessed []string // letters tried, in order
	Wrong   []string // wrong letters, in order
}

// HangmanRender renders the game. overText == nil means live play.
func HangmanRender(gid string, st HangmanState, overText *string) (string, [][]InlineButton) {
	guessed := map[rune]bool{}
	for _, g := range st.Guessed {
		for _, r := range g {
			guessed[r] = true
		}
	}
	lives := HangmanLives - len(st.Wrong)
	lines := []string{
		rlmNative + "<b>🔤 حدس کلمه</b>",
		"<code>" + escNative(HangmanMask(st.Word, guessed)) + "</code>",
		fmt.Sprintf("❤️ جان باقی‌مونده: <b>%d</b>", lives),
	}
	if len(st.Wrong) > 0 {
		wrong := make([]string, len(st.Wrong))
		for i, w := range st.Wrong {
			wrong[i] = escNative(w)
		}
		lines = append(lines, "❌ حدس‌های اشتباه: "+strings.Join(wrong, "، "))
	}
	kb := [][]InlineButton{}
	if overText == nil {
		letters := []rune(FaLetters)
		for r := 0; r < len(letters); r += 8 {
			row := []InlineButton{}
			for _, ch := range letters[r:minNative(r+8, len(letters))] {
				if guessed[ch] {
					label := "❌"
					if strings.ContainsRune(st.Word, ch) {
						label = "✅"
					}
					row = append(row, InlineButton{Text: label + string(ch), CallbackData: "gm:noop"})
				} else {
					row = append(row, InlineButton{Text: string(ch), CallbackData: fmt.Sprintf("gm:hg:%s:%c", gid, ch)})
				}
			}
			kb = append(kb, row)
		}
		kb = append(kb, []InlineButton{
			{Text: "❌ پایان بازی", CallbackData: fmt.Sprintf("gm:quit:%s", gid)},
		})
		lines = append(lines, "یه حرف انتخاب کن، یا خودت یه حرف بفرست 👇")
	} else {
		lines = append(lines, *overText)
		kb = append(kb, []InlineButton{
			{Text: "🔄 بازی دوباره", CallbackData: "gm:hnew"},
			{Text: "🎮 منوی بازی‌ها", CallbackData: "gm:menu"},
		})
	}
	return strings.Join(lines, "\n"), kb
}

func minNative(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// Games menu panel: the 🎮 بازی‌ها menu and the 📊 آمار بازی‌ها
// panel. The menu text embeds the one-line stats summary
// (games.Store.Summary); the stats panel is games.Store.Panel with
// its keyboard ([🎮 منوی بازی‌ها] + home). Pure functions of their
// inputs, like the other builders in this package.
package panels

import (
	"strings"

	"musebridge/games"
	"musebridge/lang"
)

// GamesMenuPanel renders the 🎮 بازی‌ها menu. statsSummary is the
// one-line summary (games.Store.Summary), e.g. the never-played
// line or "🏆 کوئیز 3 بازی، بهترین 8؛ ...". The classic bot
// games (دوز، بمب‌یاب، تاس) are gone (v0.6.18 merge): only
// 🔤 حدس کلمه remains next to the "بازی با Muse" games.
// GamesMenuPanelFor renders the 🎮 بازی‌ها menu in language l.
// statsSummary itself (games.Store.Summary) is still Persian
// until the games package is migrated — see docs/I18N-COVERAGE.md.
func GamesMenuPanelFor(statsSummary string, l lang.Lang) Panel {
	lines := []string{
		RLM + "<b>" + lang.T(l, "games.title") + "</b>",
		lang.T(l, "games.auto"),
		"",
		"<b>🤖 " + lang.T(l, "games.muse_games") + "</b> — " + lang.T(l, "games.with_muse"),
		"<i>" + lang.T(l, "games.mid_note") + "</i>",
		"",
		statsSummary,
	}
	kb := Keyboard{InlineKeyboard: [][]Button{
		{{Text: lang.T(l, "games.word_guess"), CallbackData: "gm:hnew"}},
		{{Text: lang.T(l, "games.quiz_muse"), CallbackData: "gm:claude:quiz"},
			{Text: lang.T(l, "games.twenty"), CallbackData: "gm:claude:20q"}},
		{{Text: lang.T(l, "games.story"), CallbackData: "gm:claude:story"},
			{Text: lang.T(l, "games.chain"), CallbackData: "gm:claude:chain"}},
		{{Text: lang.T(l, "games.number"), CallbackData: "gm:claude:number"},
			{Text: lang.T(l, "games.riddle"), CallbackData: "gm:claude:riddle"}},
		{{Text: lang.T(l, "games.math"), CallbackData: "gm:claude:math"},
			{Text: lang.T(l, "games.stats"), CallbackData: "gm:stats"}},
		{{Text: lang.T(l, "common.home"), CallbackData: "menu"}},
	}}
	return Panel{Text: strings.Join(lines, "\n"), Keyboard: Foot(kb, "")}
}

// GamesMenuPanel renders the menu in Persian (pre-i18n).
func GamesMenuPanel(statsSummary string) Panel {
	return GamesMenuPanelFor(statsSummary, lang.FA)
}

// CGamesStatsPanel renders the full 📊 آمار بازی‌های با Muse panel
// for /gamestats and the gm:stats button.
func CGamesStatsPanel(store *games.Store) Panel {
	return CGamesStatsPanelFor(store, lang.FA)
}

// CGamesStatsPanelFor renders the stats panel in language l
// (the stats body itself is still Persian; see I18N-COVERAGE.md).
func CGamesStatsPanelFor(store *games.Store, l lang.Lang) Panel {
	kb := Keyboard{InlineKeyboard: [][]Button{
		{{Text: lang.T(l, "games.menu_games"), CallbackData: "gm:menu"}},
	}}
	return Panel{Text: store.Panel(), Keyboard: Foot(kb, "")}
}

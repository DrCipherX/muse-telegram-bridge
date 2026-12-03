package bot

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"musebridge/lang"
	"musebridge/panels"
)

// TestLangDefaultIsPersian (v0.6.39): an install with no "lang"
// field in state.json keeps Persian — the current owner's
// install must not flip language on upgrade.
func TestLangDefaultIsPersian(t *testing.T) {
	b := openTestBot(t)
	if b.Lang() != lang.FA {
		t.Fatalf("default lang = %q, want fa", b.Lang())
	}
}

// TestLangCommandSwitch (v0.6.39): /lang en switches the reply
// language at once and persists it in state.json; /lang fa
// switches back. The picker opens on a bare /lang.
func TestLangCommandSwitch(t *testing.T) {
	b := openTestBot(t)
	plain := func(text string) Reply {
		return b.Dispatch(InboxRecord{UpdateID: 1, ChatID: 1, Text: text})
	}
	if r := plain("/lang"); r.Deferred || !hasButton(r.Inline, "lang:en") || !hasButton(r.Inline, "lang:fa") {
		t.Fatalf("bare /lang: no picker buttons in %v (deferred=%v)", r.Inline, r.Deferred)
	}
	if r := plain("/lang en"); r.Deferred || !strings.Contains(r.Text, "English") {
		t.Fatalf("/lang en: deferred=%v text=%q", r.Deferred, r.Text)
	}
	if b.Lang() != lang.EN {
		t.Fatalf("after /lang en, Lang() = %q", b.Lang())
	}
	// Persisted: a fresh Open of the same dir reads "en".
	b2, err := Open(b.Dir, b.Now)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	if b2.Lang() != lang.EN {
		t.Fatalf("reopened bot lang = %q, want en", b2.Lang())
	}
	// The menu and the unknown-command reply follow the switch.
	if r := plain("/menu"); !strings.Contains(r.Text, "Muse control menu") {
		t.Fatalf("/menu in en: %q", r.Text)
	}
	if r := plain("/nope"); !strings.Contains(r.Text, "don't know that command") {
		t.Fatalf("unknown command in en: %q", r.Text)
	}
	if r := plain("/lang fa"); r.Deferred || !strings.Contains(r.Text, "فارسی") {
		t.Fatalf("/lang fa: deferred=%v text=%q", r.Deferred, r.Text)
	}
	if b.Lang() != lang.FA {
		t.Fatalf("after /lang fa, Lang() = %q", b.Lang())
	}
}

// TestLangButtonSwitch (v0.6.39): tapping lang:en / lang:fa
// switches, and the state.json "lang" key survives a reload.
func TestLangButtonSwitch(t *testing.T) {
	b := openTestBot(t)
	r := b.Dispatch(InboxRecord{UpdateID: 1, ChatID: 1, Text: "[دکمه] lang:en"})
	if r.Deferred || !strings.Contains(r.Text, "English") {
		t.Fatalf("lang:en tap: deferred=%v text=%q", r.Deferred, r.Text)
	}
	raw, err := os.ReadFile(filepath.Join(b.Dir, "state.json"))
	if err != nil || !strings.Contains(string(raw), `"lang":"en"`) {
		t.Fatalf("state.json after lang:en: %q (err=%v)", raw, err)
	}
}

// TestHelpPagesBilingual (v0.6.39): /help renders in the stored
// language, paginated the same way in both.
func TestHelpPagesBilingual(t *testing.T) {
	b := openTestBot(t)
	fa := HelpPagesFor(lang.FA)
	en := HelpPagesFor(lang.EN)
	if len(fa) == 0 || len(en) == 0 {
		t.Fatal("empty help pages")
	}
	if !strings.Contains(fa[0], "راهنمای Muse") {
		t.Fatalf("FA help page 0: %.120q", fa[0])
	}
	if !strings.Contains(en[0], "Muse on Telegram") {
		t.Fatalf("EN help page 0: %.120q", en[0])
	}
	// Joining the pages reproduces the full text exactly.
	if got := strings.Join(fa, "\n\n"); got != HelpText {
		t.Fatal("FA help pages do not rejoin to HelpText")
	}
	if got := strings.Join(en, "\n\n"); got != HelpTextEN {
		t.Fatal("EN help pages do not rejoin to HelpTextEN")
	}
	// The engine serves the stored language.
	_ = b.SetLang(lang.EN)
	p := b.helpPage(0)
	if !strings.Contains(p.Text, "Muse on Telegram") {
		t.Fatalf("helpPage in en: %.120q", p.Text)
	}
}

// TestDashboardBilingual (v0.6.39): /status labels follow the
// stored language; Persian stays the default rendering.
func TestDashboardBilingual(t *testing.T) {
	b := openTestBot(t)
	fa := panels.DashboardText(b.dashboardInput())
	if !strings.Contains(fa, "پل تلگرام") {
		t.Fatalf("FA dashboard: %.200q", fa)
	}
	_ = b.SetLang(lang.EN)
	en := panels.DashboardText(b.dashboardInput())
	if !strings.Contains(en, "Telegram bridge") || strings.Contains(en, "پل تلگرام") {
		t.Fatalf("EN dashboard: %.200q", en)
	}
}

// TestMenuKeyboardsBilingual (v0.6.39): the main menu buttons
// are translated; callback_data strings never change.
func TestMenuKeyboardsBilingual(t *testing.T) {
	fa := menuKeyboardFor(lang.FA)
	en := menuKeyboardFor(lang.EN)
	if len(fa) != len(en) {
		t.Fatalf("menu rows fa=%d en=%d", len(fa), len(en))
	}
	for i := range fa {
		if len(fa[i]) != len(en[i]) {
			t.Fatalf("menu row %d: fa=%d buttons, en=%d", i, len(fa[i]), len(en[i]))
		}
		for j := range fa[i] {
			if fa[i][j].CallbackData != en[i][j].CallbackData {
				t.Fatalf("menu button %d,%d: callback changed %q -> %q", i, j, fa[i][j].CallbackData, en[i][j].CallbackData)
			}
		}
	}
	if fa[0][0].Text == en[0][0].Text {
		t.Fatal("menu work button untranslated")
	}
}

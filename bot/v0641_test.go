// v0.6.41 tests (msg 570038980): author contact in /help.
// The owner asked for his contact inside the bridge itself so
// users can report bugs and suggest improvements: the support
// group link + a direct-message link (tg://user?id=<owner id>)
// at the end of the guide, in both languages. The numeric id
// is intentionally public here — it is the author's published
// contact, not a secret (cf. the sanitisation rule for the
// public repo: only the token/pairing code stay secret).
package bot

import (
	"strings"
	"testing"

	"musebridge/lang"
)

// TestHelpHasAuthorContact (v0.6.41): both language versions of
// /help carry the author's contact — support group + DM link.
func TestHelpHasAuthorContact(t *testing.T) {
	for _, l := range []lang.Lang{lang.FA, lang.EN} {
		text := HelpTextFor(l)
		if !strings.Contains(text, "https://t.me/group_cipher") {
			t.Errorf("HelpTextFor(%v) lacks the support-group link", l)
		}
		if !strings.Contains(text, "tg://user?id=5508154883") {
			t.Errorf("HelpTextFor(%v) lacks the author DM link", l)
		}
	}
	// The contact section must not break pagination: pages still
	// rejoin to the full texts and stay within the rune limit.
	for _, l := range []lang.Lang{lang.FA, lang.EN} {
		pages := HelpPagesFor(l)
		if got := strings.Join(pages, "\n\n"); got != HelpTextFor(l) {
			t.Errorf("HelpPagesFor(%v) does not rejoin to HelpTextFor", l)
		}
		for i, p := range pages {
			if n := len([]rune(p)); n > helpPageMaxRunes {
				t.Errorf("HelpPagesFor(%v)[%d] = %d runes, want <= %d", l, i, n, helpPageMaxRunes)
			}
		}
	}
}

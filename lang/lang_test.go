package lang

import (
	"strings"
	"testing"
)

func TestNormalize(t *testing.T) {
	if Normalize("en") != EN || Normalize("English") != EN {
		t.Fatal("en not normalised")
	}
	for _, s := range []string{"fa", "", "xx", "فارسی"} {
		if Normalize(s) != FA {
			t.Fatalf("%q should normalise to fa", s)
		}
	}
}

// identicalOK are keys whose two sides are intentionally the
// same text (emoji + number only — no words in either language).
var identicalOK = map[string]bool{
	"tasks.del_btn":      true,
	"tasks.settings_btn": true,
}

func TestTFallback(t *testing.T) {
	// Unknown key: the key itself, never empty.
	if got := T(EN, "no.such.key"); got != "no.such.key" {
		t.Fatalf("unknown key: %q", got)
	}
	// Every migrated key has a non-empty Persian text and a
	// non-empty English text, and the two differ (a copy-paste
	// English entry identical to Persian is a missing
	// translation, not a translation).
	for _, k := range Keys() {
		fa, en := T(FA, k), T(EN, k)
		if fa == "" || en == "" {
			t.Fatalf("key %s has an empty side", k)
		}
		if fa == en && !strings.HasSuffix(k, ".spaces") && k != "lang.en" && !identicalOK[k] {
			t.Fatalf("key %s: EN identical to FA (untranslated)", k)
		}
	}
}

func TestLangSwitchRoundtrip(t *testing.T) {
	// Switching language changes the reply for a migrated key.
	if T(FA, "menu.work") == T(EN, "menu.work") {
		t.Fatal("menu.work must differ between fa and en")
	}
	if !strings.Contains(T(EN, "common.unknown_command"), "/help") {
		t.Fatal("EN unknown-command reply lost the /help pointer")
	}
}

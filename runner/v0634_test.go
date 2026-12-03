// v0.6.34 coordination tests (msg 570038904): the help text
// must document every live BotFather command and none of the
// removed ones, and the runner version must match the release.
package runner

import (
	"strings"
	"testing"

	"musebridge/bot"
)

func TestV0634HelpCoversAllBotCommands(t *testing.T) {
	for _, c := range botCommands {
		if !strings.Contains(bot.HelpText, "/"+c.Command) {
			t.Errorf("HelpText lacks /%s", c.Command)
		}
	}
	for _, dead := range []string{"/pbudget", "/pexpense", "/pdeadline", "/openbot", "/agents"} {
		if strings.Contains(bot.HelpText, dead) {
			t.Errorf("HelpText still mentions removed %s", dead)
		}
	}
}

func TestV0634Version(t *testing.T) {
	if Version != "0.6.41-runner" {
		t.Errorf("Version = %q, want 0.6.41-runner", Version)
	}
}

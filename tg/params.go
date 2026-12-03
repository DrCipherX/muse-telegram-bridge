package tg

import "time"

// Poll parameters for getUpdates, as used by the bridge's
// long-poll loop.
const (
	PollTimeoutSecs = 25 // getUpdates timeout param
	PollLimit       = 50
	PollHTTPTimeout = 40 * time.Second
)

// AllowedUpdates is the exact allowed_updates list the bridge
// subscribes to.
var AllowedUpdates = []string{
	"message", "edited_message", "callback_query", "poll_answer",
	"my_chat_member", "inline_query", "chosen_inline_result",
}

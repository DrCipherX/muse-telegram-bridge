package outbox

import (
	"crypto/sha1"
	"strconv"
	"strings"
)

// Constants mirrored from the Python bridge's flush_outbox.
const (
	DedupeWindow     = 600 // seconds: identical text to the same chat is sent once
	MaxAttempts      = 6   // generic failures before a file is parked in failed/
	MaxParseAttempts = 30  // ~60s at the 2s retry cadence
)

// ReplyUID returns the update_id of an outbox reply-<id>.json
// file. Strict by design: the name must end in ".json" and the
// id must be all digits; leading zeros are dropped (Python's
// str(int(...))). Anything else is not a reply file.
//
// This deliberately drops the step-1 port's reproduction of the
// Python slicing quirk (name[6:-5] turned "reply-12.txt" into
// "1"): Process only ever sees ".json" files, so the quirk was
// unreachable, and a parser that accepts ".txt" names would be a
// bug waiting for a caller.
func ReplyUID(name string) (string, bool) {
	if !strings.HasPrefix(name, "reply-") || !strings.HasSuffix(name, ".json") {
		return "", false
	}
	num := name[len("reply-") : len(name)-len(".json")]
	if num == "" {
		return "", false
	}
	for i := 0; i < len(num); i++ {
		if num[i] < '0' || num[i] > '9' {
			return "", false
		}
	}
	n, err := strconv.Atoi(num)
	if err != nil {
		return "", false
	}
	return strconv.Itoa(n), true
}

// DedupeKey is sha1("chat_id\ntext"), byte-identical to the
// Python bridge's _dedupe_key. Written without fmt.Sprintf: the
// hash is fed directly, so no intermediate string is allocated.
// (chat_id is hashed as its decimal text, exactly as Python's
// f"{chat_id}\n{text}" does.)
func DedupeKey(chatID int64, text string) string {
	h := sha1.New()
	var buf []byte
	buf = strconv.AppendInt(buf, chatID, 10)
	h.Write(buf)
	h.Write([]byte("\n"))
	h.Write([]byte(text))
	sum := h.Sum(nil)
	const hexdigits = "0123456789abcdef"
	out := make([]byte, 0, 40)
	for _, b := range sum {
		out = append(out, hexdigits[b>>4], hexdigits[b&0xf])
	}
	return string(out)
}

// RetryDelay is the generic-failure backoff:
// min(300, 3 * 2^(attempts-1)) seconds.
func RetryDelay(attempts int) int {
	if attempts < 1 {
		attempts = 1
	}
	d := 3 * (1 << (attempts - 1))
	if d > 300 {
		return 300
	}
	return d
}

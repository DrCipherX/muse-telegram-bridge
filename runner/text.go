package runner

import (
	"strings"
)

// chunkText splits text into ≤limit-char chunks on line boundaries
// (a single over-long line is hard-split), tracking <pre> blocks so
// a split never leaves a chunk with an unclosed tag — the same
// contract as the Python bridge's _chunk_html, minus its entity
// table (Go splits on rune boundaries, never inside a UTF-8 char).
func chunkText(text string, limit int) []string {
	if len([]rune(text)) <= limit {
		return []string{text}
	}
	lines := strings.SplitAfter(text, "\n")
	var chunks []string
	var cur strings.Builder
	curLen := 0
	inPre := false
	flush := func() {
		if curLen == 0 {
			return
		}
		s := cur.String()
		if inPre {
			s += "</pre>"
		}
		chunks = append(chunks, s)
		cur.Reset()
		curLen = 0
	}
	for _, ln := range lines {
		lnRunes := []rune(ln)
		// Count <pre> opens/closes in this line to keep the
		// state for the next chunk.
		opens := strings.Count(ln, "<pre>")
		closes := strings.Count(ln, "</pre>")
		if len(lnRunes) > limit {
			// Hard-split the over-long line itself.
			for len(lnRunes) > 0 {
				room := limit - curLen
				if room <= 0 {
					flush()
					room = limit
					if inPre {
						cur.WriteString("<pre>")
						curLen += 5
						room -= 5
					}
				}
				take := room
				if take > len(lnRunes) {
					take = len(lnRunes)
				}
				cur.WriteString(string(lnRunes[:take]))
				curLen += take
				lnRunes = lnRunes[take:]
			}
			if opens > closes {
				inPre = true
			} else if closes > opens {
				inPre = false
			}
			continue
		}
		if curLen+len(lnRunes) > limit {
			flush()
			if inPre {
				cur.WriteString("<pre>")
				curLen += 5
			}
		}
		cur.WriteString(ln)
		curLen += len(lnRunes)
		if opens > closes {
			inPre = true
		} else if closes > opens {
			inPre = false
		}
	}
	flush()
	if len(chunks) == 0 {
		return []string{text}
	}
	return chunks
}

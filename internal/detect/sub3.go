package detect

import (
	_ "embed"
	"strings"
	"sync"
)

//go:embed signature_sub3_default.dat
var sub3Embed string

var (
	sub3Once     sync.Once
	sub3Embedded []string
)

// DefaultSub3 returns the built-in sub_id_3 moderator signatures.
// Each non-blank line of the embedded list is one signature, in file order,
// with its case and symbols kept. The slice is computed once and must not be
// mutated. It does not report an error.
func DefaultSub3() []string {
	sub3Once.Do(func() {
		for _, line := range strings.Split(sub3Embed, "\n") {
			line = strings.TrimSpace(line)
			if line == "" {
				continue
			}
			sub3Embedded = append(sub3Embedded, line)
		}
	})
	return sub3Embedded
}

// BotBySub3 reports whether sub3 equals one moderator signature.
//
// sub3 is the click's sub_id_3, the same string the engine stored. sigs is the
// list in effect: the user's signature_sub3.dat when that file has lines,
// otherwise DefaultSub3. A match is exact equality of the whole value with one
// line, including case and symbols. It returns BotSignUA on a match and
// BotNone when sub3 is empty or not in the list. It does not allocate and
// does not report an error.
func BotBySub3(sub3 string, sigs []string) string {
	if sub3 == "" {
		return BotNone
	}
	for _, s := range sigs {
		if sub3 == s {
			return BotSignUA
		}
	}
	return BotNone
}

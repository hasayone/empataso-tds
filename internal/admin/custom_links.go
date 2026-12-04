package admin

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/hasayone/empataso-tds/internal/config"
)

const (
	// maxCustomLinkName is the longest label of one campaign link, in runes.
	maxCustomLinkName = 80
	// maxCustomLinkURL is the longest address of one campaign link, in bytes.
	maxCustomLinkURL = 2048
)

// readLimitedBody reads the request body up to limit bytes.
// w receives the error answer when the read fails: 413 when the body is over limit,
// 400 for any other read error. It returns the bytes and true, or nil and false
// after that answer is written.
func readLimitedBody(w http.ResponseWriter, r *http.Request, limit int64) ([]byte, bool) {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	if err != nil {
		writeBodyErr(w, err)
		return nil, false
	}
	return raw, true
}

// rejectedCustomLinkKey returns a top-level key shaped like custom_url that is not one of
// the ten slots. raw is one campaign object or an array of them. An empty string means every
// such key is custom_url or custom_url_2 … custom_url_10, or raw is not a JSON object or array.
// A body that is not JSON is left to the decoder; this function does not fail.
func rejectedCustomLinkKey(raw []byte) string {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return ""
	}
	switch t := v.(type) {
	case map[string]any:
		return badCustomLinkKey(t)
	case []any:
		for _, item := range t {
			obj, _ := item.(map[string]any)
			if key := badCustomLinkKey(obj); key != "" {
				return key
			}
		}
	}
	return ""
}

// badCustomLinkKey returns one rejected custom-link key of a campaign object.
// m is the decoded object. An empty string means none of its keys is a rejected slot.
func badCustomLinkKey(m map[string]any) string {
	if m == nil {
		return ""
	}
	for key := range m {
		slot, custom := customLinkSlot(key)
		if custom && slot == 0 {
			return key
		}
	}
	return ""
}

// customLinkSlot reports which labeled-link slot key names.
// slot is 1 for custom_url and 2…10 for custom_url_2…custom_url_10.
// custom is true when key is custom_url followed by digits, with or without an underscore.
// slot 0 with custom true means the key is not one of the ten slots and must be rejected,
// so custom_url2 and custom_url_11 are refused. A key that is not a custom-link key returns 0, false.
func customLinkSlot(key string) (slot int, custom bool) {
	if key == "custom_url" {
		return 1, true
	}
	rest, ok := strings.CutPrefix(key, "custom_url")
	if !ok {
		return 0, false
	}
	digits, underscored := strings.CutPrefix(rest, "_")
	if digits == "" {
		return 0, false
	}
	for _, r := range digits {
		if r < '0' || r > '9' {
			return 0, false
		}
	}
	if !underscored {
		return 0, true
	}
	n, err := strconv.Atoi(digits)
	if err != nil || n < 2 || n > 10 || strconv.Itoa(n) != digits {
		return 0, true
	}
	return n, true
}

// prepareCustomLinks trims the ten labeled links and the three reserved links of g and drops a
// pair with no address.
// g is updated in place. It returns "custom link <key> needs a name" when an address has
// no name, "custom link <key> name is too long" or "custom link <key> url is invalid"
// for a bad value, and "" when every slot is empty or a named http(s) address.
func prepareCustomLinks(g *config.Group) string {
	if msg := prepareLinkSlots(g.CustomLinkSlots(), config.CustomLinkKey); msg != "" {
		return msg
	}
	return prepareLinkSlots(g.ReservedLinkSlots(), config.ReservedLinkKey)
}

// prepareLinkSlots trims the labeled links of one slot group and drops a pair with no address.
// slots are the pointers into the campaign and keyOf names slot i (zero-based) in a message.
// It returns the client message of the first bad slot, or "" when every slot is empty or a
// named http(s) address.
func prepareLinkSlots(slots []*config.NamedURL, keyOf func(int) string) string {
	for i, slot := range slots {
		name := strings.TrimSpace(slot.Name)
		rawURL := strings.TrimSpace(slot.URL)
		if rawURL == "" {
			*slot = config.NamedURL{}
			continue
		}
		key := keyOf(i)
		if name == "" {
			return "custom link " + key + " needs a name"
		}
		if utf8.RuneCountInString(name) > maxCustomLinkName {
			return "custom link " + key + " name is too long"
		}
		if len(rawURL) > maxCustomLinkURL || !customLinkURL(rawURL) {
			return "custom link " + key + " url is invalid"
		}
		slot.Name, slot.URL = name, rawURL
	}
	return ""
}

// customLinkURL reports whether raw is an http or https address with a host and no spaces.
// raw is the trimmed address. It returns false for any other scheme, a missing host or a parse error.
func customLinkURL(raw string) bool {
	if strings.ContainsAny(raw, " \t\r\n") {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u == nil {
		return false
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return false
	}
	return u.Host != ""
}

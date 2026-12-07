package config

import (
	"errors"
	"math"
	"math/big"
	"strconv"
	"strings"
	"time"
)

// maxSpendCents is one billion currency units. Larger amounts are rejected
// so the split across clicks cannot overflow.
const maxSpendCents int64 = 100_000_000_000

// Spend currencies the admin accepts. There is no exchange rate.
var SpendCurrencies = []string{"USD", "EUR", "GBP", "RUB", "UAH"}

// SpendBucket is one stream and offer share of a saved cost.
// Cents is an integer so the parts add up to the entry.
// Unallocated is the whole amount when the interval had no clicks.
type SpendBucket struct {
	Stream      string `json:"stream"`
	OfferID     string `json:"offer_id"`
	NetworkID   string `json:"network_id"`
	Cents       int64  `json:"cents"`
	Unallocated bool   `json:"unallocated,omitempty"`
}

// Spend targets. Empty and "campaign" sit on the whole campaign.
// "stream" sits on one stream of that campaign. "source" sits on its traffic source.
// There is no other level.
const (
	SpendOnCampaign = "campaign"
	SpendOnStream   = "stream"
	SpendOnSource   = "source"
)

// maxSpendTags is how many labels one older cost may carry.
const maxSpendTags = 12

// maxSpendTagRunes is the longest older label, in runes.
const maxSpendTagRunes = 32

// maxSpendNoteRunes is the longest note, in runes.
const maxSpendNoteRunes = 500

// SpendEntry is a cost saved for one campaign interval.
// From and To are a half-open UTC window. The snapshot is not recomputed later.
// Target is empty for the whole campaign, including a record saved before targets existed.
// TargetID is the stream name or the traffic source id.
// Note is the operator's text. Tags are labels stored when the form was a chip list.
// An empty note is omitted. A new save writes note and does not write tags.
// A record that only has tags is still read: the screen joins those labels into the note and does not rewrite the file.
type SpendEntry struct {
	ID       string        `json:"id"`
	GroupID  string        `json:"group_id"`
	Zone     string        `json:"zone"`
	From     time.Time     `json:"from"`
	To       time.Time     `json:"to"`
	Cents    int64         `json:"cents"`
	Currency string        `json:"currency"`
	Unique   bool          `json:"unique"`
	Buckets  []SpendBucket `json:"buckets"`
	Target   string        `json:"target,omitempty"`
	TargetID string        `json:"target_id,omitempty"`
	Note     string        `json:"note,omitempty"`
	Tags     []string      `json:"tags,omitempty"`
}

// SpendWeight is one click bucket counted at save time.
type SpendWeight struct {
	Stream    string
	OfferID   string
	NetworkID string
	Hits      int64
	Uniq      int64
}

// ParseCents reads a positive amount with at most two decimal places.
// It returns cents. An empty string, a sign, or more than two decimals is an error.
func ParseCents(raw string) (int64, error) {
	s := strings.TrimSpace(raw)
	if s == "" || strings.HasPrefix(s, "-") || strings.HasPrefix(s, "+") {
		return 0, errors.New("amount must be positive")
	}
	if strings.Contains(s, ",") && strings.Contains(s, ".") {
		return 0, errors.New("amount must be positive")
	}
	s = strings.ReplaceAll(s, ",", ".")
	whole, frac, ok := strings.Cut(s, ".")
	if !ok {
		whole = s
		frac = ""
	} else if strings.Contains(frac, ".") || len(frac) > 2 {
		return 0, errors.New("amount must have at most two decimals")
	}
	if whole == "" {
		whole = "0"
	}
	w, err := strconv.ParseInt(whole, 10, 64)
	if err != nil || w > (math.MaxInt64-99)/100 {
		return 0, errors.New("amount must be positive")
	}
	for len(frac) < 2 {
		frac += "0"
	}
	f, err := strconv.ParseInt(frac, 10, 64)
	if err != nil {
		return 0, errors.New("amount must be positive")
	}
	cents := w*100 + f
	if cents <= 0 || cents > maxSpendCents {
		return 0, errors.New("amount must be positive")
	}
	return cents, nil
}

// mulDiv returns a*b/d. b is not larger than d for a spend split, so the
// result is at most a.
func mulDiv(a, b, d int64) int64 {
	if a <= 0 || b <= 0 || d <= 0 {
		return 0
	}
	var n, m big.Int
	n.SetInt64(a)
	m.SetInt64(b)
	n.Mul(&n, &m)
	m.SetInt64(d)
	n.Quo(&n, &m)
	if !n.IsInt64() {
		return a
	}
	return n.Int64()
}

// AllowedCurrency reports whether code is one of the spend currencies.
func AllowedCurrency(code string) bool {
	code = strings.ToUpper(strings.TrimSpace(code))
	for _, c := range SpendCurrencies {
		if c == code {
			return true
		}
	}
	return false
}

// Allocate splits cents across rows by hits or by unique clicks.
// The remainder goes to the heaviest row so the parts equal cents.
// No weight at all returns one unallocated bucket with the full amount.
func Allocate(cents int64, rows []SpendWeight, unique bool) []SpendBucket {
	if cents <= 0 {
		return nil
	}
	type w struct {
		row    SpendWeight
		weight int64
	}
	var use []w
	var sum int64
	for _, row := range rows {
		n := row.Hits
		if unique {
			n = row.Uniq
		}
		if n <= 0 {
			continue
		}
		use = append(use, w{row: row, weight: n})
		sum += n
	}
	if sum == 0 {
		return []SpendBucket{{Cents: cents, Unallocated: true}}
	}
	out := make([]SpendBucket, len(use))
	var used int64
	heavy := 0
	for i, row := range use {
		part := mulDiv(cents, row.weight, sum)
		out[i] = SpendBucket{
			Stream: row.row.Stream, OfferID: row.row.OfferID, NetworkID: row.row.NetworkID, Cents: part,
		}
		used += part
		if row.weight > use[heavy].weight {
			heavy = i
		}
	}
	out[heavy].Cents += cents - used
	return out
}

// SpendCovers reports whether the entry's window lies entirely inside the report window.
// A wider entry is not sliced.
func SpendCovers(entryFrom, entryTo, reportFrom, reportTo time.Time) bool {
	return !entryFrom.Before(reportFrom) && !entryTo.After(reportTo)
}

// SpendOverlaps reports whether two half-open windows share a moment.
func SpendOverlaps(aFrom, aTo, bFrom, bTo time.Time) bool {
	return aFrom.Before(bTo) && bFrom.Before(aTo)
}

// CleanSpendTags keeps the labels of one older cost.
// raw is a chip list still sent in the body. Empty and repeated labels (ignoring letter case) are dropped.
// It returns the labels in order. The error text is for the client: "tag too long" or "too many tags".
func CleanSpendTags(raw []string) ([]string, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	out := make([]string, 0, len(raw))
	seen := map[string]bool{}
	for _, item := range raw {
		tag := strings.TrimSpace(item)
		if tag == "" {
			continue
		}
		if len([]rune(tag)) > maxSpendTagRunes {
			return nil, errors.New("tag too long")
		}
		key := strings.ToLower(tag)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, tag)
		if len(out) > maxSpendTags {
			return nil, errors.New("too many tags")
		}
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

// CleanSpendNote keeps one note for a cost.
// raw is the form text. Ends are trimmed and line breaks become spaces.
// It returns the note. An empty note is an empty string.
// The error text is for the client: "note too long".
func CleanSpendNote(raw string) (string, error) {
	note := strings.TrimSpace(raw)
	if note == "" {
		return "", nil
	}
	note = strings.TrimSpace(strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ").Replace(note))
	if note == "" {
		return "", nil
	}
	if len([]rune(note)) > maxSpendNoteRunes {
		return "", errors.New("note too long")
	}
	return note, nil
}

// SpendNote is the note written for a new cost.
// note is the form text. tags are labels from a body that still sends the chip list.
// A non-empty note is stored as the note. An empty note with labels is stored as those labels joined once.
// The new record does not keep the label list. It returns the note to write.
// The error text is for the client.
func SpendNote(note string, tags []string) (string, error) {
	cleaned, err := CleanSpendNote(note)
	if err != nil || cleaned != "" {
		return cleaned, err
	}
	labels, err := CleanSpendTags(tags)
	if err != nil || len(labels) == 0 {
		return "", err
	}
	return CleanSpendNote(strings.Join(labels, ", "))
}

// SpendShownNote is the note to show for one stored cost.
// e is the record as read. A stored note is returned as it is.
// A record that only has tags is shown as those labels joined once. The file is not rewritten.
// A record with neither is an empty note. It does not return an error.
func SpendShownNote(e SpendEntry) string {
	if note := strings.TrimSpace(e.Note); note != "" {
		return note
	}
	parts := make([]string, 0, len(e.Tags))
	for _, tag := range e.Tags {
		tag = strings.TrimSpace(tag)
		if tag != "" {
			parts = append(parts, tag)
		}
	}
	return strings.Join(parts, ", ")
}

// SpendTarget reports where a cost sits on a campaign.
// g is the campaign. target is "", "campaign", "stream" or "source".
// id is the stream name or the traffic source id the form sent.
// An empty target and "campaign" sit on the whole campaign and store no id:
// that is the same place as a record saved before targets existed.
// "stream" must name a stream of g. "source" must be g's own traffic source.
// It returns the stored target (empty for the campaign), the stored id, and a client message.
// An empty message means the target is valid.
func SpendTarget(g Group, target, id string) (string, string, string) {
	target = strings.ToLower(strings.TrimSpace(target))
	id = strings.TrimSpace(id)
	switch target {
	case "", SpendOnCampaign:
		return "", "", ""
	case SpendOnStream:
		if id == "" || !groupHasStream(g, id) {
			return "", "", "unknown stream"
		}
		return SpendOnStream, id, ""
	case SpendOnSource:
		src := strings.TrimSpace(g.SourceID)
		if src == "" || id != src {
			return "", "", "unknown source"
		}
		return SpendOnSource, src, ""
	default:
		return "", "", "bad target"
	}
}

// groupHasStream reports whether g has a stream with this name.
func groupHasStream(g Group, name string) bool {
	for _, st := range g.Streams {
		if st.Name == name {
			return true
		}
	}
	return false
}

// NarrowSpend keeps the click weights a cost is split across.
// rows are the click buckets of the campaign window. target and id are the stored assignment.
// A stream target keeps only that stream. The campaign and the source keep every row:
// the source is the campaign's own source, and the split stays the campaign split.
// It returns the weights. It does not return an error.
func NarrowSpend(rows []SpendWeight, target, id string) []SpendWeight {
	if target != SpendOnStream {
		return rows
	}
	out := make([]SpendWeight, 0, len(rows))
	for _, row := range rows {
		if row.Stream == id {
			out = append(out, row)
		}
	}
	return out
}

// StampSpendStream names the unallocated bucket of a stream target.
// buckets is the snapshot. target and id are the stored assignment.
// When the stream had no clicks, the whole amount is one unallocated bucket;
// the stream name is written on it so the snapshot still says where it sits.
// Any other snapshot is returned as it is. It does not return an error.
func StampSpendStream(buckets []SpendBucket, target, id string) []SpendBucket {
	if target != SpendOnStream || id == "" || len(buckets) != 1 || !buckets[0].Unallocated {
		return buckets
	}
	buckets[0].Stream = id
	return buckets
}

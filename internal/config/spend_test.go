package config

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestParseCentsAndAllocate(t *testing.T) {
	cents, err := ParseCents("10.5")
	if err != nil || cents != 1050 {
		t.Fatalf("cents %d %v", cents, err)
	}
	if _, err := ParseCents("0"); err == nil {
		t.Fatal("zero accepted")
	}
	comma, err := ParseCents("12,50")
	if err != nil || comma != 1250 {
		t.Fatalf("comma cents %d %v", comma, err)
	}
	if _, err := ParseCents("1000000000000"); err == nil {
		t.Fatal("huge amount accepted")
	}
	if _, err := ParseCents("nan"); err == nil {
		t.Fatal("nan accepted")
	}
	rows := []SpendWeight{
		{Stream: "a", OfferID: "1", Hits: 1},
		{Stream: "b", OfferID: "2", Hits: 1},
	}
	parts := Allocate(1, rows, false)
	sum := parts[0].Cents + parts[1].Cents
	if sum != 1 {
		t.Fatalf("parts %v", parts)
	}
	none := Allocate(100, nil, true)
	if len(none) != 1 || !none[0].Unallocated || none[0].Cents != 100 {
		t.Fatalf("unallocated %v", none)
	}
}

func TestSpendWindow(t *testing.T) {
	a := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	b := a.Add(24 * time.Hour)
	c := b.Add(24 * time.Hour)
	if SpendOverlaps(a, b, b, c) {
		t.Fatal("adjacent windows overlap")
	}
	if !SpendOverlaps(a, c, b, c) {
		t.Fatal("nested window missed")
	}
	if SpendCovers(a, c, a, b) {
		t.Fatal("wider entry was sliced into the report")
	}
	if !SpendCovers(a, b, a, c) {
		t.Fatal("contained entry excluded")
	}
}

func TestSpendTargetAndTags(t *testing.T) {
	g := Group{
		ID: "c1", SourceID: "src",
		Streams: []Stream{{Name: "desktop"}, {Name: "mobile"}},
	}
	if target, id, msg := SpendTarget(g, "", "desktop"); msg != "" || target != "" || id != "" {
		t.Fatalf("empty target %+v %q %q", target, id, msg)
	}
	if target, id, msg := SpendTarget(g, "campaign", "src"); msg != "" || target != "" || id != "" {
		t.Fatalf("campaign target %+v %q %q", target, id, msg)
	}
	target, id, msg := SpendTarget(g, "stream", "mobile")
	if msg != "" || target != SpendOnStream || id != "mobile" {
		t.Fatalf("stream %+v %q %q", target, id, msg)
	}
	if _, _, msg := SpendTarget(g, "stream", "other"); msg != "unknown stream" {
		t.Fatalf("missing stream %q", msg)
	}
	target, id, msg = SpendTarget(g, "source", "src")
	if msg != "" || target != SpendOnSource || id != "src" {
		t.Fatalf("source %+v %q %q", target, id, msg)
	}
	if _, _, msg := SpendTarget(g, "source", "other"); msg != "unknown source" {
		t.Fatalf("foreign source %q", msg)
	}
	if _, _, msg := SpendTarget(Group{ID: "c2"}, "source", "src"); msg != "unknown source" {
		t.Fatalf("campaign without a source %q", msg)
	}
	if _, _, msg := SpendTarget(g, "offer", "1"); msg != "bad target" {
		t.Fatalf("new level %q", msg)
	}
	tags, err := CleanSpendTags([]string{"  Facebook ", "facebook", "", "Google"})
	if err != nil || len(tags) != 2 || tags[0] != "Facebook" || tags[1] != "Google" {
		t.Fatalf("tags %v %v", tags, err)
	}
	if _, err := CleanSpendTags([]string{strings.Repeat("я", maxSpendTagRunes+1)}); err == nil {
		t.Fatal("long tag accepted")
	}
	many := make([]string, maxSpendTags+1)
	for i := range many {
		many[i] = strings.Repeat("t", i+1)
	}
	if _, err := CleanSpendTags(many); err == nil {
		t.Fatal("too many tags accepted")
	}
	note, err := CleanSpendNote("  заметка  ")
	if err != nil || note != "заметка" {
		t.Fatalf("note %q %v", note, err)
	}
	if _, err := CleanSpendNote(strings.Repeat("я", maxSpendNoteRunes+1)); err == nil {
		t.Fatal("long note accepted")
	}
	folded, err := SpendNote("", []string{"Facebook", "Google"})
	if err != nil || folded != "Facebook, Google" {
		t.Fatalf("folded %q %v", folded, err)
	}
	own, err := SpendNote("своя", []string{"Facebook"})
	if err != nil || own != "своя" {
		t.Fatalf("note wins %q %v", own, err)
	}
	if got := SpendShownNote(SpendEntry{Tags: []string{"facebook", "google"}}); got != "facebook, google" {
		t.Fatalf("shown tags %q", got)
	}
	if got := SpendShownNote(SpendEntry{Note: "своя", Tags: []string{"facebook"}}); got != "своя" {
		t.Fatalf("shown note %q", got)
	}
	if SpendShownNote(SpendEntry{}) != "" {
		t.Fatal("empty note")
	}
	weights := []SpendWeight{
		{Stream: "desktop", OfferID: "o1", Hits: 1},
		{Stream: "mobile", OfferID: "o2", Hits: 3},
	}
	kept := NarrowSpend(weights, SpendOnStream, "mobile")
	if len(kept) != 1 || kept[0].OfferID != "o2" {
		t.Fatalf("narrow %v", kept)
	}
	if all := NarrowSpend(weights, SpendOnSource, "src"); len(all) != 2 {
		t.Fatalf("source keeps the campaign split %v", all)
	}
	parts := Allocate(100, kept, false)
	if len(parts) != 1 || parts[0].Cents != 100 || parts[0].Stream != "mobile" {
		t.Fatalf("stream split %v", parts)
	}
	stamped := StampSpendStream(Allocate(50, nil, false), SpendOnStream, "desktop")
	if len(stamped) != 1 || !stamped[0].Unallocated || stamped[0].Stream != "desktop" || stamped[0].Cents != 50 {
		t.Fatalf("unallocated stream %v", stamped)
	}
	raw := []byte(`{"id":"1","group_id":"c1","cents":100,"currency":"USD","unique":false,"buckets":[{"stream":"a","cents":100}]}`)
	var old SpendEntry
	if err := json.Unmarshal(raw, &old); err != nil {
		t.Fatal(err)
	}
	if old.Target != "" || old.TargetID != "" || old.Note != "" || old.Tags != nil || old.Cents != 100 {
		t.Fatalf("old record %+v", old)
	}
	out, err := json.Marshal(old)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "target") || strings.Contains(string(out), "tags") || strings.Contains(string(out), "note") {
		t.Fatalf("old record gained fields %s", out)
	}
	var labeled SpendEntry
	labeledRaw := []byte(`{"id":"2","group_id":"c1","cents":100,"currency":"USD","unique":false,"tags":["facebook","google"],"buckets":[]}`)
	if err := json.Unmarshal(labeledRaw, &labeled); err != nil {
		t.Fatal(err)
	}
	if labeled.Note != "" || len(labeled.Tags) != 2 || SpendShownNote(labeled) != "facebook, google" {
		t.Fatalf("old tags %+v shown %q", labeled, SpendShownNote(labeled))
	}
	back, err := json.Marshal(labeled)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(back), `"tags"`) || strings.Contains(string(back), `"note"`) {
		t.Fatalf("old tags rewritten %s", back)
	}
}

package store

import (
	"errors"
	"strings"
	"testing"
)

func allWavesReady() func(w wave) bool {
	return func(w wave) bool { return true }
}

func TestJournalOrderByDefault(t *testing.T) {
	order, slow, err := journalOrderBy("events", "", true, allWavesReady())
	if err != nil || slow {
		t.Fatalf("order=%q slow=%v err=%v", order, slow, err)
	}
	if order != "ts DESC, cid" {
		t.Fatalf("order = %q", order)
	}
}

func TestJournalOrderByTS(t *testing.T) {
	order, slow, err := journalOrderBy("events", "ts", false, allWavesReady())
	if err != nil || !slow {
		t.Fatalf("order=%q slow=%v err=%v", order, slow, err)
	}
	if order != "ts ASC, cid" {
		t.Fatalf("order = %q", order)
	}
	order, _, _ = journalOrderBy("events", "ts", true, allWavesReady())
	if order != "ts DESC, cid" {
		t.Fatalf("desc order = %q", order)
	}
}

func TestJournalOrderByField(t *testing.T) {
	order, slow, err := journalOrderBy("events", "country", true, allWavesReady())
	if err != nil || !slow {
		t.Fatalf("order=%q slow=%v err=%v", order, slow, err)
	}
	if order != "country DESC, ts DESC, cid" {
		t.Fatalf("order = %q", order)
	}
	order, _, err = journalOrderBy("conversions", "profit", false, allWavesReady())
	if err != nil {
		t.Fatal(err)
	}
	if order != "profit ASC, ts DESC, cid, status" {
		t.Fatalf("profit order = %q", order)
	}
}

// TestJournalOrderByNumericNative checks that numeric and date fields are ordered by
// their own column, never as text: as text 9.5 would rank above 100 and the top by
// revenue over the whole match would be wrong before the page is cut.
func TestJournalOrderByNumericNative(t *testing.T) {
	cases := []struct{ table, field, want string }{
		{"conversions", "profit", "profit DESC, ts DESC, cid, status"},
		{"conversions", "depsum", "depsum DESC, ts DESC, cid, status"},
		{"conversions", "dep2sum", "dep2sum DESC, ts DESC, cid, status"},
		{"conversions", "click_ts", "click_ts DESC, ts DESC, cid, status"},
		{"conversions", "asn", "asn DESC, ts DESC, cid, status"},
		{"events", "asn", "asn DESC, ts DESC, cid"},
		{"events", "uniq", "uniq DESC, ts DESC, cid"},
		{"conversions", "country", "country DESC, ts DESC, cid, status"},
	}
	for _, c := range cases {
		order, slow, err := journalOrderBy(c.table, c.field, true, allWavesReady())
		if err != nil || !slow {
			t.Fatalf("%s %s: order=%q slow=%v err=%v", c.table, c.field, order, slow, err)
		}
		if order != c.want {
			t.Errorf("%s %s: order = %q, want %q", c.table, c.field, order, c.want)
		}
		if strings.Contains(order, "toString(") {
			t.Errorf("%s %s sorts as text: %q", c.table, c.field, order)
		}
	}
}

func TestSortColumnRejects(t *testing.T) {
	ready := allWavesReady()
	cases := []string{"step", "useragent", "x;drop", "campaign desc", "nope", "status"}
	for _, name := range cases {
		if _, err := SortColumn("events", name, ready); !errors.Is(err, ErrBadSort) {
			t.Errorf("SortColumn(events, %q) = %v, want ErrBadSort", name, err)
		}
	}
	if _, err := SortColumn("events", "status", ready); !errors.Is(err, ErrBadSort) {
		t.Errorf("status on events: %v", err)
	}
}

func TestSortColumnCampaignAlias(t *testing.T) {
	expr, err := SortColumn("events", "group", allWavesReady())
	if err != nil || expr != "group_name" {
		t.Fatalf("group alias: expr=%q err=%v", expr, err)
	}
}

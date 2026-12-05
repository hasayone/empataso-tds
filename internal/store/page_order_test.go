package store

import (
	"sort"
	"strings"
	"testing"
)

// orderRow is one conversion as the journal ORDER BY sees it.
type orderRow struct {
	profit float64
	ts     int
	cid    string
	status string
}

// orderKey is the value of one ORDER BY column of r; ok is false for a column
// the test does not model.
func (r orderRow) orderKey(col string) (v any, ok bool) {
	switch col {
	case "profit":
		return r.profit, true
	case "ts":
		return r.ts, true
	case "cid":
		return r.cid, true
	case "status":
		return r.status, true
	}
	return nil, false
}

// orderCmp compares a and b by the terms of an ORDER BY string such as
// "profit DESC, ts DESC, cid, status". It returns a negative number when a
// ranks first, a positive one when b does and zero when the terms cannot tell
// them apart. An unmodelled column fails the test.
func orderCmp(t *testing.T, order string, a, b orderRow) int {
	t.Helper()
	for _, term := range strings.Split(order, ",") {
		f := strings.Fields(term)
		col, desc := f[0], len(f) > 1 && f[1] == "DESC"
		av, ok := a.orderKey(col)
		bv, ok2 := b.orderKey(col)
		if !ok || !ok2 {
			t.Fatalf("order column %q is not modelled", col)
		}
		c := 0
		switch x := av.(type) {
		case float64:
			c = cmpOrdered(x, bv.(float64))
		case int:
			c = cmpOrdered(x, bv.(int))
		case string:
			c = cmpOrdered(x, bv.(string))
		}
		if desc {
			c = -c
		}
		if c != 0 {
			return c
		}
	}
	return 0
}

// cmpOrdered returns -1, 0 or 1 for a below, equal to or above b.
func cmpOrdered[T int | float64 | string](a, b T) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// pageOrderRows is a filtered set with ties on every sort key: equal profits,
// equal times, and a lead and a sale of one click that share profit and time.
func pageOrderRows() []orderRow {
	return []orderRow{
		{260, 100, "a", "lead"}, {260, 100, "a", "sale"},
		{260, 100, "b", "lead"}, {260, 100, "b", "sale"},
		{260, 90, "c", "sale"}, {210, 100, "d", "sale"},
		{210, 100, "d", "lead"}, {370, 50, "e", "sale"},
		{370, 50, "e", "lead"}, {35, 10, "f", "lead"},
		{35, 10, "f", "sale"}, {248.41, 70, "g", "sale"},
		{0, 100, "h", "lead"}, {0, 100, "h", "sale"},
	}
}

// TestJournalOrderTotal checks that the conversion order ranks no two rows of
// the key (cid, status) equal. A tie lets the database place such rows
// differently on two requests, so a row can repeat on the next page or vanish
// between pages.
func TestJournalOrderTotal(t *testing.T) {
	for _, field := range []string{"profit", "ts"} {
		for _, desc := range []bool{true, false} {
			order, _, err := journalOrderBy("conversions", field, desc, allWavesReady())
			if err != nil {
				t.Fatal(err)
			}
			rows := pageOrderRows()
			for i := range rows {
				for j := i + 1; j < len(rows); j++ {
					if orderCmp(t, order, rows[i], rows[j]) == 0 {
						t.Errorf("%q ranks %+v and %+v equal", order, rows[i], rows[j])
					}
				}
			}
		}
	}
}

// TestJournalPagesContinueOrder checks that pages cut from the one order of the
// whole set join into that order: no row repeats or is lost, and the first row
// of the next page never ranks before the last row of the page above it, so
// the value at the boundary does not jump back. The pages are cut small so
// that the 260, 210 and 35 groups straddle the boundaries.
func TestJournalPagesContinueOrder(t *testing.T) {
	for _, desc := range []bool{true, false} {
		order, _, err := journalOrderBy("conversions", "profit", desc, allWavesReady())
		if err != nil {
			t.Fatal(err)
		}
		all := pageOrderRows()
		sort.SliceStable(all, func(i, j int) bool { return orderCmp(t, order, all[i], all[j]) < 0 })
		for size := 2; size <= 5; size++ {
			var joined []orderRow
			var prev []orderRow
			for off := 0; off < len(all); off += size {
				page := all[off:min(off+size, len(all))]
				if len(prev) > 0 {
					last, first := prev[len(prev)-1], page[0]
					if desc && first.profit > last.profit || !desc && first.profit < last.profit {
						t.Errorf("desc=%v size=%d: page at %d starts at %v after %v", desc, size, off, first.profit, last.profit)
					}
				}
				joined = append(joined, page...)
				prev = page
			}
			seen := map[[2]string]bool{}
			for _, r := range joined {
				k := [2]string{r.cid, r.status}
				if seen[k] {
					t.Errorf("desc=%v size=%d: %v repeats", desc, size, k)
				}
				seen[k] = true
			}
			if len(seen) != len(pageOrderRows()) {
				t.Errorf("desc=%v size=%d: %d rows reached the pages, want %d", desc, size, len(seen), len(pageOrderRows()))
			}
		}
	}
}

// TestPostbackPageSQLOrdersBeforeCut checks that the match and the order cover
// the whole union and that LIMIT and OFFSET come after ORDER BY, with no cut
// inside the union.
func TestPostbackPageSQLOrdersBeforeCut(t *testing.T) {
	order, _, err := journalOrderBy("conversions", "profit", true, allWavesReady())
	if err != nil {
		t.Fatal(err)
	}
	from := conversionUnion(true, true, true, conversionLateWaves{}, false, true)
	q := postbackPageSQL("profit, cid", from, "ts >= ? AND ts < ?", order)
	if strings.Contains(from, "LIMIT") || strings.Contains(from, "ORDER BY") {
		t.Fatalf("the union cuts or orders inside: %s", from)
	}
	ob, lim := strings.Index(q, " ORDER BY "), strings.Index(q, " LIMIT ")
	if ob < 0 || lim < ob || strings.Count(q, "LIMIT") != 1 {
		t.Fatalf("LIMIT does not follow ORDER BY: %s", q)
	}
	if !strings.HasSuffix(q, " ORDER BY "+order+" LIMIT ? OFFSET ?") {
		t.Fatalf("query tail = %s", q)
	}
}

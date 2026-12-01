package cron

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hasayone/empataso-tds/internal/store"
)

// dimValue is the value one row has in a breakdown, named the way the store
// names it: trimmed, countries upper case, device spellings joined.
func dimValue(p store.PostbackRow, dim string) string {
	switch dim {
	case store.DimCampaign:
		return strings.TrimSpace(p.Group)
	case store.DimStream:
		return strings.TrimSpace(p.Stream)
	case store.DimCountry:
		return strings.ToUpper(strings.TrimSpace(p.Country))
	case store.DimDevice:
		d := strings.TrimSpace(p.Device)
		switch strings.ToLower(d) {
		case "computer", "desktop":
			return "computer"
		case "phone", "tablet":
			return strings.ToLower(d)
		}
		return d
	case store.DimKeyword:
		return strings.TrimSpace(p.Keyword)
	}
	return ""
}

// breakdownOf sums rows by dim: the top largest values, then the rest, the way
// the store answers over a whole period. Rows without a value are left out.
func breakdownOf(rows []store.PostbackRow, dim string, top int) store.DimBreakdown {
	sums := map[string]float64{}
	for _, r := range rows {
		if name := dimValue(r, dim); name != "" {
			sums[name] += r.Profit
		}
	}
	lines := make([]store.DimSum, 0, len(sums))
	for name, sum := range sums {
		lines = append(lines, store.DimSum{Name: name, Profit: sum})
	}
	sort.Slice(lines, func(i, j int) bool {
		if lines[i].Profit != lines[j].Profit {
			return lines[i].Profit > lines[j].Profit
		}
		return lines[i].Name < lines[j].Name
	})
	var out store.DimBreakdown
	if len(lines) <= top {
		out.Top = lines
		return out
	}
	out.Top = lines[:top]
	for _, d := range lines[top:] {
		out.Rest++
		out.RestProfit += d.Profit
	}
	return out
}

// sectionsOf is every summary breakdown of rows, as the store returns them.
func sectionsOf(rows []store.PostbackRow) map[string]store.DimBreakdown {
	out := map[string]store.DimBreakdown{}
	for _, dim := range convSummaryDims {
		out[dim] = breakdownOf(rows, dim, convSummaryLines)
	}
	return out
}

// sectionLines returns the lines of the section titled title in a summary text.
func sectionLines(t *testing.T, text, title string) []string {
	t.Helper()
	for _, block := range strings.Split(text, "\n\n") {
		lines := strings.Split(block, "\n")
		if lines[0] == title {
			return lines[1:]
		}
	}
	t.Fatalf("no section %q in\n%s", title, text)
	return nil
}

// sectionTotal adds up the amounts of the section titled title, remainder
// line included.
func sectionTotal(t *testing.T, text, title string) float64 {
	t.Helper()
	sum := 0.0
	for _, line := range sectionLines(t, text, title) {
		i := strings.LastIndex(line, " — ")
		if i < 0 {
			t.Fatalf("line without an amount: %q", line)
		}
		v, err := strconv.ParseFloat(strings.TrimSuffix(line[i+len(" — "):], " $"), 64)
		if err != nil {
			t.Fatalf("line %q: %v", line, err)
		}
		sum += v
	}
	return sum
}

// TestSummarySectionsCoverWholePeriod checks that the campaign, stream,
// country and device sections add up to the period payout when the period has
// more than one thousand conversions. The store caps a page of rows at 1000
// and the first version of the summary summed only that page, so its sections
// fell short of the payout line. The sections now come from the store's sum
// over the whole period, and each section's lines plus its "more" line must
// equal the payout. Streams are not countries: the stream names here share no
// value with the country codes.
func TestSummarySectionsCoverWholePeriod(t *testing.T) {
	t.Setenv("EMTDS_ALERT_LANG", "en")
	e := newEnv(t)
	pb := &fakePB{}
	e.r.pb = pb
	clock := time.Date(2026, 9, 30, 12, 0, 0, 0, time.UTC)
	e.r.now = func() time.Time { return clock }
	countries := []string{"us", "de", "fr"}
	devices := []string{"phone", "tablet"}
	const n = 1500
	for i := 0; i < n; i++ {
		pb.rows = append(pb.rows, store.PostbackRow{
			TS:      clock.Add(-time.Hour),
			Profit:  1.25,
			Group:   fmt.Sprintf("camp%d", i%9),
			Stream:  fmt.Sprintf("flow%d", i%12),
			Country: countries[i%len(countries)],
			Device:  devices[i%len(devices)],
			CID:     fmt.Sprintf("c%d", i),
		})
	}
	cfg := Default()
	cfg.Telegram = tg
	cfg.Conversions.Period = "today"
	if msg, err := e.r.runConversions(context.Background(), cfg); err != nil || !strings.Contains(msg, "profit 1875.00") {
		t.Fatalf("run: %q %v", msg, err)
	}
	m := e.messages()
	if len(m) != 1 || !strings.HasPrefix(m[0], "Earned today\n1875.00 $") {
		t.Fatalf("messages = %q", m)
	}
	for _, title := range []string{"Campaigns", "Streams", "Countries", "Devices"} {
		if got := sectionTotal(t, m[0], title); math.Abs(got-1875) > 0.005 {
			t.Errorf("%s add up to %.2f, the period payout is 1875.00\n%s", title, got, m[0])
		}
	}
	campaigns := sectionLines(t, m[0], "Campaigns")
	if len(campaigns) != convSummaryLines+1 || !strings.HasPrefix(campaigns[convSummaryLines], "and 4 more") {
		t.Errorf("campaigns = %q", campaigns)
	}
	streams := strings.Join(sectionLines(t, m[0], "Streams"), "\n")
	countryLines := strings.Join(sectionLines(t, m[0], "Countries"), "\n")
	if !strings.Contains(streams, "flow") || strings.Contains(streams, "US") || strings.Contains(countryLines, "flow") {
		t.Errorf("streams and countries mixed:\n%s\n%s", streams, countryLines)
	}
}

// TestDailySummaryTokensCoverWholePeriod checks that the [CAMPAIGNS] token of
// a saved daily template gets the whole-period lines, not a page of rows.
func TestDailySummaryTokensCoverWholePeriod(t *testing.T) {
	t.Setenv("EMTDS_ALERT_LANG", "en")
	e := newEnv(t)
	pb := &fakePB{}
	e.r.pb = pb
	clock := time.Date(2026, 9, 30, 12, 0, 0, 0, time.UTC)
	e.r.now = func() time.Time { return clock }
	for i := 0; i < 1200; i++ {
		pb.rows = append(pb.rows, store.PostbackRow{
			TS: clock.Add(-time.Hour), Profit: 2, Group: fmt.Sprintf("camp%d", i%7), Stream: "flow", CID: fmt.Sprintf("c%d", i),
		})
	}
	cfg := Default()
	cfg.Telegram = tg
	cfg.Conversions.Schedule = "daily"
	cfg.Conversions.SummaryTemplate = "[PERIOD]\n[PROFIT]\n[CAMPAIGNS]"
	if _, err := e.r.announceConversions(context.Background(), cfg, convSummaryForce); err != nil {
		t.Fatal(err)
	}
	m := e.messages()
	if len(m) != 1 || !strings.HasPrefix(m[0], "today\n2400.00 $\n") {
		t.Fatalf("messages = %q", m)
	}
	total := 0.0
	for _, line := range strings.Split(m[0], "\n")[2:] {
		v, err := strconv.ParseFloat(strings.TrimSuffix(line[strings.LastIndex(line, " — ")+len(" — "):], " $"), 64)
		if err != nil {
			t.Fatalf("line %q: %v", line, err)
		}
		total += v
	}
	if math.Abs(total-2400) > 0.005 {
		t.Fatalf("[CAMPAIGNS] adds up to %.2f, the payout is 2400.00\n%s", total, m[0])
	}
}

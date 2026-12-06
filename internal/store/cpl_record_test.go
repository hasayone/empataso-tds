package store

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
)

// memConvRow is one conversion row kept by memConvConn.
type memConvRow struct {
	cid, status, original string
	profit                float64
	auto                  uint8
	ts                    time.Time
}

// memConvConn is a driver.Conn that keeps conversions in memory and answers the point lookups
// RecordConversion makes: the click, the stored lead, the pair seen before, the previous status
// and the sale tid. Every insert adds a physical row, as ClickHouse does before a merge.
type memConvConn struct {
	driver.Conn
	offer string
	rows  []memConvRow
}

// memConvRowAnswer is the driver.Row of one memConvConn lookup.
type memConvRowAnswer struct {
	scan func(dest ...any) error
}

func (r memConvRowAnswer) Err() error { return nil }

func (r memConvRowAnswer) Scan(dest ...any) error { return r.scan(dest...) }

func (r memConvRowAnswer) ScanStruct(dest any) error { return sql.ErrNoRows }

// countAnswer is the one-number answer of a count() lookup.
func countAnswer(n int) memConvRowAnswer {
	return memConvRowAnswer{scan: func(dest ...any) error {
		*(dest[0].(*uint64)) = uint64(n)
		return nil
	}}
}

// QueryRow answers the lookups by the statement text.
func (c *memConvConn) QueryRow(_ context.Context, query string, args ...any) driver.Row {
	switch {
	case strings.Contains(query, "FROM events WHERE cid"):
		return memConvRowAnswer{scan: func(dest ...any) error {
			for _, d := range dest {
				switch p := d.(type) {
				case *time.Time:
					*p = time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)
				case *string:
					*p = ""
				}
			}
			*(dest[len(dest)-4].(*string)) = c.offer
			return nil
		}}
	case strings.Contains(query, "status = 'lead'"):
		n := 0
		for _, r := range c.rows {
			if r.cid == args[0] && r.status == "lead" {
				n++
			}
		}
		return countAnswer(n)
	case strings.Contains(query, "AND ts <> ?"):
		n := 0
		for _, r := range c.rows {
			if r.cid == args[0] && r.status == args[1] && !r.ts.Equal(args[2].(time.Time)) {
				n++
			}
		}
		return countAnswer(n)
	case strings.Contains(query, "SELECT status FROM conversions"):
		at, status := args[1].(time.Time), args[3].(string)
		var best *memConvRow
		for i, r := range c.rows {
			if r.cid != args[0] || !(r.ts.Before(at) || (r.ts.Equal(at) && r.status != status)) {
				continue
			}
			if best == nil || r.ts.After(best.ts) {
				best = &c.rows[i]
			}
		}
		if best == nil {
			return memConvRowAnswer{scan: func(...any) error { return sql.ErrNoRows }}
		}
		return memConvRowAnswer{scan: func(dest ...any) error { *(dest[0].(*string)) = best.status; return nil }}
	case strings.Contains(query, "startsWith(status, 'sale:')"):
		n := 0
		for _, r := range c.rows {
			if r.cid == args[0] && (r.status == "sale" || strings.HasPrefix(r.status, "sale:")) {
				n++
			}
		}
		return countAnswer(n)
	case strings.Contains(query, "SELECT count() FROM conversions WHERE cid = ? AND status = ?"):
		n := 0
		for _, r := range c.rows {
			if r.cid == args[0] && r.status == args[1] {
				n++
			}
		}
		return countAnswer(n)
	}
	return memConvRowAnswer{scan: func(...any) error { return sql.ErrNoRows }}
}

// memConvBatch is the driver.Batch that stores an appended row in its memConvConn.
type memConvBatch struct {
	driver.Batch
	conn *memConvConn
	cols []string
}

func (b *memConvBatch) Append(v ...any) error {
	var r memConvRow
	for i, col := range b.cols {
		switch col {
		case "ts":
			r.ts = v[i].(time.Time)
		case "cid":
			r.cid = v[i].(string)
		case "status":
			r.status = v[i].(string)
		case "original_status":
			r.original = v[i].(string)
		case "profit":
			r.profit = v[i].(float64)
		case "auto_sale":
			r.auto = v[i].(uint8)
		}
	}
	b.conn.rows = append(b.conn.rows, r)
	return nil
}

func (b *memConvBatch) Send() error { return nil }

// PrepareBatch reads the column list of the INSERT statement.
func (c *memConvConn) PrepareBatch(_ context.Context, query string, _ ...driver.PrepareBatchOption) (driver.Batch, error) {
	open, end := strings.Index(query, "("), strings.LastIndex(query, ")")
	cols := strings.Split(query[open+1:end], ",")
	for i := range cols {
		cols[i] = strings.TrimSpace(cols[i])
	}
	return &memConvBatch{conn: c, cols: cols}, nil
}

// newMemConvCH is a store whose click belongs to offer, with the click and extended conversion columns on.
func newMemConvCH(offer string) (*CH, *memConvConn) {
	conn := &memConvConn{offer: offer}
	return &CH{
		conn: conn, limits: testLimits(), clickCols: true, extConv: true, autoConv: true,
		originColumnReader: func() (map[string]map[string]bool, error) { return map[string]map[string]bool{}, nil },
	}, conn
}

// statuses lists the stored statuses of the click in write order.
func (c *memConvConn) statuses(cid string) []string {
	var out []string
	for _, r := range c.rows {
		if r.cid == cid {
			out = append(out, r.status)
		}
	}
	return out
}

// foldedProfit is the payout a report would sum after ReplacingMergeTree keeps the newest row of each status.
func (c *memConvConn) foldedProfit(cid string) float64 {
	latest := map[string]memConvRow{}
	for _, r := range c.rows {
		if r.cid != cid {
			continue
		}
		prev, ok := latest[r.status]
		if !ok || !r.ts.Before(prev.ts) {
			latest[r.status] = r
		}
	}
	var sum float64
	for _, r := range latest {
		sum += r.profit
	}
	return sum
}

func autoSaleFor(offer string) func(string) bool {
	return func(id string) bool { return id == offer }
}

var cplAt = time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)

func leadAsSaleFor(offer string) func(string) bool {
	return func(id string) bool { return id == offer }
}

// TestRecordConversionKeepsSentStatusText checks that a status the network sent
// with its own capitals stays in original_status after the stored status is normalized.
func TestRecordConversionKeepsSentStatusText(t *testing.T) {
	c, conn := newMemConvCH("o1")
	res, err := c.RecordConversion(context.Background(), PostbackIn{CID: "c1", Status: "Approved", Profit: 3, At: cplAt})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != "approved" || len(conn.rows) != 1 || conn.rows[0].status != "approved" || conn.rows[0].original != "Approved" {
		t.Fatalf("row %+v result %+v, want status approved and original Approved", conn.rows, res)
	}
}

func TestLeadAsSaleRewrite(t *testing.T) {
	in := PostbackIn{CID: "c", Status: "lead", Original: "Registration"}
	got := leadAsSale(in, false)
	if got.Status != "sale" || got.Original != "Registration" {
		t.Fatalf("lead of a cpl offer = %+v, want sale with the sent text kept", got)
	}
	raw := leadAsSale(PostbackIn{CID: "c", Status: " Lead "}, false)
	if raw.Status != "sale" || raw.Original != " Lead " {
		t.Fatalf("empty original = %+v, want the sent status text", raw)
	}
	if kept := leadAsSale(in, true); kept.Status != "lead" || kept.Original != "Registration" {
		t.Fatalf("a stored lead must stay a lead: %+v", kept)
	}
	for _, status := range []string{"sale", "rejected", ""} {
		if same := leadAsSale(PostbackIn{CID: "c", Status: status}, false); same.Status != status || same.Original != "" {
			t.Fatalf("status %q must not change: %+v", status, same)
		}
	}
}

func TestRecordConversionCPLLeadIsSale(t *testing.T) {
	c, conn := newMemConvCH("o1")
	res, err := c.RecordConversion(context.Background(), PostbackIn{
		CID: "c1", Status: "lead", Original: "Registration", At: cplAt, LeadAsSale: leadAsSaleFor("o1"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != "sale" || !res.Fresh {
		t.Fatalf("result = %+v, want a fresh sale", res)
	}
	if len(conn.rows) != 1 || conn.rows[0].status != "sale" || conn.rows[0].original != "Registration" {
		t.Fatalf("stored rows = %+v, want one sale with original_status Registration", conn.rows)
	}
}

func TestRecordConversionCPLOriginalIsSentText(t *testing.T) {
	c, conn := newMemConvCH("o1")
	if _, err := c.RecordConversion(context.Background(), PostbackIn{CID: "c1", Status: "Lead", At: cplAt, LeadAsSale: leadAsSaleFor("o1")}); err != nil {
		t.Fatal(err)
	}
	if conn.rows[0].status != "sale" || conn.rows[0].original != "Lead" {
		t.Fatalf("row = %+v, want sale and original_status Lead, not sale", conn.rows[0])
	}
}

func TestRecordConversionCPALeadStaysLead(t *testing.T) {
	for name, fn := range map[string]func(string) bool{"no switch": nil, "switch off": func(string) bool { return false }, "another offer": leadAsSaleFor("other")} {
		c, conn := newMemConvCH("o1")
		res, err := c.RecordConversion(context.Background(), PostbackIn{CID: "c1", Status: "lead", At: cplAt, LeadAsSale: fn})
		if err != nil {
			t.Fatal(err)
		}
		if res.Status != "lead" || !res.Fresh || len(conn.rows) != 1 || conn.rows[0].status != "lead" {
			t.Fatalf("%s: result %+v rows %+v, want a fresh lead", name, res, conn.rows)
		}
	}
}

func TestRecordConversionCPLRejectedAndLegacyUntouched(t *testing.T) {
	c, conn := newMemConvCH("o1")
	if _, err := c.RecordConversion(context.Background(), PostbackIn{CID: "c1", Status: "rejected", At: cplAt, LeadAsSale: leadAsSaleFor("o1")}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.RecordConversion(context.Background(), PostbackIn{CID: "c2", Status: "lead", At: cplAt, Legacy: true, LeadAsSale: leadAsSaleFor("o1")}); err != nil {
		t.Fatal(err)
	}
	if got := conn.statuses("c1"); len(got) != 1 || got[0] != "rejected" {
		t.Fatalf("rejected = %v", got)
	}
	if got := conn.statuses("c2"); len(got) != 1 || got[0] != "lead" {
		t.Fatalf("the old pixel must stay a lead: %v", got)
	}
}

func TestRecordConversionCPLRepeatIsNotFresh(t *testing.T) {
	c, conn := newMemConvCH("o1")
	ctx := context.Background()
	rules := func(in PostbackIn) PostbackIn { in.LeadAsSale = leadAsSaleFor("o1"); return in }
	first, err := c.RecordConversion(ctx, rules(PostbackIn{CID: "c1", Status: "lead", At: cplAt}))
	if err != nil || !first.Fresh {
		t.Fatalf("first lead: %+v %v", first, err)
	}
	again, err := c.RecordConversion(ctx, rules(PostbackIn{CID: "c1", Status: "lead", At: cplAt.Add(time.Minute)}))
	if err != nil || again.Fresh || again.Status != "sale" {
		t.Fatalf("a repeat lead after the substituted sale: %+v %v, want Fresh=false and sale", again, err)
	}
	sale, err := c.RecordConversion(ctx, rules(PostbackIn{CID: "c1", Status: "sale", At: cplAt.Add(2 * time.Minute)}))
	if err != nil || sale.Fresh {
		t.Fatalf("a real sale after the substituted one: %+v %v, want Fresh=false", sale, err)
	}
	for _, s := range conn.statuses("c1") {
		if s != "sale" {
			t.Fatalf("stored statuses = %v, want only sale", conn.statuses("c1"))
		}
	}
}

func TestRecordConversionCPLRetrySameTimeStaysFresh(t *testing.T) {
	c, _ := newMemConvCH("o1")
	ctx := context.Background()
	in := PostbackIn{CID: "c1", Status: "lead", At: cplAt, LeadAsSale: leadAsSaleFor("o1")}
	if _, err := c.RecordConversion(ctx, in); err != nil {
		t.Fatal(err)
	}
	retry, err := c.RecordConversion(ctx, in)
	if err != nil || !retry.Fresh {
		t.Fatalf("a retry of the same postback: %+v %v, want it to stay the first arrival", retry, err)
	}
}

func TestRecordConversionStoredLeadIsNotConverted(t *testing.T) {
	c, conn := newMemConvCH("o1")
	ctx := context.Background()
	if _, err := c.RecordConversion(ctx, PostbackIn{CID: "c1", Status: "lead", At: cplAt}); err != nil {
		t.Fatal(err)
	}
	res, err := c.RecordConversion(ctx, PostbackIn{CID: "c1", Status: "lead", At: cplAt.Add(time.Minute), LeadAsSale: leadAsSaleFor("o1")})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != "lead" || res.Fresh {
		t.Fatalf("result = %+v, want a repeat lead", res)
	}
	for _, s := range conn.statuses("c1") {
		if s != "lead" {
			t.Fatalf("statuses = %v: the offer switched to cpl later must not rewrite the old lead", conn.statuses("c1"))
		}
	}
}

func TestRecordConversionCPLUpsellKeepsSaleTID(t *testing.T) {
	c, conn := newMemConvCH("o1")
	ctx := context.Background()
	rules := func(in PostbackIn) PostbackIn {
		in.LeadAsSale = leadAsSaleFor("o1")
		in.Upsell = func(string) bool { return true }
		return in
	}
	if _, err := c.RecordConversion(ctx, rules(PostbackIn{CID: "c1", Status: "lead", TID: "T1", At: cplAt})); err != nil {
		t.Fatal(err)
	}
	up, err := c.RecordConversion(ctx, rules(PostbackIn{CID: "c1", Status: "sale", TID: "T2", At: cplAt.Add(time.Minute)}))
	if err != nil || !up.Fresh || up.Status != "sale" {
		t.Fatalf("upsell with a second tid: %+v %v, want a fresh sale", up, err)
	}
	if got := conn.statuses("c1"); len(got) != 2 || got[0] != "sale" || got[1] != "sale:t2" {
		t.Fatalf("statuses = %v, want sale then sale:t2 (the tid is stored lower-cased)", got)
	}
}

func TestRecordConversionAutoSaleWritesLeadAndSale(t *testing.T) {
	c, conn := newMemConvCH("o1")
	res, err := c.RecordConversion(context.Background(), PostbackIn{
		CID: "c1", Status: "lead", Profit: 10, Original: "Registration", At: cplAt, OfferAutoSale: autoSaleFor("o1"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if !res.AutoSale || !res.AutoFresh || res.Status != "lead" || res.Profit != 10 || res.AutoProfit != 10 {
		t.Fatalf("result = %+v, want a fresh lead and a sale of 10", res)
	}
	if got := conn.statuses("c1"); len(got) != 2 || got[0] != "lead" || got[1] != "sale" {
		t.Fatalf("statuses = %v, want lead then sale", got)
	}
	lead, sale := conn.rows[0], conn.rows[1]
	if lead.profit != 0 || lead.auto != 0 || sale.profit != 10 || sale.auto != 1 || sale.original != "lead" {
		t.Fatalf("rows = %+v, want a zero lead and a marked sale of 10 with original lead", conn.rows)
	}
	if conn.foldedProfit("c1") != 10 {
		t.Fatalf("report profit = %v, want 10 once", conn.foldedProfit("c1"))
	}
}

func TestRecordConversionAutoSaleZeroIsOneRow(t *testing.T) {
	c, conn := newMemConvCH("o1")
	res, err := c.RecordConversion(context.Background(), PostbackIn{
		CID: "c1", Status: "lead", Profit: 0, At: cplAt, OfferAutoSale: autoSaleFor("o1"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.AutoSale || res.Status != "lead" || len(conn.statuses("c1")) != 1 {
		t.Fatalf("result %+v statuses %v, want one lead and no sale", res, conn.statuses("c1"))
	}
}

func TestRecordConversionAutoSaleOffIsOneSale(t *testing.T) {
	c, conn := newMemConvCH("o1")
	res, err := c.RecordConversion(context.Background(), PostbackIn{
		CID: "c1", Status: "lead", Profit: 10, At: cplAt, LeadAsSale: leadAsSaleFor("o1"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.AutoSale || res.Status != "sale" || len(conn.rows) != 1 || conn.rows[0].profit != 10 || conn.foldedProfit("c1") != 10 {
		t.Fatalf("off = %+v rows %+v, want one sale of 10", res, conn.rows)
	}
}

func TestRecordConversionAutoSaleRepeatDoesNotDouble(t *testing.T) {
	c, conn := newMemConvCH("o1")
	ctx := context.Background()
	in := PostbackIn{CID: "c1", Status: "lead", Profit: 10, At: cplAt, OfferAutoSale: autoSaleFor("o1")}
	if _, err := c.RecordConversion(ctx, in); err != nil {
		t.Fatal(err)
	}
	in.At = cplAt.Add(time.Minute)
	in.Profit = 40
	again, err := c.RecordConversion(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if again.AutoSale || again.Fresh {
		t.Fatalf("repeat = %+v, want no second sale", again)
	}
	sales := 0
	for _, r := range conn.rows {
		if r.status == "sale" {
			sales++
			if r.auto != 1 || r.profit != 10 {
				t.Fatalf("sale row = %+v, want the first marked sale of 10", r)
			}
		}
	}
	if sales != 1 || conn.foldedProfit("c1") != 10 {
		t.Fatalf("sales %d profit %v rows %+v, want one sale and 10", sales, conn.foldedProfit("c1"), conn.rows)
	}
}

func TestRecordConversionAutoSaleThenRealSaleCountsOnce(t *testing.T) {
	c, conn := newMemConvCH("o1")
	ctx := context.Background()
	rules := func(in PostbackIn) PostbackIn {
		in.OfferAutoSale = autoSaleFor("o1")
		return in
	}
	if _, err := c.RecordConversion(ctx, rules(PostbackIn{CID: "c1", Status: "lead", Profit: 10, At: cplAt})); err != nil {
		t.Fatal(err)
	}
	sale, err := c.RecordConversion(ctx, rules(PostbackIn{CID: "c1", Status: "sale", Profit: 25, At: cplAt.Add(time.Minute)}))
	if err != nil {
		t.Fatal(err)
	}
	if sale.AutoSale || sale.Fresh || sale.Status != "sale" || sale.Profit != 25 {
		t.Fatalf("real sale = %+v, want a repeat sale of 25", sale)
	}
	if conn.foldedProfit("c1") != 25 {
		t.Fatalf("report profit = %v rows %+v, want 25 once", conn.foldedProfit("c1"), conn.rows)
	}
}

func TestRecordConversionAutoSaleLegacyStaysLead(t *testing.T) {
	c, conn := newMemConvCH("o1")
	res, err := c.RecordConversion(context.Background(), PostbackIn{
		CID: "c1", Status: "lead", Profit: 10, At: cplAt, Legacy: true, OfferAutoSale: autoSaleFor("o1"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.AutoSale || res.Status != "lead" || len(conn.rows) != 1 || conn.rows[0].profit != 10 {
		t.Fatalf("legacy = %+v rows %+v, want one lead of 10", res, conn.rows)
	}
}

func TestAutoSaleColumn(t *testing.T) {
	body := alterSQL("conversions", waveAuto)
	if body != "ADD COLUMN IF NOT EXISTS auto_sale UInt8 DEFAULT 0" {
		t.Fatalf("alter %q", body)
	}
	if alterSQL("events", waveAuto) != "" {
		t.Fatal("events must not gain auto_sale")
	}
	with := conversionUnion(false, false, false, conversionLateWaves{auto: true}, false, false)
	if !strings.Contains(with, "toUInt8(0) AS auto_sale") || !strings.Contains(with, "auto_sale FROM conversions") {
		t.Fatalf("journal union dropped auto_sale: %s", with)
	}
	if without := conversionUnion(true, true, true, conversionLateWaves{}, false, false); strings.Contains(without, "auto_sale") {
		t.Fatal("a report union must not name auto_sale")
	}
}

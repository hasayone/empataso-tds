package main

import (
	"errors"
	"net/url"
	"testing"
	"time"

	"github.com/hasayone/empataso-tds/internal/config"
	"github.com/hasayone/empataso-tds/internal/store"
)

// cplOffers is a catalog with one offer of every payout type, an offer without a type and an upsell offer.
func cplOffers(t *testing.T) *config.Book[config.Offer] {
	t.Helper()
	return offersBook(t, []config.Offer{
		{ID: "cpl", PayoutModel: "cpl", Payout: 3, PayoutParam: true, Upsell: true},
		{ID: "auto", PayoutModel: "cpl", CplAutoSale: true, Payout: 3, PayoutParam: true},
		{ID: "cpa", PayoutModel: "cpa"},
		{ID: "cpc", PayoutModel: "cpc"},
		{ID: "none"},
	})
}

// TestOfferLeadAsSaleLookup checks the lookup the engine hands to the store: only an offer of the cpl type answers
// true; the other types, an unknown id, an engine without a catalog and a nil engine answer false.
func TestOfferLeadAsSaleLookup(t *testing.T) {
	d := &engineDeps{offers: cplOffers(t)}
	for id, want := range map[string]bool{"cpl": true, "cpa": false, "cpc": false, "none": false, "missing": false} {
		if got := d.offerLeadAsSale(id); got != want {
			t.Errorf("offer %s: %v, want %v", id, got, want)
		}
	}
	if (&engineDeps{}).offerLeadAsSale("cpl") {
		t.Error("an engine without a catalog records no lead as a sale")
	}
	var none *engineDeps
	if none.offerLeadAsSale("cpl") {
		t.Error("a nil engine records no lead as a sale")
	}
	if d.offerLeadAsSale("auto") || !d.offerAutoSale("auto") || d.offerAutoSale("cpl") || none.offerAutoSale("auto") {
		t.Fatalf("auto lookup lead %v auto-offer %v cpl %v nil %v", d.offerLeadAsSale("auto"), d.offerAutoSale("auto"), d.offerAutoSale("cpl"), none.offerAutoSale("auto"))
	}
}

// ruleAnswers is what the lookups of one store input say about the offers of cplOffers.
type ruleAnswers struct {
	leadAsSale map[string]bool
	autoSale   map[string]bool
	upsell     map[string]bool
	reserve    map[string]bool
}

// answersOf asks the three offer lookups of in about every offer of cplOffers.
func answersOf(in store.PostbackIn) ruleAnswers {
	out := ruleAnswers{leadAsSale: map[string]bool{}, autoSale: map[string]bool{}, upsell: map[string]bool{}, reserve: map[string]bool{}}
	for _, id := range []string{"cpl", "auto", "cpa", "cpc", "none", "missing"} {
		out.leadAsSale[id] = in.LeadAsSale != nil && in.LeadAsSale(id)
		out.autoSale[id] = in.OfferAutoSale != nil && in.OfferAutoSale(id)
		out.upsell[id] = in.Upsell != nil && in.Upsell(id)
		if in.OfferPayout != nil {
			_, out.reserve[id] = in.OfferPayout(id)
		}
	}
	return out
}

// TestDirectAndQueuedInputsAgree checks that the direct path and the replay from the disk queue give the store the
// same offer rules: after a ClickHouse failure a cpl lead must still be recorded as a sale.
func TestDirectAndQueuedInputsAgree(t *testing.T) {
	cs := &fakeConv{err: errors.New("boom")}
	d := queueEnv(t, cs)
	d.offers = cplOffers(t)
	if rec := sendPostback(d, "/postback?subid=abc&status=lead"); rec.Code != 200 {
		t.Fatalf("answer %d", rec.Code)
	}
	direct := answersOf(cs.calls[0])
	if !direct.leadAsSale["cpl"] || direct.leadAsSale["auto"] || !direct.autoSale["auto"] || direct.autoSale["cpl"] || direct.leadAsSale["cpa"] || direct.leadAsSale["cpc"] || direct.leadAsSale["none"] || direct.leadAsSale["missing"] {
		t.Fatalf("direct path lead-as-sale %v auto %v", direct.leadAsSale, direct.autoSale)
	}
	if !direct.upsell["cpl"] || direct.upsell["cpa"] {
		t.Fatalf("direct path upsell answers %v", direct.upsell)
	}

	cs.set(store.ConversionResult{GroupID: "g1"}, nil)
	if n := drain(d); n != 1 {
		t.Fatalf("drained %d segments, want 1", n)
	}
	replayed := answersOf(cs.calls[len(cs.calls)-1])
	for _, id := range []string{"cpl", "auto", "cpa", "cpc", "none", "missing"} {
		if direct.leadAsSale[id] != replayed.leadAsSale[id] || direct.autoSale[id] != replayed.autoSale[id] || direct.upsell[id] != replayed.upsell[id] || direct.reserve[id] != replayed.reserve[id] {
			t.Errorf("offer %s: direct %v/%v/%v, queued %v/%v/%v", id,
				direct.leadAsSale[id], direct.upsell[id], direct.reserve[id],
				replayed.leadAsSale[id], replayed.upsell[id], replayed.reserve[id])
		}
	}

	spooled := newSpooledPostback(parsePostback(url.Values{"subid": {"abc"}, "status": {"lead"}}), url.Values{}, time.Now())
	if got := answersOf(spooled.storeIn(d)); !got.leadAsSale["cpl"] || got.leadAsSale["cpa"] {
		t.Fatalf("storeIn lead-as-sale answers %v", got.leadAsSale)
	}
	if in := spooled.storeIn(nil); in.LeadAsSale == nil || in.LeadAsSale("cpl") {
		t.Fatal("storeIn on a nil engine must answer false")
	}
}

// TestEffectiveStatus checks the status that follows a stored conversion: the store's, else the postback's.
func TestEffectiveStatus(t *testing.T) {
	if got := effectiveStatus(store.ConversionResult{Status: "sale"}, "lead"); got != "sale" {
		t.Errorf("substituted sale = %q", got)
	}
	if got := effectiveStatus(store.ConversionResult{}, "lead"); got != "lead" {
		t.Errorf("a store that sets no status = %q, want the postback's", got)
	}
}

// cplTemplates is a campaign with one outbound template on lead and one on sale.
func cplTemplates() *config.Groups {
	return config.NewGroups(&config.Group{
		ID: "g1", Status: true,
		Postbacks: []config.OutboundPostback{
			{URL: "https://pb.example/lead?cid={subid}&st={status}", Method: "GET", Statuses: []string{"lead"}},
			{URL: "https://pb.example/sale?cid={subid}&st={status}", Method: "GET", Statuses: []string{"sale"}},
		},
	})
}

// TestCPLLeadFiresSaleTemplateOnly checks that a lead the store recorded as a sale sends the sale template with the
// macro {status} equal to sale, never the lead template, while the journal keeps the status the network sent.
func TestCPLLeadFiresSaleTemplateOnly(t *testing.T) {
	cs := &fakeConv{res: store.ConversionResult{GroupID: "g1", Fresh: true, Status: "sale"}}
	d := journalEnv(t, cs)
	d.groups = cplTemplates()
	if rec := sendPostback(d, "/postback?subid=abc&status=lead&payout=2"); rec.Code != 200 {
		t.Fatalf("answer %d", rec.Code)
	}
	if len(d.outbound) != 1 {
		t.Fatalf("queued %d outbound jobs, want the sale template only", len(d.outbound))
	}
	job := <-d.outbound
	if job.Status != "sale" || job.URL != "https://pb.example/sale?cid=abc&st=sale" {
		t.Fatalf("job %+v, want the sale template with status sale", job)
	}
	rows := closeJournal(t, d, cs)
	if len(rows) != 1 || rows[0].Status != "lead" {
		t.Fatalf("journal %+v, want one line with the status the network sent", rows)
	}
}

// TestLeadStillFiresLeadTemplate checks the old behaviour: a store that reports no status, and a lead that stays a
// lead, send the lead template.
func TestLeadStillFiresLeadTemplate(t *testing.T) {
	for name, res := range map[string]store.ConversionResult{
		"no status":    {GroupID: "g1", Fresh: true},
		"stays a lead": {GroupID: "g1", Fresh: true, Status: "lead"},
	} {
		cs := &fakeConv{res: res}
		d := queueEnv(t, cs)
		d.groups = cplTemplates()
		if rec := sendPostback(d, "/postback?subid=abc&status=lead"); rec.Code != 200 {
			t.Fatalf("%s: answer %d", name, rec.Code)
		}
		if len(d.outbound) != 1 {
			t.Fatalf("%s: queued %d, want the lead template", name, len(d.outbound))
		}
		if job := <-d.outbound; job.Status != "lead" || job.URL != "https://pb.example/lead?cid=abc&st=lead" {
			t.Fatalf("%s: job %+v", name, job)
		}
	}
}

// TestCPLQueuedLeadFiresSaleTemplate checks the same through the disk queue: after a failure the replay of a lead
// the store records as a sale sends the sale template.
func TestCPLQueuedLeadFiresSaleTemplate(t *testing.T) {
	cs := &fakeConv{err: errors.New("boom")}
	d := queueEnv(t, cs)
	d.groups = cplTemplates()
	if rec := sendPostback(d, "/postback?subid=abc&status=lead"); rec.Code != 200 {
		t.Fatalf("answer %d", rec.Code)
	}
	cs.set(store.ConversionResult{GroupID: "g1", Fresh: true, Status: "sale"}, nil)
	if n := drain(d); n != 1 {
		t.Fatalf("drained %d, want 1", n)
	}
	if len(d.outbound) != 1 {
		t.Fatalf("queued %d, want the sale template only", len(d.outbound))
	}
	if job := <-d.outbound; job.Status != "sale" || job.URL != "https://pb.example/sale?cid=abc&st=sale" {
		t.Fatalf("job %+v", job)
	}
}

// TestCPLAutoSaleOutbound checks that a lead which also stored a sale queues the lead template and the sale
// template, and the sale job carries the auto-sale mark. The journal line of the inbound postback does too.
func TestCPLAutoSaleOutbound(t *testing.T) {
	cs := &fakeConv{res: store.ConversionResult{GroupID: "g1", Fresh: true, Status: "lead", Profit: 10, AutoSale: true, AutoFresh: true, AutoProfit: 10}}
	d := journalEnv(t, cs)
	d.groups = cplTemplates()
	if rec := sendPostback(d, "/postback?subid=abc&status=lead&payout=10"); rec.Code != 200 {
		t.Fatalf("answer %d", rec.Code)
	}
	if len(d.outbound) != 2 {
		t.Fatalf("queued %d outbound jobs, want the lead and the sale", len(d.outbound))
	}
	lead, sale := <-d.outbound, <-d.outbound
	if lead.Status != "lead" || lead.Auto || sale.Status != "sale" || !sale.Auto || sale.Payout != 10 {
		t.Fatalf("jobs lead %+v sale %+v, want an ordinary lead and a marked sale of 10", lead, sale)
	}
	rows := closeJournal(t, d, cs)
	if len(rows) != 1 || rows[0].Status != "lead" || rows[0].AutoSale != 1 {
		t.Fatalf("journal %+v, want the inbound lead marked", rows)
	}
}

package config

import "testing"

// TestOfferPayoutKind checks the payout type of an offer: an empty or unknown model is cpa,
// cpc and cpl are read without case and spaces, and only cpl records a lead as a sale.
func TestOfferPayoutKind(t *testing.T) {
	cases := []struct {
		model string
		kind  string
		lead  bool
	}{
		{"", PayoutCPA, false},
		{"cpa", PayoutCPA, false},
		{"cpc", PayoutCPC, false},
		{"cpl", PayoutCPL, true},
		{" CPL ", PayoutCPL, true},
		{"Cpc", PayoutCPC, false},
		{"revshare", PayoutCPA, false},
	}
	for _, c := range cases {
		o := Offer{PayoutModel: c.model}
		if got := o.PayoutKind(); got != c.kind {
			t.Errorf("PayoutKind(%q) = %q, want %q", c.model, got, c.kind)
		}
		if got := o.LeadAsSale(); got != c.lead {
			t.Errorf("LeadAsSale(%q) = %v, want %v", c.model, got, c.lead)
		}
		if o.AutoSale() {
			t.Errorf("AutoSale(%q) = true, want false without the switch", c.model)
		}
	}
	on := Offer{PayoutModel: "cpl", CplAutoSale: true}
	if on.LeadAsSale() || !on.AutoSale() {
		t.Fatalf("cpl with the switch: LeadAsSale %v AutoSale %v, want false true", on.LeadAsSale(), on.AutoSale())
	}
	if (Offer{PayoutModel: "cpa", CplAutoSale: true}).AutoSale() {
		t.Fatal("the switch on a non-cpl offer must not add a sale")
	}
}

// TestOfferCPLMoney checks that cpl moves money like cpa: no revenue on the click and the
// reserve payout of the postback parameter tick, while cpc keeps the click revenue and no reserve.
func TestOfferCPLMoney(t *testing.T) {
	cpl := Offer{PayoutModel: "cpl", Payout: 7, PayoutCurrency: "USD", PayoutParam: true}
	if _, ok := cpl.ClickRevenue(); ok {
		t.Error("cpl must not write revenue on the click")
	}
	if v, ok := cpl.ReservePayout(); !ok || v != 7 {
		t.Errorf("cpl reserve = %v %v, want 7 true", v, ok)
	}
	cpa := Offer{PayoutModel: "cpa", Payout: 7, PayoutCurrency: "USD", PayoutParam: true}
	cv, cok := cpl.ReservePayout()
	av, aok := cpa.ReservePayout()
	if cv != av || cok != aok {
		t.Errorf("cpl reserve %v %v differs from cpa %v %v", cv, cok, av, aok)
	}
	cpc := Offer{PayoutModel: "cpc", Payout: 7, PayoutCurrency: "USD", PayoutParam: true}
	if v, ok := cpc.ClickRevenue(); !ok || v != 7 {
		t.Errorf("cpc click revenue = %v %v, want 7 true", v, ok)
	}
	if _, ok := cpc.ReservePayout(); ok {
		t.Error("cpc must not give a reserve payout")
	}
}

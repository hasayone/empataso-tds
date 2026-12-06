package admin

import "github.com/hasayone/empataso-tds/internal/config"

// maskOfferPayout clears the payout amount, currency, model, the payout-parameter
// flag and the CPL auto-sale flag of o when the profit group is hidden for v, so the
// offer carries nothing that states how it is paid. o is a copy owned by the caller.
// It does nothing when profit is visible. An administrator is never treated as hidden.
func maskOfferPayout(v viewer, o *config.Offer) {
	if fieldHidden(v, "profit") {
		o.Payout = 0
		o.PayoutCurrency = ""
		o.PayoutModel = ""
		o.PayoutParam = false
		o.CplAutoSale = false
	}
}

// keepOfferPayout restores the stored payout amount, currency, model, the
// payout-parameter flag and the CPL auto-sale flag into o when the profit group
// is hidden for v, because the caller never saw them and cannot have meant to
// change them. old is the stored offer, nil for a new offer: those fields of a
// new offer then stay empty, and an empty model is accepted by validOfferPayoutModel.
// A model other than cpl drops the auto-sale flag. It does nothing when profit is visible.
func keepOfferPayout(v viewer, o *config.Offer, old *config.Offer) {
	if !fieldHidden(v, "profit") {
		return
	}
	o.Payout, o.PayoutCurrency, o.PayoutModel, o.PayoutParam = 0, "", "", false
	o.CplAutoSale = false
	if old != nil {
		o.Payout, o.PayoutCurrency = old.Payout, old.PayoutCurrency
		o.PayoutModel, o.PayoutParam = old.PayoutModel, old.PayoutParam
		o.CplAutoSale = old.CplAutoSale
	}
	if o.PayoutKind() != config.PayoutCPL {
		o.CplAutoSale = false
	}
}

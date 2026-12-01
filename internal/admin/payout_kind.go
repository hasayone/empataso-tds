package admin

import (
	"context"
	"strings"

	"github.com/hasayone/empataso-tds/internal/store"
)

// payoutKinds maps an offer id to the payout type of that offer in the catalog.
// ctx carries the request. The value is CPA, CPC or CPL; an offer without a
// payout model is CPA. A missing offer store, an empty catalog and a list error
// give a nil map, so every payout type cell stays empty. It does not fail.
func (s *Server) payoutKinds(ctx context.Context) map[string]string {
	list, err := s.offerList(ctx)
	if err != nil || len(list) == 0 {
		return nil
	}
	out := make(map[string]string, len(list))
	for _, o := range list {
		out[o.ID] = strings.ToUpper(o.PayoutKind())
	}
	return out
}

// fillSlicePayoutKinds sets PayoutKind of report rows from kinds, keyed by the offer id.
// rows is changed in place. A row without an offer, or with an offer that is not in
// kinds, keeps an empty value. It does not fail.
func fillSlicePayoutKinds(rows []store.SliceRow, kinds map[string]string) {
	for i := range rows {
		rows[i].PayoutKind = kinds[rows[i].Offer]
	}
}

// fillLogPayoutKinds sets PayoutKind of click journal rows from kinds, keyed by the offer id.
// rows is changed in place. A row without an offer, or with an offer that is not in
// kinds, keeps an empty value. It does not fail.
func fillLogPayoutKinds(rows []store.LogRow, kinds map[string]string) {
	for i := range rows {
		rows[i].PayoutKind = kinds[rows[i].OfferID]
	}
}

// fillPostbackPayoutKinds sets PayoutKind of conversion journal rows from kinds, keyed by the offer id.
// rows is changed in place. A row without an offer, or with an offer that is not in
// kinds, keeps an empty value. It does not fail.
func fillPostbackPayoutKinds(rows []store.PostbackRow, kinds map[string]string) {
	for i := range rows {
		rows[i].PayoutKind = kinds[rows[i].Offer]
	}
}

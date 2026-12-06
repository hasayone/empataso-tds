package admin

import (
	"context"
	"strings"
	"time"
)

// MultiCabinetDriver is a driver without a balance method whose statistics and offers of several
// cabinets of one network can be put together. Without a balance the extra cabinets of a network
// have nothing else to feed, so a driver that implements this reads them for statistics and offers.
// MergeStats adds the report rows of the cabinets that share a caption. MergeOffers joins the lists.
// Both return a new slice and never fail.
type MultiCabinetDriver interface {
	MergeStats(parts [][]StatRow) []StatRow
	MergeOffers(parts [][]OfferRow) []OfferRow
}

// partnerReadCreds lists the cabinets whose statistics and offers one call reads for set.
// d is the engine. The first cabinet is always listed. The extra cabinets follow, in the saved order,
// only for an engine without a balance that is a MultiCabinetDriver; an extra cabinet without a token,
// without a usable address or without the login the engine needs is skipped.
// It returns at least one Creds and never fails.
func partnerReadCreds(d Driver, set partnerSettings) []Creds {
	out := []Creds{set.creds()}
	spec := d.Spec()
	if _, ok := d.(MultiCabinetDriver); !ok || spec.Balance {
		return out
	}
	for _, c := range set.Cabinets {
		base := c.BaseURL
		if base == "" {
			base = set.BaseURL
		}
		if c.Token == "" || !partnerAddressReady(spec, set.Site, base) {
			continue
		}
		if spec.NeedsLogin && strings.TrimSpace(c.Login) == "" {
			continue
		}
		out = append(out, Creds{Token: c.Token, Login: c.Login, Site: set.Site, BaseURL: base})
	}
	return out
}

// partnerFetchStats loads the statistics of every readable cabinet of set and puts them together.
// ctx cancels the calls. slice is the statistics slice, empty for an engine without slices.
// from and to are the inclusive days. With one cabinet the rows are the driver's own.
// It returns ErrNoMethod when d has no statistics method, and the first error of a cabinet otherwise.
func partnerFetchStats(ctx context.Context, d Driver, set partnerSettings, slice string, from, to time.Time) ([]StatRow, error) {
	creds := partnerReadCreds(d, set)
	parts := make([][]StatRow, 0, len(creds))
	for _, c := range creds {
		var rows []StatRow
		var err error
		if ms, multi := d.(StatsSliceDriver); multi && slice != "" {
			rows, err = ms.FetchStatsSlice(ctx, c, slice, from, to)
		} else if sd, ok := d.(StatsDriver); ok {
			rows, err = sd.FetchStats(ctx, c, from, to)
		} else {
			return nil, ErrNoMethod
		}
		if err != nil {
			return nil, err
		}
		parts = append(parts, rows)
	}
	if len(parts) == 1 {
		return parts[0], nil
	}
	return d.(MultiCabinetDriver).MergeStats(parts), nil
}

// partnerFetchOffers loads the offer list of every readable cabinet of set and joins the lists.
// ctx cancels the calls. With one cabinet the rows are the driver's own.
// It returns ErrNoMethod when d has no offers method, and the first error of a cabinet otherwise.
func partnerFetchOffers(ctx context.Context, d Driver, set partnerSettings) ([]OfferRow, error) {
	od, ok := d.(OffersDriver)
	if !ok {
		return nil, ErrNoMethod
	}
	creds := partnerReadCreds(d, set)
	parts := make([][]OfferRow, 0, len(creds))
	for _, c := range creds {
		rows, err := od.FetchOffers(ctx, c)
		if err != nil {
			return nil, err
		}
		parts = append(parts, rows)
	}
	if len(parts) == 1 {
		return parts[0], nil
	}
	return d.(MultiCabinetDriver).MergeOffers(parts), nil
}

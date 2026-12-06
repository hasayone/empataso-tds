package admin

import (
	"context"
	"errors"
	"strings"
	"time"
)

// partnerSyncOne reads what the driver of network id can return and stores one snapshot.
// Balance and offers run on every sync; statistics and conversions use the rolling seven-day
// window and refresh at most once per UTC day. ErrPartnerAuth stops immediately with auth_error.
// LGaming also probes each cabinet key here, at most once per 30 days. There is no second poller.
func (s *Server) partnerSyncOne(ctx context.Context, id string) {
	p := &s.partners
	p.mu.RLock()
	set := p.settings[id]
	prev := p.snaps[id]
	p.mu.RUnlock()
	if !s.partnerSyncActive(id, set) {
		return
	}
	d, ok := driverByID(set.DriverID)
	if !ok {
		return
	}
	spec := d.Spec()
	creds := set.creds()
	now := s.partnerNow()
	today := now.UTC().Truncate(24 * time.Hour)
	todayKey := today.Format("2006-01-02")
	weekFrom, weekTo := partnerWeekPeriod(today)
	weekFromKey, weekToKey := weekFrom.Format("2006-01-02"), weekTo.Format("2006-01-02")

	snap := prev
	snap.FetchedAt = now
	runWeek := prev.WeekSynced != todayKey

	var (
		gotOK         bool
		last          error
		balanceTried  bool
		balanceFailed error
	)
	if set.DriverID == lgamingID {
		probedOK, stop := s.lgamingRefreshKeys(ctx, id, set, d, now, prev)
		if stop {
			return
		}
		if probedOK {
			gotOK = true
		}
	}

	if spec.Balance && set.showBalance() {
		balanceTried = true
		if !s.partnerSyncActive(id, set) {
			return
		}
		cctx, cancel := context.WithTimeout(ctx, partnersFetchTimeout)
		bal, err := d.FetchBalance(cctx, creds)
		cancel()
		if ctx.Err() != nil {
			return
		}
		if errors.Is(err, ErrPartnerAuth) {
			auth := partnerAuthSnap(prev, now, err, set.Token)
			extra, aborted := s.partnerExtraSnaps(ctx, d, set, prev.Cabinets)
			if aborted {
				return
			}
			auth.Cabinets = extra
			s.partnerSyncFinish(id, set, now, auth)
			return
		}
		if err != nil {
			balanceFailed, last = err, err
		} else {
			snap.Balance, snap.Hold, snap.Available = bal.Balance, bal.Hold, bal.Available
			snap.OKAt = now
			gotOK = true
		}
		extra, aborted := s.partnerExtraSnaps(ctx, d, set, prev.Cabinets)
		if aborted {
			return
		}
		snap.Cabinets = extra
	}
	if runWeek && spec.Stats {
		if !s.partnerSyncActive(id, set) {
			return
		}
		cctx, cancel := context.WithTimeout(ctx, partnersFetchTimeout)
		slice := ""
		if _, multi := d.(StatsSliceDriver); multi && len(spec.StatsSlices) > 0 {
			slice = spec.StatsSlices[0]
		}
		stats, err := partnerFetchStats(cctx, d, set, slice, weekFrom, weekTo)
		cancel()
		if ctx.Err() != nil {
			return
		}
		if errors.Is(err, ErrPartnerAuth) {
			if set.DriverID == lgamingID {
				s.partnerMarkKey(id, "", set.Token, time.Time{}, true)
			}
			s.partnerSyncFinish(id, set, now, partnerAuthSnap(prev, now, err, set.Token))
			return
		}
		if err != nil {
			last = err
		} else {
			snap.WeekFrom, snap.WeekTo = weekFromKey, weekToKey
			snap.WeekStats = stats
			snap.WeekSynced = todayKey
			gotOK = true
			if set.DriverID == lgamingID {
				s.partnerMarkKey(id, "", set.Token, now, false)
			}
		}
	}
	if runWeek && spec.Conversions {
		if cd, ok := d.(ConversionsDriver); ok {
			if !s.partnerSyncActive(id, set) {
				return
			}
			cctx, cancel := context.WithTimeout(ctx, partnersFetchTimeout)
			convs, err := cd.FetchConversions(cctx, creds, weekFrom, weekTo)
			cancel()
			if ctx.Err() != nil {
				return
			}
			if errors.Is(err, ErrPartnerAuth) {
				s.partnerSyncFinish(id, set, now, partnerAuthSnap(prev, now, err, set.Token))
				return
			}
			if err != nil {
				last = err
			} else {
				snap.WeekFrom, snap.WeekTo = weekFromKey, weekToKey
				snap.WeekConversions = convs
				snap.WeekSynced = todayKey
				gotOK = true
			}
		}
	}
	if spec.Offers {
		if _, ok := d.(OffersDriver); ok {
			if !s.partnerSyncActive(id, set) {
				return
			}
			cctx, cancel := context.WithTimeout(ctx, partnersFetchTimeout)
			offers, err := partnerFetchOffers(cctx, d, set)
			cancel()
			if ctx.Err() != nil {
				return
			}
			if errors.Is(err, ErrPartnerAuth) {
				s.partnerSyncFinish(id, set, now, partnerAuthSnap(prev, now, err, set.Token))
				return
			}
			if err != nil {
				last = err
			} else {
				snap.TodayOffers = offers
				snap.TodayDate = todayKey
				gotOK = true
			}
		}
	}

	switch {
	case balanceTried && balanceFailed != nil:
		snap.Status = partnerFailStatus(balanceFailed)
		snap.Error = partnerErrText(balanceFailed, set.Token)
	case balanceTried:
		snap.Status, snap.Error = partnerOK, ""
		if snap.OKAt.IsZero() {
			snap.OKAt = now
		}
	case gotOK:
		snap.Status, snap.Error = partnerOK, ""
		if snap.OKAt.IsZero() {
			snap.OKAt = now
		}
	default:
		snap.Status = partnerStale
		if last != nil {
			snap.Status = partnerFailStatus(last)
			snap.Error = partnerErrText(last, set.Token)
		}
		if !prev.hasData() && runWeek {
			snap.WeekStats, snap.WeekConversions, snap.TodayOffers = nil, nil, nil
		}
	}
	s.partnerSyncFinish(id, set, now, snap)
}

// partnerAuthSnap builds a snapshot for ErrPartnerAuth that keeps prior balance and weekly data.
func partnerAuthSnap(prev partnerSnap, now time.Time, err error, token string) partnerSnap {
	return partnerSnap{
		FetchedAt: now, Status: partnerAuthError, Error: partnerErrText(err, token),
		Balance: prev.Balance, Hold: prev.Hold, Available: prev.Available, OKAt: prev.OKAt,
		TodayDate: prev.TodayDate, TodayOffers: prev.TodayOffers,
		WeekFrom: prev.WeekFrom, WeekTo: prev.WeekTo, WeekSynced: prev.WeekSynced,
		WeekStats: prev.WeekStats, WeekConversions: prev.WeekConversions,
	}
}

// partnerExtraSnaps reads the balance of each extra cabinet of set.
// d is the engine and prev the snaps already stored. A cabinet without a token or a usable
// address is skipped. An error keeps the previous amounts of that cabinet and does not write zeros.
// aborted is true when ctx is done; the caller then stores nothing. Engines without a balance
// method are not called. The maps are amounts by currency, not a rate.
func (s *Server) partnerExtraSnaps(ctx context.Context, d Driver, set partnerSettings, prev []partnerCabinetSnap) (out []partnerCabinetSnap, aborted bool) {
	spec := d.Spec()
	if !spec.Balance || !set.showBalance() || len(set.Cabinets) == 0 {
		return nil, false
	}
	old := make(map[string]partnerCabinetSnap, len(prev))
	for _, c := range prev {
		old[c.ID] = c
	}
	for _, c := range set.Cabinets {
		if ctx.Err() != nil {
			return out, true
		}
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
		creds := Creds{Token: c.Token, Login: c.Login, Site: set.Site, BaseURL: base}
		cctx, cancel := context.WithTimeout(ctx, partnersFetchTimeout)
		bal, err := d.FetchBalance(cctx, creds)
		cancel()
		if ctx.Err() != nil {
			return out, true
		}
		one := partnerCabinetSnap{ID: c.ID}
		if prevOne, ok := old[c.ID]; ok {
			one = prevOne
			one.ID = c.ID
		}
		if err != nil {
			one.Status = partnerFailStatus(err)
			one.Error = partnerErrText(err, c.Token)
		} else {
			one.Balance, one.Hold, one.Available = bal.Balance, bal.Hold, bal.Available
			one.OKAt = s.partnerNow()
			one.Status, one.Error = partnerOK, ""
		}
		out = append(out, one)
	}
	return out, false
}

// partnerSyncActive reports whether sync for id may still run: settings match set and polling is allowed.
func (s *Server) partnerSyncActive(id string, set partnerSettings) bool {
	p := &s.partners
	p.mu.RLock()
	defer p.mu.RUnlock()
	cur := p.settings[id]
	if cur.DriverID != set.DriverID || cur.Site != set.Site || cur.BaseURL != set.BaseURL || cur.Token != set.Token || cur.Login != set.Login || !cur.enabled() || !partnerCabinetsSame(cur.Cabinets, set.Cabinets) {
		return false
	}
	return s.partnerPollable(cur)
}

// partnerSyncFinish stores snap for network id when settings still match set.
func (s *Server) partnerSyncFinish(id string, set partnerSettings, now time.Time, snap partnerSnap) {
	p := &s.partners
	p.mu.Lock()
	defer p.mu.Unlock()
	cur := p.settings[id]
	if cur.DriverID != set.DriverID || cur.Site != set.Site || cur.BaseURL != set.BaseURL || cur.Token != set.Token || cur.Login != set.Login || !cur.enabled() || !partnerCabinetsSame(cur.Cabinets, set.Cabinets) {
		return
	}
	if snap.FetchedAt.IsZero() {
		snap.FetchedAt = now
	}
	p.snaps[id] = partnerSnapMigrated(snap)
	if werr := writePartnerFile(s.cfg.PartnerBalanceFile, p.snaps); werr != nil {
		s.logWarn("partners: balance file was not saved")
	}
	if snap.Status == partnerAuthError || snap.Status == partnerFormatChange || snap.Status == partnerPlatformError || (snap.Status == partnerStale && snap.Error != "") {
		s.logWarn("partners: sync failed", "network", id, "driver", set.DriverID, "status", snap.Status)
	}
}
package admin

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/hasayone/empataso-tds/internal/config"
)

// partnerTokenRe is the shape of an accepted partner API key; partnerSlugRe of a network template slug.
var (
	partnerTokenRe = regexp.MustCompile(`^[\x21-\x7e]{1,512}$`)
	partnerSlugRe  = regexp.MustCompile(`^[a-z0-9-]{0,80}$`)
)

// registerPartners mounts the partners routes. They sit in the integrations section
// and carry the cookie flag, so an API key cannot call them. Writing a partner
// (PUT) is reserved for an administrator. Reading totals needs the balance capability.
// s is the server and mux receives the routes.
func registerPartners(s *Server, mux *http.ServeMux) {
	s.handle(mux, "GET /api/partner-drivers", http.HandlerFunc(s.handlePartnerDrivers))
	s.handle(mux, "GET /api/partners", http.HandlerFunc(s.handlePartnersGet))
	s.handle(mux, "GET /api/partners/totals", http.HandlerFunc(s.handlePartnersTotals))
	s.handle(mux, "PUT /api/partners/{id}", http.HandlerFunc(s.handlePartnerPut))
	s.handle(mux, "GET /api/partners/{id}/stats", http.HandlerFunc(s.handlePartnerStats))
	s.handle(mux, "GET /api/partners/{id}/conversions", http.HandlerFunc(s.handlePartnerConversions))
	s.handle(mux, "GET /api/partners/{id}/offers", http.HandlerFunc(s.handlePartnerOffers))
	s.handle(mux, "GET /api/partners/{id}/balance", http.HandlerFunc(s.handlePartnerBalance))
}

// handlePartnerDrivers answers with the specs of the registered drivers, sorted by title.
func (s *Server) handlePartnerDrivers(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, Drivers())
}

// handlePartnersGet answers with one row per network the caller may see, in catalog order.
// A row holds the driver, its abilities, the status and the last balance; never a token or a login.
// It answers 500 "read error" when networks.json cannot be read.
func (s *Server) handlePartnersGet(w http.ResponseWriter, r *http.Request) {
	nets, err := s.partnerNetworks(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "read error")
		return
	}
	nets = s.visiblePartnerNets(r.Context(), nets)
	now := s.partnerNow()
	sess := sessionFrom(r.Context())
	s.partners.mu.RLock()
	rows := make([]partnerRow, 0, len(nets))
	for _, n := range nets {
		rows = append(rows, s.partnerRowForViewer(sess, s.partnerRowFor(n, now)))
	}
	s.partners.mu.RUnlock()
	writeJSON(w, http.StatusOK, rows)
}

// handlePartnersTotals answers with balance, hold and available summed in USD across connected
// networks the caller may see. Currencies without a Frankfurter rate are omitted from the sums and
// listed in missing_currencies. A kind with nothing converted is JSON null, not zero. When the rate
// feed is down, USD still sums at rate 1 and every other currency is missing; the call stays 200.
// A hidden profit answers with null sums: the footer is money.
func (s *Server) handlePartnersTotals(w http.ResponseWriter, r *http.Request) {
	if s.hidesProfit(sessionFrom(r.Context())) {
		writeJSON(w, http.StatusOK, partnerTotalsUSD{})
		return
	}
	nets, err := s.partnerNetworks(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "read error")
		return
	}
	nets = s.visiblePartnerNets(r.Context(), nets)
	s.partners.mu.RLock()
	balance, hold, available := s.partnerAmountMaps(nets)
	s.partners.mu.RUnlock()
	toUSD, date := fxRatesForTotals(r.Context())
	totals := fxTotalsInUSD(balance, hold, available, toUSD)
	writeJSON(w, http.StatusOK, partnerTotalsUSD{
		BalanceUSD:        usdPtr(totals.BalanceUSD, totals.BalanceIncluded),
		HoldUSD:           usdPtr(totals.HoldUSD, totals.HoldIncluded),
		AvailableUSD:      usdPtr(totals.AvailableUSD, totals.AvailableIncluded),
		MissingCurrencies: totals.Missing, RatesDate: date,
	})
}

// partnerNetwork finds network id in the catalog.
// found is false when it is absent or the caller of ctx may not see it, which the partner
// routes answer as 404. err is set when the catalog cannot be read.
func (s *Server) partnerNetwork(ctx context.Context, id string) (n config.AffiliateNetwork, found bool, err error) {
	nets, err := s.partnerNetworks(ctx)
	if err != nil {
		return n, false, err
	}
	for _, c := range nets {
		if c.ID == id {
			if !s.partnerVisible(ctx, c) {
				return n, false, nil
			}
			return c, true, nil
		}
	}
	return n, false, nil
}

// validPartnerLogin reports whether a login is acceptable: at most 128 bytes and no control characters.
func validPartnerLogin(v string) bool {
	if len(v) > 128 {
		return false
	}
	return !strings.ContainsFunc(v, unicode.IsControl)
}

// mergePartner applies a PUT body on top of the stored settings.
// cur is the stored record. A new or cleared engine and a new site wipe the stored token and
// login, so a key never reaches a cabinet it was not entered for. A legacy driver id (affise-q3)
// is read as its engine and site; an explicit body.Site wins over the legacy one. The site must be
// one of the sites of the engine, and an engine without sites takes none. An empty or masked token
// keeps the stored one; an empty login clears the stored one only when body.LoginSet is true.
// It returns the record to store and msg, a client message, when the body is not acceptable.
func mergePartner(cur partnerSettings, body partnerPut) (next partnerSettings, msg string) {
	next = cur
	setSite := func(site string) {
		if site != next.Site {
			next.Site, next.Token, next.Login = site, "", ""
		}
	}
	if body.DriverID != nil {
		id, legacySite := canonicalDriver(strings.TrimSpace(*body.DriverID), "")
		if id != "" {
			if _, ok := driverByID(id); !ok {
				return cur, "unknown driver_id"
			}
		}
		if id != cur.DriverID {
			next.DriverID, next.Site, next.Token, next.Login = id, "", "", ""
		}
		if legacySite != "" && body.Site == nil {
			setSite(legacySite)
		}
	}
	if body.Site != nil {
		setSite(strings.TrimSpace(*body.Site))
	}
	if body.BaseURL != nil {
		raw := strings.TrimSpace(*body.BaseURL)
		nextURL := ""
		if raw != "" {
			norm, err := partnerBaseOrigin(raw)
			if err != nil {
				return cur, "base_url is not valid"
			}
			nextURL = norm
		}
		if nextURL != next.BaseURL {
			next.BaseURL, next.Token, next.Login = nextURL, "", ""
		}
	}
	if next.BaseURL != "" && next.DriverID != "" {
		d, ok := driverByID(next.DriverID)
		if !ok || d.Spec().BaseURLMode == "" {
			if body.BaseURL != nil && strings.TrimSpace(*body.BaseURL) != "" {
				return cur, "base_url is not used"
			}
			next.BaseURL = ""
		}
	}
	if next.Site != "" {
		d, ok := driverByID(next.DriverID)
		if !ok || !d.Spec().hasSite(next.Site) {
			return cur, "site is not valid"
		}
	}
	token := strings.TrimSpace(body.Token)
	if !isKeitaroKeyMask(token) {
		if !partnerTokenRe.MatchString(token) {
			return cur, "token is not valid"
		}
		next.Token = token
	}
	switch login := strings.TrimSpace(body.Login); {
	case login != "":
		if !validPartnerLogin(login) {
			return cur, "login is not valid"
		}
		next.Login = login
	case body.LoginSet:
		next.Login = ""
	}
	if next.DriverID == "" && (next.Token != "" || next.Login != "") {
		return cur, "driver_id required for token"
	}
	if body.ShowBalance != nil {
		v := *body.ShowBalance
		next.ShowBalance = &v
	}
	if body.Enabled != nil {
		v := *body.Enabled
		next.Enabled = &v
	}
	if body.TemplateSlug != nil {
		slug := strings.TrimSpace(*body.TemplateSlug)
		if !partnerSlugRe.MatchString(slug) {
			return cur, "template_slug is not valid"
		}
		next.TemplateSlug = slug
	}
	return next, ""
}

// handlePartnerPut saves the engine, the site, the integration flag and the secrets of one network to
// the settings file with mode 0600.
// Answers: 400 for bad JSON, an unknown driver_id, a site the engine does not have, a token without a
// driver or a bad field; 404 when the network is not in the catalog; 503 when no settings file is
// configured; 500 "save error" when the file cannot be written, with the stored state unchanged.
// A new engine, site or token drops the old balance and wakes the poller; so does switching the
// integration on. Success is 200 with the row of the network. The token is never echoed or logged.
func (s *Server) handlePartnerPut(w http.ResponseWriter, r *http.Request) {
	var body partnerPut
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, partnersBody)).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "bad json")
		return
	}
	if s.cfg.PartnersFile == "" {
		writeErr(w, http.StatusServiceUnavailable, "partners settings unavailable")
		return
	}
	id := r.PathValue("id")
	n, found, err := s.partnerNetwork(r.Context(), id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "read error")
		return
	}
	if !found {
		writeErr(w, http.StatusNotFound, "not found")
		return
	}
	p := &s.partners
	p.mu.Lock()
	defer p.mu.Unlock()
	cur := p.settings[id]
	next, msg := mergePartner(cur, body)
	if msg != "" {
		writeErr(w, http.StatusBadRequest, msg)
		return
	}
	settings := maps.Clone(p.settings)
	if next == (partnerSettings{}) {
		delete(settings, id)
	} else {
		settings[id] = next
	}
	if err := writePartnerFile(s.cfg.PartnersFile, settings); err != nil {
		writeErr(w, http.StatusInternalServerError, "save error")
		return
	}
	p.settings = settings
	cabinetChanged := next.DriverID != cur.DriverID || next.Site != cur.Site || next.BaseURL != cur.BaseURL || next.Token != cur.Token || next.Login != cur.Login
	if cabinetChanged || next.enabled() != cur.enabled() {
		if _, had := p.snaps[id]; had && cabinetChanged {
			snaps := maps.Clone(p.snaps)
			delete(snaps, id)
			p.snaps = snaps
			if err := writePartnerFile(s.cfg.PartnerBalanceFile, snaps); err != nil {
				s.logWarn("partners: balance file was not saved")
			}
		}
		s.partnersKick()
	}
	s.logInfo("partners settings saved", "network", id, "driver", next.DriverID, "site", next.Site, "enabled", next.enabled())
	sess := sessionFrom(r.Context())
	writeJSON(w, http.StatusOK, s.partnerRowForViewer(sess, s.partnerRowFor(n, s.partnerNow())))
}

// parsePartnerPeriod reads the from and to query values (YYYY-MM-DD, UTC).
// An empty to is today and an empty from is six days before to. It returns the two days and a
// client message when a value is not a date, the period is reversed or wider than partnersStatsMaxDays.
func parsePartnerPeriod(fromQ, toQ string, today time.Time) (from, to time.Time, msg string) {
	const layout = "2006-01-02"
	to = today.UTC().Truncate(24 * time.Hour)
	if toQ != "" {
		t, err := time.Parse(layout, toQ)
		if err != nil {
			return from, to, "to must be YYYY-MM-DD"
		}
		to = t
	}
	from = to.AddDate(0, 0, -6)
	if fromQ != "" {
		t, err := time.Parse(layout, fromQ)
		if err != nil {
			return from, to, "from must be YYYY-MM-DD"
		}
		from = t
	}
	if from.After(to) {
		return from, to, "from is after to"
	}
	if to.Sub(from) > partnersStatsMaxDays*24*time.Hour {
		return from, to, "period is too long"
	}
	return from, to, ""
}

// handlePartnerStats returns the statistics report of one network through its driver.
// Query: from and to, YYYY-MM-DD. Answers: 404 with code no_method when the driver has no
// statistics (or the network has no driver), 404 not_found for an unknown network, 400 for a bad
// period, 409 when the integration is off, no token is saved or the engine needs a site and none is
// chosen, 502 when the partner refuses, changes its format or is unreachable. An engine without a
// statistics method is answered before any request is made. The partner error text is logged without
// secrets and not sent on. A hidden profit clears profit and money extras and leaves the
// date, the currency and every other column.
func (s *Server) handlePartnerStats(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	set, d, ok := s.partnerGate(w, r, id, func(spec DriverSpec) bool { return spec.Stats })
	if !ok {
		return
	}
	sd, isStats := d.(StatsDriver)
	if !isStats {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "no_method", "code": "no_method"})
		return
	}
	slice, msg := partnerStatsSlice(d, r.URL.Query().Get("slice"))
	if msg != "" {
		writeErr(w, http.StatusBadRequest, msg)
		return
	}
	from, to, msg := parsePartnerPeriod(r.URL.Query().Get("from"), r.URL.Query().Get("to"), s.partnerNow())
	if msg != "" {
		writeErr(w, http.StatusBadRequest, msg)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), partnersFetchTimeout)
	defer cancel()
	creds := set.creds()
	var rows []StatRow
	var err error
	if ms, multi := d.(StatsSliceDriver); multi && slice != "" {
		rows, err = ms.FetchStatsSlice(ctx, creds, slice, from, to)
	} else {
		rows, err = sd.FetchStats(ctx, creds, from, to)
	}
	if err != nil {
		partnerFail(w, s, id, set, err)
		return
	}
	if rows == nil {
		rows = []StatRow{}
	}
	if s.hidesProfit(sessionFrom(r.Context())) {
		rows = stripStatMoney(rows)
	}
	out := map[string]any{
		"network_id": id, "driver_id": set.DriverID,
		"from": from.Format("2006-01-02"), "to": to.Format("2006-01-02"), "rows": rows,
	}
	if slice != "" {
		out["slice"] = slice
	}
	writeJSON(w, http.StatusOK, out)
}

// handlePartnerBalance reads the balance of one network through its driver.
// It answers like partnerGate when the integration is off, the token is missing, the site is
// required but empty, or the engine has no balance method. A caller who is not read-only syncs
// first. A read-only caller gets the stored snapshot and does not call the partner. A failed
// live sync answers 502 with partner_status (auth_error, format_changed, platform_error, stale).
// A success answers with the maps and status ok; empty maps stay null, not zero-filled.
func (s *Server) handlePartnerBalance(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	_, _, ok := s.partnerGate(w, r, id, func(spec DriverSpec) bool { return spec.Balance })
	if !ok {
		return
	}
	sess := sessionFrom(r.Context())
	if !s.viewerFrom(r.Context()).readOnly {
		s.partnerSyncOne(r.Context(), id)
	}
	n, found, err := s.partnerNetwork(r.Context(), id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "read error")
		return
	}
	if !found {
		writeErr(w, http.StatusNotFound, "not found")
		return
	}
	row := s.partnerRowForViewer(sess, s.partnerRowFor(n, s.partnerNow()))
	switch row.Status {
	case partnerAuthError, partnerFormatChange, partnerPlatformError:
		partnerStatusHTTP(w, row.Status)
		return
	case partnerStale:
		if row.Error != "" {
			partnerStatusHTTP(w, row.Status)
			return
		}
	}
	out := map[string]any{"network_id": id, "driver_id": row.DriverID, "status": row.Status}
	if len(row.Balance) > 0 {
		out["balance"] = row.Balance
	}
	if len(row.Hold) > 0 {
		out["hold"] = row.Hold
	}
	if len(row.Available) > 0 {
		out["available"] = row.Available
	}
	if len(row.TodayOffers) > 0 {
		out["today_offers"] = row.TodayOffers
	}
	writeJSON(w, http.StatusOK, out)
}

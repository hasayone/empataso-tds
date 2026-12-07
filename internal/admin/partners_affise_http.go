package admin

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
)

// partnerGate checks that network id is configured for a partner call.
// need reports whether the driver capability is enough. On failure it writes the response.
// It returns false when the handler should stop.
func (s *Server) partnerGate(w http.ResponseWriter, r *http.Request, id string, need func(DriverSpec) bool) (partnerSettings, Driver, bool) {
	_, found, err := s.partnerNetwork(r.Context(), id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "read error")
		return partnerSettings{}, nil, false
	}
	if !found {
		writeErr(w, http.StatusNotFound, "not found")
		return partnerSettings{}, nil, false
	}
	s.partners.mu.RLock()
	set := s.partners.settings[id]
	s.partners.mu.RUnlock()
	d, ok := driverByID(set.DriverID)
	if !ok || d == nil || !need(d.Spec()) {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "no_method", "code": "no_method"})
		return partnerSettings{}, nil, false
	}
	switch {
	case !set.enabled():
		writeErr(w, http.StatusConflict, "integration disabled")
		return partnerSettings{}, nil, false
	case !partnerAddressReady(d.Spec(), set.Site, set.BaseURL):
		msg := "no site"
		if d.Spec().BaseURLMode == baseURLRequired && strings.TrimSpace(set.BaseURL) == "" {
			msg = "no base_url"
		}
		writeErr(w, http.StatusConflict, msg)
		return partnerSettings{}, nil, false
	case set.Token == "":
		writeErr(w, http.StatusConflict, "no token")
		return partnerSettings{}, nil, false
	case d.Spec().NeedsLogin && strings.TrimSpace(set.Login) == "":
		writeErr(w, http.StatusConflict, "no login")
		return partnerSettings{}, nil, false
	}
	return set, d, true
}

// partnerStatusHTTP answers 502 with partner_status in params for a stored row status.
func partnerStatusHTTP(w http.ResponseWriter, status string) {
	var msg string
	switch status {
	case partnerAuthError:
		msg = "partner refused the key"
	case partnerFormatChange:
		msg = "partner format changed"
	case partnerPlatformError:
		msg = "partner platform error"
	default:
		msg = "partner unavailable"
	}
	writeErrParams(w, http.StatusBadGateway, msg, map[string]any{"partner_status": status})
}

// partnerFail writes the usual partner upstream error for err.
func partnerFail(w http.ResponseWriter, s *Server, id string, set partnerSettings, err error) {
	s.logWarn("partners: request failed", "network", id, "driver", set.DriverID, "err", partnerErrText(err, set.Token))
	switch {
	case errors.Is(err, ErrNoMethod):
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "no_method", "code": "no_method"})
	default:
		if msg := partnerPlainMessage(err); msg != "" {
			params := map[string]any{"partner_status": partnerStale}
			if ip := partnerPlainIP(err); ip != "" {
				params["ip"] = ip
			}
			writeErrParams(w, http.StatusBadGateway, msg, params)
			return
		}
		partnerStatusHTTP(w, partnerFailStatus(err))
	}
}

// partnerPlainMessage is a short public code for a cabinet refusal that is not a changed report.
// err is the driver error. It returns empty when the refusal has no such code.
// The code has no key, login or address.
func partnerPlainMessage(err error) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	switch {
	case strings.Contains(msg, "invalid affiliate id"):
		return "invalid_affiliate_id"
	case strings.Contains(msg, "affiliate id must be numeric"):
		return "affiliate_id_numeric"
	case strings.Contains(msg, "ip not authenticated"):
		return "ip_not_authenticated"
	default:
		return ""
	}
}

// partnerPlainIP is the public address a cabinet put in a whitelist refusal.
// err is the driver error. It returns empty when the refusal names no public address.
func partnerPlainIP(err error) string {
	var ip *cellxpertIPError
	if errors.As(err, &ip) && ip != nil {
		return ip.ip
	}
	return ""
}

// handlePartnerConversions returns conversions of one network for a period.
// Query from and to, YYYY-MM-DD. Answers like handlePartnerStats; no_method when the driver has no report.
// A hidden profit clears payouts and leaves status, currency, country and the date.
func (s *Server) handlePartnerConversions(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	set, d, ok := s.partnerGate(w, r, id, func(spec DriverSpec) bool { return spec.Conversions })
	if !ok {
		return
	}
	cd, isConv := d.(ConversionsDriver)
	if !isConv {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "no_method", "code": "no_method"})
		return
	}
	from, to, msg := parsePartnerPeriod(r.URL.Query().Get("from"), r.URL.Query().Get("to"), s.partnerNow())
	if msg != "" {
		writeErr(w, http.StatusBadRequest, msg)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), partnersFetchTimeout)
	defer cancel()
	rows, err := cd.FetchConversions(ctx, set.creds(), from, to)
	if err != nil {
		partnerFail(w, s, id, set, err)
		return
	}
	if rows == nil {
		rows = []ConversionRow{}
	}
	if s.hidesProfit(sessionFrom(r.Context())) {
		rows = stripConvMoney(rows)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"network_id": id, "driver_id": set.DriverID,
		"from": from.Format("2006-01-02"), "to": to.Format("2006-01-02"), "rows": rows,
	})
}

// handlePartnerOffers returns the partner offer list of one network.
func (s *Server) handlePartnerOffers(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	set, d, ok := s.partnerGate(w, r, id, func(spec DriverSpec) bool { return spec.Offers })
	if !ok {
		return
	}
	if _, isOffers := d.(OffersDriver); !isOffers {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "no_method", "code": "no_method"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), partnersFetchTimeout)
	defer cancel()
	rows, err := partnerFetchOffers(ctx, d, set)
	if err != nil {
		partnerFail(w, s, id, set, err)
		return
	}
	if rows == nil {
		rows = []OfferRow{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"network_id": id, "driver_id": set.DriverID, "rows": rows})
}

// partnerStatsSlice checks the slice query for a statistics call.
// An empty slice is getbydate for an engine without several slices.
// A bad slice for a multi-slice engine returns a message and makes no call.
func partnerStatsSlice(d Driver, slice string) (string, string) {
	slice = strings.TrimSpace(slice)
	spec := d.Spec()
	sd, multi := d.(StatsSliceDriver)
	if multi && len(spec.StatsSlices) > 0 {
		if slice == "" {
			slice = spec.StatsSlices[0]
		}
		if !slices.Contains(sd.StatSlices(), slice) {
			return "", "unknown statistics slice"
		}
		return slice, ""
	}
	if slice != "" {
		return "", "unknown statistics slice"
	}
	return "", ""
}
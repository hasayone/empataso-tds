package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	// alanbaseID is the id of the Alanbase partner engine saved in partners.json.
	alanbaseID = "alanbase"
	// alanbaseStatsPath is the common statistics report of the partner API.
	alanbaseStatsPath = "/v1/partner/statistic/common"
	// alanbaseConversionsPath is the conversions report of the partner API.
	alanbaseConversionsPath = "/v1/partner/statistic/conversions"
	// alanbaseOffersPath is the offer list of the partner API.
	alanbaseOffersPath = "/v1/partner/offers"
	// alanbaseKeyHeader is the header the partner API requires. The key is never put in the URL.
	alanbaseKeyHeader = "API-KEY"
	// alanbaseTimezone is the zone of the date window. The admin period is UTC.
	alanbaseTimezone = "UTC"
	// alanbaseCurrency is the currency the statistics call asks the cabinet to convert to.
	// The common report has no currency of its own, and currency_code is required.
	alanbaseCurrency = "USD"
	// alanbaseStatsPage is the page size of the common report. The document caps it at 500.
	alanbaseStatsPage = 500
	// alanbaseConvPage is the page size of conversions. The document caps it at 1000.
	alanbaseConvPage = 1000
	// alanbaseOffersPage is the page size of offers. An offer carries descriptions, so the page stays small.
	alanbaseOffersPage = 50
	// alanbaseMaxPages is the most pages one call reads.
	alanbaseMaxPages = 20
	// alanbaseMaxDays is the widest period the common report documents.
	alanbaseMaxDays = 90
)

// alanbaseSites lists the Alanbase cabinets whose API host is already known.
// The title is the network name the panel matches. host is the partner API
// ({name}.api.alanbase.com), not the cabinet panel ({name}.partner.alanbase.com).
// A network that is not here still uses the address typed in the integration. No key is stored here.
var alanbaseSites = []struct{ id, title, host string }{
	{"fcp-latam", "FCP Latam", "firstclasspartners.api.alanbase.com"},
}

// alanbaseDriver reads one Alanbase partner cabinet.
// base replaces the origin. Empty means the origin in Creds.BaseURL.
// Tests set base to an httptest server. A user request never does.
type alanbaseDriver struct {
	base string
}

var (
	_ Driver            = alanbaseDriver{}
	_ StatsDriver       = alanbaseDriver{}
	_ ConversionsDriver = alanbaseDriver{}
	_ OffersDriver      = alanbaseDriver{}
)

// Spec describes Alanbase.
// The key is the API-KEY header. There is no login. A known site carries its host.
// base_url stays optional for a cabinet that is not in the list. Balance is not in the partner API.
func (alanbaseDriver) Spec() DriverSpec {
	sites := make([]DriverSite, 0, len(alanbaseSites))
	for _, s := range alanbaseSites {
		sites = append(sites, DriverSite{ID: s.id, Title: s.title, Host: s.host})
	}
	return DriverSpec{
		ID:          alanbaseID,
		Title:       "Alanbase",
		Auth:        AuthHeader,
		NeedsLogin:  false,
		Balance:     false,
		Stats:       true,
		Conversions: true,
		Offers:      true,
		Sites:       sites,
		BaseURLMode: baseURLOptional,
	}
}

// FetchBalance reports that the partner API has no balance method.
// ctx and creds are ignored. It returns a zero BalanceSnap and ErrNoMethod and makes no HTTP call.
func (alanbaseDriver) FetchBalance(context.Context, Creds) (BalanceSnap, error) {
	return BalanceSnap{}, ErrNoMethod
}

// FetchStats loads the common report grouped by day for the inclusive days from through to.
// ctx cancels the call. creds.Token is the API key. creds.BaseURL is the cabinet origin.
// creds.Login and creds.Site are not sent. Dates are YYYY-MM-DD HH:mm in UTC.
// Profit is the confirmed payout. Currency is alanbaseCurrency, the code the call asks for.
// It returns an error when the period is reversed or wider than alanbaseMaxDays, when the key or
// the origin is missing, when the report has more pages than alanbaseMaxPages (no rows are returned
// then), ErrFormat when a page is not the documented object, ErrPartnerAuth for HTTP 401 and 403,
// and a plain error otherwise. No error text holds the key or the address.
func (d alanbaseDriver) FetchStats(ctx context.Context, creds Creds, from, to time.Time) ([]StatRow, error) {
	first, last, err := alanbaseSpan(from, to)
	if err != nil {
		return nil, err
	}
	q := url.Values{}
	q.Set("group_by", "day")
	q.Set("timezone", alanbaseTimezone)
	q.Set("currency_code", alanbaseCurrency)
	q.Set("date_from", first.Format("2006-01-02")+" 00:00")
	q.Set("date_to", last.Format("2006-01-02")+" 23:59")
	q.Set("per_page", strconv.Itoa(alanbaseStatsPage))
	var out []StatRow
	err = d.eachPage(ctx, creds, alanbaseStatsPath, q, alanbaseStatsPage, func(item map[string]json.RawMessage) error {
		out = append(out, alanbaseStat(item))
		return nil
	})
	if err != nil {
		return nil, err
	}
	if out == nil {
		out = []StatRow{}
	}
	return out, nil
}

// FetchConversions loads conversions for the inclusive days from through to.
// ctx cancels the call. creds.Token is the API key. creds.BaseURL is the cabinet origin.
// creds.Login and creds.Site are not sent. The end of the last day is 23:59:59, as the document asks.
// It returns an error when the period is reversed or wider than alanbaseMaxDays, when a page is not
// the documented object or a conversion has no id, when the report has more pages than alanbaseMaxPages
// (no rows are returned then), ErrPartnerAuth for HTTP 401 and 403, and a plain error otherwise.
// No error text holds the key or the address. Email, IP and user agent from the answer are not kept.
func (d alanbaseDriver) FetchConversions(ctx context.Context, creds Creds, from, to time.Time) ([]ConversionRow, error) {
	first, last, err := alanbaseSpan(from, to)
	if err != nil {
		return nil, err
	}
	q := url.Values{}
	q.Set("timezone", alanbaseTimezone)
	q.Set("date_from", first.Format("2006-01-02")+" 00:00:00")
	q.Set("date_to", last.Format("2006-01-02")+" 23:59:59")
	q.Set("per_page", strconv.Itoa(alanbaseConvPage))
	var out []ConversionRow
	err = d.eachPage(ctx, creds, alanbaseConversionsPath, q, alanbaseConvPage, func(item map[string]json.RawMessage) error {
		row, ok := alanbaseConversion(item)
		if !ok {
			return ErrFormat
		}
		out = append(out, row)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if out == nil {
		out = []ConversionRow{}
	}
	return out, nil
}

// FetchOffers reads the offer list, page by page.
// ctx cancels the call. creds.Token is the API key. creds.BaseURL is the cabinet origin.
// creds.Login and creds.Site are not sent. Status is taken from is_avaliable.
// It returns an error when a page is not the documented object or an offer has no numeric id,
// when the list has more pages than alanbaseMaxPages (no rows are returned then), ErrPartnerAuth
// for HTTP 401 and 403, and a plain error otherwise. No error text holds the key or the address.
func (d alanbaseDriver) FetchOffers(ctx context.Context, creds Creds) ([]OfferRow, error) {
	q := url.Values{}
	q.Set("per_page", strconv.Itoa(alanbaseOffersPage))
	var out []OfferRow
	err := d.eachPage(ctx, creds, alanbaseOffersPath, q, alanbaseOffersPage, func(item map[string]json.RawMessage) error {
		row, err := alanbaseOffer(item)
		if err != nil {
			return err
		}
		out = append(out, row)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if out == nil {
		out = []OfferRow{}
	}
	return out, nil
}

// eachPage reads path page by page and calls handle for every data item.
// ctx cancels the walk. q receives page; the caller owns q and may already hold filters.
// pageSize is the per_page that was set on q. It returns the error of a call or of handle.
// It returns an error when another page is still indicated after alanbaseMaxPages.
// An empty page ends the walk.
func (d alanbaseDriver) eachPage(ctx context.Context, creds Creds, path string, q url.Values, pageSize int, handle func(map[string]json.RawMessage) error) error {
	for page := 1; page <= alanbaseMaxPages; page++ {
		q.Set("page", strconv.Itoa(page))
		raw, err := d.call(ctx, creds, path, q)
		if err != nil {
			return err
		}
		items, last, err := alanbaseData(raw)
		if err != nil {
			return err
		}
		for _, item := range items {
			if err := handle(item); err != nil {
				return err
			}
		}
		if len(items) == 0 || len(items) < pageSize || (last > 0 && page >= last) {
			return nil
		}
	}
	return errors.New("alanbase: page limit " + strconv.Itoa(alanbaseMaxPages))
}

// call performs one GET of path with q and the API key of creds.
// ctx cancels the call. The key is the API-KEY header and is not written into the URL.
// It returns the body. It returns an error when the key is empty or the origin cannot be used,
// ErrPartnerAuth for HTTP 401 and 403, and a plain error otherwise.
// No error text holds the key or the URL.
func (d alanbaseDriver) call(ctx context.Context, creds Creds, path string, q url.Values) ([]byte, error) {
	token := strings.TrimSpace(creds.Token)
	if token == "" {
		return nil, errors.New("alanbase: no key")
	}
	scheme, host, err := d.origin(creds)
	if err != nil {
		return nil, errors.New(pdrvRedact("alanbase: "+err.Error(), token))
	}
	u := url.URL{Scheme: scheme, Host: host, Path: path}
	if len(q) > 0 {
		u.RawQuery = q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, errors.New(pdrvRedact("alanbase: request not built", token))
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set(alanbaseKeyHeader, token)
	return pdrvRead(pdrvClient(d.base), req, token, "alanbase")
}

// alanbaseHost returns the fixed host of site, or empty when site is not a known cabinet.
// site is the id saved on the network. It does not return an error.
func alanbaseHost(site string) string {
	for _, s := range alanbaseSites {
		if s.id == site {
			return s.host
		}
	}
	return ""
}

// alanbaseAPIHost returns the partner API host for host.
// A panel name ending in .partner.alanbase.com is returned with the same labels and
// .api.alanbase.com. Any other host, including one that is already the API host, is unchanged.
// It does not return an error.
func alanbaseAPIHost(host string) string {
	const panel = ".partner.alanbase.com"
	h := strings.TrimSpace(host)
	if len(h) > len(panel) && strings.EqualFold(h[len(h)-len(panel):], panel) {
		return h[:len(h)-len(panel)] + ".api.alanbase.com"
	}
	return h
}

// origin resolves the scheme and host of the call.
// d.base, when set, replaces the origin for tests. Otherwise a non-empty creds.BaseURL is the
// cabinet origin, and an empty one uses the host of creds.Site from alanbaseSites.
// A panel host *.partner.alanbase.com is called as *.api.alanbase.com.
// It returns an error that does not include the origin when neither is available.
func (d alanbaseDriver) origin(creds Creds) (string, string, error) {
	if d.base != "" {
		scheme, host, err := pdrvOrigin(d.base, "")
		if err != nil {
			return "", "", errors.New("no base_url")
		}
		return scheme, host, nil
	}
	if strings.TrimSpace(creds.BaseURL) != "" {
		origin, err := partnerBaseOrigin(creds.BaseURL)
		if err != nil {
			return "", "", errors.New("no base_url")
		}
		u, err := url.Parse(origin)
		if err != nil || u.Host == "" {
			return "", "", errors.New("no base_url")
		}
		return u.Scheme, alanbaseAPIHost(u.Host), nil
	}
	host := alanbaseHost(creds.Site)
	if host == "" {
		return "", "", errors.New("no base_url")
	}
	return "https", alanbaseAPIHost(host), nil
}

// alanbaseSpan returns the inclusive UTC days of from and to.
// It returns an error when to is before from or the span is wider than alanbaseMaxDays.
func alanbaseSpan(from, to time.Time) (time.Time, time.Time, error) {
	first := from.UTC().Truncate(24 * time.Hour)
	last := to.UTC().Truncate(24 * time.Hour)
	if last.Before(first) || int(last.Sub(first).Hours()/24)+1 > alanbaseMaxDays {
		return time.Time{}, time.Time{}, errors.New("alanbase: period is too long")
	}
	return first, last, nil
}

// alanbaseData decodes the data array and the last page of one answer.
// raw is the body. last is meta.last_page, or 0 when meta has no last page.
// It returns ErrFormat when the body is not an object or data is not an array.
func alanbaseData(raw []byte) ([]map[string]json.RawMessage, int, error) {
	var env struct {
		Data json.RawMessage `json:"data"`
		Meta struct {
			LastPage int `json:"last_page"`
		} `json:"meta"`
	}
	if json.Unmarshal(raw, &env) != nil {
		return nil, 0, ErrFormat
	}
	data := bytes.TrimSpace(env.Data)
	if len(data) == 0 || data[0] != '[' {
		return nil, 0, ErrFormat
	}
	var items []map[string]json.RawMessage
	if json.Unmarshal(data, &items) != nil {
		return nil, 0, ErrFormat
	}
	return items, env.Meta.LastPage, nil
}

// alanbaseExtraKeys are the StatRow.Extra names alanbaseStat copies, in write order.
var alanbaseExtraKeys = []string{
	"clicks", "unique_clicks", "confirmed_count",
	"pending_payout", "hold_payout", "rejected_payout", "total_payout", "total_count",
}

// alanbaseStat maps one common-report object to a StatRow.
// item is one element of data. Profit is conversions.confirmed.payout, otherwise total.payout, otherwise 0.
// The date is the day group label. Currency is alanbaseCurrency.
func alanbaseStat(item map[string]json.RawMessage) StatRow {
	var groups []struct {
		Field string          `json:"group_field"`
		ID    json.RawMessage `json:"id"`
		Label string          `json:"label"`
	}
	_ = json.Unmarshal(item["group_fields"], &groups)
	date := ""
	for _, g := range groups {
		if g.Field != "day" {
			continue
		}
		date = strings.TrimSpace(g.Label)
		if date == "" {
			date, _ = rawText(g.ID)
			date = strings.TrimSpace(date)
		}
	}
	if date == "" {
		date = "—"
	}
	var conv struct {
		Confirmed struct {
			Count  json.RawMessage `json:"count"`
			Payout json.RawMessage `json:"payout"`
		} `json:"confirmed"`
		Pending struct {
			Payout json.RawMessage `json:"payout"`
		} `json:"pending"`
		Hold struct {
			Payout json.RawMessage `json:"payout"`
		} `json:"hold"`
		Rejected struct {
			Payout json.RawMessage `json:"payout"`
		} `json:"rejected"`
		Total struct {
			Count  json.RawMessage `json:"count"`
			Payout json.RawMessage `json:"payout"`
		} `json:"total"`
	}
	_ = json.Unmarshal(item["conversions"], &conv)
	profit, ok := rawText(conv.Confirmed.Payout)
	if !ok {
		profit, ok = rawText(conv.Total.Payout)
	}
	if !ok {
		profit = "0"
	}
	extra := map[string]string{}
	put := func(key string, raw json.RawMessage) {
		text, ok := rawText(raw)
		if ok && strings.TrimSpace(text) != "" {
			extra[key] = strings.TrimSpace(text)
		}
	}
	values := map[string]json.RawMessage{
		"clicks":           item["click_count"],
		"unique_clicks":    item["click_unique_count"],
		"confirmed_count":  conv.Confirmed.Count,
		"pending_payout":   conv.Pending.Payout,
		"hold_payout":      conv.Hold.Payout,
		"rejected_payout":  conv.Rejected.Payout,
		"total_payout":     conv.Total.Payout,
		"total_count":      conv.Total.Count,
	}
	for _, key := range alanbaseExtraKeys {
		put(key, values[key])
	}
	if len(extra) == 0 {
		extra = nil
	}
	return StatRow{Date: date, Currency: alanbaseCurrency, Profit: strings.TrimSpace(profit), Extra: extra}
}

// alanbaseConversion maps one conversion object to a ConversionRow.
// item is one element of data. It returns false when conversion_id is missing.
func alanbaseConversion(item map[string]json.RawMessage) (ConversionRow, bool) {
	id, ok := rawText(item["conversion_id"])
	id = strings.TrimSpace(id)
	if !ok || id == "" {
		return ConversionRow{}, false
	}
	status, _ := rawText(item["status"])
	created, _ := rawText(item["conversion_datetime"])
	payout, _ := rawText(item["payout"])
	cur, _ := rawText(item["payout_currency"])
	click, _ := rawText(item["click_id"])
	country, _ := rawText(item["country"])
	var goal struct {
		Name string `json:"name"`
		Key  string `json:"key"`
	}
	_ = json.Unmarshal(item["goal"], &goal)
	goalText := strings.TrimSpace(goal.Key)
	if goalText == "" {
		goalText = strings.TrimSpace(goal.Name)
	}
	var offer struct {
		ID   json.RawMessage `json:"id"`
		Name string          `json:"name"`
	}
	_ = json.Unmarshal(item["offer"], &offer)
	offerID, _ := rawText(offer.ID)
	return ConversionRow{
		ID: id, Status: strings.TrimSpace(status), CreatedAt: strings.TrimSpace(created),
		Currency: strings.TrimSpace(cur), Payouts: strings.TrimSpace(payout), Goal: goalText,
		OfferID: strings.TrimSpace(offerID), OfferTitle: strings.TrimSpace(offer.Name),
		Country: strings.TrimSpace(country), ClickID: strings.TrimSpace(click),
	}, true
}

// alanbaseOffer maps one offer object to an OfferRow.
// item is one element of data. It returns ErrFormat when id is missing or not an integer.
// Status is available or unavailable from is_avaliable, and empty when that field is absent.
func alanbaseOffer(item map[string]json.RawMessage) (OfferRow, error) {
	text, ok := rawText(item["id"])
	if !ok {
		return OfferRow{}, ErrFormat
	}
	id, err := strconv.Atoi(strings.TrimSpace(text))
	if err != nil {
		return OfferRow{}, ErrFormat
	}
	name, _ := rawText(item["name"])
	status := ""
	if flag, ok := rawText(item["is_avaliable"]); ok {
		switch strings.ToLower(strings.TrimSpace(flag)) {
		case "true", "1":
			status = "available"
		case "false", "0":
			status = "unavailable"
		}
	}
	return OfferRow{ID: id, Title: strings.TrimSpace(name), Status: status}, nil
}

func init() {
	RegisterDriver(alanbaseDriver{})
}

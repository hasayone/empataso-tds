package admin

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	// scaleoID is the id of the Scaleo engine. The cabinet origin comes from Creds.BaseURL.
	scaleoID = "scaleo"
	// scaleoBalancePath is the affiliate balance of the Scaleo public API.
	scaleoBalancePath = "/api/v2/affiliate/aff-billing/balances"
	// scaleoStatsPath is the affiliate statistics report with a flat row per breakdown combination.
	scaleoStatsPath = "/api/v2/affiliate/reports/statistics-flat"
	// scaleoConversionsPath is the affiliate conversions report.
	scaleoConversionsPath = "/api/v2/affiliate/reports/conversions"
	// scaleoOffersPath is the list of offers open to the affiliate.
	scaleoOffersPath = "/api/v2/affiliate/offers"

	// scaleoStatsColumns are the report columns the statistics call asks for.
	scaleoStatsColumns = "clicks,unique_clicks,cv_approved,approved_payout,cv_pending,pending_payout,cv_rejected,rejected_payout"
	// scaleoConversionColumns are the report columns the conversions call asks for.
	scaleoConversionColumns = "transaction_id,conversion_status,added_timestamp,payout,offer,goal,geo,aff_click_id"

	// scaleoReportPage is how many rows one statistics or conversions request asks for.
	scaleoReportPage = 1000
	// scaleoOffersPage is how many offers one offers request asks for. An offer carries long
	// descriptions, so the page stays small enough for the body limit.
	scaleoOffersPage = 100
	// scaleoMaxPages is the most pages one call reads.
	scaleoMaxPages = 20
)

// scaleoStatExtra are the report columns copied into StatRow.Extra under their own names.
var scaleoStatExtra = []string{
	"clicks", "unique_clicks", "cv_approved", "cv_pending", "pending_payout", "cv_rejected", "rejected_payout",
}

// scaleoSite is one Scaleo network: the id saved in partners.json, its caption and the tracking
// host of its cabinet. The host is the tracking domain of the network, not its dashboard.
type scaleoSite struct{ id, title, host string }

// scaleoSites lists the Scaleo cabinets whose API host is already known.
// The host is the tracking API host of that network. A network that is not here still uses
// the address typed in the integration.
var scaleoSites = []scaleoSite{
	{"city-affiliate", "City Affiliate", "cityaffiliate.sclapi.com"},
	{"tandem", "Tandem", "tndm.sclapi.com"},
	{"jacklead", "Jacklead", "kingspartner.sclapi.com"},
	{"snakex", "SnakeX", "snakex.sclapi.com"},
}

// scaleoDriver reads the affiliate cabinet of a Scaleo network chosen by Creds.Site.
// sites is the table of networks. base replaces the origin and is set by tests only.
type scaleoDriver struct {
	sites []scaleoSite
	base  string
}

var (
	_ Driver            = (*scaleoDriver)(nil)
	_ StatsDriver       = (*scaleoDriver)(nil)
	_ ConversionsDriver = (*scaleoDriver)(nil)
	_ OffersDriver      = (*scaleoDriver)(nil)
)

// Spec describes Scaleo: the key travels as the api-key query parameter, there is no login, and
// the engine offers balance, statistics, conversions and offers. A known site carries its host.
// base_url stays optional: an empty site is the manual cabinet address, a chosen site uses its host.
func (d *scaleoDriver) Spec() DriverSpec {
	var sites []DriverSite
	for _, s := range d.sites {
		sites = append(sites, DriverSite{ID: s.id, Title: s.title, Host: s.host})
	}
	return DriverSpec{
		ID: scaleoID, Title: "Scaleo", Auth: AuthQuery,
		Balance: true, Stats: true, Conversions: true, Offers: true,
		Sites: sites, BaseURLMode: baseURLOptional,
	}
}

// scaleoURL returns the address of path for the network creds.Site with the key and the page in
// the query. page and size zero leave the paging out.
// It returns an error when the key is empty or the site is not one of d.sites; the error holds
// neither the key nor an address.
func (d *scaleoDriver) scaleoURL(creds Creds, path string, page, size int) (string, error) {
	if creds.Token == "" {
		return "", errors.New("scaleo: no key")
	}
	scheme, host := "https", ""
	switch {
	case d.base != "":
		var err error
		if scheme, host, err = pdrvOrigin(d.base, ""); err != nil {
			return "", errors.New("scaleo: " + err.Error())
		}
	case strings.TrimSpace(creds.BaseURL) != "":
		origin, err := partnerBaseOrigin(creds.BaseURL)
		if err != nil {
			return "", errors.New("scaleo: base_url is not valid")
		}
		u, err := url.Parse(origin)
		if err != nil || u.Host == "" {
			return "", errors.New("scaleo: base_url is not valid")
		}
		scheme, host = u.Scheme, u.Host
	default:
		for _, s := range d.sites {
			if s.id == creds.Site {
				host = s.host
			}
		}
		if host == "" {
			return "", errors.New("scaleo: site is not chosen")
		}
	}
	q := url.Values{}
	q.Set("api-key", creds.Token)
	if size > 0 {
		q.Set("page", strconv.Itoa(page))
		q.Set("perPage", strconv.Itoa(size))
	}
	u := url.URL{Scheme: scheme, Host: host, Path: path, RawQuery: q.Encode()}
	return u.String(), nil
}

// call sends one request of the public API and returns the info object of the answer.
// method is GET or POST. body, when not nil, is encoded as the JSON request body. page and size
// give the page asked for, zero for an unpaged call.
// It returns ErrPartnerAuth for HTTP 401 and 403, ErrFormat when the answer is not the Scaleo
// envelope with an info object, and a plain error otherwise. No error text holds the key.
func (d *scaleoDriver) call(ctx context.Context, creds Creds, method, path string, body any, page, size int) (map[string]json.RawMessage, error) {
	rawURL, err := d.scaleoURL(creds, path, page, size)
	if err != nil {
		return nil, err
	}
	var payload []byte
	if body != nil {
		if payload, err = json.Marshal(body); err != nil {
			return nil, errors.New("scaleo: request not built")
		}
	}
	raw, err := pdrvDo(ctx, pdrvClient(d.base), method, rawURL, payload, creds.Token, "scaleo")
	if err != nil {
		return nil, err
	}
	var env struct {
		Info map[string]json.RawMessage `json:"info"`
	}
	if json.Unmarshal(raw, &env) != nil || env.Info == nil {
		return nil, ErrFormat
	}
	return env.Info, nil
}

// scaleoText returns the text of a scalar JSON value, or of the "value" field when it is an object
// such as {"id":1,"value":"Offer"}. It returns false for anything else.
func scaleoText(raw json.RawMessage) (string, bool) {
	if text, ok := rawText(raw); ok {
		return strings.TrimSpace(text), true
	}
	var obj struct {
		Value json.RawMessage `json:"value"`
	}
	if json.Unmarshal(raw, &obj) != nil {
		return "", false
	}
	text, ok := rawText(obj.Value)
	return strings.TrimSpace(text), ok
}

// scaleoAmount reads a money value that Scaleo writes as a number or as a numeric string.
// It returns false for a missing value or text that is not a finite number.
func scaleoAmount(raw json.RawMessage) (float64, bool) {
	text, ok := rawText(raw)
	if !ok {
		return 0, false
	}
	v, err := strconv.ParseFloat(strings.TrimSpace(text), 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, false
	}
	return v, true
}

// FetchBalance reads the affiliate balance. Balance is the approved balance, Hold the pending
// balance and Available the balance due, all under the default currency of the cabinet.
// It returns ErrFormat when the answer has no balance object, no currency or no approved balance.
func (d *scaleoDriver) FetchBalance(ctx context.Context, creds Creds) (BalanceSnap, error) {
	info, err := d.call(ctx, creds, "GET", scaleoBalancePath, nil, 0, 0)
	if err != nil {
		return BalanceSnap{}, err
	}
	var bal map[string]json.RawMessage
	if json.Unmarshal(info["billing-affiliate-balance"], &bal) != nil || bal == nil {
		return BalanceSnap{}, ErrFormat
	}
	cur, ok := scaleoText(bal["currency"])
	approved, okApproved := scaleoAmount(bal["approved_balance"])
	if !ok || cur == "" || !okApproved {
		return BalanceSnap{}, ErrFormat
	}
	snap := BalanceSnap{
		Balance:   map[string]float64{cur: approved},
		Hold:      map[string]float64{},
		Available: map[string]float64{},
	}
	if v, ok := scaleoAmount(bal["pending_balance"]); ok {
		snap.Hold[cur] = v
	}
	if v, ok := scaleoAmount(bal["balance_due"]); ok {
		snap.Available[cur] = v
	}
	return snap, nil
}

// scaleoRange is the request body of a report: the inclusive dates from through to as YYYY-MM-DD.
func scaleoRange(from, to time.Time) map[string]any {
	return map[string]any{"rangeFrom": from.Format("2006-01-02"), "rangeTo": to.Format("2006-01-02")}
}

// FetchStats loads one row per day and currency from from through to, inclusive dates.
// Profit is the approved payout as Scaleo wrote it. Clicks and the conversion counts are in Extra.
// It returns ErrFormat when an answer is not the report shape or a row has no approved payout,
// and an error when the report has more than scaleoMaxPages pages; then no rows are returned.
func (d *scaleoDriver) FetchStats(ctx context.Context, creds Creds, from, to time.Time) ([]StatRow, error) {
	body := scaleoRange(from, to)
	body["breakdowns"] = "day,currency"
	body["columns"] = scaleoStatsColumns
	var out []StatRow
	for page := 1; page <= scaleoMaxPages; page++ {
		info, err := d.call(ctx, creds, "POST", scaleoStatsPath, body, page, scaleoReportPage)
		if err != nil {
			return nil, err
		}
		var rep struct {
			Rows []map[string]json.RawMessage `json:"rows"`
		}
		if json.Unmarshal(info["rows"], &rep) != nil {
			return nil, ErrFormat
		}
		for _, row := range rep.Rows {
			parsed, err := scaleoStatRow(row)
			if err != nil {
				return nil, err
			}
			out = append(out, parsed)
		}
		if len(rep.Rows) < scaleoReportPage {
			return out, nil
		}
	}
	return nil, errors.New("scaleo: page limit " + strconv.Itoa(scaleoMaxPages))
}

// scaleoStatRow maps one report row to a StatRow.
// row is one element of info.rows.rows. It returns ErrFormat when approved_payout is missing.
func scaleoStatRow(row map[string]json.RawMessage) (StatRow, error) {
	profit, ok := rawText(row["approved_payout"])
	if !ok {
		return StatRow{}, ErrFormat
	}
	date, ok := scaleoText(row["date"])
	if !ok {
		date, _ = scaleoText(row["day"])
	}
	cur, _ := scaleoText(row["currency"])
	var extra map[string]string
	for _, key := range scaleoStatExtra {
		text, ok := rawText(row[key])
		if !ok {
			continue
		}
		if extra == nil {
			extra = make(map[string]string, len(scaleoStatExtra))
		}
		extra[key] = text
	}
	return StatRow{Date: date, Currency: cur, Profit: profit, Extra: extra}, nil
}

// scaleoConversion is one transaction of the conversions report.
type scaleoConversion struct {
	ID       json.RawMessage `json:"transaction_id"`
	Status   json.RawMessage `json:"conversion_status"`
	Added    json.RawMessage `json:"added_timestamp"`
	Currency json.RawMessage `json:"currency"`
	Payout   json.RawMessage `json:"payout"`
	Offer    json.RawMessage `json:"offer"`
	Goal     json.RawMessage `json:"goal"`
	Geo      struct {
		Code json.RawMessage `json:"country_code"`
	} `json:"geo"`
	ClickID json.RawMessage `json:"aff_click_id"`
}

// FetchConversions loads the conversions from from through to, inclusive dates.
// It returns ErrFormat when an answer has no transactions list or a transaction has no id,
// and an error when the report has more than scaleoMaxPages pages; then no rows are returned.
func (d *scaleoDriver) FetchConversions(ctx context.Context, creds Creds, from, to time.Time) ([]ConversionRow, error) {
	body := scaleoRange(from, to)
	body["columns"] = scaleoConversionColumns
	var out []ConversionRow
	for page := 1; page <= scaleoMaxPages; page++ {
		info, err := d.call(ctx, creds, "POST", scaleoConversionsPath, body, page, scaleoReportPage)
		if err != nil {
			return nil, err
		}
		var list []scaleoConversion
		if json.Unmarshal(info["transactions"], &list) != nil {
			return nil, ErrFormat
		}
		for _, c := range list {
			row, ok := c.row()
			if !ok {
				return nil, ErrFormat
			}
			out = append(out, row)
		}
		if len(list) < scaleoReportPage {
			return out, nil
		}
	}
	return nil, errors.New("scaleo: page limit " + strconv.Itoa(scaleoMaxPages))
}

// row maps the transaction to a ConversionRow; it returns false when the transaction has no id.
func (c scaleoConversion) row() (ConversionRow, bool) {
	id, ok := scaleoText(c.ID)
	if !ok || id == "" {
		return ConversionRow{}, false
	}
	var r ConversionRow
	r.ID = id
	r.Status, _ = scaleoText(c.Status)
	r.CreatedAt, _ = scaleoText(c.Added)
	r.Currency, _ = scaleoText(c.Currency)
	r.Payouts, _ = rawText(c.Payout)
	r.Goal, _ = scaleoText(c.Goal)
	r.Country, _ = scaleoText(c.Geo.Code)
	r.ClickID, _ = scaleoText(c.ClickID)
	var offer struct {
		ID    json.RawMessage `json:"id"`
		Value json.RawMessage `json:"value"`
	}
	if json.Unmarshal(c.Offer, &offer) == nil {
		r.OfferID, _ = rawText(offer.ID)
		r.OfferTitle, _ = rawText(offer.Value)
	}
	return r, true
}

// FetchOffers lists the offers open to the affiliate. Scaleo gives no status text, so Status is empty.
// It returns ErrFormat when an answer has no offers list or an offer has no numeric id,
// and an error when the list has more than scaleoMaxPages pages; then no rows are returned.
func (d *scaleoDriver) FetchOffers(ctx context.Context, creds Creds) ([]OfferRow, error) {
	var out []OfferRow
	for page := 1; page <= scaleoMaxPages; page++ {
		info, err := d.call(ctx, creds, "GET", scaleoOffersPath, nil, page, scaleoOffersPage)
		if err != nil {
			return nil, err
		}
		var list []struct {
			ID    json.RawMessage `json:"id"`
			Title string          `json:"title"`
		}
		if json.Unmarshal(info["offers"], &list) != nil {
			return nil, ErrFormat
		}
		for _, o := range list {
			text, _ := rawText(o.ID)
			id, err := strconv.Atoi(text)
			if err != nil {
				return nil, ErrFormat
			}
			out = append(out, OfferRow{ID: id, Title: o.Title})
		}
		if len(list) < scaleoOffersPage {
			return out, nil
		}
	}
	return nil, errors.New("scaleo: page limit " + strconv.Itoa(scaleoMaxPages))
}

func init() {
	RegisterDriver(&scaleoDriver{sites: scaleoSites})
}

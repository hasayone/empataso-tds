package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	// vortexID is the id of the Vortex engine saved in partners.json.
	vortexID = "vortex"
	// vortexHost is the only Vortex API host. The OpenAPI document is served by this host and its
	// server URL is "/", so the host is this one. Callers cannot replace it.
	vortexHost = "api.partner.vortexads.io"
	// vortexBalancePath is the current affiliate balance.
	vortexBalancePath = "/me/balance"
	// vortexReportsPath is the aggregated statistics report.
	vortexReportsPath = "/reports/"
	// vortexClicksPath is the click log. A conversion is a click that carries a conversion status
	// or a conversion time; the document has no separate conversions path.
	vortexClicksPath = "/clicks/"
	// vortexOffersPath is the offer list.
	vortexOffersPath = "/offers/"

	// vortexPageLimit is the page size of offers and clicks. The document caps it at 100.
	vortexPageLimit = 100
	// vortexReportLimit is the most report rows one statistics call asks for. The document caps
	// limit at 200 and the report has no page parameter.
	vortexReportLimit = 200
	// vortexMaxPages is the most pages one offers or conversions call reads.
	vortexMaxPages = 20
)

// vortexExtraKeys are the report fields copied into StatRow.Extra.
// payout is the profit and is not copied again.
var vortexExtraKeys = []string{
	"affiliate", "clicks", "uniqueClicks", "approvedLeads", "approvedSales",
	"holdLeads", "holdSales", "holdPayout", "crClicks", "crUniqueClicks",
	"epc", "epuClicks", "click2lead", "lead2sale",
}

// vortexDriver reads the Vortex partner cabinet.
// base replaces the origin. Empty means https:// plus vortexHost.
// Tests set base to an httptest server. A user request never does.
type vortexDriver struct {
	base string
}

var (
	_ Driver            = vortexDriver{}
	_ StatsDriver       = vortexDriver{}
	_ ConversionsDriver = vortexDriver{}
	_ OffersDriver      = vortexDriver{}
)

// Spec describes Vortex.
// The token is sent as Authorization: Bearer. There is no login and no site: one host serves the cabinet.
// Balance, statistics, conversions and offers are the methods the document describes.
func (vortexDriver) Spec() DriverSpec {
	return DriverSpec{
		ID:          vortexID,
		Title:       "Vortex",
		Auth:        AuthHeader,
		NeedsLogin:  false,
		Balance:     true,
		Stats:       true,
		Conversions: true,
		Offers:      true,
	}
}

// call performs one GET of path with q and the bearer token of creds.
// ctx cancels the call. creds.Token is the JWT. creds.Login and creds.Site are not sent.
// It returns the body. It returns an error when the token is empty or the test origin cannot be
// parsed, ErrPartnerAuth for HTTP 401 and 403, and a plain error otherwise.
// No error text holds the token or the URL.
func (d vortexDriver) call(ctx context.Context, creds Creds, path string, q url.Values) ([]byte, error) {
	if creds.Token == "" {
		return nil, errors.New("vortex: no token")
	}
	scheme, host, err := pdrvOrigin(d.base, vortexHost)
	if err != nil {
		return nil, errors.New(pdrvRedact("vortex: "+err.Error(), creds.Token))
	}
	u := url.URL{Scheme: scheme, Host: host, Path: path}
	if len(q) > 0 {
		u.RawQuery = q.Encode()
	}
	return pdrvGetBearer(ctx, pdrvClient(d.base), u.String(), creds.Token, "vortex")
}

// FetchBalance reads GET /me/balance.
// ctx cancels the call. creds.Token is the bearer JWT. creds.Login and creds.Site are ignored.
// The JSON number is the amount the document already describes as divided by 100, so it is stored
// as that number. The document gives no currency, no hold and no available amount: the amount is
// stored under an empty currency code, and Hold and Available are empty.
// It returns ErrFormat when the body is not an object with a finite numeric balance, ErrPartnerAuth
// for HTTP 401 and 403, and a plain error otherwise. No error text holds the token.
func (d vortexDriver) FetchBalance(ctx context.Context, creds Creds) (BalanceSnap, error) {
	raw, err := d.call(ctx, creds, vortexBalancePath, nil)
	if err != nil {
		return BalanceSnap{}, err
	}
	amount, err := parseVortexBalance(raw)
	if err != nil {
		return BalanceSnap{}, err
	}
	return BalanceSnap{
		Balance:   map[string]float64{"": amount},
		Hold:      map[string]float64{},
		Available: map[string]float64{},
	}, nil
}

// FetchStats loads GET /reports/ for the inclusive days from through to.
// ctx cancels the call. creds.Token is the bearer JWT. creds.Login and creds.Site are ignored.
// from and to are sent as Unix seconds from the start of the first UTC day through the end of the
// last. The report is one aggregate for that range and its rows have no date, so every row is
// labelled with that day, or with first/last when the range is longer than a day.
// Profit is the JSON text of payout. A row with a null or missing payout is skipped.
// The document names no currency, so Currency is empty.
// It returns an error when the period is reversed or wider than partnersStatsMaxDays,
// ErrFormat when the body is not a report or a payout is not a finite number, ErrPartnerAuth for
// HTTP 401 and 403, and a plain error otherwise. No error text holds the token.
func (d vortexDriver) FetchStats(ctx context.Context, creds Creds, from, to time.Time) ([]StatRow, error) {
	first, last, err := vortexSpan(from, to)
	if err != nil {
		return nil, err
	}
	q := url.Values{}
	q.Set("from", strconv.FormatInt(first.Unix(), 10))
	q.Set("to", strconv.FormatInt(last.Unix()+86399, 10))
	q.Set("limit", strconv.Itoa(vortexReportLimit))
	raw, err := d.call(ctx, creds, vortexReportsPath, q)
	if err != nil {
		return nil, err
	}
	return parseVortexReport(raw, vortexDateLabel(first, last))
}

// FetchConversions loads clicks whose conversion falls in the inclusive days from through to.
// ctx cancels the call. creds.Token is the bearer JWT. creds.Login and creds.Site are ignored.
// The call is GET /clicks/ with conversionFrom and conversionTo as Unix seconds. Pages are read
// while meta.hasNext is true, at most vortexMaxPages pages of vortexPageLimit.
// A click with neither conversionStatus nor a positive conversionTime is left out.
// It returns an error when the period is reversed or wider than partnersStatsMaxDays, when the
// report has more pages than vortexMaxPages (no rows are returned then), ErrFormat when a page is
// not the documented envelope or a kept click has no id, ErrPartnerAuth for HTTP 401 and 403, and
// a plain error otherwise. No error text holds the token.
func (d vortexDriver) FetchConversions(ctx context.Context, creds Creds, from, to time.Time) ([]ConversionRow, error) {
	first, last, err := vortexSpan(from, to)
	if err != nil {
		return nil, err
	}
	q := url.Values{}
	q.Set("conversionFrom", strconv.FormatInt(first.Unix(), 10))
	q.Set("conversionTo", strconv.FormatInt(last.Unix()+86399, 10))
	var out []ConversionRow
	err = d.eachPage(ctx, creds, vortexClicksPath, q, func(item map[string]json.RawMessage) error {
		row, keep, err := vortexConversion(item)
		if err != nil {
			return err
		}
		if keep {
			out = append(out, row)
		}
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
// ctx cancels the call. creds.Token is the bearer JWT. creds.Login and creds.Site are ignored.
// Pages are read while meta.hasNext is true, at most vortexMaxPages pages of vortexPageLimit.
// It returns id, title and status of each offer. It returns an error when the list has more pages
// than vortexMaxPages (no rows are returned then), ErrFormat when a page is not the documented
// envelope or an offer has no numeric id, ErrPartnerAuth for HTTP 401 and 403, and a plain error
// otherwise. No error text holds the token.
func (d vortexDriver) FetchOffers(ctx context.Context, creds Creds) ([]OfferRow, error) {
	var out []OfferRow
	err := d.eachPage(ctx, creds, vortexOffersPath, url.Values{}, func(item map[string]json.RawMessage) error {
		row, err := vortexOffer(item)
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

// eachPage reads path page by page and calls handle for every item.
// ctx cancels the walk. q receives page and limit; the caller owns q and may already hold filters.
// It returns the error of a call or of handle. It returns an error when hasNext is still true after
// vortexMaxPages. An empty page ends the walk even when hasNext is true.
func (d vortexDriver) eachPage(ctx context.Context, creds Creds, path string, q url.Values, handle func(map[string]json.RawMessage) error) error {
	q.Set("limit", strconv.Itoa(vortexPageLimit))
	for page := 1; page <= vortexMaxPages; page++ {
		q.Set("page", strconv.Itoa(page))
		raw, err := d.call(ctx, creds, path, q)
		if err != nil {
			return err
		}
		items, hasNext, err := parseVortexPage(raw)
		if err != nil {
			return err
		}
		for _, item := range items {
			if err := handle(item); err != nil {
				return err
			}
		}
		if !hasNext || len(items) == 0 {
			return nil
		}
	}
	return fmt.Errorf("vortex: page limit %d", vortexMaxPages)
}

// vortexSpan returns the inclusive UTC days of from and to.
// It returns an error when to is before from or the span is wider than partnersStatsMaxDays.
func vortexSpan(from, to time.Time) (first, last time.Time, err error) {
	first = from.UTC().Truncate(24 * time.Hour)
	last = to.UTC().Truncate(24 * time.Hour)
	if last.Before(first) || last.Sub(first) > partnersStatsMaxDays*24*time.Hour {
		return time.Time{}, time.Time{}, errors.New("vortex: period is too long")
	}
	return first, last, nil
}

// vortexDateLabel is the day label of a report that has no date of its own.
// A one-day range is YYYY-MM-DD. A longer range is first/last, both YYYY-MM-DD.
func vortexDateLabel(first, last time.Time) string {
	start := first.Format("2006-01-02")
	if last.Equal(first) {
		return start
	}
	return start + "/" + last.Format("2006-01-02")
}

// parseVortexBalance decodes GET /me/balance.
// raw is the body. It returns the balance number.
// It returns ErrFormat when the body is not an object with a finite numeric balance.
func parseVortexBalance(raw []byte) (float64, error) {
	var env struct {
		Balance json.RawMessage `json:"balance"`
	}
	if json.Unmarshal(raw, &env) != nil {
		return 0, ErrFormat
	}
	text, ok := vortexNumber(env.Balance)
	if !ok {
		return 0, ErrFormat
	}
	v, err := strconv.ParseFloat(text, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, ErrFormat
	}
	return v, nil
}

// parseVortexReport decodes one statistics answer.
// raw is the body. date is the label of the range that was asked for.
// It returns one StatRow per item that has a numeric payout. A null or missing payout is skipped.
// It returns ErrFormat when the body has no items array or a payout is not a finite number.
func parseVortexReport(raw []byte, date string) ([]StatRow, error) {
	items, err := vortexItemList(raw)
	if err != nil {
		return nil, err
	}
	out := make([]StatRow, 0, len(items))
	for _, item := range items {
		row, keep, err := vortexStat(item, date)
		if err != nil {
			return nil, err
		}
		if keep {
			out = append(out, row)
		}
	}
	return out, nil
}

// vortexStat maps one report object to a StatRow.
// item is one element of items. date is the label of the asked range.
// It returns keep false when payout is missing or null. It returns ErrFormat when payout is not a
// finite number. Currency is empty: the document does not name one.
func vortexStat(item map[string]json.RawMessage, date string) (StatRow, bool, error) {
	raw := bytes.TrimSpace(item["payout"])
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return StatRow{}, false, nil
	}
	profit, ok := vortexNumber(raw)
	if !ok {
		return StatRow{}, false, ErrFormat
	}
	var extra map[string]string
	for _, key := range vortexExtraKeys {
		text, ok := vortexNumber(item[key])
		if !ok {
			continue
		}
		if extra == nil {
			extra = make(map[string]string)
		}
		extra[key] = text
	}
	return StatRow{Date: date, Profit: profit, Extra: extra}, true, nil
}

// vortexConversion maps one click to a conversion row.
// item is one element of items. It returns keep false when the click has neither a conversion
// status nor a positive conversion time. It returns ErrFormat when a kept click has no id, or when
// a present payout is not a finite number.
// CreatedAt is conversionTime when it is a positive Unix second, otherwise the click time.
// Currency is empty: the document does not name one. Offer title is empty: the click has none.
func vortexConversion(item map[string]json.RawMessage) (ConversionRow, bool, error) {
	status, _ := rawText(item["conversionStatus"])
	status = strings.TrimSpace(status)
	created, hasCreated := vortexUnix(item["conversionTime"])
	if status == "" && !hasCreated {
		return ConversionRow{}, false, nil
	}
	id, ok := rawText(item["id"])
	id = strings.TrimSpace(id)
	if !ok || id == "" {
		return ConversionRow{}, false, ErrFormat
	}
	if !hasCreated {
		created, _ = vortexUnix(item["time"])
	}
	payout := ""
	raw := bytes.TrimSpace(item["payout"])
	if len(raw) > 0 && !bytes.Equal(raw, []byte("null")) {
		text, ok := vortexNumber(raw)
		if !ok {
			return ConversionRow{}, false, ErrFormat
		}
		payout = text
	}
	offer, _ := rawText(item["offer"])
	country, _ := rawText(item["country"])
	return ConversionRow{
		ID:        id,
		Status:    status,
		CreatedAt: created,
		Payouts:   payout,
		Goal:      vortexGoals(item["goals"]),
		OfferID:   strings.TrimSpace(offer),
		Country:   strings.TrimSpace(country),
		ClickID:   id,
	}, true, nil
}

// vortexOffer maps one offer object to an OfferRow.
// item is one element of items. It returns ErrFormat when id is missing or not an integer.
// Title and status are the text the document returns; an absent one is empty.
func vortexOffer(item map[string]json.RawMessage) (OfferRow, error) {
	text, ok := rawText(item["id"])
	if !ok {
		return OfferRow{}, ErrFormat
	}
	id, err := strconv.Atoi(strings.TrimSpace(text))
	if err != nil {
		return OfferRow{}, ErrFormat
	}
	title, _ := rawText(item["title"])
	status, _ := rawText(item["status"])
	return OfferRow{ID: id, Title: strings.TrimSpace(title), Status: strings.TrimSpace(status)}, nil
}

// vortexItemList decodes the items array of an answer that has no page meta.
// raw is the body. It returns ErrFormat when items is missing, null, or not an array of objects.
func vortexItemList(raw []byte) ([]map[string]json.RawMessage, error) {
	var env struct {
		Items json.RawMessage `json:"items"`
	}
	if json.Unmarshal(raw, &env) != nil {
		return nil, ErrFormat
	}
	return decodeVortexItems(env.Items)
}

// parseVortexPage decodes one page of offers or clicks.
// raw is the body. It returns the items and meta.hasNext.
// It returns ErrFormat when items is not an array of objects or meta.hasNext is absent.
func parseVortexPage(raw []byte) ([]map[string]json.RawMessage, bool, error) {
	var env struct {
		Items json.RawMessage `json:"items"`
		Meta  json.RawMessage `json:"meta"`
	}
	if json.Unmarshal(raw, &env) != nil {
		return nil, false, ErrFormat
	}
	items, err := decodeVortexItems(env.Items)
	if err != nil {
		return nil, false, err
	}
	var meta struct {
		HasNext *bool `json:"hasNext"`
	}
	if json.Unmarshal(env.Meta, &meta) != nil || meta.HasNext == nil {
		return nil, false, ErrFormat
	}
	return items, *meta.HasNext, nil
}

// decodeVortexItems decodes a JSON array of objects.
// raw is the items value. It returns ErrFormat when raw is empty, null, or not an array of objects.
func decodeVortexItems(raw json.RawMessage) ([]map[string]json.RawMessage, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || raw[0] != '[' {
		return nil, ErrFormat
	}
	var items []map[string]json.RawMessage
	if json.Unmarshal(raw, &items) != nil {
		return nil, ErrFormat
	}
	return items, nil
}

// vortexNumber reports whether raw is a finite JSON number and returns its literal text.
// raw is one encoded value. A string, object, array, bool or null is not a number:
// the document types these amounts as numbers, already divided by 100.
func vortexNumber(raw json.RawMessage) (string, bool) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return "", false
	}
	switch raw[0] {
	case '-', '0', '1', '2', '3', '4', '5', '6', '7', '8', '9':
	default:
		return "", false
	}
	text := string(raw)
	v, err := strconv.ParseFloat(text, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return "", false
	}
	return text, true
}

// vortexUnix formats a positive Unix second as RFC3339 in UTC.
// raw is one encoded value. It returns false for a missing, zero, negative or non-integer value.
func vortexUnix(raw json.RawMessage) (string, bool) {
	text, ok := rawText(raw)
	if !ok {
		return "", false
	}
	sec, err := strconv.ParseInt(strings.TrimSpace(text), 10, 64)
	if err != nil || sec <= 0 {
		return "", false
	}
	return time.Unix(sec, 0).UTC().Format(time.RFC3339), true
}

// vortexGoals joins a JSON array of strings with commas.
// raw is the goals value. It returns an empty string when raw is not an array of strings or is empty.
func vortexGoals(raw json.RawMessage) string {
	var goals []string
	if json.Unmarshal(raw, &goals) != nil || len(goals) == 0 {
		return ""
	}
	return strings.Join(goals, ",")
}

func init() {
	RegisterDriver(vortexDriver{})
}

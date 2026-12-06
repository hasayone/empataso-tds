package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	// winID is the id of the 1win partner engine saved in partners.json.
	winID = "1win"
	// winHost is the partner API host. The catalog template is named 1win.run;
	// calls go to this host, not to that name.
	winHost = "1w.run"
	// winLinksPath is the partner link list. The cabinet has no offer catalog;
	// this list is what FetchOffers reads.
	winLinksPath = "/api/v2/links/list"
	// winStatsPath is the statistics report grouped by day.
	winStatsPath = "/api/v3/stats/by-date"
	// winTokenHeader is the header the partner API requires. The key is never put in the URL.
	winTokenHeader = "token"
	// winLinksPage is how many links one page asks for. The document names the
	// parameter rowa and does not cap it; 100 keeps a page small.
	winLinksPage = 100
	// winMaxPages is the most link pages one FetchOffers call reads.
	winMaxPages = 20
)

// winSites is the one known 1win cabinet.
// id matches a network named 1win. title matches the catalog template 1win.run.
// host is the API host the panel shows until the user saves another choice.
var winSites = []struct{ id, title, host string }{
	{"1win", "1win.run", winHost},
}

// winExtraKeys are the StatRow.Extra names winStat copies, in write order.
// profit_total_sum is StatRow.Profit and is not copied here.
var winExtraKeys = []string{"visits", "regs", "new_deposit", "cpa_profit", "rs_profit"}

// winDriver reads one 1win partner cabinet.
// base replaces the origin. Empty means https plus the host of the chosen site.
// Tests set base to an httptest server. A user request never does.
type winDriver struct {
	base string
}

var (
	_ Driver       = winDriver{}
	_ StatsDriver  = winDriver{}
	_ OffersDriver = winDriver{}
)

// Spec describes 1win.
// The key is the token header. There is no login. The site carries the host 1w.run.
// Balance and a conversion list are not in the partner API. Offers are the link list.
func (winDriver) Spec() DriverSpec {
	sites := make([]DriverSite, 0, len(winSites))
	for _, s := range winSites {
		sites = append(sites, DriverSite{ID: s.id, Title: s.title, Host: s.host})
	}
	return DriverSpec{
		ID:      winID,
		Title:   "1win",
		Auth:    AuthHeader,
		Offers:  true,
		Stats:   true,
		Sites:   sites,
	}
}

// FetchBalance reports that the partner API has no balance method.
// ctx and creds are ignored. It returns a zero BalanceSnap and ErrNoMethod and makes no HTTP call.
func (winDriver) FetchBalance(context.Context, Creds) (BalanceSnap, error) {
	return BalanceSnap{}, ErrNoMethod
}

// FetchStats loads the by-date report for the inclusive days from through to.
// ctx cancels the call. creds.Token is the token header. creds.Login is not sent.
// dateFrom and dateTo are Unix milliseconds: the start of the first UTC day and the
// end of the last. The document types both as numbers and does not name the unit.
// Profit is profit_total_sum as the cabinet wrote it. The report has no currency.
// It returns an error when the period is reversed or wider than partnersStatsMaxDays,
// when the key or the site is missing, ErrFormat when the body is not the documented
// object or a day has no date or profit, ErrPartnerAuth for HTTP 401 and 403, and a
// plain error when the cabinet sets error to true. No error text holds the key or the address.
func (d winDriver) FetchStats(ctx context.Context, creds Creds, from, to time.Time) ([]StatRow, error) {
	first, last, err := winSpan(from, to)
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(map[string]int64{
		"dateFrom": first.UnixMilli(),
		"dateTo":   last.Add(24*time.Hour - time.Millisecond).UnixMilli(),
	})
	if err != nil {
		return nil, errors.New("1win: request not built")
	}
	raw, err := d.call(ctx, creds, http.MethodPost, winStatsPath, nil, body)
	if err != nil {
		return nil, err
	}
	var env struct {
		Error json.RawMessage `json:"error"`
		Days  json.RawMessage `json:"days"`
	}
	if json.Unmarshal(raw, &env) != nil || winFlag(env.Error) {
		if winFlag(env.Error) {
			return nil, errors.New("1win: report rejected")
		}
		return nil, ErrFormat
	}
	days := bytes.TrimSpace(env.Days)
	if len(days) == 0 || days[0] != '[' {
		return nil, ErrFormat
	}
	var items []map[string]json.RawMessage
	if json.Unmarshal(days, &items) != nil {
		return nil, ErrFormat
	}
	out := make([]StatRow, 0, len(items))
	for _, item := range items {
		row, err := winStat(item)
		if err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, nil
}

// FetchOffers reads the partner link list, page by page, as the offer rows of this engine.
// ctx cancels the call. creds.Token is the token header. creds.Login is not sent.
// Page is p and the page size is rowa. Title is link_name. The tracking link is not kept.
// Status is cpa when is_cpa is true, and empty otherwise.
// It returns an error when a page is not the documented object or a link has no numeric id,
// when the list has more pages than winMaxPages (no rows are returned then), ErrPartnerAuth
// for HTTP 401 and 403, and a plain error otherwise. No error text holds the key or the address.
func (d winDriver) FetchOffers(ctx context.Context, creds Creds) ([]OfferRow, error) {
	var out []OfferRow
	for page := 1; page <= winMaxPages; page++ {
		q := url.Values{}
		q.Set("p", strconv.Itoa(page))
		q.Set("rowa", strconv.Itoa(winLinksPage))
		raw, err := d.call(ctx, creds, http.MethodGet, winLinksPath, q, nil)
		if err != nil {
			return nil, err
		}
		items, total, err := winLinks(raw)
		if err != nil {
			return nil, err
		}
		for _, item := range items {
			row, err := winLink(item)
			if err != nil {
				return nil, err
			}
			out = append(out, row)
		}
		if len(items) == 0 || len(items) < winLinksPage || (total > 0 && page*winLinksPage >= total) {
			if out == nil {
				out = []OfferRow{}
			}
			return out, nil
		}
	}
	return nil, errors.New("1win: page limit " + strconv.Itoa(winMaxPages))
}

// call performs one request of path with the token of creds.
// ctx cancels the call. method is GET or POST. q is the query, body the JSON body.
// The token is the token header and is not written into the URL.
// It returns the body. It returns an error when the key is empty or the origin cannot be used,
// ErrPartnerAuth for HTTP 401 and 403, and a plain error otherwise.
// No error text holds the key or the URL.
func (d winDriver) call(ctx context.Context, creds Creds, method, path string, q url.Values, body []byte) ([]byte, error) {
	token := strings.TrimSpace(creds.Token)
	if token == "" {
		return nil, errors.New("1win: no key")
	}
	scheme, host, err := d.origin(creds)
	if err != nil {
		return nil, errors.New(pdrvRedact("1win: "+err.Error(), token))
	}
	u := url.URL{Scheme: scheme, Host: host, Path: path}
	if len(q) > 0 {
		u.RawQuery = q.Encode()
	}
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), reader)
	if err != nil {
		return nil, errors.New(pdrvRedact("1win: request not built", token))
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set(winTokenHeader, token)
	return pdrvRead(pdrvClient(d.base), req, token, "1win")
}

// origin resolves the scheme and host of the call.
// d.base, when set, replaces the origin for tests. Otherwise creds.Site must be a known cabinet.
// It returns an error that does not include the origin when the site is not known.
func (d winDriver) origin(creds Creds) (string, string, error) {
	if d.base != "" {
		scheme, host, err := pdrvOrigin(d.base, "")
		if err != nil {
			return "", "", errors.New("no base_url")
		}
		return scheme, host, nil
	}
	for _, s := range winSites {
		if s.id == creds.Site {
			return "https", s.host, nil
		}
	}
	return "", "", errors.New("no base_url")
}

// winSpan returns the inclusive UTC days of from and to.
// It returns an error when to is before from or the span is wider than partnersStatsMaxDays.
func winSpan(from, to time.Time) (time.Time, time.Time, error) {
	first := from.UTC().Truncate(24 * time.Hour)
	last := to.UTC().Truncate(24 * time.Hour)
	if last.Before(first) || last.Sub(first) > partnersStatsMaxDays*24*time.Hour {
		return time.Time{}, time.Time{}, errors.New("1win: period is too long")
	}
	return first, last, nil
}

// winFlag reports whether raw is the JSON boolean true.
// Missing, false and any other shape are false. It does not return an error.
func winFlag(raw json.RawMessage) bool {
	var on bool
	return json.Unmarshal(bytes.TrimSpace(raw), &on) == nil && on
}

// winLinks decodes the links array and the total of one list answer.
// raw is the body. It returns ErrFormat when the body is not an object or links is not an array.
func winLinks(raw []byte) ([]map[string]json.RawMessage, int, error) {
	var env struct {
		Links json.RawMessage `json:"links"`
		Total int             `json:"total"`
	}
	if json.Unmarshal(raw, &env) != nil {
		return nil, 0, ErrFormat
	}
	data := bytes.TrimSpace(env.Links)
	if len(data) == 0 || data[0] != '[' {
		return nil, 0, ErrFormat
	}
	var items []map[string]json.RawMessage
	if json.Unmarshal(data, &items) != nil {
		return nil, 0, ErrFormat
	}
	return items, env.Total, nil
}

// winLink maps one link object to an OfferRow.
// item is one element of links. It returns ErrFormat when id is missing or not an integer.
// Title is link_name. The link address is not copied. Status is cpa when is_cpa is true.
func winLink(item map[string]json.RawMessage) (OfferRow, error) {
	text, ok := rawText(item["id"])
	if !ok {
		return OfferRow{}, ErrFormat
	}
	id, err := strconv.Atoi(strings.TrimSpace(text))
	if err != nil {
		return OfferRow{}, ErrFormat
	}
	name, _ := rawText(item["link_name"])
	status := ""
	if winFlag(item["is_cpa"]) {
		status = "cpa"
	}
	return OfferRow{ID: id, Title: strings.TrimSpace(name), Status: status}, nil
}

// winStat maps one day object to a StatRow.
// item is one element of days. It returns ErrFormat when date or profit_total_sum is missing.
// Currency stays empty: the report has no currency field.
func winStat(item map[string]json.RawMessage) (StatRow, error) {
	date, ok := rawText(item["date"])
	date = strings.TrimSpace(date)
	if !ok || date == "" {
		return StatRow{}, ErrFormat
	}
	profit, ok := rawText(item["profit_total_sum"])
	if !ok {
		return StatRow{}, ErrFormat
	}
	extra := map[string]string{}
	for _, key := range winExtraKeys {
		text, ok := rawText(item[key])
		if ok && strings.TrimSpace(text) != "" {
			extra[key] = strings.TrimSpace(text)
		}
	}
	if len(extra) == 0 {
		extra = nil
	}
	return StatRow{Date: date, Profit: strings.TrimSpace(profit), Extra: extra}, nil
}

func init() {
	RegisterDriver(winDriver{})
}

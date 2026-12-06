package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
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
	// winStatsPath is the statistics report grouped by day, the default slice.
	winStatsPath = "/api/v3/stats/by-date"
	// winTokenHeader is the header the partner API requires. The key is never put in the URL.
	winTokenHeader = "token"
	// winLinksPage is how many links one page asks for. The document names the
	// size parameter rowa, but the server reads rows and ignores rowa.
	winLinksPage = 100
	// winMaxPages is the most link pages one FetchOffers call reads.
	winMaxPages = 20
	// winRateMax is how many calls of one route a window may hold. The document allows 10
	// calls of a route per 15 seconds from one IP; two are kept free for other callers.
	winRateMax = 8
	// winRateWindow is the length of the rate window named by the document.
	winRateWindow = 15 * time.Second
	// winTotalLabel is the Date of the one row of the total slice.
	winTotalLabel = "total"
)

// winSites is the one known 1win cabinet.
// id matches a network named 1win. title matches the catalog template 1win.run.
// host is the API host the panel shows until the user saves another choice.
var winSites = []struct{ id, title, host string }{
	{"1win", "1win.run", winHost},
}

// winSlice describes one statistics report of the partner API.
// id is the slice name shown in the panel. path is the report; path+"/detailed" is its detailed twin.
// list is the key that holds the rows in both answers. key names the field that identifies a row.
type winSlice struct {
	id, path, list, key string
}

// winSlices are the statistics reports in the order the panel lists them; the first is the default.
// days, countries, sources and links take a period. total is the whole account and takes none.
var winSlices = []winSlice{
	{"days", winStatsPath, "days", "date"},
	{"countries", "/api/v3/stats/by-countries", "countries", "country"},
	{"sources", "/api/v3/stats/by-source", "sources", "source"},
	{"links", "/api/v3/stats/by-hash", "hashes", "hash"},
	{"total", "/api/v3/stats/all", "values", ""},
}

// winExtraKeys are the StatRow.Extra names the driver copies from the basic and the detailed
// report, in write order. profit_total_sum is the base of StatRow.Profit and is not copied here.
// poker_rake_profit, fantasy_rake_profit and trading_profit are partner income that
// profit_total_sum does not hold; they are added into StatRow.Profit and also kept as columns.
var winExtraKeys = []string{
	"visits", "regs", "new_deposit", "deposits_amount", "deposits_sum", "loss_total_sum", "difference",
	"cpa_profit", "rs_profit", "poker_rake_profit", "fantasy_rake_profit", "trading_profit",
}

// winIncomeKeys are the keys of the detailed report that are partner income and join profit_total_sum.
// loss_trading_sum, profit_trading_sum, poker_rake and fantasy_rake are a loss, a turnover or a rake of
// the players, not income of the partner, and are not added.
var winIncomeKeys = []string{"poker_rake_profit", "fantasy_rake_profit", "trading_profit"}

// winGate keeps the call times of every route and lets a call through only when its route
// has fewer than limit calls inside the window. It is safe for concurrent use.
type winGate struct {
	mu     sync.Mutex
	limit  int
	window time.Duration
	hits   map[string][]time.Time
}

// winLimit is the gate of production calls. All cabinets share it, because the limit is per IP.
var winLimit = newWinGate(winRateMax, winRateWindow)

// newWinGate returns a gate that lets limit calls of one route start inside window.
func newWinGate(limit int, window time.Duration) *winGate {
	return &winGate{limit: limit, window: window, hits: map[string][]time.Time{}}
}

// wait blocks until a call of route may start and then counts it.
// ctx cancels the wait. route is the request path without the query.
// It returns the context error text without the route when ctx ends first, and nil otherwise.
func (g *winGate) wait(ctx context.Context, route string) error {
	for {
		g.mu.Lock()
		now := time.Now()
		kept := g.hits[route][:0]
		for _, at := range g.hits[route] {
			if now.Sub(at) < g.window {
				kept = append(kept, at)
			}
		}
		g.hits[route] = kept
		if len(kept) < g.limit {
			g.hits[route] = append(kept, now)
			g.mu.Unlock()
			return nil
		}
		delay := kept[0].Add(g.window).Sub(now)
		g.mu.Unlock()
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return errors.New("1win: rate limit wait cancelled")
		case <-timer.C:
		}
	}
}

// winDriver reads one 1win partner cabinet.
// base replaces the origin. Empty means https plus the host of the chosen site.
// gate limits the calls of a route. Nil means the shared production gate, or no gate
// when base is set. Tests set base to an httptest server. A user request never does.
type winDriver struct {
	base string
	gate *winGate
}

var (
	_ Driver           = winDriver{}
	_ StatsDriver      = winDriver{}
	_ StatsSliceDriver = winDriver{}
	_ OffersDriver     = winDriver{}

	_ MultiCabinetDriver = winDriver{}
)

// Spec describes 1win.
// The key is the token header. There is no login. The site carries the host 1w.run.
// Balance and a conversion list are not in the partner API. Offers are the link list.
// Statistics have the slices of winSlices.
func (winDriver) Spec() DriverSpec {
	sites := make([]DriverSite, 0, len(winSites))
	for _, s := range winSites {
		sites = append(sites, DriverSite{ID: s.id, Title: s.title, Host: s.host})
	}
	return DriverSpec{
		ID:          winID,
		Title:       "1win",
		Auth:        AuthHeader,
		Offers:      true,
		Stats:       true,
		StatsSlices: winSliceIDs(),
		Sites:       sites,
	}
}

// winSliceIDs returns the ids of winSlices in order.
func winSliceIDs() []string {
	ids := make([]string, 0, len(winSlices))
	for _, s := range winSlices {
		ids = append(ids, s.id)
	}
	return ids
}

// StatSlices returns the statistics slice ids the panel may offer.
func (winDriver) StatSlices() []string { return winSliceIDs() }

// FetchBalance reports that the partner API has no balance method.
// ctx and creds are ignored. It returns a zero BalanceSnap and ErrNoMethod and makes no HTTP call.
func (winDriver) FetchBalance(context.Context, Creds) (BalanceSnap, error) {
	return BalanceSnap{}, ErrNoMethod
}

// FetchStats loads the days slice for the inclusive days from through to.
// It is FetchStatsSlice with the slice days.
func (d winDriver) FetchStats(ctx context.Context, creds Creds, from, to time.Time) ([]StatRow, error) {
	return d.FetchStatsSlice(ctx, creds, winSlices[0].id, from, to)
}

// FetchStatsSlice loads one statistics slice and its detailed twin and joins them row by row.
// ctx cancels the call. creds.Token is the token header. creds.Login is not sent.
// dateFrom and dateTo are Unix milliseconds: the start of the first UTC day and the end of the
// last (the document types both as numbers; seconds give a day in 1970). The total slice has no period.
// Profit is profit_total_sum of the basic report plus poker_rake_profit, fantasy_rake_profit and
// trading_profit of the detailed one; a missing field counts as zero. The report has no currency.
// Date is the day, the country, the source name or the link name of the row, and total for the total slice.
// It returns an error when the slice is unknown, the period is reversed or wider than
// partnersStatsMaxDays, when the key or the site is missing, ErrFormat when an answer is not the
// documented object or a row has no key or profit_total_sum, ErrPartnerAuth for HTTP 401 and 403,
// and a plain error when the cabinet sets error to true. No error text holds the key or the address.
func (d winDriver) FetchStatsSlice(ctx context.Context, creds Creds, slice string, from, to time.Time) ([]StatRow, error) {
	i := slices.IndexFunc(winSlices, func(s winSlice) bool { return s.id == slice })
	if i < 0 {
		return nil, errors.New("1win: unknown slice")
	}
	sl := winSlices[i]
	body := []byte("{}")
	if sl.list != "values" {
		first, last, err := winSpan(from, to)
		if err != nil {
			return nil, err
		}
		body, err = json.Marshal(map[string]int64{
			"dateFrom": first.UnixMilli(),
			"dateTo":   last.Add(24*time.Hour - time.Millisecond).UnixMilli(),
		})
		if err != nil {
			return nil, errors.New("1win: request not built")
		}
	}
	basic, err := d.report(ctx, creds, sl.path, sl.list, body)
	if err != nil {
		return nil, err
	}
	detailed, err := d.report(ctx, creds, sl.path+"/detailed", sl.list, body)
	if err != nil {
		return nil, err
	}
	return winJoin(sl, basic, detailed)
}

// report posts body to path and returns the rows under list.
// list holds an array of objects, or one object (values of the total reports is both).
// It returns ErrFormat when the answer is not an object or list is missing or not made of objects,
// a plain error when the cabinet sets error to true, and the errors of call.
func (d winDriver) report(ctx context.Context, creds Creds, path, list string, body []byte) ([]map[string]json.RawMessage, error) {
	raw, err := d.call(ctx, creds, http.MethodPost, path, nil, body)
	if err != nil {
		return nil, err
	}
	var env map[string]json.RawMessage
	if json.Unmarshal(raw, &env) != nil {
		return nil, ErrFormat
	}
	if winFlag(env["error"]) {
		return nil, errors.New("1win: report rejected")
	}
	return winObjects(env[list])
}

// winObjects decodes raw as a list of objects. A single object is a list of one.
// It returns ErrFormat for an empty value, null or any other shape.
func winObjects(raw json.RawMessage) ([]map[string]json.RawMessage, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return nil, ErrFormat
	}
	var items []map[string]json.RawMessage
	switch raw[0] {
	case '[':
		if json.Unmarshal(raw, &items) != nil {
			return nil, ErrFormat
		}
	case '{':
		var one map[string]json.RawMessage
		if json.Unmarshal(raw, &one) != nil {
			return nil, ErrFormat
		}
		items = []map[string]json.RawMessage{one}
	default:
		return nil, ErrFormat
	}
	return items, nil
}

// FetchOffers reads the partner link list, page by page, as the offer rows of this engine.
// ctx cancels the call. creds.Token is the token header. creds.Login is not sent.
// Page is p and the page size is rows. Title is link_name. The tracking link is not kept.
// Status is cpa when is_cpa is true, and empty otherwise.
// The answer carries totalCount, the number of links; total is the number of pages here and is not read.
// Reading stops at an empty page, at totalCount links, or, without totalCount, at a short page.
// It returns an error when a page is not the documented object or a link has no numeric id,
// when the list has more pages than winMaxPages (no rows are returned then), ErrPartnerAuth
// for HTTP 401 and 403, and a plain error otherwise. No error text holds the key or the address.
func (d winDriver) FetchOffers(ctx context.Context, creds Creds) ([]OfferRow, error) {
	out := []OfferRow{}
	seen := map[int]bool{}
	for page := 1; page <= winMaxPages; page++ {
		q := url.Values{}
		q.Set("p", strconv.Itoa(page))
		q.Set("rows", strconv.Itoa(winLinksPage))
		raw, err := d.call(ctx, creds, http.MethodGet, winLinksPath, q, nil)
		if err != nil {
			return nil, err
		}
		items, count, err := winLinks(raw)
		if err != nil {
			return nil, err
		}
		fresh := 0
		for _, item := range items {
			row, err := winLink(item)
			if err != nil {
				return nil, err
			}
			if seen[row.ID] {
				continue
			}
			seen[row.ID] = true
			out = append(out, row)
			fresh++
		}
		switch {
		case fresh == 0, count > 0 && len(out) >= count, count == 0 && len(items) < winLinksPage:
			return out, nil
		}
	}
	return nil, errors.New("1win: page limit " + strconv.Itoa(winMaxPages))
}

// call performs one request of path with the token of creds.
// ctx cancels the call and the wait for the rate window. method is GET or POST.
// q is the query, body the JSON body. The token is the token header and is not written into the URL.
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
	if gate := d.limiter(); gate != nil {
		if err := gate.wait(ctx, path); err != nil {
			return nil, err
		}
	}
	return winRead(pdrvClient(d.base), req, token)
}

// limiter returns the gate for a call: the driver's own, the shared production gate, or nil for a test server.
func (d winDriver) limiter() *winGate {
	switch {
	case d.gate != nil:
		return d.gate
	case d.base != "":
		return nil
	}
	return winLimit
}

// winRead sends req and returns the body of a 2xx answer.
// token is removed from any error text. Redirects are not followed.
// HTTP 401 and 403 are ErrPartnerAuth, and so is HTTP 404 whose errorMessage says the partner or
// the API token was not found (the document lists both). Any other status is an error that
// names the status and the errorCode of the document, never the body or the URL.
func winRead(client *http.Client, req *http.Request, token string) ([]byte, error) {
	res, err := client.Do(req)
	if err != nil {
		return nil, pdrvFail("1win", err, token)
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden {
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4096))
		return nil, ErrPartnerAuth
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		var fail struct {
			Code    string `json:"errorCode"`
			Message string `json:"errorMessage"`
		}
		head, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
		_ = json.Unmarshal(head, &fail)
		if res.StatusCode == http.StatusNotFound && (strings.Contains(fail.Message, "Partner not found") || strings.Contains(fail.Message, "ApiToken not found")) {
			return nil, ErrPartnerAuth
		}
		text := "1win: http " + strconv.Itoa(res.StatusCode)
		if len(fail.Code) <= 8 && strings.HasPrefix(fail.Code, "PRST") {
			text += " " + fail.Code
		}
		return nil, errors.New(pdrvRedact(text, token))
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, pdrvBodyLimit+1))
	if err != nil {
		return nil, pdrvFail("1win", err, token)
	}
	if len(raw) > pdrvBodyLimit {
		return nil, errors.New(pdrvRedact("1win: response too large", token))
	}
	return raw, nil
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

// winLinks decodes the links array and the count of one list answer.
// raw is the body. count is totalCount, the number of links, and zero when the answer has none.
// It returns ErrFormat when the body is not an object or links is not an array.
func winLinks(raw []byte) ([]map[string]json.RawMessage, int, error) {
	var env struct {
		Links json.RawMessage `json:"links"`
		Count int             `json:"totalCount"`
	}
	if json.Unmarshal(raw, &env) != nil {
		return nil, 0, ErrFormat
	}
	data := bytes.TrimSpace(env.Links)
	if len(data) == 0 || data[0] != '[' {
		return nil, 0, ErrFormat
	}
	items, err := winObjects(data)
	if err != nil {
		return nil, 0, err
	}
	return items, env.Count, nil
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

// winRowKey returns the identity and the caption of one report row of slice sl at position i.
// The total slice has one row captioned total. A row without an identity returns ok false.
// Sources are captioned by source_name and links by their link name, each falling back to the id.
func winRowKey(sl winSlice, i int, item map[string]json.RawMessage) (key, label string, ok bool) {
	if sl.key == "" {
		return strconv.Itoa(i), winTotalLabel, true
	}
	id, found := rawText(item[sl.key])
	id = strings.TrimSpace(id)
	if !found || id == "" {
		return "", "", false
	}
	label = id
	switch sl.key {
	case "source":
		if name, named := rawText(item["source_name"]); named && strings.TrimSpace(name) != "" {
			label = strings.TrimSpace(name)
		}
	case "hash":
		var link map[string]json.RawMessage
		if json.Unmarshal(item["link"], &link) == nil {
			if name, named := rawText(link["name"]); named && strings.TrimSpace(name) != "" {
				label = strings.TrimSpace(name)
			}
		}
	}
	return id, label, true
}

// winNumber reads a JSON number or numeric text as an exact decimal.
// ok is false when raw is empty, null or not a number.
func winNumber(raw json.RawMessage) (*big.Rat, bool) {
	text, ok := rawText(raw)
	if !ok {
		return nil, false
	}
	return winRat(text)
}

// winRat reads text as an exact decimal. ok is false when text is empty or not a number.
func winRat(text string) (*big.Rat, bool) {
	return new(big.Rat).SetString(strings.TrimSpace(text))
}

// winMoney writes r as a decimal text with two fraction digits and no trailing zeros.
// Two digits drop the binary tail a JSON number such as 20625.239999999998 would keep.
func winMoney(r *big.Rat) string {
	text := r.FloatString(2)
	text = strings.TrimRight(strings.TrimRight(text, "0"), ".")
	if text == "" || text == "-0" {
		return "0"
	}
	return text
}

// winJoin joins the basic and the detailed rows of slice sl into StatRows.
// A row is the same in both reports when its identity is the same. Profit is profit_total_sum plus the
// income fields of the detailed row. Extra holds the numeric winExtraKeys of either row, written without float noise. A detailed row without
// a basic one is kept with profit_total_sum zero. Rows of days are sorted by date; the others keep the
// order of the cabinet.
// It returns ErrFormat when a row has no identity, a basic row has no profit_total_sum, or an income
// field is not a number.
func winJoin(sl winSlice, basic, detailed []map[string]json.RawMessage) ([]StatRow, error) {
	type acc struct {
		label  string
		profit *big.Rat
		extra  map[string]string
	}
	rows := map[string]*acc{}
	order := []string{}
	touch := func(i int, item map[string]json.RawMessage) (*acc, error) {
		key, label, ok := winRowKey(sl, i, item)
		if !ok {
			return nil, ErrFormat
		}
		a := rows[key]
		if a == nil {
			a = &acc{label: label, profit: new(big.Rat), extra: map[string]string{}}
			rows[key] = a
			order = append(order, key)
		}
		for _, k := range winExtraKeys {
			if v, ok := winNumber(item[k]); ok {
				a.extra[k] = winMoney(v)
			}
		}
		return a, nil
	}
	for i, item := range basic {
		a, err := touch(i, item)
		if err != nil {
			return nil, err
		}
		total, ok := winNumber(item["profit_total_sum"])
		if !ok {
			return nil, ErrFormat
		}
		a.profit.Add(a.profit, total)
	}
	for i, item := range detailed {
		a, err := touch(i, item)
		if err != nil {
			return nil, err
		}
		for _, k := range winIncomeKeys {
			if _, present := rawText(item[k]); !present {
				continue
			}
			v, ok := winNumber(item[k])
			if !ok {
				return nil, ErrFormat
			}
			a.profit.Add(a.profit, v)
		}
	}
	out := make([]StatRow, 0, len(order))
	for _, key := range order {
		a := rows[key]
		extra := a.extra
		if len(extra) == 0 {
			extra = nil
		}
		out = append(out, StatRow{Date: a.label, Profit: winMoney(a.profit), Extra: extra})
	}
	if sl.key == "date" {
		slices.SortStableFunc(out, func(a, b StatRow) int { return strings.Compare(a.Date, b.Date) })
	}
	return out, nil
}

// MergeStats adds the report rows of several cabinets that share a caption: Profit and every numeric
// extra column are summed exactly, a text that is not a number is dropped from the sum. Rows keep the
// order in which a caption first appears, and are sorted when every caption is a day.
// parts is one report per cabinet. It returns a new slice.
func (winDriver) MergeStats(parts [][]StatRow) []StatRow {
	type acc struct {
		profit *big.Rat
		extra  map[string]*big.Rat
	}
	rows := map[string]*acc{}
	order := []string{}
	for _, part := range parts {
		for _, row := range part {
			a := rows[row.Date]
			if a == nil {
				a = &acc{profit: new(big.Rat), extra: map[string]*big.Rat{}}
				rows[row.Date] = a
				order = append(order, row.Date)
			}
			if v, ok := winRat(row.Profit); ok {
				a.profit.Add(a.profit, v)
			}
			for k, text := range row.Extra {
				v, ok := winRat(text)
				if !ok {
					continue
				}
				if a.extra[k] == nil {
					a.extra[k] = new(big.Rat)
				}
				a.extra[k].Add(a.extra[k], v)
			}
		}
	}
	out := make([]StatRow, 0, len(order))
	days := true
	for _, label := range order {
		a := rows[label]
		var extra map[string]string
		if len(a.extra) > 0 {
			extra = make(map[string]string, len(a.extra))
			for k, v := range a.extra {
				extra[k] = winMoney(v)
			}
		}
		if _, err := time.Parse("2006-01-02", label); err != nil {
			days = false
		}
		out = append(out, StatRow{Date: label, Profit: winMoney(a.profit), Extra: extra})
	}
	if days {
		slices.SortStableFunc(out, func(a, b StatRow) int { return strings.Compare(a.Date, b.Date) })
	}
	return out
}

// MergeOffers joins the link lists of several cabinets in the order of the cabinets.
// parts is one list per cabinet. It returns a new slice.
func (winDriver) MergeOffers(parts [][]OfferRow) []OfferRow {
	out := []OfferRow{}
	for _, part := range parts {
		out = append(out, part...)
	}
	return out
}

func init() {
	RegisterDriver(winDriver{})
}

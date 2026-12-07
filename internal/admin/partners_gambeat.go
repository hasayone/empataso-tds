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
	// gambeatID is the id of the Gambeat engine saved in partners.json.
	gambeatID = "gambeat"
	// gambeatSiteID is the only site. Its title matches a network named gambeat or gambeat.network.
	gambeatSiteID = "gambeat"
	// gambeatHost is the only reports host. It is the host of the Ezra Public Reports API
	// published at /ext-api/v2/reports/docs. Callers cannot replace it.
	gambeatHost = "api.gambeat.network"
	// gambeatKeyHeader is the header the reports API requires. The key is never put in the URL.
	gambeatKeyHeader = "Api-Key"
	// gambeatStatsPath is the flat statistics report.
	gambeatStatsPath = "/ext-api/v2/reports/statistics-flat"
	// gambeatConversionsPath is the conversions report.
	gambeatConversionsPath = "/ext-api/v2/reports/conversions"
	// gambeatKeyPage is the cabinet page that shows the key. The key is not part of the address.
	gambeatKeyPage = "https://gambeat.network/settings/api-key"

	// gambeatPerPage is how many rows one request asks for.
	// The documented default is 100. Statistics allow at most 1000 and conversions at most 2000.
	gambeatPerPage = 100
	// gambeatMaxPages is the most pages one FetchStats or FetchConversions call reads.
	gambeatMaxPages = 20
	// gambeatTZ is the timezone of the inclusive dates. The reports API defaults to UTC.
	gambeatTZ = "UTC"
)

// gambeatStatColumns are the statistics columns named by the reports example.
// They are counts and a breakdown label. The example has no payout column, so StatRow.Profit stays empty.
var gambeatStatColumns = []string{"clicks", "hosts", "conversionApproved"}

// gambeatStatExtra are the statistics fields copied into StatRow.Extra.
// day is StatRow.Date and is not copied. None of these is money.
var gambeatStatExtra = []string{"clicks", "hosts", "conversionApproved", "offer"}

// gambeatConvColumns are the conversion columns named by the reports example.
var gambeatConvColumns = []string{"id", "createdAt", "conversionStatus", "goal"}

// gambeatDriver reads Gambeat statistics and conversions.
// The cabinet is the Ezra reports API on gambeatHost.
// The clicks report and the catalog exist in that API and are not called:
// the engine template has no click list, and the catalog is a field dictionary.
// There is no balance method. base replaces the origin. Empty means https:// plus gambeatHost.
// Tests set base to an httptest server. A user request never does.
type gambeatDriver struct {
	base string
}

// gambeatInfo is the info object of one reports answer.
// Pagination is the page object. Rows is the flat statistics list.
// Transactions is the conversions list. A call uses only the list of its own report.
type gambeatInfo struct {
	Pagination   json.RawMessage `json:"pagination"`
	Rows         json.RawMessage `json:"rows"`
	Transactions json.RawMessage `json:"transactions"`
}

// gambeatStatsBody is one statistics request.
// Dates are inclusive YYYY-MM-DD. Page and perPage stay in the body:
// the API rejects the same fields in both the body and the query.
type gambeatStatsBody struct {
	RangeFrom  string   `json:"rangeFrom"`
	RangeTo    string   `json:"rangeTo"`
	Timezone   string   `json:"timezone"`
	Page       int      `json:"page"`
	PerPage    int      `json:"perPage"`
	Breakdowns []string `json:"breakdowns"`
	Columns    []string `json:"columns"`
}

// gambeatConvBody is one conversions request.
// showHidden is sent as false: hidden conversions need a separate permission and stay out.
type gambeatConvBody struct {
	RangeFrom  string   `json:"rangeFrom"`
	RangeTo    string   `json:"rangeTo"`
	Timezone   string   `json:"timezone"`
	Page       int      `json:"page"`
	PerPage    int      `json:"perPage"`
	Columns    []string `json:"columns"`
	ShowHidden bool     `json:"showHidden"`
}

var (
	_ Driver            = gambeatDriver{}
	_ StatsDriver       = gambeatDriver{}
	_ ConversionsDriver = gambeatDriver{}
)

// Spec describes Gambeat.
// The key is the Api-Key header. There is no login. Statistics and conversions are offered.
// Balance and offers are not: the reports API has neither method.
// One site carries the fixed host so the form shows it and a matching network name selects the engine.
func (gambeatDriver) Spec() DriverSpec {
	return DriverSpec{
		ID:          gambeatID,
		Title:       "Gambeat",
		Auth:        AuthHeader,
		NeedsLogin:  false,
		Balance:     false,
		Stats:       true,
		Conversions: true,
		Offers:      false,
		Sites: []DriverSite{{
			ID:    gambeatSiteID,
			Title: "Gambeat",
			Host:  gambeatHost,
		}},
	}
}

// FetchBalance reports that the Gambeat reports API has no balance method.
// ctx and creds are ignored. Creds.Login and Creds.Token are not read.
// It returns a zero BalanceSnap and ErrNoMethod. It does not perform an HTTP call.
func (gambeatDriver) FetchBalance(context.Context, Creds) (BalanceSnap, error) {
	return BalanceSnap{}, ErrNoMethod
}

// FetchStats loads one row per day and offer from from through to, inclusive UTC dates.
// ctx cancels the walk. creds.Token is the Api-Key header. creds.Login and creds.Site are not sent.
// Profit stays empty: the documented columns are counts, not a payout.
// It returns an error when the period is reversed or wider than partnersStatsMaxDays,
// ErrFormat when an answer is not the flat report, and an error when the report has more
// than gambeatMaxPages pages; then no rows are returned.
// An empty key returns an error and makes no HTTP call. No error text holds the key.
func (d gambeatDriver) FetchStats(ctx context.Context, creds Creds, from, to time.Time) ([]StatRow, error) {
	if err := gambeatSpan(from, to); err != nil {
		return nil, err
	}
	body := gambeatStatsBody{
		RangeFrom:  from.UTC().Format("2006-01-02"),
		RangeTo:    to.UTC().Format("2006-01-02"),
		Timezone:   gambeatTZ,
		PerPage:    gambeatPerPage,
		Breakdowns: []string{"day", "offer"},
		Columns:    append([]string(nil), gambeatStatColumns...),
	}
	var out []StatRow
	for page := 1; page <= gambeatMaxPages; page++ {
		body.Page = page
		info, err := d.post(ctx, creds, gambeatStatsPath, body)
		if err != nil {
			return nil, err
		}
		more, list, err := gambeatPage(info.Pagination, info.Rows)
		if err != nil {
			return nil, err
		}
		for _, row := range list {
			out = append(out, gambeatStat(row))
		}
		if !more || len(list) == 0 {
			return out, nil
		}
	}
	return nil, errors.New("gambeat: page limit " + strconv.Itoa(gambeatMaxPages))
}

// FetchConversions loads the conversions from from through to, inclusive UTC dates.
// ctx cancels the walk. creds.Token is the Api-Key header. creds.Login and creds.Site are not sent.
// It returns an error when the period is reversed or wider than partnersStatsMaxDays,
// ErrFormat when an answer has no transactions list or a transaction has no id,
// and an error when the report has more than gambeatMaxPages pages; then no rows are returned.
// An empty key returns an error and makes no HTTP call. No error text holds the key.
func (d gambeatDriver) FetchConversions(ctx context.Context, creds Creds, from, to time.Time) ([]ConversionRow, error) {
	if err := gambeatSpan(from, to); err != nil {
		return nil, err
	}
	body := gambeatConvBody{
		RangeFrom: from.UTC().Format("2006-01-02"),
		RangeTo:   to.UTC().Format("2006-01-02"),
		Timezone:  gambeatTZ,
		PerPage:   gambeatPerPage,
		Columns:   append([]string(nil), gambeatConvColumns...),
	}
	var out []ConversionRow
	for page := 1; page <= gambeatMaxPages; page++ {
		body.Page = page
		info, err := d.post(ctx, creds, gambeatConversionsPath, body)
		if err != nil {
			return nil, err
		}
		more, list, err := gambeatPage(info.Pagination, info.Transactions)
		if err != nil {
			return nil, err
		}
		for _, row := range list {
			parsed, ok := gambeatConversion(row)
			if !ok {
				return nil, ErrFormat
			}
			out = append(out, parsed)
		}
		if !more || len(list) == 0 {
			return out, nil
		}
	}
	return nil, errors.New("gambeat: page limit " + strconv.Itoa(gambeatMaxPages))
}

// gambeatSpan checks the inclusive UTC days of from and to.
// It returns an error when to is before from or the span is wider than partnersStatsMaxDays.
func gambeatSpan(from, to time.Time) error {
	first := from.UTC().Truncate(24 * time.Hour)
	last := to.UTC().Truncate(24 * time.Hour)
	if last.Before(first) || last.Sub(first) > partnersStatsMaxDays*24*time.Hour {
		return errors.New("gambeat: period is too long")
	}
	return nil
}

// endpoint builds one report address.
// path is the report path. The key is not placed in the URL.
// It returns the URL, or an error that does not include the test origin, when that origin cannot be parsed.
func (d gambeatDriver) endpoint(path string) (string, error) {
	scheme, host, err := pdrvOrigin(d.base, gambeatHost)
	if err != nil {
		return "", errors.New("gambeat: address")
	}
	u := url.URL{Scheme: scheme, Host: host, Path: path}
	return u.String(), nil
}

// post sends one report request and returns its info object.
// path is the report path. body is encoded as JSON. creds.Token is the Api-Key header.
// It returns an error when the key is empty, ErrPartnerAuth for HTTP 401 and 403,
// ErrFormat when the answer has no info object, and a plain error otherwise.
// HTTP 422 is a validation error and is not ErrPartnerAuth. No error text holds the key or the address.
func (d gambeatDriver) post(ctx context.Context, creds Creds, path string, body any) (gambeatInfo, error) {
	token := strings.TrimSpace(creds.Token)
	if token == "" {
		return gambeatInfo{}, errors.New("gambeat: no key")
	}
	rawURL, err := d.endpoint(path)
	if err != nil {
		return gambeatInfo{}, err
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return gambeatInfo{}, errors.New("gambeat: request not built")
	}
	raw, err := gambeatDo(ctx, pdrvClient(d.base), rawURL, payload, token)
	if err != nil {
		return gambeatInfo{}, err
	}
	var env struct {
		Status string       `json:"status"`
		Info   *gambeatInfo `json:"info"`
	}
	if json.Unmarshal(raw, &env) != nil || env.Info == nil || (env.Status != "" && env.Status != "success") {
		return gambeatInfo{}, ErrFormat
	}
	return *env.Info, nil
}

// gambeatDo sends one POST and returns the body.
// ctx cancels the call. client is the production client or the loopback client used in tests.
// rawURL is the full address and must not contain the key. body is the JSON request.
// token is sent as the Api-Key header and is removed from any error text.
// It returns ErrPartnerAuth for HTTP 401 and 403. It returns an error when the request cannot
// be sent, the transport fails, the status is outside 200–299, or the body is over pdrvBodyLimit.
// The error does not contain rawURL. Redirects are not followed.
func gambeatDo(ctx context.Context, client *http.Client, rawURL string, body []byte, token string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, rawURL, bytes.NewReader(body))
	if err != nil {
		return nil, errors.New(pdrvRedact("gambeat: request not built", token))
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(gambeatKeyHeader, token)
	res, err := client.Do(req)
	if err != nil {
		return nil, pdrvFail("gambeat", err, token)
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden {
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4096))
		return nil, ErrPartnerAuth
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4096))
		return nil, errors.New(pdrvRedact("gambeat: http "+strconv.Itoa(res.StatusCode), token))
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, pdrvBodyLimit+1))
	if err != nil {
		return nil, pdrvFail("gambeat", err, token)
	}
	if len(raw) > pdrvBodyLimit {
		return nil, errors.New(pdrvRedact("gambeat: response too large", token))
	}
	return raw, nil
}

// gambeatPage reads one report page.
// pagination is the info.pagination object. list is info.rows or info.transactions.
// It returns whether another page follows, and the row objects.
// It returns ErrFormat when pagination is missing or list is not a JSON array.
func gambeatPage(pagination, list json.RawMessage) (bool, []map[string]json.RawMessage, error) {
	more, err := gambeatMore(pagination)
	if err != nil {
		return false, nil, err
	}
	rows, err := gambeatArray(list)
	if err != nil {
		return false, nil, err
	}
	return more, rows, nil
}

// gambeatMore reads pagination.hasMore.
// raw is the pagination object. It returns ErrFormat when raw is missing, null, or not an object.
func gambeatMore(raw json.RawMessage) (bool, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) || raw[0] != '{' {
		return false, ErrFormat
	}
	var page struct {
		HasMore bool `json:"hasMore"`
	}
	if json.Unmarshal(raw, &page) != nil {
		return false, ErrFormat
	}
	return page.HasMore, nil
}

// gambeatArray decodes a flat list of row objects.
// raw is info.rows or info.transactions. A nested object is not a list.
// It returns ErrFormat when raw is missing, null, or not a JSON array.
func gambeatArray(raw json.RawMessage) ([]map[string]json.RawMessage, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || raw[0] != '[' {
		return nil, ErrFormat
	}
	var rows []map[string]json.RawMessage
	if json.Unmarshal(raw, &rows) != nil {
		return nil, ErrFormat
	}
	return rows, nil
}

// gambeatStat maps one statistics object to a StatRow.
// row is one element of info.rows. Date is the day breakdown. Profit stays empty.
// Counts and the offer label are copied as the cabinet wrote them.
func gambeatStat(row map[string]json.RawMessage) StatRow {
	var extra map[string]string
	for _, key := range gambeatStatExtra {
		text := gambeatLabel(row[key])
		if text == "" {
			continue
		}
		if extra == nil {
			extra = make(map[string]string, len(gambeatStatExtra))
		}
		extra[key] = text
	}
	return StatRow{Date: gambeatLabel(row["day"]), Extra: extra}
}

// gambeatConversion maps one transaction object to a ConversionRow.
// row is one element of info.transactions. It returns false when the transaction has no id.
// Payout stays empty: the documented columns have no payout.
func gambeatConversion(row map[string]json.RawMessage) (ConversionRow, bool) {
	id := gambeatLabel(row["id"])
	if id == "" {
		return ConversionRow{}, false
	}
	return ConversionRow{
		ID:        id,
		Status:    gambeatLabel(row["conversionStatus"]),
		CreatedAt: gambeatLabel(row["createdAt"]),
		Goal:      gambeatLabel(row["goal"]),
	}, true
}

// gambeatLabel returns the text of a scalar JSON value, or of the value or id field when it is an object.
// raw is one encoded value. A number keeps its literal, so a status 2, 3 or 4 stays as written.
// It returns an empty string for a missing value, null, a list, or an object without a scalar value and id.
func gambeatLabel(raw json.RawMessage) string {
	if text, ok := rawText(raw); ok {
		return strings.TrimSpace(text)
	}
	var obj struct {
		ID    json.RawMessage `json:"id"`
		Value json.RawMessage `json:"value"`
	}
	if json.Unmarshal(raw, &obj) != nil {
		return ""
	}
	if text, ok := rawText(obj.Value); ok {
		if s := strings.TrimSpace(text); s != "" {
			return s
		}
	}
	if text, ok := rawText(obj.ID); ok {
		return strings.TrimSpace(text)
	}
	return ""
}

func init() {
	RegisterDriver(gambeatDriver{})
}

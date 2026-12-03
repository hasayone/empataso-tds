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
	// gambitID is the id of the Gambit engine saved in partners.json.
	gambitID = "gambit"
	// gambitHost is the only Gambit reports host. It is the host of the Ezra Public Reports API
	// published at /ext-api/v2/reports/docs. Callers cannot replace it.
	gambitHost = "api.gambeat.network"
	// gambitKeyHeader is the header the reports API requires. The key is never put in the URL.
	gambitKeyHeader = "Api-Key"
	// gambitStatsPath is the flat statistics report.
	gambitStatsPath = "/ext-api/v2/reports/statistics-flat"
	// gambitConversionsPath is the conversions report.
	gambitConversionsPath = "/ext-api/v2/reports/conversions"

	// gambitPerPage is how many rows one statistics or conversions request asks for.
	// Statistics allow at most 1000 and conversions at most 2000, so 1000 fits both.
	gambitPerPage = 1000
	// gambitMaxPages is the most pages one FetchStats or FetchConversions call reads.
	gambitMaxPages = 20
)

// gambitStatsColumns are the statistics columns the call asks the cabinet to return.
// approved_payout is the affiliate commission stored in StatRow.Profit.
// The report types each row as an object; these are the payout and counter columns of that report.
var gambitStatsColumns = []string{
	"approved_payout", "pending_payout", "clicks", "unique_clicks",
	"cv_approved", "cv_pending", "cv_rejected", "rejected_payout",
}

// gambitStatExtra are the statistics columns copied into StatRow.Extra.
// approved_payout is not copied: it is StatRow.Profit.
var gambitStatExtra = []string{
	"pending_payout", "clicks", "unique_clicks",
	"cv_approved", "cv_pending", "cv_rejected", "rejected_payout",
}

// gambitConversionColumns are the conversion columns the call asks the cabinet to return.
var gambitConversionColumns = []string{
	"transaction_id", "conversion_status", "added_timestamp", "payout",
	"currency", "offer", "goal", "geo", "aff_click_id",
}

// gambitDriver reads Gambit affiliate statistics and conversions.
// The cabinet is the Ezra reports API on gambitHost. There is no balance and no offer list
// in that API, and the clicks report is not a method of the driver interface.
// base replaces the origin. Empty means https:// plus gambitHost.
// Tests set base to an httptest server. A user request never does.
type gambitDriver struct {
	base string
}

// gambitInfo is the info object of one reports answer.
// Pagination is the page object. Rows is the flat statistics list.
// Transactions is the conversions list. A call uses only the list of its own report.
type gambitInfo struct {
	Pagination   json.RawMessage `json:"pagination"`
	Rows         json.RawMessage `json:"rows"`
	Transactions json.RawMessage `json:"transactions"`
}

var (
	_ Driver            = gambitDriver{}
	_ StatsDriver       = gambitDriver{}
	_ ConversionsDriver = gambitDriver{}
)

// Spec describes Gambit.
// The key is the Api-Key header. There is no login. Statistics and conversions are offered.
// Balance and offers are not: the reports API has neither method. There is one host and no sites.
func (gambitDriver) Spec() DriverSpec {
	return DriverSpec{
		ID:          gambitID,
		Title:       "Gambit",
		Auth:        AuthHeader,
		NeedsLogin:  false,
		Balance:     false,
		Stats:       true,
		Conversions: true,
		Offers:      false,
	}
}

// FetchBalance reports that the Gambit reports API has no balance method.
// ctx and creds are ignored. Creds.Login and Creds.Token are not read.
// It returns a zero BalanceSnap and ErrNoMethod. It does not perform an HTTP call.
func (gambitDriver) FetchBalance(context.Context, Creds) (BalanceSnap, error) {
	return BalanceSnap{}, ErrNoMethod
}

// FetchStats loads one row per day and currency from from through to, inclusive dates.
// ctx cancels the walk. creds.Token is the Api-Key header. creds.Login is not sent.
// Dates are YYYY-MM-DD. Profit is approved_payout as the cabinet wrote it.
// It returns ErrFormat when an answer is not the flat report or a row has no approved payout,
// and an error when the report has more than gambitMaxPages pages; then no rows are returned.
// An empty key returns an error and makes no HTTP call. No error text holds the key.
func (d gambitDriver) FetchStats(ctx context.Context, creds Creds, from, to time.Time) ([]StatRow, error) {
	body := gambitRange(from, to)
	body["dataType"] = "conversion"
	body["breakdowns"] = []string{"day", "currency"}
	body["columns"] = gambitStatsColumns
	var out []StatRow
	for page := 1; page <= gambitMaxPages; page++ {
		info, err := d.call(ctx, creds, gambitStatsPath, body, page)
		if err != nil {
			return nil, err
		}
		more, list, err := gambitPage(info.Pagination, info.Rows)
		if err != nil {
			return nil, err
		}
		for _, row := range list {
			parsed, err := gambitStatRow(row)
			if err != nil {
				return nil, err
			}
			out = append(out, parsed)
		}
		if !more || len(list) == 0 {
			return out, nil
		}
	}
	return nil, errors.New("gambit: page limit " + strconv.Itoa(gambitMaxPages))
}

// FetchConversions loads the conversions from from through to, inclusive dates.
// ctx cancels the walk. creds.Token is the Api-Key header. creds.Login is not sent.
// It returns ErrFormat when an answer has no transactions list or a transaction has no id,
// and an error when the report has more than gambitMaxPages pages; then no rows are returned.
// An empty key returns an error and makes no HTTP call. No error text holds the key.
func (d gambitDriver) FetchConversions(ctx context.Context, creds Creds, from, to time.Time) ([]ConversionRow, error) {
	body := gambitRange(from, to)
	body["columns"] = gambitConversionColumns
	var out []ConversionRow
	for page := 1; page <= gambitMaxPages; page++ {
		info, err := d.call(ctx, creds, gambitConversionsPath, body, page)
		if err != nil {
			return nil, err
		}
		more, list, err := gambitPage(info.Pagination, info.Transactions)
		if err != nil {
			return nil, err
		}
		for _, row := range list {
			parsed, ok := gambitConversion(row)
			if !ok {
				return nil, ErrFormat
			}
			out = append(out, parsed)
		}
		if !more || len(list) == 0 {
			return out, nil
		}
	}
	return nil, errors.New("gambit: page limit " + strconv.Itoa(gambitMaxPages))
}

// gambitRange is the shared request body: inclusive dates from and to as YYYY-MM-DD, in UTC.
// from and to are the period the caller passed. The map is safe to add fields to.
func gambitRange(from, to time.Time) map[string]any {
	return map[string]any{
		"rangeFrom": from.Format("2006-01-02"),
		"rangeTo":   to.Format("2006-01-02"),
		"timezone":  "UTC",
	}
}

// pageURL builds one report request.
// creds supplies the key, which is checked and not placed in the URL. path is the report path.
// page is 1-based. The page size is gambitPerPage, passed only in the query.
// It returns the URL, or an error that contains neither the key nor an address, when the key is
// empty or the test origin cannot be parsed.
func (d gambitDriver) pageURL(creds Creds, path string, page int) (string, error) {
	if creds.Token == "" {
		return "", errors.New("gambit: no key")
	}
	scheme, host, err := pdrvOrigin(d.base, gambitHost)
	if err != nil {
		return "", errors.New(pdrvRedact("gambit: "+err.Error(), creds.Token))
	}
	q := url.Values{}
	q.Set("page", strconv.Itoa(page))
	q.Set("perPage", strconv.Itoa(gambitPerPage))
	u := url.URL{Scheme: scheme, Host: host, Path: path, RawQuery: q.Encode()}
	return u.String(), nil
}

// call sends one report request and returns its info object.
// path is the report path. body is encoded as JSON. page is the page asked for.
// It returns ErrPartnerAuth for HTTP 401 and 403, ErrFormat when the answer has no info object,
// and a plain error otherwise. No error text holds the key or the address.
func (d gambitDriver) call(ctx context.Context, creds Creds, path string, body map[string]any, page int) (gambitInfo, error) {
	rawURL, err := d.pageURL(creds, path, page)
	if err != nil {
		return gambitInfo{}, err
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return gambitInfo{}, errors.New("gambit: request not built")
	}
	raw, err := gambitDo(ctx, pdrvClient(d.base), rawURL, payload, creds.Token)
	if err != nil {
		return gambitInfo{}, err
	}
	var env struct {
		Info *gambitInfo `json:"info"`
	}
	if json.Unmarshal(raw, &env) != nil || env.Info == nil {
		return gambitInfo{}, ErrFormat
	}
	return *env.Info, nil
}

// gambitDo sends one POST and returns the body.
// ctx cancels the call. client is the production client or the loopback client used in tests.
// rawURL is the full address and must not contain the key. body is the JSON request.
// token is sent as the Api-Key header and is removed from any error text.
// It returns ErrPartnerAuth for HTTP 401 and 403. It returns an error when the request cannot
// be sent, the transport fails, the status is outside 200–299, or the body is over pdrvBodyLimit.
// The error does not contain rawURL. Redirects are not followed.
func gambitDo(ctx context.Context, client *http.Client, rawURL string, body []byte, token string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, rawURL, bytes.NewReader(body))
	if err != nil {
		return nil, errors.New(pdrvRedact("gambit: request not built", token))
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(gambitKeyHeader, token)
	res, err := client.Do(req)
	if err != nil {
		return nil, pdrvFail("gambit", err, token)
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden {
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4096))
		return nil, ErrPartnerAuth
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4096))
		return nil, errors.New(pdrvRedact("gambit: http "+strconv.Itoa(res.StatusCode), token))
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, pdrvBodyLimit+1))
	if err != nil {
		return nil, pdrvFail("gambit", err, token)
	}
	if len(raw) > pdrvBodyLimit {
		return nil, errors.New(pdrvRedact("gambit: response too large", token))
	}
	return raw, nil
}

// gambitPage reads one report page.
// pagination is the info.pagination object. list is info.rows or info.transactions.
// It returns whether another page follows, and the row objects.
// It returns ErrFormat when pagination is missing or list is not a JSON array.
func gambitPage(pagination, list json.RawMessage) (bool, []map[string]json.RawMessage, error) {
	more, err := gambitMore(pagination)
	if err != nil {
		return false, nil, err
	}
	rows, err := gambitArray(list)
	if err != nil {
		return false, nil, err
	}
	return more, rows, nil
}

// gambitMore reads pagination.hasMore.
// raw is the pagination object. It returns ErrFormat when raw is missing, null, or not an object.
func gambitMore(raw json.RawMessage) (bool, error) {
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

// gambitArray decodes a flat list of row objects.
// raw is info.rows or info.transactions. A nested object is not a list.
// It returns ErrFormat when raw is missing, null, or not a JSON array.
func gambitArray(raw json.RawMessage) ([]map[string]json.RawMessage, error) {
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

// gambitStatRow maps one statistics object to a StatRow.
// row is one element of info.rows. Money and counters keep their JSON spelling.
// It returns ErrFormat when approved_payout is missing, null, or not a scalar or a value object.
func gambitStatRow(row map[string]json.RawMessage) (StatRow, error) {
	profit := gambitLabel(row["approved_payout"])
	if profit == "" {
		return StatRow{}, ErrFormat
	}
	date := gambitLabel(row["day"])
	if date == "" {
		date = gambitLabel(row["date"])
	}
	var extra map[string]string
	for _, key := range gambitStatExtra {
		text := gambitLabel(row[key])
		if text == "" {
			continue
		}
		if extra == nil {
			extra = make(map[string]string, len(gambitStatExtra))
		}
		extra[key] = text
	}
	return StatRow{Date: date, Currency: gambitLabel(row["currency"]), Profit: profit, Extra: extra}, nil
}

// gambitConversion maps one transaction object to a ConversionRow.
// row is one element of info.transactions. It returns false when the transaction has no id.
func gambitConversion(row map[string]json.RawMessage) (ConversionRow, bool) {
	id := gambitLabel(row["transaction_id"])
	if id == "" {
		return ConversionRow{}, false
	}
	payout := gambitLabel(row["payout"])
	offerID, offerTitle := gambitOffer(row["offer"])
	return ConversionRow{
		ID:         id,
		Status:     gambitLabel(row["conversion_status"]),
		CreatedAt:  gambitLabel(row["added_timestamp"]),
		Currency:   gambitLabel(row["currency"]),
		Payouts:    payout,
		Goal:       gambitLabel(row["goal"]),
		OfferID:    offerID,
		OfferTitle: offerTitle,
		Country:    gambitCountry(row),
		ClickID:    gambitLabel(row["aff_click_id"]),
	}, true
}

// gambitOffer reads an offer that the report writes as a scalar id or as an object with id and value.
// raw is the offer field. The id is the scalar or the object id. The title is the object value.
// A missing or unreadable offer returns two empty strings.
func gambitOffer(raw json.RawMessage) (string, string) {
	if text, ok := rawText(raw); ok {
		return strings.TrimSpace(text), ""
	}
	var obj struct {
		ID    json.RawMessage `json:"id"`
		Value json.RawMessage `json:"value"`
	}
	if json.Unmarshal(raw, &obj) != nil {
		return "", ""
	}
	return gambitLabel(obj.ID), gambitLabel(obj.Value)
}

// gambitCountry reads the ISO country of a transaction.
// row is one transaction. A geo object uses country_code. A scalar geo or country is used as written.
// It returns an empty string when none of those fields is present.
func gambitCountry(row map[string]json.RawMessage) string {
	raw := bytes.TrimSpace(row["geo"])
	if len(raw) > 0 && !bytes.Equal(raw, []byte("null")) {
		if text, ok := rawText(raw); ok {
			return strings.TrimSpace(text)
		}
		var geo struct {
			Code json.RawMessage `json:"country_code"`
		}
		if json.Unmarshal(raw, &geo) == nil {
			if text := gambitLabel(geo.Code); text != "" {
				return text
			}
		}
	}
	return gambitLabel(row["country"])
}

// gambitLabel returns the text of a scalar JSON value, or of the value or id field when it is an object.
// raw is one encoded value. A number keeps its literal. Quotes are removed from a string.
// It returns an empty string for a missing value, null, a list, or an object without a scalar value and id.
func gambitLabel(raw json.RawMessage) string {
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
	RegisterDriver(gambitDriver{})
}

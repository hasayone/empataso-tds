package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"sort"
	"time"
)

const (
	// maggicoHost is the only Maggico API host. Callers cannot replace it.
	maggicoHost = "maggicoaffiliates.com"
	// maggicoStatsPath is the remote statistics document.
	maggicoStatsPath = "/api/stats"
)

// maggicoExtraKeys are the statistic fields copied into StatRow.Extra.
// Names match the JSON keys, including GEO and NGR.
var maggicoExtraKeys = []string{
	"GEO", "rotator", "NGR", "deposits",
	"first_deposit_count", "registrations", "revshare_income",
}

// maggicoDriver loads Maggico affiliate statistics.
// base replaces the origin. Empty means https:// plus maggicoHost.
// Tests set base to an httptest server. A user request never does.
type maggicoDriver struct {
	base string
}

// Spec describes Maggico.
// The token is a query parameter. There is no login, no balance method, and a statistics method.
func (maggicoDriver) Spec() DriverSpec {
	return DriverSpec{
		ID:         "maggico",
		Title:      "Maggico",
		Auth:       AuthQuery,
		NeedsLogin: false,
		Balance:    false,
		Stats:      true,
	}
}

// FetchBalance reports that Maggico has no balance method.
// ctx and creds are ignored.
// It returns a zero BalanceSnap and ErrNoMethod. It does not perform an HTTP call.
func (maggicoDriver) FetchBalance(context.Context, Creds) (BalanceSnap, error) {
	return BalanceSnap{}, ErrNoMethod
}

// FetchStats loads Maggico statistics from from through to, inclusive dates.
// ctx cancels the call. creds.Token is sent as the query token. Dates are YYYY-MM-DD.
// A period answer is an object of date to rows. A single day may be a bare array.
// Numbers may be JSON numbers or strings. A minus sign is kept.
// Profit is web_cpa_income when that field is a scalar, otherwise GGR.
// It returns ErrFormat when the body is neither shape, or a row has neither money field.
func (d maggicoDriver) FetchStats(ctx context.Context, creds Creds, from, to time.Time) ([]StatRow, error) {
	rawURL, err := d.statsURL(creds, from, to)
	if err != nil {
		return nil, err
	}
	raw, err := pdrvGet(ctx, pdrvClient(d.base), rawURL, creds.Token, "maggico")
	if err != nil {
		return nil, err
	}
	return parseMaggico(raw)
}

// statsURL builds the statistics request.
// creds supplies the token. from and to are the inclusive dates.
// It returns the URL, or an error whose text does not contain the token or the address,
// when the test origin cannot be parsed.
func (d maggicoDriver) statsURL(creds Creds, from, to time.Time) (string, error) {
	scheme, host, err := pdrvOrigin(d.base, maggicoHost)
	if err != nil {
		return "", errors.New(pdrvRedact("maggico: "+err.Error(), creds.Token))
	}
	u := url.URL{Scheme: scheme, Host: host, Path: maggicoStatsPath}
	q := url.Values{}
	q.Set("token", creds.Token)
	q.Set("date_from", from.Format("2006-01-02"))
	q.Set("date_to", to.Format("2006-01-02"))
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// parseMaggico decodes a statistics body.
// raw is the response. Leading space is ignored. An array is one day.
// An object maps a date key to an array of rows. Date keys are visited in order.
// It returns ErrFormat when the JSON is neither shape or a row has no money field.
func parseMaggico(raw []byte) ([]StatRow, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return nil, ErrFormat
	}
	switch raw[0] {
	case '[':
		var rows []map[string]json.RawMessage
		if err := json.Unmarshal(raw, &rows); err != nil {
			return nil, ErrFormat
		}
		return maggicoRows(rows, "")
	case '{':
		var days map[string][]map[string]json.RawMessage
		if err := json.Unmarshal(raw, &days); err != nil {
			return nil, ErrFormat
		}
		keys := make([]string, 0, len(days))
		for key := range days {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		var out []StatRow
		for _, key := range keys {
			part, err := maggicoRows(days[key], key)
			if err != nil {
				return nil, err
			}
			out = append(out, part...)
		}
		return out, nil
	default:
		return nil, ErrFormat
	}
}

// maggicoRows maps one day's rows.
// rows are the statistic objects. dayKey is the object key, empty for a bare array.
// It returns ErrFormat when any row has neither web_cpa_income nor GGR as a scalar.
func maggicoRows(rows []map[string]json.RawMessage, dayKey string) ([]StatRow, error) {
	out := make([]StatRow, 0, len(rows))
	for _, row := range rows {
		parsed, err := maggicoRow(row, dayKey)
		if err != nil {
			return nil, err
		}
		out = append(out, parsed)
	}
	return out, nil
}

// maggicoRow maps one statistic object to a StatRow.
// row is the object. dayKey is used as the date when stats_date is absent or empty.
// Profit prefers web_cpa_income over GGR. Negative literals are kept.
// It returns ErrFormat when both money fields are missing, null, or not scalars.
func maggicoRow(row map[string]json.RawMessage, dayKey string) (StatRow, error) {
	profit, ok := maggicoProfit(row)
	if !ok {
		return StatRow{}, ErrFormat
	}
	date := dayKey
	if text, ok := rawText(row["stats_date"]); ok && text != "" {
		date = text
	}
	currency, _ := rawText(row["currency_name"])
	var extra map[string]string
	for _, key := range maggicoExtraKeys {
		text, ok := rawText(row[key])
		if !ok {
			continue
		}
		if extra == nil {
			extra = make(map[string]string, len(maggicoExtraKeys))
		}
		extra[key] = text
	}
	return StatRow{Date: date, Currency: currency, Profit: profit, Extra: extra}, nil
}

// maggicoProfit chooses the money value of one row.
// row is the statistic object.
// It returns the text and true. web_cpa_income wins when it is a scalar, including zero
// and a negative number. Otherwise GGR is used. Both absent returns false.
func maggicoProfit(row map[string]json.RawMessage) (string, bool) {
	if text, ok := rawText(row["web_cpa_income"]); ok {
		return text, true
	}
	if text, ok := rawText(row["GGR"]); ok {
		return text, true
	}
	return "", false
}

func init() {
	RegisterDriver(maggicoDriver{})
}

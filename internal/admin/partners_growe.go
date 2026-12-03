package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/hasayone/empataso-tds/internal/security"
)

const (
	// groweHost is the only Growe API host. Callers cannot replace it.
	groweHost = "api.growe.partners"
	// groweStatsPath is the affiliate statistics report.
	groweStatsPath = "/data/affiliate_statistics/reports"

	// growePerPage is how many report rows one request asks for.
	growePerPage = 100
	// groweMaxPages is the most report pages one FetchStats call reads.
	groweMaxPages = 20

	// pdrvTimeout bounds one partner HTTP call, including the body.
	pdrvTimeout = 30 * time.Second
	// pdrvBodyLimit is the largest response body a partner call keeps.
	pdrvBodyLimit = 4 << 20
)

// pdrvHTTP calls partner APIs in production.
// It does not follow redirects and refuses a dial to a non-public address.
var pdrvHTTP = newPdrvClient(true)

// pdrvLoopback is the client tests use against httptest.
// httptest listens on loopback, which pdrvHTTP rejects.
// Nothing reads this client unless a driver base was set by a test.
var pdrvLoopback = newPdrvClient(false)

// groweDriver loads Growe affiliate statistics.
// base replaces the origin. Empty means https:// plus groweHost.
// Tests set base to an httptest server. A user request never does.
type groweDriver struct {
	base string
}

// groweExtraKeys are the report fields copied into StatRow.Extra.
// affiliate_id is intentionally absent.
var groweExtraKeys = []string{
	"brand", "tracker_name", "ngr", "deposits",
	"ftd_count", "registration", "cpa_count", "deposit_count",
}

// newPdrvClient builds an HTTP client that does not follow redirects.
// guard attaches security.GuardDial when true.
// The timeout is pdrvTimeout. A nil error is not returned; the client is always built.
func newPdrvClient(guard bool) *http.Client {
	dialer := &net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}
	if guard {
		dialer.Control = security.GuardDial
	}
	return &http.Client{
		Timeout: pdrvTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
		Transport: &http.Transport{
			Proxy:               nil,
			DialContext:         dialer.DialContext,
			TLSHandshakeTimeout: 5 * time.Second,
			IdleConnTimeout:     30 * time.Second,
			MaxIdleConns:        2,
		},
	}
}

// pdrvClient chooses the HTTP client for one call.
// testBase empty returns the production client. Any other value returns the
// loopback client, because that value is an httptest URL.
func pdrvClient(testBase string) *http.Client {
	if testBase != "" {
		return pdrvLoopback
	}
	return pdrvHTTP
}

// pdrvOrigin resolves the scheme and host for a call.
// testBase empty returns https and host. Otherwise testBase is parsed and only
// its scheme and host are used.
// It returns an error when testBase is not an absolute http or https URL.
// The error text is fixed and does not include testBase.
func pdrvOrigin(testBase, host string) (string, string, error) {
	if testBase == "" {
		return "https", host, nil
	}
	u, err := url.Parse(testBase)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return "", "", errors.New("address")
	}
	return u.Scheme, u.Host, nil
}

// pdrvRedact removes secret from msg.
// secret empty returns msg unchanged, so an empty secret is not inserted between letters.
// The query-escaped form is removed as well, because the token travels in the query string.
func pdrvRedact(msg, secret string) string {
	if secret == "" {
		return msg
	}
	msg = strings.ReplaceAll(msg, secret, "")
	if esc := url.QueryEscape(secret); esc != "" && esc != secret {
		msg = strings.ReplaceAll(msg, esc, "")
	}
	return msg
}

// pdrvGet performs one GET and returns the body.
// ctx cancels the call. rawURL is the full address. token is removed from any
// error text. who is the driver name used as the error prefix.
// It returns an error on a request that cannot be sent, a transport failure,
// a body over pdrvBodyLimit, or an HTTP status outside 200–299.
// HTTP 401 and 403 are ErrPartnerAuth. The error does not contain rawURL.
// Redirects are not followed.
func pdrvGet(ctx context.Context, client *http.Client, rawURL, token, who string) ([]byte, error) {
	return pdrvDo(ctx, client, http.MethodGet, rawURL, nil, token, who)
}

// pdrvGetBearer performs one GET and sends Authorization: Bearer token.
// ctx cancels the call. rawURL is the full address. token is the bearer secret and is
// removed from any error text. who is the driver name used as the error prefix.
// It returns the errors of pdrvGet. The token is not written into the URL.
// Redirects are not followed.
func pdrvGetBearer(ctx context.Context, client *http.Client, rawURL, token, who string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, errors.New(pdrvRedact(who+": request not built", token))
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	return pdrvRead(client, req, token, who)
}

// pdrvDo performs one request and returns the body.
// method is the HTTP method. body is sent as application/json when it is not nil.
// The other arguments and the errors are those of pdrvGet.
func pdrvDo(ctx context.Context, client *http.Client, method, rawURL string, body []byte, token, who string) ([]byte, error) {
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, rawURL, reader)
	if err != nil {
		return nil, errors.New(pdrvRedact(who+": request not built", token))
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return pdrvRead(client, req, token, who)
}

// pdrvRead performs req and returns the body.
// token is removed from error text. who prefixes the error.
// It returns ErrPartnerAuth for HTTP 401 and 403, an error for any other status outside
// 200–299, for a body over pdrvBodyLimit and for a transport failure.
// The URL of req is not copied into the error. Redirects are not followed by the client.
func pdrvRead(client *http.Client, req *http.Request, token, who string) ([]byte, error) {
	res, err := client.Do(req)
	if err != nil {
		return nil, pdrvFail(who, err, token)
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden {
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4096))
		return nil, ErrPartnerAuth
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4096))
		return nil, errors.New(pdrvRedact(who+": http "+strconv.Itoa(res.StatusCode), token))
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, pdrvBodyLimit+1))
	if err != nil {
		return nil, pdrvFail(who, err, token)
	}
	if len(raw) > pdrvBodyLimit {
		return nil, errors.New(pdrvRedact(who+": response too large", token))
	}
	return raw, nil
}

// pdrvFail maps a transport error to a fixed message.
// who is the driver prefix. err selects timeout versus a generic failure. token is
// stripped from that message.
// It returns "timeout" when err is a deadline, otherwise "request failed".
// The URL inside err is not copied: a query token would ride along with it.
func pdrvFail(who string, err error, token string) error {
	kind := "request failed"
	var ne net.Error
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout()) {
		kind = "timeout"
	}
	return errors.New(pdrvRedact(who+": "+kind, token))
}

// rawText converts one JSON value to the text that was in the document.
// A JSON string loses its quotes. A number keeps its literal, including a leading minus.
// raw is one encoded value.
// It returns false when raw is empty, null, or an object or array.
func rawText(raw json.RawMessage) (string, bool) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return "", false
	}
	switch raw[0] {
	case '"':
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return "", false
		}
		return s, true
	case '{', '[':
		return "", false
	default:
		return string(raw), true
	}
}

// Spec describes Growe.
// The token is a query parameter. There is no login, no balance method, and a statistics method.
func (groweDriver) Spec() DriverSpec {
	return DriverSpec{
		ID:         "growe",
		Title:      "Growe",
		Auth:       AuthQuery,
		NeedsLogin: false,
		Balance:    false,
		Stats:      true,
	}
}

// FetchBalance reports that Growe has no balance method.
// ctx and creds are ignored.
// It returns a zero BalanceSnap and ErrNoMethod. It does not perform an HTTP call.
func (groweDriver) FetchBalance(context.Context, Creds) (BalanceSnap, error) {
	return BalanceSnap{}, ErrNoMethod
}

// FetchStats loads Growe report rows from from through to, inclusive dates.
// ctx cancels the walk. creds.Token is sent as the query token. Dates are YYYY-MM-DD.
// It returns one StatRow per report row. Profit, ngr and deposits stay the JSON text.
// It returns ErrNoMethod never: the method exists. ErrFormat when a row has no profit.
// It returns an error when a page cannot be read, or when the report has more than
// groweMaxPages pages. In that last case no rows are returned.
func (d groweDriver) FetchStats(ctx context.Context, creds Creds, from, to time.Time) ([]StatRow, error) {
	var out []StatRow
	for page := 1; page <= groweMaxPages; page++ {
		rawURL, err := d.pageURL(creds, from, to, page)
		if err != nil {
			return nil, err
		}
		raw, err := pdrvGet(ctx, pdrvClient(d.base), rawURL, creds.Token, "growe")
		if err != nil {
			return nil, err
		}
		rows, total, err := parseGrowePage(raw)
		if err != nil {
			return nil, err
		}
		out = append(out, rows...)
		if total <= page {
			return out, nil
		}
	}
	return nil, fmt.Errorf("growe: page limit %d", groweMaxPages)
}

// pageURL builds one report request.
// creds supplies the token. from and to are the inclusive dates. page is 1-based.
// It returns the URL, or an error whose text does not contain the token or the address,
// when the test origin cannot be parsed.
func (d groweDriver) pageURL(creds Creds, from, to time.Time, page int) (string, error) {
	scheme, host, err := pdrvOrigin(d.base, groweHost)
	if err != nil {
		return "", errors.New(pdrvRedact("growe: "+err.Error(), creds.Token))
	}
	u := url.URL{Scheme: scheme, Host: host, Path: groweStatsPath}
	q := url.Values{}
	q.Set("token", creds.Token)
	q.Set("start", from.Format("2006-01-02"))
	q.Set("end", to.Format("2006-01-02"))
	q.Set("per_page", strconv.Itoa(growePerPage))
	q.Set("page", strconv.Itoa(page))
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// parseGrowePage decodes one reports page.
// raw is the response body.
// It returns the rows and total_pages. A missing total_pages is zero, which stops the walk.
// It returns ErrFormat when the body is not the report object or a row has no profit.
func parseGrowePage(raw []byte) ([]StatRow, int, error) {
	var env struct {
		Data       []map[string]json.RawMessage `json:"data"`
		TotalPages int                          `json:"total_pages"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, 0, ErrFormat
	}
	out := make([]StatRow, 0, len(env.Data))
	for _, row := range env.Data {
		parsed, err := groweRow(row)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, parsed)
	}
	return out, env.TotalPages, nil
}

// groweRow maps one report object to a StatRow.
// row is one element of data. Money fields keep their JSON spelling.
// It returns ErrFormat when profit is missing, null, or not a scalar.
// affiliate_id is not copied.
func groweRow(row map[string]json.RawMessage) (StatRow, error) {
	profit, ok := rawText(row["profit"])
	if !ok {
		return StatRow{}, ErrFormat
	}
	date, _ := rawText(row["transaction_date"])
	currency, _ := rawText(row["currency"])
	var extra map[string]string
	for _, key := range groweExtraKeys {
		text, ok := rawText(row[key])
		if !ok {
			continue
		}
		if extra == nil {
			extra = make(map[string]string, len(groweExtraKeys))
		}
		extra[key] = text
	}
	return StatRow{Date: date, Currency: currency, Profit: profit, Extra: extra}, nil
}

func init() {
	RegisterDriver(groweDriver{})
}

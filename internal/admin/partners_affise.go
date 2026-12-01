package admin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/hasayone/empataso-tds/internal/security"
)

const (
	// affiseID is the id of the one Affise engine; the cabinet is a site setting inside it.
	affiseID = "affise"
	// affiseBalancePath is the balance path of the Affise API 3.0.
	affiseBalancePath = "/3.0/balance"
	affiseStatsGetByDate = "/3.0/stats/getbydate"
	affiseStatsGetByHour = "/3.0/stats/getbyhour"
	affiseStatsGetBySub  = "/3.0/stats/getbysub"
	affiseStatsCustom    = "/3.0/stats/custom"
	affiseConversionsPath = "/3.0/stats/conversions"
	affiseOffersPath      = "/3.0/partner/offers"
	// affiseStatsLimit is how many stat rows one statistics request asks for.
	affiseStatsLimit = 100
	// affiseStatsMaxPages is the most statistics pages one statistics call reads.
	affiseStatsMaxPages = 5
	// affiseListMaxPages is the most pages one conversions or offers call reads.
	affiseListMaxPages = 5
	// affiseBody is the largest answer read from Affise, in bytes.
	affiseBody = 1 << 20
	// affiseTimeout bounds a whole Affise request.
	affiseTimeout = 20 * time.Second
)

// affiseSites lists the Affise cabinets the panel can read, as sites of the one engine. The hosts
// are fixed here; no address ever comes from a user. The title is the caption of the site.
var affiseSites = []struct{ id, title, host string }{
	{"q3", "Q3", "api-nsqnetwork.affise.com"},
	{"gulfstream", "Gulfstream", "api-gulfstream.affise.com"},
	{"kultra", "Kultra", "api-kultra.affise.com"},
	{"3snet", "3snet", "api-3snet.affise.com"},
}

// affiseStatSlices maps a statistics slice id to the Affise API path.
var affiseStatSlices = map[string]string{
	"getbydate": affiseStatsGetByDate,
	"getbyhour": affiseStatsGetByHour,
	"getbysub":  affiseStatsGetBySub,
	"custom":    affiseStatsCustom,
}

func init() {
	RegisterDriver(newAffiseDriver())
}

// affiseDriver reads the balance and the statistics of an Affise cabinet chosen by Creds.Site.
// base replaces "https://"+host and client replaces the HTTP client; both are set by tests only.
type affiseDriver struct {
	spec   DriverSpec
	base   string
	client *http.Client
}

var (
	_ Driver            = (*affiseDriver)(nil)
	_ StatsDriver       = (*affiseDriver)(nil)
	_ StatsSliceDriver  = (*affiseDriver)(nil)
	_ ConversionsDriver = (*affiseDriver)(nil)
	_ OffersDriver      = (*affiseDriver)(nil)
)

// newAffiseDriver returns the Affise engine. It authorizes with the API-Key header, needs no login,
// offers the balance and the statistics, and lists the cabinets of affiseSites as its sites.
func newAffiseDriver() *affiseDriver {
	sites := make([]DriverSite, 0, len(affiseSites))
	for _, s := range affiseSites {
		sites = append(sites, DriverSite{ID: s.id, Title: s.title})
	}
	return &affiseDriver{
		spec: DriverSpec{
			ID: affiseID, Title: "Affise", Auth: AuthHeader,
			Balance: true, Stats: true, Conversions: true, Offers: true,
			StatsSlices: []string{"getbydate", "getbyhour", "getbysub", "custom"},
			Sites:       sites,
		},
	}
}

// StatSlices returns the statistics slice ids of Affise.
func (d *affiseDriver) StatSlices() []string { return slices.Clone(d.spec.StatsSlices) }

// Spec returns the description of the driver.
func (d *affiseDriver) Spec() DriverSpec { return d.spec }

// newAffiseClient builds the HTTP client of the Affise drivers. It never follows a redirect, has
// a timeout and reads no proxy from the environment. control, when not nil, runs on every
// connection before it is made; production passes security.GuardDial so a private address is refused.
func newAffiseClient(control func(network, address string, c syscall.RawConn) error) *http.Client {
	dialer := &net.Dialer{Timeout: 10 * time.Second, Control: control}
	return &http.Client{
		Timeout:       affiseTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport: &http.Transport{
			DialContext:           dialer.DialContext,
			TLSHandshakeTimeout:   10 * time.Second,
			ResponseHeaderTimeout: 15 * time.Second,
			MaxIdleConns:          4,
			IdleConnTimeout:       30 * time.Second,
		},
	}
}

// affiseDefaultClient is the guarded client every production Affise driver shares.
var affiseDefaultClient = sync.OnceValue(func() *http.Client { return newAffiseClient(security.GuardDial) })

// httpClient returns the client of the driver.
func (d *affiseDriver) httpClient() *http.Client {
	if d.client != nil {
		return d.client
	}
	return affiseDefaultClient()
}

// requestURL returns the address of path on the cabinet of site. query is added when not empty.
// The host comes from affiseSites only; the one exception is d.base, set by tests.
// It returns an error when the site is not one of the engine's, so no request is made for it.
func (d *affiseDriver) requestURL(site, path string, query url.Values) (string, error) {
	origin := d.base
	if origin == "" {
		host := ""
		for _, s := range affiseSites {
			if s.id == site {
				host = s.host
			}
		}
		if host == "" {
			return "", errors.New("partner: site is not chosen")
		}
		origin = "https://" + host
	}
	if len(query) == 0 {
		return origin + path, nil
	}
	return origin + path + "?" + query.Encode(), nil
}

// affiseFlexString accepts a JSON string or number for ids Affise may send either way.
type affiseFlexString string

// UnmarshalJSON reads a quoted string or a number and stores its decimal text.
func (s *affiseFlexString) UnmarshalJSON(b []byte) error {
	raw := strings.TrimSpace(string(b))
	if raw == "null" {
		*s = ""
		return nil
	}
	if len(raw) > 0 && raw[0] == '"' {
		var t string
		if json.Unmarshal(b, &t) != nil {
			return errors.New("not a string")
		}
		*s = affiseFlexString(strings.TrimSpace(t))
		return nil
	}
	var n json.Number
	if json.Unmarshal(b, &n) != nil {
		return errors.New("not id")
	}
	*s = affiseFlexString(n.String())
	return nil
}

func (s affiseFlexString) String() string { return string(s) }

// affiseAmount is a currency amount that Affise writes as a JSON number or as a numeric string.
type affiseAmount float64

// UnmarshalJSON reads a number or a quoted number. Anything else, and NaN or infinity, is an error.
func (a *affiseAmount) UnmarshalJSON(b []byte) error {
	s := strings.Trim(strings.TrimSpace(string(b)), `"`)
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return errors.New("not an amount")
	}
	*a = affiseAmount(v)
	return nil
}

// affiseAmounts is a map of currency code to amount. An empty JSON array, which some APIs write
// for an empty map, is an empty map; JSON null leaves the map nil, the same as a missing key.
type affiseAmounts map[string]affiseAmount

// UnmarshalJSON reads an object of amounts, an empty array or null. Any other value is an error.
func (m *affiseAmounts) UnmarshalJSON(b []byte) error {
	switch s := strings.TrimSpace(string(b)); {
	case s == "null":
		return nil
	case s == "[]":
		*m = affiseAmounts{}
		return nil
	}
	var out map[string]affiseAmount
	if err := json.Unmarshal(b, &out); err != nil {
		return err
	}
	*m = out
	return nil
}

// affiseBalanceBody is the answer of GET /3.0/balance: status 1 when present and the three maps of
// currency code to amount. A nil map means the answer lacked it. Some cabinets omit status; then
// only the three maps are checked.
type affiseBalanceBody struct {
	Status  *int `json:"status"`
	Balance *struct {
		Balance   affiseAmounts `json:"balance"`
		Hold      affiseAmounts `json:"hold"`
		Available affiseAmounts `json:"available"`
	} `json:"balance"`
}

// get sends one GET of path with query to the cabinet of creds.Site and returns the body.
// The key goes in the API-Key header only, never in the address; a redirect is not followed, the
// client dials through security.GuardDial, the request has a timeout and the body is cut at
// affiseBody bytes. It returns ErrPartnerAuth for HTTP 401 and 403, and a plain error for an empty
// key, an unknown site, another status, a transport failure or a cancelled context. No error text
// holds the address or the key.
func (d *affiseDriver) get(ctx context.Context, creds Creds, path string, query url.Values) ([]byte, error) {
	token := strings.TrimSpace(creds.Token)
	if token == "" {
		return nil, errors.New("partner: token is empty")
	}
	target, err := d.requestURL(creds.Site, path, query)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, errors.New("partner: request was not built")
	}
	req.Header.Set("API-Key", token)
	req.Header.Set("Accept", "application/json")
	resp, err := d.httpClient().Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("partner: request stopped: %w", ctx.Err())
		}
		return nil, errors.New("partner: request failed")
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return nil, ErrPartnerAuth
	case resp.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("partner: http status %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, affiseBody))
	if err != nil {
		return nil, errors.New("partner: answer was not read")
	}
	return raw, nil
}

// FetchBalance asks GET /3.0/balance of the cabinet of creds.Site (see get for the request rules).
// The answer must hold the three maps balance.balance, balance.hold and balance.available and
// status 1 when status is present; the currency codes are upper-cased. It returns ErrFormat for
// a body that is not that shape, and the errors of get otherwise.
func (d *affiseDriver) FetchBalance(ctx context.Context, creds Creds) (BalanceSnap, error) {
	raw, err := d.get(ctx, creds, affiseBalancePath, nil)
	if err != nil {
		return BalanceSnap{}, err
	}
	return parseAffiseBalance(raw)
}

// affiseStatusSlices are the action groups of a day row the report keeps, in output order.
var affiseStatusSlices = []string{"confirmed", "pending", "declined", "hold"}

// affiseAction is one action group of a day row. A missing or null number is nil.
type affiseAction struct {
	Revenue *affiseAmount `json:"revenue"`
	Charge  *affiseAmount `json:"charge"`
	Earning *affiseAmount `json:"earning"`
	Count   *affiseAmount `json:"count"`
}

// affiseStatsBody is the answer of GET /3.0/stats/getbydate: status 1, one entry per day in stats
// (an empty list for an empty period) and the paging in pagination.
type affiseStatsBody struct {
	Status int `json:"status"`
	Stats  []struct {
		Slice   json.RawMessage `json:"slice"`
		Traffic struct {
			Raw  json.RawMessage `json:"raw"`
			Uniq json.RawMessage `json:"uniq"`
		} `json:"traffic"`
		Actions map[string]affiseAction `json:"actions"`
	} `json:"stats"`
	Pagination struct {
		TotalCount int `json:"total_count"`
	} `json:"pagination"`
}

// FetchStats asks GET /3.0/stats/getbydate for the period from through to of creds.Site.
func (d *affiseDriver) FetchStats(ctx context.Context, creds Creds, from, to time.Time) ([]StatRow, error) {
	return d.FetchStatsSlice(ctx, creds, "getbydate", from, to)
}

// FetchStatsSlice loads one Affise statistics endpoint named slice for the period from through to.
// An unknown slice returns ErrNoMethod and makes no HTTP call. For getbysub filter[offer][0]=0 is
// sent, for custom slice[0]=day. It returns ErrFormat for an unexpected body and the errors of get
// otherwise.
func (d *affiseDriver) FetchStatsSlice(ctx context.Context, creds Creds, slice string, from, to time.Time) ([]StatRow, error) {
	path, ok := affiseStatSlices[slice]
	if !ok {
		return nil, ErrNoMethod
	}
	var out []StatRow
	for page := 1; page <= affiseStatsMaxPages; page++ {
		query := url.Values{}
		query.Set("filter[date_from]", from.Format("2006-01-02"))
		query.Set("filter[date_to]", to.Format("2006-01-02"))
		query.Set("orderType", "asc")
		query.Set("limit", strconv.Itoa(affiseStatsLimit))
		query.Set("page", strconv.Itoa(page))
		switch slice {
		case "getbysub":
			query.Set("filter[offer][0]", "0")
		case "custom":
			query.Set("slice[0]", "day")
		}
		raw, err := d.get(ctx, creds, path, query)
		if err != nil {
			return nil, err
		}
		rows, total, err := parseAffiseStats(raw)
		if err != nil {
			return nil, err
		}
		out = append(out, rows...)
		if len(rows) == 0 || len(out) >= total {
			return out, nil
		}
	}
	return out, nil
}

// parseAffiseStats decodes one page of GET /3.0/stats/getbydate.
// It returns the day rows and the total_count of the report. It returns ErrFormat when the body is
// not JSON, status is not 1, the stats list is missing or a row has no total actions.
func parseAffiseStats(raw []byte) ([]StatRow, int, error) {
	var body affiseStatsBody
	if json.Unmarshal(raw, &body) != nil || body.Status != 1 || body.Stats == nil {
		return nil, 0, ErrFormat
	}
	out := make([]StatRow, 0, len(body.Stats))
	for _, day := range body.Stats {
		total, ok := day.Actions["total"]
		if !ok || total.Revenue == nil {
			return nil, 0, ErrFormat
		}
		extra := map[string]string{}
		putText := func(key string, v *affiseAmount) {
			if v != nil {
				extra[key] = strconv.FormatFloat(float64(*v), 'f', -1, 64)
			}
		}
		putRaw := func(key string, v json.RawMessage) {
			if text, ok := rawText(v); ok {
				extra[key] = text
			}
		}
		putRaw("raw", day.Traffic.Raw)
		putRaw("uniq", day.Traffic.Uniq)
		putText("charge", total.Charge)
		putText("earning", total.Earning)
		putText("count", total.Count)
		for _, status := range affiseStatusSlices {
			act := day.Actions[status]
			putText(status+"_revenue", act.Revenue)
			putText(status+"_count", act.Count)
		}
		label, err := affiseSliceLabel(day.Slice)
		if err != nil {
			return nil, 0, ErrFormat
		}
		out = append(out, StatRow{
			Date:   label,
			Profit: strconv.FormatFloat(float64(*total.Revenue), 'f', -1, 64),
			Extra:  extra,
		})
	}
	return out, body.Pagination.TotalCount, nil
}

// parseAffiseBalance decodes the body of GET /3.0/balance.
// It returns ErrFormat when the body is not JSON, status is present and not 1, or one of the three maps is missing.
func parseAffiseBalance(raw []byte) (BalanceSnap, error) {
	var body affiseBalanceBody
	if json.Unmarshal(raw, &body) != nil || body.Balance == nil {
		return BalanceSnap{}, ErrFormat
	}
	if body.Status != nil && *body.Status != 1 {
		return BalanceSnap{}, ErrFormat
	}
	b := body.Balance
	if b.Balance == nil || b.Hold == nil || b.Available == nil {
		return BalanceSnap{}, ErrFormat
	}
	return BalanceSnap{Balance: affiseMap(b.Balance), Hold: affiseMap(b.Hold), Available: affiseMap(b.Available)}, nil
}

// affiseMap converts in to a map by upper-cased, trimmed currency code.
func affiseMap(in affiseAmounts) map[string]float64 {
	out := make(map[string]float64, len(in))
	for code, v := range in {
		out[strings.ToUpper(strings.TrimSpace(code))] = float64(v)
	}
	return out
}

// affiseSliceLabel builds a row key from the slice object of a statistics answer.
func affiseSliceLabel(raw json.RawMessage) (string, error) {
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil || len(m) == 0 {
		return "", errors.New("bad slice")
	}
	y, mo, d := affiseInt(m, "year"), affiseInt(m, "month"), affiseInt(m, "day")
	if y > 0 && mo > 0 && d > 0 {
		s := fmt.Sprintf("%04d-%02d-%02d", y, mo, d)
		if h, ok := m["hour"]; ok {
			if hr, err := affiseAnyInt(h); err == nil {
				s += fmt.Sprintf(" %02d:00", hr)
			}
		}
		return s, nil
	}
	var parts []string
	for i := 1; i <= 5; i++ {
		k := fmt.Sprintf("sub%d", i)
		if v, ok := m[k].(string); ok && strings.TrimSpace(v) != "" {
			parts = append(parts, v)
		}
	}
	if len(parts) > 0 {
		return strings.Join(parts, " · "), nil
	}
	if v, ok := m["offer"]; ok {
		if t, ok := v.(string); ok && t != "" {
			return t, nil
		}
		if n, err := affiseAnyInt(v); err == nil {
			return strconv.Itoa(n), nil
		}
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k+"="+affiseScalar(m[k]))
	}
	if len(out) == 0 {
		return "", errors.New("empty slice")
	}
	return strings.Join(out, ", "), nil
}

// affiseInt reads an integer field from a slice map.
func affiseInt(m map[string]any, key string) int {
	v, ok := m[key]
	if !ok {
		return 0
	}
	n, err := affiseAnyInt(v)
	if err != nil {
		return 0
	}
	return n
}

// affiseAnyInt parses a JSON number from an any value.
func affiseAnyInt(v any) (int, error) {
	switch x := v.(type) {
	case float64:
		return int(x), nil
	case string:
		n, err := strconv.Atoi(strings.TrimSpace(x))
		return n, err
	default:
		return 0, errors.New("not int")
	}
}

// affiseScalar formats one slice dimension for a fallback label.
func affiseScalar(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	default:
		b, _ := json.Marshal(x)
		return string(b)
	}
}

// affiseConversionsBody is the answer of GET /3.0/stats/conversions.
type affiseConversionsBody struct {
	Status      int `json:"status"`
	Conversions []struct {
		ID        string          `json:"id"`
		Status    json.RawMessage `json:"status"`
		Currency  string          `json:"currency"`
		Goal      *string         `json:"goal"`
		Country   string          `json:"country"`
		ClickID   affiseFlexString `json:"clickid"`
		CbID      affiseFlexString `json:"cbid"`
		CreatedAt string          `json:"created_at"`
		Payouts   *affiseAmount   `json:"payouts"`
		Revenue   *affiseAmount   `json:"revenue"`
		OfferID   affiseFlexString `json:"offer_id"`
		Offer     *struct {
			ID    int    `json:"id"`
			Title string `json:"title"`
		} `json:"offer"`
	} `json:"conversions"`
	Pagination struct {
		TotalCount int `json:"total_count"`
	} `json:"pagination"`
}

// FetchConversions asks GET /3.0/stats/conversions for the period from through to of creds.Site.
// Only id, status, times, currency, payouts, goal, offer id and title, country and clickid are kept.
func (d *affiseDriver) FetchConversions(ctx context.Context, creds Creds, from, to time.Time) ([]ConversionRow, error) {
	var out []ConversionRow
	for page := 1; page <= affiseListMaxPages; page++ {
		query := url.Values{}
		query.Set("date_from", from.Format("2006-01-02"))
		query.Set("date_to", to.Format("2006-01-02"))
		query.Set("page", strconv.Itoa(page))
		query.Set("limit", strconv.Itoa(affiseStatsLimit))
		raw, err := d.get(ctx, creds, affiseConversionsPath, query)
		if err != nil {
			return nil, err
		}
		rows, total, err := parseAffiseConversions(raw)
		if err != nil {
			return nil, err
		}
		out = append(out, rows...)
		if len(rows) == 0 || len(out) >= total {
			return out, nil
		}
	}
	return out, nil
}

// parseAffiseConversions decodes one page of GET /3.0/stats/conversions.
func parseAffiseConversions(raw []byte) ([]ConversionRow, int, error) {
	var body affiseConversionsBody
	if json.Unmarshal(raw, &body) != nil || body.Status != 1 || body.Conversions == nil {
		return nil, 0, ErrFormat
	}
	out := make([]ConversionRow, 0, len(body.Conversions))
	for _, c := range body.Conversions {
		click := c.ClickID.String()
		if click == "" {
			click = c.CbID.String()
		}
		row := ConversionRow{
			ID: c.ID, Status: affiseConvStatus(c.Status), Currency: c.Currency, Country: c.Country,
			ClickID: click, CreatedAt: c.CreatedAt, OfferID: c.OfferID.String(),
		}
		if c.Goal != nil {
			row.Goal = *c.Goal
		}
		switch {
		case c.Payouts != nil:
			row.Payouts = strconv.FormatFloat(float64(*c.Payouts), 'f', -1, 64)
		case c.Revenue != nil:
			row.Payouts = strconv.FormatFloat(float64(*c.Revenue), 'f', -1, 64)
		}
		if c.Offer != nil {
			if row.OfferID == "" && c.Offer.ID != 0 {
				row.OfferID = strconv.Itoa(c.Offer.ID)
			}
			row.OfferTitle = c.Offer.Title
		}
		out = append(out, row)
	}
	total := body.Pagination.TotalCount
	if total == 0 {
		total = len(out)
	}
	return out, total, nil
}

// affiseConvStatus turns a conversion status from the answer into text.
func affiseConvStatus(raw json.RawMessage) string {
	var n int
	if json.Unmarshal(raw, &n) == nil {
		switch n {
		case 1:
			return "confirmed"
		case 2:
			return "pending"
		case 3:
			return "declined"
		case 5:
			return "hold"
		default:
			return strconv.Itoa(n)
		}
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	return strings.Trim(string(raw), `"`)
}

// affiseOffersBody is the answer of GET /3.0/partner/offers with only the list fields used.
type affiseOffersBody struct {
	Status     int             `json:"status"`
	Offers     json.RawMessage `json:"offers"`
	Data       json.RawMessage `json:"data"`
	Pagination struct {
		TotalCount int `json:"total_count"`
		NextPage   int `json:"next_page"`
	} `json:"pagination"`
}

// FetchOffers asks GET /3.0/partner/offers of creds.Site page by page.
// Only id, title and a short status are returned; payment blocks from the answer are not read.
func (d *affiseDriver) FetchOffers(ctx context.Context, creds Creds) ([]OfferRow, error) {
	var out []OfferRow
	for page := 1; page <= affiseListMaxPages; page++ {
		query := url.Values{}
		query.Set("page", strconv.Itoa(page))
		query.Set("limit", strconv.Itoa(affiseStatsLimit))
		raw, err := d.get(ctx, creds, affiseOffersPath, query)
		if err != nil {
			return nil, err
		}
		rows, total, next, err := parseAffiseOffers(raw)
		if err != nil {
			return nil, err
		}
		out = append(out, rows...)
		if len(rows) == 0 || len(out) >= total || next == 0 {
			return out, nil
		}
	}
	return out, nil
}

// parseAffiseOffers decodes one page of GET /3.0/partner/offers.
// The list may sit in offers or data; status on a row may be a string or a number.
func parseAffiseOffers(raw []byte) ([]OfferRow, int, int, error) {
	var body affiseOffersBody
	if json.Unmarshal(raw, &body) != nil || body.Status != 1 {
		return nil, 0, 0, ErrFormat
	}
	list, ok := body.offerItems()
	if !ok {
		return nil, 0, 0, ErrFormat
	}
	out := make([]OfferRow, 0, len(list))
	for _, o := range list {
		out = append(out, OfferRow{ID: o.ID, Title: o.Title, Status: affiseOfferStatusRaw(o.Status, o.StopAt, o.RequiredApproval)})
	}
	total := body.Pagination.TotalCount
	if total == 0 {
		total = len(out)
	}
	return out, total, body.Pagination.NextPage, nil
}

type affiseOfferItem struct {
	ID               int             `json:"id"`
	Title            string          `json:"title"`
	StopAt           string          `json:"stop_at"`
	RequiredApproval bool            `json:"required_approval"`
	Status           json.RawMessage `json:"status"`
}

// offerItems returns the offer rows of one Affise list page. The second value is false when JSON is not a list.
func (b affiseOffersBody) offerItems() ([]affiseOfferItem, bool) {
	raw := b.Offers
	if len(raw) == 0 || string(raw) == "null" {
		raw = b.Data
	}
	if len(raw) == 0 || string(raw) == "null" {
		return nil, true
	}
	var list []affiseOfferItem
	if json.Unmarshal(raw, &list) != nil {
		return nil, false
	}
	return list, true
}

// affiseOfferStatus builds a short status line for the offer list.
func affiseOfferStatus(status, stopAt string, needApproval bool) string {
	if s := strings.TrimSpace(status); s != "" {
		return s
	}
	if strings.TrimSpace(stopAt) != "" {
		return "stopped"
	}
	if needApproval {
		return "approval"
	}
	return "active"
}

// affiseOfferStatusRaw builds a short status from a JSON status field that may be a string or code.
func affiseOfferStatusRaw(status json.RawMessage, stopAt string, needApproval bool) string {
	if len(status) > 0 {
		var s string
		if json.Unmarshal(status, &s) == nil && strings.TrimSpace(s) != "" {
			return s
		}
		var n int
		if json.Unmarshal(status, &n) == nil {
			switch n {
			case 1:
				return "active"
			case 0:
				return "paused"
			default:
				return strconv.Itoa(n)
			}
		}
	}
	return affiseOfferStatus("", stopAt, needApproval)
}

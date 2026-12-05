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
	"regexp"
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
	// affiseOffersLimit is how many offers one offers request asks for. An offer carries its
	// descriptions in every language, up to about 100 KB, so a page stays small.
	affiseOffersLimit = 50
	// affiseOffersMaxPages is the most pages one offers call reads.
	affiseOffersMaxPages = 10
	// affiseOffersBody is the largest offers page read from Affise, in bytes.
	affiseOffersBody = 8 << 20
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
	{"limitedclub", "Limited Club", "api-limitedclub.affise.com"},
	{"triangles", "Triangles", "api-triangles.affise.com"},
	{"slotscity", "Affiliate City", "api-slotscity.affise.com"},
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
		sites = append(sites, DriverSite{ID: s.id, Title: s.title, Host: s.host})
	}
	return &affiseDriver{
		spec: DriverSpec{
			ID: affiseID, Title: "Affise", Auth: AuthHeader,
			Balance: true, Stats: true, Conversions: true, Offers: true,
			StatsSlices: []string{"getbydate", "getbyhour", "getbysub", "custom"},
			Sites:       sites, BaseURLMode: baseURLOptional,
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

// requestURL returns the address of path. query is added when not empty.
// d.base, set by tests, replaces the origin. Otherwise a non-empty baseURL is the cabinet
// origin and the site is not required. An empty baseURL uses the host of site from affiseSites.
// It returns an error when baseURL is set but not a valid origin, or when no origin and no site
// host is available. The error does not contain an address or a key.
func (d *affiseDriver) requestURL(site, baseURL, path string, query url.Values) (string, error) {
	origin := d.base
	if origin == "" {
		if strings.TrimSpace(baseURL) != "" {
			var err error
			if origin, err = partnerBaseOrigin(baseURL); err != nil {
				return "", errors.New("partner: base_url is not valid")
			}
		} else {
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
	}
	if len(query) == 0 {
		return origin + path, nil
	}
	return origin + path + "?" + query.Encode(), nil
}

// affiseFlexString accepts a JSON string or number for ids and labels Affise may send either way.
type affiseFlexString string

// UnmarshalJSON reads a quoted string or a number and stores its text. null, an object, a list
// and a boolean store an empty text: such a field is not a reason to reject the whole answer.
func (s *affiseFlexString) UnmarshalJSON(b []byte) error {
	raw := strings.TrimSpace(string(b))
	if raw == "" || raw == "null" {
		*s = ""
		return nil
	}
	if raw[0] == '"' {
		var t string
		if json.Unmarshal(b, &t) != nil {
			return errors.New("not a string")
		}
		*s = affiseFlexString(strings.TrimSpace(t))
		return nil
	}
	var n json.Number
	if json.Unmarshal(b, &n) != nil {
		*s = ""
		return nil
	}
	*s = affiseFlexString(n.String())
	return nil
}

func (s affiseFlexString) String() string { return string(s) }

// affiseAmount is a currency amount that Affise writes as a JSON number or as a numeric string.
type affiseAmount float64

// UnmarshalJSON reads a number or a quoted number; an empty quoted text is zero.
// Anything else, and NaN or infinity, is an error.
func (a *affiseAmount) UnmarshalJSON(b []byte) error {
	s := strings.TrimSpace(strings.Trim(strings.TrimSpace(string(b)), `"`))
	if s == "" {
		*a = 0
		return nil
	}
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
// client dials through security.GuardDial, the request has a timeout and the body is read up to
// affiseBody bytes. It returns ErrPartnerAuth for HTTP 401 and 403, and a plain error for an empty
// key, an unknown site, another status, a body over the limit, a transport failure or a cancelled
// context. No error text holds the address or the key.
func (d *affiseDriver) get(ctx context.Context, creds Creds, path string, query url.Values) ([]byte, error) {
	return d.getLimited(ctx, creds, path, query, affiseBody)
}

// getLimited is get with its own largest body of maxBody bytes. A longer answer is a plain error
// "answer is too large", never a cut body that would read as a changed format.
func (d *affiseDriver) getLimited(ctx context.Context, creds Creds, path string, query url.Values, maxBody int64) ([]byte, error) {
	token := strings.TrimSpace(creds.Token)
	if token == "" {
		return nil, errors.New("partner: token is empty")
	}
	target, err := d.requestURL(creds.Site, creds.BaseURL, path, query)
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
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return nil, errors.New("partner: answer was not read")
	}
	if int64(len(raw)) > maxBody {
		return nil, errors.New("partner: answer is too large")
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

// affiseTrafficExtra are traffic counters copied into StatRow.Extra. They are not amounts.
var affiseTrafficExtra = []string{"raw", "uniq"}

// affiseTotalExtra are total-action fields copied into StatRow.Extra.
// charge and earning are money; count is not. Each status slice adds its own keys.
var affiseTotalExtra = []string{"charge", "earning", "count"}

// affiseExtraKeys lists every StatRow.Extra key affiseStatRow may write.
// Status names come from affiseStatusSlices. The result is a new slice. It does not fail.
func affiseExtraKeys() []string {
	out := make([]string, 0, len(affiseTrafficExtra)+len(affiseTotalExtra)+2*len(affiseStatusSlices))
	out = append(out, affiseTrafficExtra...)
	out = append(out, affiseTotalExtra...)
	for _, status := range affiseStatusSlices {
		out = append(out, status+"_revenue", status+"_count")
	}
	return out
}

// affiseTotalAmount returns the total-action number named key.
// key is one of affiseTotalExtra. An unknown key returns nil. There is no error.
func affiseTotalAmount(total affiseAction, key string) *affiseAmount {
	switch key {
	case "charge":
		return total.Charge
	case "earning":
		return total.Earning
	case "count":
		return total.Count
	default:
		return nil
	}
}

// affiseAction is one action group of a day row. A missing or null number is nil.
type affiseAction struct {
	Revenue *affiseAmount `json:"revenue"`
	Payouts *affiseAmount `json:"payouts"`
	Charge  *affiseAmount `json:"charge"`
	Earning *affiseAmount `json:"earning"`
	Count   *affiseAmount `json:"count"`
}

// UnmarshalJSON reads an action group. An empty list or null, which PHP writes for an empty
// group, is a group without numbers.
func (a *affiseAction) UnmarshalJSON(b []byte) error {
	if affiseEmptyJSON(b) {
		*a = affiseAction{}
		return nil
	}
	type plain affiseAction
	var p plain
	if err := json.Unmarshal(b, &p); err != nil {
		return err
	}
	*a = affiseAction(p)
	return nil
}

// affiseStatDay is one entry of the statistics list. slice, traffic and actions stay raw because
// Affise writes an empty one as a list, not as an object.
type affiseStatDay struct {
	Slice   json.RawMessage `json:"slice"`
	Traffic json.RawMessage `json:"traffic"`
	Actions json.RawMessage `json:"actions"`
}

// affiseEmptyJSON reports whether b is nothing, null or an empty list, the way PHP writes an empty map.
func affiseEmptyJSON(b []byte) bool {
	switch strings.TrimSpace(string(b)) {
	case "", "null", "[]":
		return true
	}
	return false
}

// affiseEnvelope is the part of a list answer the drivers share: the rows still raw, the total
// count and the next page number.
type affiseEnvelope struct {
	list  json.RawMessage
	total int
	next  int
}

// affiseListScopes are the keys whose object may hold the list itself.
var affiseListScopes = []string{"data", "result"}

// parseAffiseEnvelope reads the shared frame of an Affise list answer. status may be missing; when
// present it must be 1 (a number or a text). The list is the first of listKeys that holds a list,
// at the top of the answer or one level down in data or result. It returns false when the body is
// not an object, the status is a failure or none of the keys holds a list.
func parseAffiseEnvelope(raw []byte, listKeys ...string) (affiseEnvelope, bool) {
	var top map[string]json.RawMessage
	if json.Unmarshal(raw, &top) != nil || top == nil || !affiseStatusOK(top["status"]) {
		return affiseEnvelope{}, false
	}
	scopes := []map[string]json.RawMessage{top}
	for _, key := range affiseListScopes {
		var inner map[string]json.RawMessage
		if json.Unmarshal(top[key], &inner) == nil && inner != nil {
			scopes = append(scopes, inner)
		}
	}
	for _, scope := range scopes {
		for _, key := range listKeys {
			if v := bytesTrim(scope[key]); len(v) > 0 && v[0] == '[' {
				total, next := affisePaging(top)
				return affiseEnvelope{list: v, total: total, next: next}, true
			}
		}
	}
	return affiseEnvelope{}, false
}

// bytesTrim returns raw without leading and trailing spaces.
func bytesTrim(raw json.RawMessage) json.RawMessage {
	return json.RawMessage(strings.TrimSpace(string(raw)))
}

// affiseStatusOK reports whether the status of an answer is a success: missing, null, 1, "1",
// true, "ok" or "success".
func affiseStatusOK(raw json.RawMessage) bool {
	switch strings.ToLower(strings.Trim(strings.TrimSpace(string(raw)), `"`)) {
	case "", "null", "1", "true", "ok", "success":
		return true
	}
	return false
}

// affisePaging reads total_count and next_page from the pagination object of an answer, or from
// the top of it. Numbers may be texts; anything unreadable is zero.
func affisePaging(top map[string]json.RawMessage) (total, next int) {
	var page map[string]json.RawMessage
	if json.Unmarshal(top["pagination"], &page) != nil || page == nil {
		page = top
	}
	num := func(key string) int {
		var a affiseAmount
		if json.Unmarshal(page[key], &a) != nil || a < 0 {
			return 0
		}
		return int(a)
	}
	return num("total_count"), num("next_page")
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

// affiseStatsListKeys are the keys that may hold the day list of a statistics answer.
var affiseStatsListKeys = []string{"stats", "data", "offers", "rows"}

// affiseProfit returns the profit text of a total group: revenue, else payouts, earning or charge.
// A group that has only a count is zero. The second value is false when the group has no number at all.
func affiseProfit(a affiseAction) (string, bool) {
	for _, v := range []*affiseAmount{a.Revenue, a.Payouts, a.Earning, a.Charge} {
		if v != nil {
			return strconv.FormatFloat(float64(*v), 'f', -1, 64), true
		}
	}
	if a.Count != nil {
		return "0", true
	}
	return "", false
}

// parseAffiseStats decodes one page of a statistics answer (getbydate, getbyhour, getbysub, custom).
// The list sits in stats, data, offers or rows; status may be missing; ids and sums may be numbers
// or texts; an empty slice, traffic, actions or pagination written as a list is accepted. A day
// without actions is a zero row. It returns the rows and the total_count of the report, and ErrFormat
// when the body is not JSON, status is a failure, no list is found, or a day has actions but no
// total group with a sum.
func parseAffiseStats(raw []byte) ([]StatRow, int, error) {
	env, ok := parseAffiseEnvelope(raw, affiseStatsListKeys...)
	if !ok {
		return nil, 0, ErrFormat
	}
	var days []affiseStatDay
	if json.Unmarshal(env.list, &days) != nil {
		return nil, 0, ErrFormat
	}
	out := make([]StatRow, 0, len(days))
	for _, day := range days {
		row, err := affiseStatRow(day)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, row)
	}
	return out, env.total, nil
}

// affiseStatRow turns one entry of the statistics list into a report row.
// It returns ErrFormat for actions that are not an object, or an object without a total group with a sum.
func affiseStatRow(day affiseStatDay) (StatRow, error) {
	var actions map[string]affiseAction
	if !affiseEmptyJSON(day.Actions) && json.Unmarshal(day.Actions, &actions) != nil {
		return StatRow{}, ErrFormat
	}
	profit, total := "0", affiseAction{}
	if actions != nil {
		var ok bool
		if total, ok = actions["total"]; !ok {
			return StatRow{}, ErrFormat
		}
		if profit, ok = affiseProfit(total); !ok {
			return StatRow{}, ErrFormat
		}
	}
	extra := map[string]string{}
	putText := func(key string, v *affiseAmount) {
		if v != nil {
			extra[key] = strconv.FormatFloat(float64(*v), 'f', -1, 64)
		}
	}
	var traffic map[string]json.RawMessage
	if json.Unmarshal(day.Traffic, &traffic) == nil {
		for _, key := range affiseTrafficExtra {
			if text, ok := rawText(traffic[key]); ok {
				extra[key] = text
			}
		}
	}
	for _, key := range affiseTotalExtra {
		putText(key, affiseTotalAmount(total, key))
	}
	for _, status := range affiseStatusSlices {
		act := actions[status]
		putText(status+"_revenue", act.Revenue)
		putText(status+"_count", act.Count)
	}
	return StatRow{Date: affiseSliceLabel(day.Slice), Profit: profit, Extra: extra}, nil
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

// affiseSliceLabel builds the row caption from the slice of a statistics entry: the date (with the
// hour for getbyhour), the sub labels, the offer, or every dimension as name=value. A slice that is
// missing, empty or written as a list gives the dash.
func affiseSliceLabel(raw json.RawMessage) string {
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil || len(m) == 0 {
		return "—"
	}
	y, mo, d := affiseInt(m, "year"), affiseInt(m, "month"), affiseInt(m, "day")
	if y > 0 && mo > 0 && d > 0 {
		s := fmt.Sprintf("%04d-%02d-%02d", y, mo, d)
		if h, ok := m["hour"]; ok {
			if hr, err := affiseAnyInt(h); err == nil {
				s += fmt.Sprintf(" %02d:00", hr)
			}
		}
		return s
	}
	if day, ok := m["day"].(string); ok && affiseDayRe.MatchString(strings.TrimSpace(day)) {
		return strings.TrimSpace(day)
	}
	var parts []string
	for i := 1; i <= 5; i++ {
		k := fmt.Sprintf("sub%d", i)
		if v, ok := m[k].(string); ok && strings.TrimSpace(v) != "" {
			parts = append(parts, v)
		}
	}
	if len(parts) > 0 {
		return strings.Join(parts, " · ")
	}
	if v, ok := m["offer"]; ok {
		if t, ok := v.(string); ok && t != "" {
			return t
		}
		if n, err := affiseAnyInt(v); err == nil {
			return strconv.Itoa(n)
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
	return strings.Join(out, ", ")
}

// affiseDayRe matches a calendar day written as one text, as the custom report gives it.
var affiseDayRe = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}`)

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

// affiseConversion is one conversion of GET /3.0/stats/conversions. ids, texts and sums may be
// numbers or texts; status, goal and offer stay raw because their shape differs between cabinets.
type affiseConversion struct {
	ID        affiseFlexString `json:"id"`
	Status    json.RawMessage  `json:"status"`
	Currency  affiseFlexString `json:"currency"`
	Goal      json.RawMessage  `json:"goal"`
	Country   affiseFlexString `json:"country"`
	ClickID   affiseFlexString `json:"clickid"`
	CbID      affiseFlexString `json:"cbid"`
	CreatedAt affiseFlexString `json:"created_at"`
	Payouts   *affiseAmount    `json:"payouts"`
	Revenue   *affiseAmount    `json:"revenue"`
	OfferID   affiseFlexString `json:"offer_id"`
	Offer     json.RawMessage  `json:"offer"`
}

// affiseConversionListKeys are the keys that may hold the conversion list of an answer.
var affiseConversionListKeys = []string{"conversions", "data", "offers", "rows"}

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
// The list sits in conversions, data, offers or rows; status may be missing; ids and sums may be
// numbers or texts; the click id falls back to cbid and the payout to revenue. It returns the rows
// and the total_count, and ErrFormat when the body is not JSON, status is a failure or no list is found.
func parseAffiseConversions(raw []byte) ([]ConversionRow, int, error) {
	env, ok := parseAffiseEnvelope(raw, affiseConversionListKeys...)
	if !ok {
		return nil, 0, ErrFormat
	}
	var list []affiseConversion
	if json.Unmarshal(env.list, &list) != nil {
		return nil, 0, ErrFormat
	}
	out := make([]ConversionRow, 0, len(list))
	for _, c := range list {
		click := c.ClickID.String()
		if click == "" {
			click = c.CbID.String()
		}
		row := ConversionRow{
			ID: c.ID.String(), Status: affiseConvStatus(c.Status), Currency: c.Currency.String(), Country: c.Country.String(),
			ClickID: click, CreatedAt: c.CreatedAt.String(), OfferID: c.OfferID.String(),
			Goal: affiseNamed(c.Goal),
		}
		switch {
		case c.Payouts != nil:
			row.Payouts = strconv.FormatFloat(float64(*c.Payouts), 'f', -1, 64)
		case c.Revenue != nil:
			row.Payouts = strconv.FormatFloat(float64(*c.Revenue), 'f', -1, 64)
		}
		id, title := affiseOfferRef(c.Offer)
		if row.OfferID == "" {
			row.OfferID = id
		}
		row.OfferTitle = title
		out = append(out, row)
	}
	total := env.total
	if total == 0 {
		total = len(out)
	}
	return out, total, nil
}

// affiseNamed reads a text that Affise may send as a string, a number or an object with a
// title or name. Anything else is empty.
func affiseNamed(raw json.RawMessage) string {
	var obj map[string]affiseFlexString
	if json.Unmarshal(raw, &obj) == nil {
		for _, key := range []string{"title", "name", "id"} {
			if v := obj[key].String(); v != "" {
				return v
			}
		}
		return ""
	}
	var s affiseFlexString
	if json.Unmarshal(raw, &s) == nil {
		return s.String()
	}
	return ""
}

// affiseOfferRef reads the offer of a conversion: an object with id and title or name, or a bare id.
func affiseOfferRef(raw json.RawMessage) (id, title string) {
	var obj struct {
		ID    affiseFlexString `json:"id"`
		Title affiseFlexString `json:"title"`
		Name  affiseFlexString `json:"name"`
	}
	if json.Unmarshal(raw, &obj) == nil {
		title = obj.Title.String()
		if title == "" {
			title = obj.Name.String()
		}
		if obj.ID.String() != "0" {
			id = obj.ID.String()
		}
		return id, title
	}
	var s affiseFlexString
	if json.Unmarshal(raw, &s) == nil && s.String() != "0" {
		return s.String(), ""
	}
	return "", ""
}

// affiseConvStatus turns a conversion status from the answer into text: the numeric codes (also
// as texts) get a name, any other text stays as it is.
func affiseConvStatus(raw json.RawMessage) string {
	text := strings.Trim(strings.TrimSpace(string(raw)), `"`)
	if text == "null" {
		return ""
	}
	n, err := strconv.Atoi(text)
	if err != nil {
		return text
	}
	switch n {
	case 1:
		return "confirmed"
	case 2:
		return "pending"
	case 3:
		return "declined"
	case 5:
		return "hold"
	}
	return text
}

// affiseOfferListKeys are the keys that may hold the offer list of an answer.
var affiseOfferListKeys = []string{"offers", "data", "items", "rows"}

// FetchOffers asks GET /3.0/partner/offers of creds.Site page by page.
// Only id, title and a short status are returned; payment blocks from the answer are not read.
// A page holds affiseOffersLimit offers and may be as large as affiseOffersBody bytes, because a
// real offer carries descriptions in every language. It returns ErrFormat for an answer with no
// offer list, ErrPartnerAuth for HTTP 401 and 403 and the errors of getLimited otherwise.
func (d *affiseDriver) FetchOffers(ctx context.Context, creds Creds) ([]OfferRow, error) {
	var out []OfferRow
	for page := 1; page <= affiseOffersMaxPages; page++ {
		query := url.Values{}
		query.Set("page", strconv.Itoa(page))
		query.Set("limit", strconv.Itoa(affiseOffersLimit))
		raw, err := d.getLimited(ctx, creds, affiseOffersPath, query, affiseOffersBody)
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
// status may be missing, a number or a text; the list sits in offers, data, items or rows, at the
// top of the answer or inside data or result; an empty or null list is a page without offers; ids
// and titles may be numbers or texts, and a field written as an empty list is an empty field.
// It returns the rows, the total_count and the next page, and ErrFormat when the body is not
// JSON, status is a failure, or the answer has no offer list at all.
func parseAffiseOffers(raw []byte) ([]OfferRow, int, int, error) {
	env, ok := parseAffiseEnvelope(raw, affiseOfferListKeys...)
	if !ok {
		if affiseEmptyOfferPage(raw) {
			return []OfferRow{}, 0, 0, nil
		}
		return nil, 0, 0, ErrFormat
	}
	var items []json.RawMessage
	if json.Unmarshal(env.list, &items) != nil {
		return nil, 0, 0, ErrFormat
	}
	out := make([]OfferRow, 0, len(items))
	for _, item := range items {
		var o affiseOfferItem
		if json.Unmarshal(item, &o) != nil {
			continue
		}
		out = append(out, o.row())
	}
	total := env.total
	if total == 0 {
		total = len(out)
	}
	return out, total, env.next, nil
}

// affiseEmptyOfferPage reports whether raw is a successful answer whose offer list is written as
// nothing: null, an empty list or an empty object, which PHP writes for an empty list.
func affiseEmptyOfferPage(raw []byte) bool {
	var top map[string]json.RawMessage
	if json.Unmarshal(raw, &top) != nil || top == nil || !affiseStatusOK(top["status"]) {
		return false
	}
	for _, key := range affiseOfferListKeys {
		v, present := top[key]
		if !present {
			continue
		}
		if affiseEmptyJSON(v) || strings.TrimSpace(string(v)) == "{}" {
			return true
		}
	}
	return false
}

// affiseOfferItem is one offer of the list. Every field stays loose: ids and texts may be numbers,
// and status, stop_at and required_approval differ between cabinets.
type affiseOfferItem struct {
	ID               affiseFlexString `json:"id"`
	OfferID          affiseFlexString `json:"offer_id"`
	Title            json.RawMessage  `json:"title"`
	Name             json.RawMessage  `json:"name"`
	StopAt           affiseFlexString `json:"stop_at"`
	RequiredApproval json.RawMessage  `json:"required_approval"`
	Status           json.RawMessage  `json:"status"`
}

// row turns the offer into a list row. The id is zero when it is not a number.
func (o affiseOfferItem) row() OfferRow {
	id := o.ID.String()
	if id == "" {
		id = o.OfferID.String()
	}
	n, _ := strconv.Atoi(id)
	title := affiseNamed(o.Title)
	if title == "" {
		title = affiseNamed(o.Name)
	}
	approval := strings.ToLower(strings.Trim(strings.TrimSpace(string(o.RequiredApproval)), `"`))
	return OfferRow{
		ID: n, Title: title,
		Status: affiseOfferStatusRaw(o.Status, o.StopAt.String(), approval == "true" || approval == "1" || approval == "yes"),
	}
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

// affiseOfferStatusRaw builds a short status from a JSON status field that may be a text, a code
// (also as a text), a boolean, null or an empty list. Code 1 is active and 0 is paused; any other
// text stays as it is, and a missing status falls back to stop_at and required_approval.
func affiseOfferStatusRaw(status json.RawMessage, stopAt string, needApproval bool) string {
	text := strings.TrimSpace(string(status))
	if text != "" && text[0] != '[' && text[0] != '{' {
		var s string
		if text[0] == '"' {
			if json.Unmarshal(status, &s) != nil {
				s = ""
			}
		} else {
			s = text
		}
		switch s = strings.TrimSpace(s); strings.ToLower(s) {
		case "", "null":
		case "1", "true":
			return "active"
		case "0", "false":
			return "paused"
		default:
			return s
		}
	}
	return affiseOfferStatus("", stopAt, needApproval)
}

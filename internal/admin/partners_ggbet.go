package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	// ggbetID is the id of the GGBet partner engine saved in partners.json.
	ggbetID = "ggbet"
	// ggbetHost is the API host written in the remote-statistics instruction.
	// The example link is https://demo-fireaff.com/api/stats. The cabinet page is not that host.
	ggbetHost = "demo-fireaff.com"
	// burnHost is the API host of Burn Partners. The cabinet is https://mb-affiliates.com.
	// The statistics path is the same /api/stats. This host is not the GGBet host.
	burnHost = "mb-affiliates.com"
	// vpartnersHost is the API host of V Partners. Public remote-statistics links of that cabinet
	// use https://v.partners/api/stats with the same token query. The path is not taken from Burn.
	vpartnersHost = "v.partners"
	// ggbetStatsPath is the only method in that instruction.
	ggbetStatsPath = "/api/stats"
)

// ggbetSites are the names that select this engine.
// The first four share the host from the GGBet instruction.
// Burn Partners and mb-affiliates use the Burn cabinet. V Partners uses vpartnersHost.
// Title GGBetAff is the catalog template. id ggbet matches a network named ggbet.
// Title GG Aff matches gg aff. id and title fireaff match FireAff.
// Title Burn Partners matches that network name. id burn-partners matches burn-partners.
// id and title mb-affiliates match mb-affiliates. Title V Partners matches that name.
// id vpartners matches the catalog template VPartners.
var ggbetSites = []struct{ id, title, host string }{
	{"ggbetaff", "GGBetAff", ggbetHost},
	{"ggbet", "GGBet", ggbetHost},
	{"ggaff", "GG Aff", ggbetHost},
	{"fireaff", "FireAff", ggbetHost},
	{"burn-partners", "Burn Partners", burnHost},
	{"mb-affiliates", "mb-affiliates", burnHost},
	{"vpartners", "V Partners", vpartnersHost},
}

// ggbetExtraKeys are the statistic fields copied into StatRow.Extra, in write order.
// Names are the tags of the instruction. currency_name is StatRow.Currency and is not copied here.
var ggbetExtraKeys = []string{
	"landing_hits", "landing_hosts", "tds_unique_redirects", "unique_clicks",
	"hits", "hosts", "registrations", "registrations_to_hosts_tds",
	"withdrawals_count", "reg2paid_percent",
	"first_deposit_count", "first_deposit_amount",
	"deposits_count", "in-out", "deposits", "web_rev_paid_rate",
	"rd_count", "rd", "withdrawals", "comppoints",
	"GGR", "ng", "NGR", "income",
	"web_cpa_income", "approved_cpa", "rejected_cpa", "revshare_income",
	"rotator", "utm_sub_id", "sub_id_2", "sub_id_3", "sub_id_4", "sub_id_5",
	"GEO", "title", "qual_cpa_count",
}

// ggbetIncomeKeys are the affiliate income fields. Their sum is StatRow.Profit.
// GGR, NGR, deposits and the rates are not income of the affiliate and are not added.
var ggbetIncomeKeys = []string{"web_cpa_income", "revshare_income"}

// ggbetMoneyKeys are amount fields. A present value that is not a number is ErrFormat.
// Rates and counts are not in this list.
var ggbetMoneyKeys = []string{
	"first_deposit_amount", "in-out", "deposits", "web_rev_paid_rate",
	"rd", "withdrawals", "comppoints", "GGR", "ng", "NGR", "income",
	"web_cpa_income", "revshare_income",
}

// ggbetCountKeys are integer fields. A present value that is not a whole number is ErrFormat.
var ggbetCountKeys = []string{
	"landing_hits", "landing_hosts", "tds_unique_redirects", "unique_clicks",
	"hits", "hosts", "registrations", "withdrawals_count",
	"first_deposit_count", "deposits_count", "rd_count",
	"approved_cpa", "rejected_cpa", "qual_cpa_count",
}

// ggbetDriver reads one GGBet partner cabinet.
// base replaces the origin. Empty means https plus the host of the chosen site.
// Tests set base to an httptest server. A user request never does.
type ggbetDriver struct {
	base string
}

var (
	_ Driver      = ggbetDriver{}
	_ StatsDriver = ggbetDriver{}
)

// Spec describes the remote-statistics engine shared by GGBet, Burn Partners and V Partners.
// The key is the query parameter token. There is no login.
// GGBet sites carry demo-fireaff.com. Burn Partners carries mb-affiliates.com. V Partners carries v.partners.
// The method has statistics and no balance, conversion list or offer list.
// The select title names each cabinet so Burn Partners and V Partners are visible next to GGBet.
func (ggbetDriver) Spec() DriverSpec {
	sites := make([]DriverSite, 0, len(ggbetSites))
	for _, s := range ggbetSites {
		sites = append(sites, DriverSite{ID: s.id, Title: s.title, Host: s.host})
	}
	return DriverSpec{
		ID:    ggbetID,
		Title: "GGBet / Burn Partners / V Partners",
		Auth:  AuthQuery,
		Stats: true,
		Sites: sites,
	}
}

// FetchBalance reports that the instruction has no balance method.
// ctx and creds are ignored. It returns a zero BalanceSnap and ErrNoMethod and makes no HTTP call.
func (ggbetDriver) FetchBalance(context.Context, Creds) (BalanceSnap, error) {
	return BalanceSnap{}, ErrNoMethod
}

// FetchStats loads the remote statistics for the inclusive days from through to.
// ctx cancels the call. creds.Token is the query token. creds.Login is not sent.
// One day uses the query date. A longer span uses date_from and date_to. Both are YYYY-MM-DD.
// The body is the documented XML document stats/row, or JSON of the same records.
// Date is the rotator. Currency is currency_name. Profit is web_cpa_income plus revshare_income;
// a missing income field is skipped, and a row without either keeps Profit empty.
// It returns an error when the period is reversed or wider than partnersStatsMaxDays, when the key
// or the site is missing, ErrFormat when the body is not that document or a money or count field
// is not a number, ErrPartnerAuth for HTTP 401 and 403, and a plain error for another HTTP status.
// No error text holds the key or the address.
func (d ggbetDriver) FetchStats(ctx context.Context, creds Creds, from, to time.Time) ([]StatRow, error) {
	rawURL, err := d.statsURL(creds, from, to)
	if err != nil {
		return nil, err
	}
	raw, err := ggbetGet(ctx, pdrvClient(d.base), rawURL, creds.Token)
	if err != nil {
		return nil, err
	}
	return ggbetParse(raw)
}

// statsURL builds the statistics request.
// creds supplies the token and the site. from and to are inclusive UTC days.
// It returns the URL, or an error whose text does not contain the token, when the key, the site
// or the test origin cannot be used.
func (d ggbetDriver) statsURL(creds Creds, from, to time.Time) (string, error) {
	token := strings.TrimSpace(creds.Token)
	if token == "" {
		return "", errors.New("ggbet: no key")
	}
	first, last, err := ggbetSpan(from, to)
	if err != nil {
		return "", err
	}
	scheme, host, err := d.origin(creds)
	if err != nil {
		return "", errors.New(pdrvRedact("ggbet: "+err.Error(), token))
	}
	u := url.URL{Scheme: scheme, Host: host, Path: ggbetStatsPath}
	q := url.Values{}
	q.Set("token", token)
	if first.Equal(last) {
		q.Set("date", first.Format("2006-01-02"))
	} else {
		q.Set("date_from", first.Format("2006-01-02"))
		q.Set("date_to", last.Format("2006-01-02"))
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// origin resolves the scheme and host of the call.
// d.base, when set, replaces the origin for tests. Otherwise creds.Site must be a known cabinet.
// It returns an error that does not include the origin when the site is not known.
func (d ggbetDriver) origin(creds Creds) (string, string, error) {
	if d.base != "" {
		scheme, host, err := pdrvOrigin(d.base, "")
		if err != nil {
			return "", "", errors.New("no site")
		}
		return scheme, host, nil
	}
	for _, s := range ggbetSites {
		if s.id == creds.Site {
			return "https", s.host, nil
		}
	}
	return "", "", errors.New("no site")
}

// ggbetSpan returns the inclusive UTC days of from and to.
// It returns an error when to is before from or the span is wider than partnersStatsMaxDays.
func ggbetSpan(from, to time.Time) (time.Time, time.Time, error) {
	first := from.UTC().Truncate(24 * time.Hour)
	last := to.UTC().Truncate(24 * time.Hour)
	if last.Before(first) || last.Sub(first) > partnersStatsMaxDays*24*time.Hour {
		return time.Time{}, time.Time{}, errors.New("ggbet: period is too long")
	}
	return first, last, nil
}

// ggbetGet performs one GET and asks for the XML document or the same records as JSON.
// ctx cancels the call. rawURL is the full address. token is removed from any error text.
// It returns the errors of pdrvRead. Redirects are not followed.
func ggbetGet(ctx context.Context, client *http.Client, rawURL, token string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, errors.New(pdrvRedact("ggbet: request not built", token))
	}
	req.Header.Set("Accept", "application/xml, text/xml, application/json")
	return pdrvRead(client, req, token, "ggbet")
}

// ggbetParse decodes one statistics body.
// raw is the response. A leading byte order mark and space are ignored.
// A document that starts with "<" is the XML stats/row example. JSON is an array of records,
// one record object, or an object whose row or stats member holds those records.
// It returns ErrFormat when the body is neither shape or a row is not the documented record.
func ggbetParse(raw []byte) ([]StatRow, error) {
	raw = bytes.TrimSpace(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF}))
	if len(raw) == 0 {
		return nil, ErrFormat
	}
	switch raw[0] {
	case '<':
		return ggbetParseXML(raw)
	case '[', '{':
		return ggbetParseJSON(raw)
	default:
		return nil, ErrFormat
	}
}

// ggbetXMLDoc is the documented statistics document.
type ggbetXMLDoc struct {
	XMLName xml.Name     `xml:"stats"`
	Rows    []ggbetXMLRow `xml:"row"`
}

// ggbetXMLRow is one record. Fields are the child tags, in document order.
type ggbetXMLRow struct {
	Fields []ggbetXMLField `xml:",any"`
}

// ggbetXMLField is one child tag and its text.
type ggbetXMLField struct {
	XMLName xml.Name
	Value   string `xml:",chardata"`
}

// ggbetParseXML decodes the documented stats document.
// raw is the body. It returns the rows, or ErrFormat when the root is not stats or a row is not a record.
func ggbetParseXML(raw []byte) ([]StatRow, error) {
	var doc ggbetXMLDoc
	if err := xml.Unmarshal(raw, &doc); err != nil || doc.XMLName.Local != "stats" {
		return nil, ErrFormat
	}
	out := make([]StatRow, 0, len(doc.Rows))
	for _, row := range doc.Rows {
		fields := make(map[string]string, len(row.Fields))
		for _, field := range row.Fields {
			name := strings.TrimSpace(field.XMLName.Local)
			text := strings.TrimSpace(field.Value)
			if name == "" || text == "" {
				continue
			}
			fields[name] = text
		}
		parsed, err := ggbetRow(fields)
		if err != nil {
			return nil, err
		}
		out = append(out, parsed)
	}
	return out, nil
}

// ggbetParseJSON decodes JSON records of the same fields as the XML document.
// raw is the body. An array is the record list. An object is one record, or a wrapper
// whose row or stats member is a record or a list. stats may itself be an object with row.
// It returns ErrFormat when the JSON is another shape or a row is not a record.
func ggbetParseJSON(raw []byte) ([]StatRow, error) {
	if raw[0] == '[' {
		return ggbetJSONList(raw)
	}
	var env map[string]json.RawMessage
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, ErrFormat
	}
	if row, ok := env["row"]; ok {
		return ggbetJSONValue(row)
	}
	if stats, ok := env["stats"]; ok {
		stats = bytes.TrimSpace(stats)
		if len(stats) == 0 {
			return nil, ErrFormat
		}
		if stats[0] == '[' {
			return ggbetJSONList(stats)
		}
		if stats[0] != '{' {
			return nil, ErrFormat
		}
		var box map[string]json.RawMessage
		if err := json.Unmarshal(stats, &box); err != nil {
			return nil, ErrFormat
		}
		if row, ok := box["row"]; ok {
			return ggbetJSONValue(row)
		}
		return nil, ErrFormat
	}
	if !ggbetLooksLikeRecord(env) {
		return nil, ErrFormat
	}
	return ggbetJSONMaps([]map[string]json.RawMessage{env})
}

// ggbetJSONValue decodes one JSON value that is a record or a list of records.
// raw is the encoded value. It returns ErrFormat when raw is neither.
func ggbetJSONValue(raw json.RawMessage) ([]StatRow, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return nil, ErrFormat
	}
	switch raw[0] {
	case '[':
		return ggbetJSONList(raw)
	case '{':
		var row map[string]json.RawMessage
		if err := json.Unmarshal(raw, &row); err != nil {
			return nil, ErrFormat
		}
		return ggbetJSONMaps([]map[string]json.RawMessage{row})
	default:
		return nil, ErrFormat
	}
}

// ggbetJSONList decodes a JSON array of records.
// raw is the array. It returns ErrFormat when the array is not a list of objects.
func ggbetJSONList(raw []byte) ([]StatRow, error) {
	var rows []map[string]json.RawMessage
	if err := json.Unmarshal(raw, &rows); err != nil {
		return nil, ErrFormat
	}
	return ggbetJSONMaps(rows)
}

// ggbetLooksLikeRecord reports whether env has a documented field.
// currency_name counts. A date-keyed object does not.
func ggbetLooksLikeRecord(env map[string]json.RawMessage) bool {
	if _, ok := env["currency_name"]; ok {
		return true
	}
	for _, key := range ggbetExtraKeys {
		if _, ok := env[key]; ok {
			return true
		}
	}
	return false
}

// ggbetJSONMaps maps JSON records to StatRows.
// rows are the objects. A null field is absent. An object or array field is ErrFormat.
// It returns ErrFormat when a row is not the documented record.
func ggbetJSONMaps(rows []map[string]json.RawMessage) ([]StatRow, error) {
	out := make([]StatRow, 0, len(rows))
	for _, row := range rows {
		fields := make(map[string]string, len(row))
		for key, raw := range row {
			text, ok, err := ggbetScalar(raw)
			if err != nil {
				return nil, err
			}
			if !ok {
				continue
			}
			fields[key] = text
		}
		parsed, err := ggbetRow(fields)
		if err != nil {
			return nil, err
		}
		out = append(out, parsed)
	}
	return out, nil
}

// ggbetScalar reads one JSON scalar as text.
// raw empty or null is absent. An object or array is ErrFormat.
// It returns the text and whether the field was present.
func ggbetScalar(raw json.RawMessage) (string, bool, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return "", false, nil
	}
	text, ok := rawText(raw)
	if !ok {
		return "", false, ErrFormat
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return "", false, nil
	}
	return text, true, nil
}

// ggbetRow maps one record to a StatRow.
// fields are the tag or JSON key to the text the document wrote.
// Date is rotator. Currency is currency_name. Unknown keys are left out.
// It returns ErrFormat when a present money field is not a number or a present count is not a whole number.
func ggbetRow(fields map[string]string) (StatRow, error) {
	extra := map[string]string{}
	for _, key := range ggbetExtraKeys {
		text, ok := fields[key]
		if !ok {
			continue
		}
		if ggbetIsMoney(key) {
			if _, ok := ggbetNumber(text); !ok {
				return StatRow{}, ErrFormat
			}
		}
		if ggbetIsCount(key) {
			if _, ok := ggbetWhole(text); !ok {
				return StatRow{}, ErrFormat
			}
		}
		extra[key] = text
	}
	profit, err := ggbetProfit(extra)
	if err != nil {
		return StatRow{}, err
	}
	if len(extra) == 0 {
		extra = nil
	}
	return StatRow{Date: extra["rotator"], Currency: fields["currency_name"], Profit: profit, Extra: extra}, nil
}

// ggbetProfit sums the affiliate income fields that the record actually contains.
// extra is the copied fields. A missing income field is skipped. No income field leaves Profit empty.
// It returns ErrFormat when a present income field is not a number. The result keeps the decimal
// places of the values that were added. Percents are not part of this sum.
func ggbetProfit(extra map[string]string) (string, error) {
	var parts []string
	for _, key := range ggbetIncomeKeys {
		text, ok := extra[key]
		if !ok {
			continue
		}
		if _, ok := ggbetNumber(text); !ok {
			return "", ErrFormat
		}
		parts = append(parts, text)
	}
	switch len(parts) {
	case 0:
		return "", nil
	case 1:
		return parts[0], nil
	default:
		sum := new(big.Rat)
		for _, text := range parts {
			n, _ := ggbetNumber(text)
			sum.Add(sum, n)
		}
		return sum.FloatString(ggbetScale(parts...)), nil
	}
}

// ggbetIsMoney reports whether key is an amount field of this report.
func ggbetIsMoney(key string) bool {
	for _, name := range ggbetMoneyKeys {
		if name == key {
			return true
		}
	}
	return false
}

// ggbetIsCount reports whether key is an integer field of this report.
func ggbetIsCount(key string) bool {
	for _, name := range ggbetCountKeys {
		if name == key {
			return true
		}
	}
	return false
}

// ggbetNumber reads text as a decimal.
// ok is false when text is empty or not a number. The result is not a binary float.
func ggbetNumber(text string) (*big.Rat, bool) {
	r, ok := new(big.Rat).SetString(strings.TrimSpace(text))
	return r, ok
}

// ggbetWhole reads text as an integer.
// ok is false when text is empty, not a number, or not a whole number.
func ggbetWhole(text string) (*big.Rat, bool) {
	r, ok := ggbetNumber(text)
	if !ok || !r.IsInt() {
		return nil, false
	}
	return r, true
}

// ggbetScale is the most digits after the decimal among texts.
// A value without a decimal point adds nothing.
func ggbetScale(texts ...string) int {
	n := 0
	for _, text := range texts {
		if i := strings.IndexByte(text, '.'); i >= 0 {
			if d := len(text) - i - 1; d > n {
				n = d
			}
		}
	}
	return n
}

func init() {
	RegisterDriver(ggbetDriver{})
}

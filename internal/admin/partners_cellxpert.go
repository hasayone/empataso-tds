package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	// cellxpertID is the id of the Cellxpert engine saved in partners.json.
	cellxpertID = "cellxpert"
	// cellxpertAPIPath is the single affiliate path. The command chooses the report.
	cellxpertAPIPath = "/api/"
	// cellxpertMaxDays is the widest inclusive span of one Cellxpert call. A longer
	// period is split, because the collection asks to stay within 31 days.
	cellxpertMaxDays = 31

	cellxpertCmdMedia         = "mediareport"
	cellxpertCmdRegistrations = "registrations"
	cellxpertCmdCommissions   = "commissions"
)

// cellxpertSites lists the Cellxpert cabinets whose API host is already known.
// The title is the network name the panel matches. A network that is not here still uses
// the address typed in the integration. No login or key is stored here.
var cellxpertSites = []struct{ id, title, host string }{
	{"coolaffs", "Coolaffs", "track.coolaffs.com"},
	{"fcp", "FCP", "go.firstclass-partners.com"},
}

// cellxpertMediaExtra are MediaReport fields copied into StatRow.Extra.
// Commission is the profit and is not copied again.
var cellxpertMediaExtra = []string{
	"Brand", "Impressions", "Visitors", "Unique_Visitors", "Leads", "Unique_Leads",
	"Unique_Pre_Reals", "FTD", "QFTD", "Demo", "Unique_Demo", "Registrations", "Deposits", "PL", "Volume",
}

// cellxpertRegExtra are registration fields copied into ConversionRow.Extra.
// User id, date, status, country, tracking code and Commission already have their own columns.
var cellxpertRegExtra = []string{
	"Position_Count", "PL", "Net_PL", "Lot_Amount", "Volume", "First_Deposit",
	"Deposits", "Withdrawals", "Net_Deposits", "Deposit_Count",
}

// cellxpertCommExtra are commission fields copied into ConversionRow.Extra.
// id, type, created, Commission and the tracking code already have their own columns.
var cellxpertCommExtra = []string{"TraderId"}

// cellxpertDriver reads one Cellxpert cabinet.
// base replaces the origin. Empty means the origin in Creds.BaseURL.
// Tests set base to an httptest server. A user request never does.
type cellxpertDriver struct {
	base string
}

var (
	_ Driver            = cellxpertDriver{}
	_ StatsDriver       = cellxpertDriver{}
	_ ConversionsDriver = cellxpertDriver{}
)

// Spec describes Cellxpert.
// The affiliate id is Creds.Login and the access key is Creds.Token. Both are headers.
// A known site carries its host. base_url stays optional for a cabinet that is not in the list.
// There is no balance and no offer list.
func (cellxpertDriver) Spec() DriverSpec {
	sites := make([]DriverSite, 0, len(cellxpertSites))
	for _, s := range cellxpertSites {
		sites = append(sites, DriverSite{ID: s.id, Title: s.title, Host: s.host})
	}
	return DriverSpec{
		ID:          cellxpertID,
		Title:       "Cellxpert",
		Auth:        AuthHeader,
		NeedsLogin:  true,
		Balance:     false,
		Stats:       true,
		Conversions: true,
		Offers:      false,
		Sites:       sites,
		BaseURLMode: baseURLOptional,
	}
}

// FetchBalance reports that the Cellxpert affiliate collection has no balance command.
// ctx and creds are ignored. It returns a zero BalanceSnap and ErrNoMethod and makes no HTTP call.
func (cellxpertDriver) FetchBalance(context.Context, Creds) (BalanceSnap, error) {
	return BalanceSnap{}, ErrNoMethod
}

// FetchStats loads the media report for the inclusive days from through to.
// ctx cancels the call. creds.Login is the affiliate id, creds.Token the access key,
// creds.BaseURL the cabinet origin. creds.Site selects a known host when the origin is empty.
// Profit is the Commission text of a day row. A span wider than cellxpertMaxDays is read in chunks.
// It returns ErrPartnerAuth for HTTP 401 and 403 and for the collection's authentication text,
// ErrFormat when a successful body is not the media report, and a plain error otherwise.
// No error text holds the key, the login or the address.
func (d cellxpertDriver) FetchStats(ctx context.Context, creds Creds, from, to time.Time) ([]StatRow, error) {
	spans, err := cellxpertSpans(from, to)
	if err != nil {
		return nil, err
	}
	var out []StatRow
	for _, span := range spans {
		q := cellxpertPeriod(cellxpertCmdMedia, span[0], span[1])
		q.Set("Day", "1")
		raw, err := d.call(ctx, creds, q)
		if err != nil {
			return nil, err
		}
		rows, err := parseCellxpertMedia(raw)
		if err != nil {
			return nil, err
		}
		out = append(out, rows...)
	}
	if out == nil {
		out = []StatRow{}
	}
	return out, nil
}

// FetchConversions loads commissions and registrations for the inclusive days from through to.
// ctx cancels the call. creds is the same as for FetchStats.
// A commission row uses the commission id, amount and type, and keeps TraderId in Extra.
// A registration row uses the user id, is marked with goal registration, and keeps the
// documented counts and sums in Extra. There is no separate list of conversion events beyond these two.
// It returns the errors of call and ErrFormat when a successful body is not the report that was asked for.
// No error text holds the key, the login or the address.
func (d cellxpertDriver) FetchConversions(ctx context.Context, creds Creds, from, to time.Time) ([]ConversionRow, error) {
	spans, err := cellxpertSpans(from, to)
	if err != nil {
		return nil, err
	}
	var out []ConversionRow
	for _, span := range spans {
		raw, err := d.call(ctx, creds, cellxpertPeriod(cellxpertCmdCommissions, span[0], span[1]))
		if err != nil {
			return nil, err
		}
		comms, err := parseCellxpertCommissions(raw)
		if err != nil {
			return nil, err
		}
		out = append(out, comms...)
		q := cellxpertPeriod(cellxpertCmdRegistrations, span[0], span[1])
		q.Set("json", "1")
		raw, err = d.call(ctx, creds, q)
		if err != nil {
			return nil, err
		}
		regs, err := parseCellxpertRegistrations(raw)
		if err != nil {
			return nil, err
		}
		out = append(out, regs...)
	}
	if out == nil {
		out = []ConversionRow{}
	}
	return out, nil
}

// call performs one GET of /api/ with q.
// ctx cancels the call. creds.Login is sent as the affiliateid header and creds.Token as x-api-key.
// Neither value is written into the URL. It returns the body.
// It returns an error when the key or the login is empty or the origin cannot be used,
// ErrPartnerAuth for HTTP 401 and 403 and for an authentication refusal written as a 200 body,
// a plain error when the body is "Invalid Affiliate Id", "IP Not Authenticated" or the collection's "Bad Command" text.
// No error text holds the secrets or the URL.
func (d cellxpertDriver) call(ctx context.Context, creds Creds, q url.Values) ([]byte, error) {
	token := strings.TrimSpace(creds.Token)
	login := strings.TrimSpace(creds.Login)
	if token == "" {
		return nil, errors.New("cellxpert: no key")
	}
	if login == "" {
		return nil, errors.New("cellxpert: no login")
	}
	if !cellxpertDigits(login) {
		return nil, errors.New("cellxpert: affiliate id must be numeric")
	}
	scheme, host, err := d.origin(creds)
	if err != nil {
		return nil, errors.New(cellxpertRedact(err.Error(), token, login))
	}
	u := url.URL{Scheme: scheme, Host: host, Path: cellxpertAPIPath, RawQuery: q.Encode()}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, errors.New(cellxpertRedact("cellxpert: request not built", token, login))
	}
	req.Header.Set("Accept", "application/json, application/xml, text/xml")
	req.Header.Set("affiliateid", login)
	req.Header.Set("x-api-key", token)
	raw, err := pdrvRead(pdrvClient(d.base), req, token, "cellxpert")
	if err != nil {
		if errors.Is(err, ErrPartnerAuth) {
			return nil, err
		}
		return nil, errors.New(cellxpertRedact(err.Error(), token, login))
	}
	text := strings.TrimSpace(string(raw))
	if cellxpertAuthText(text) {
		return nil, ErrPartnerAuth
	}
	if cellxpertAffiliateText(text) {
		return nil, errors.New("cellxpert: invalid affiliate id")
	}
	if ip, ok := cellxpertIPAddress(text); ok {
		return nil, &cellxpertIPError{ip: ip}
	}
	if strings.EqualFold(text, "Bad Command") {
		return nil, errors.New("cellxpert: command refused")
	}
	return raw, nil
}

// cellxpertHost returns the fixed host of site, or empty when site is not a known cabinet.
// site is the id saved on the network. It does not return an error.
func cellxpertHost(site string) string {
	for _, s := range cellxpertSites {
		if s.id == site {
			return s.host
		}
	}
	return ""
}

// origin resolves the scheme and host of the call.
// d.base, when set, replaces the origin for tests. Otherwise a non-empty creds.BaseURL is the
// cabinet origin, and an empty one uses the host of creds.Site from cellxpertSites.
// It returns an error that does not include the origin when neither is available.
func (d cellxpertDriver) origin(creds Creds) (string, string, error) {
	if d.base != "" {
		return pdrvOrigin(d.base, "")
	}
	if strings.TrimSpace(creds.BaseURL) != "" {
		origin, err := partnerBaseOrigin(creds.BaseURL)
		if err != nil {
			return "", "", errors.New("cellxpert: no base_url")
		}
		u, err := url.Parse(origin)
		if err != nil || u.Host == "" {
			return "", "", errors.New("cellxpert: no base_url")
		}
		return u.Scheme, u.Host, nil
	}
	host := cellxpertHost(creds.Site)
	if host == "" {
		return "", "", errors.New("cellxpert: no base_url")
	}
	return "https", host, nil
}

// cellxpertPeriod is the query of one report command for the inclusive days from and to.
// command is mediareport, commissions or registrations. Dates are YYYY-MM-DD.
func cellxpertPeriod(command string, from, to time.Time) url.Values {
	q := url.Values{}
	q.Set("command", command)
	q.Set("fromdate", from.Format("2006-01-02"))
	q.Set("todate", to.Format("2006-01-02"))
	return q
}

// cellxpertSpans splits the inclusive UTC days of from and to into windows of cellxpertMaxDays.
// It returns an error when to is before from.
func cellxpertSpans(from, to time.Time) ([][2]time.Time, error) {
	first := from.UTC().Truncate(24 * time.Hour)
	last := to.UTC().Truncate(24 * time.Hour)
	if last.Before(first) {
		return nil, errors.New("cellxpert: period is too long")
	}
	var out [][2]time.Time
	for start := first; !start.After(last); {
		end := start.AddDate(0, 0, cellxpertMaxDays-1)
		if end.After(last) {
			end = last
		}
		out = append(out, [2]time.Time{start, end})
		start = end.AddDate(0, 0, 1)
	}
	return out, nil
}

// parseCellxpertMedia decodes a media report.
// raw is the body. Each row element becomes one StatRow. Profit is Commission.
// It returns ErrFormat when the body is not XML or a row has no Commission.
func parseCellxpertMedia(raw []byte) ([]StatRow, error) {
	rows, err := cellxpertXML(raw, "row")
	if err != nil {
		return nil, err
	}
	out := make([]StatRow, 0, len(rows))
	for _, row := range rows {
		profit, ok := row["Commission"]
		if !ok {
			return nil, ErrFormat
		}
		out = append(out, StatRow{Date: strings.TrimSpace(row["Day"]), Profit: strings.TrimSpace(profit), Extra: cellxpertExtra(row, cellxpertMediaExtra)})
	}
	return out, nil
}

// parseCellxpertCommissions decodes a commissions report.
// raw is the body. It returns ErrFormat when the body is not XML or a commission has no id.
func parseCellxpertCommissions(raw []byte) ([]ConversionRow, error) {
	rows, err := cellxpertXML(raw, "Commission")
	if err != nil {
		return nil, err
	}
	out := make([]ConversionRow, 0, len(rows))
	for _, row := range rows {
		id := strings.TrimSpace(row["id"])
		if id == "" {
			return nil, ErrFormat
		}
		click := strings.TrimSpace(row["TrackingCode"])
		if click == "" {
			click = strings.TrimSpace(row["afp"])
		}
		out = append(out, ConversionRow{
			ID: id, Status: strings.TrimSpace(row["CommissionType"]), CreatedAt: strings.TrimSpace(row["created"]),
			Payouts: strings.TrimSpace(row["Commission"]), Goal: strings.TrimSpace(row["CommissionType"]),
			ClickID: click, Extra: cellxpertExtra(row, cellxpertCommExtra),
		})
	}
	return out, nil
}

// parseCellxpertRegistrations decodes a registrations report asked with json=1.
// raw is the body. A missing or null registrations list is an empty report.
// It returns ErrFormat when the body is not a JSON object, the object has other fields and no list,
// or an item has no User_ID.
func parseCellxpertRegistrations(raw []byte) ([]ConversionRow, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return []ConversionRow{}, nil
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal(raw, &obj) != nil {
		return nil, ErrFormat
	}
	reg, ok := obj["registrations"]
	reg = bytes.TrimSpace(reg)
	if !ok || len(reg) == 0 || bytes.Equal(reg, []byte("null")) {
		if len(obj) == 0 || (len(obj) == 1 && ok) {
			return []ConversionRow{}, nil
		}
		return nil, ErrFormat
	}
	var body struct {
		Registrations []map[string]json.RawMessage `json:"registrations"`
	}
	if json.Unmarshal(raw, &body) != nil || body.Registrations == nil {
		return nil, ErrFormat
	}
	out := make([]ConversionRow, 0, len(body.Registrations))
	for _, item := range body.Registrations {
		id, ok := rawText(item["User_ID"])
		id = strings.TrimSpace(id)
		if !ok || id == "" {
			return nil, ErrFormat
		}
		status, _ := rawText(item["Status"])
		created, _ := rawText(item["Registration_Date"])
		payout, _ := rawText(item["Commission"])
		country, _ := rawText(item["Country"])
		click, _ := rawText(item["Tracking_Code"])
		if strings.TrimSpace(click) == "" {
			click, _ = rawText(item["afp"])
		}
		extra := map[string]string{}
		for _, key := range cellxpertRegExtra {
			text, ok := rawText(item[key])
			if ok && strings.TrimSpace(text) != "" {
				extra[key] = strings.TrimSpace(text)
			}
		}
		if len(extra) == 0 {
			extra = nil
		}
		out = append(out, ConversionRow{
			ID: id, Status: strings.TrimSpace(status), CreatedAt: strings.TrimSpace(created),
			Payouts: strings.TrimSpace(payout), Goal: "registration", Country: strings.TrimSpace(country),
			ClickID: strings.TrimSpace(click), Extra: extra,
		})
	}
	return out, nil
}

// cellxpertExtra copies the named children of row, skipping blanks.
// row is one XML record. keys are the field names to keep. It returns nil when none are present.
// It does not return an error.
func cellxpertExtra(row map[string]string, keys []string) map[string]string {
	extra := map[string]string{}
	for _, key := range keys {
		if v := strings.TrimSpace(row[key]); v != "" {
			extra[key] = v
		}
	}
	if len(extra) == 0 {
		return nil
	}
	return extra
}

// cellxpertXML reads every direct child named parent of the document and maps its child text.
// raw is the body. parent is "row" or "Commission". A later child with the same name replaces
// the earlier one. It returns ErrFormat when raw is not XML.
func cellxpertXML(raw []byte, parent string) ([]map[string]string, error) {
	dec := xml.NewDecoder(bytes.NewReader(raw))
	var out []map[string]string
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, ErrFormat
		}
		start, ok := tok.(xml.StartElement)
		if !ok || start.Name.Local != parent {
			continue
		}
		var node struct {
			Fields []struct {
				XMLName xml.Name
				Value   string `xml:",chardata"`
			} `xml:",any"`
		}
		if dec.DecodeElement(&node, &start) != nil {
			return nil, ErrFormat
		}
		row := map[string]string{}
		for _, f := range node.Fields {
			row[f.XMLName.Local] = strings.TrimSpace(f.Value)
		}
		out = append(out, row)
	}
}

// cellxpertAuthText reports whether the cabinet refused the key in a 200 body.
// text is the trimmed body. The collection writes "Bad Authentication Key".
func cellxpertAuthText(text string) bool {
	return strings.EqualFold(text, "Bad Authentication Key") || strings.Contains(strings.ToLower(text), "bad authentication")
}

// cellxpertAffiliateText reports whether the cabinet rejected the affiliate id in a 200 body.
// text is the trimmed body. Coolaffs writes "Invalid Affiliate Id" when the login is not that id.
// It is not a report and not a changed format.
func cellxpertAffiliateText(text string) bool {
	return strings.EqualFold(strings.TrimSpace(text), "Invalid Affiliate Id")
}

// cellxpertLoginNumeric is the partners-row flag for a saved Cellxpert login.
// driver is the engine id and login is the stored affiliate id. It returns nil for any other engine
// and when the login is empty. The bool is false when the saved login is not only digits.
func cellxpertLoginNumeric(driver, login string) *bool {
	login = strings.TrimSpace(login)
	if driver != cellxpertID || login == "" {
		return nil
	}
	ok := cellxpertDigits(login)
	return &ok
}

// cellxpertDigits reports whether login is an affiliate id made only of digits.
// login is the trimmed value. An empty string is not an id.
func cellxpertDigits(login string) bool {
	if login == "" {
		return false
	}
	for _, r := range login {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// cellxpertIPError is a 200 body that names the caller address as not allowed.
// ip is that address when it is a public IP, otherwise empty. Error does not include the address.
type cellxpertIPError struct {
	ip string
}

// Error is the stable text of a whitelist refusal. It returns that text and no address.
func (e *cellxpertIPError) Error() string {
	return "cellxpert: ip not authenticated"
}

// cellxpertIPAddress reports a whitelist refusal and the public address in the body, if any.
// text is the trimmed body. ok is false when the body is not that refusal.
// The address is empty when the body has none or it is not a public IP.
func cellxpertIPAddress(text string) (string, bool) {
	text = strings.TrimSpace(text)
	if !strings.HasPrefix(strings.ToLower(text), "ip not authenticated") {
		return "", false
	}
	ip := ""
	if i := strings.LastIndex(text, ":"); i >= 0 {
		ip = strings.TrimSpace(text[i+1:])
	}
	parsed := net.ParseIP(ip)
	if !publicIP(parsed) {
		ip = ""
	}
	return ip, true
}

// cellxpertRedact removes token and login from msg.
// An empty secret is left untouched so it is not inserted between letters.
func cellxpertRedact(msg, token, login string) string {
	msg = pdrvRedact(msg, token)
	return pdrvRedact(msg, login)
}

func init() {
	RegisterDriver(cellxpertDriver{})
}

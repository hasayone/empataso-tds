package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
)

const (
	// lgamingID is the id of the LGaming partner engine saved in partners.json.
	lgamingID = "lgaming"
	// lgamingHost is the public API host from the OpenAPI server list.
	// The cabinet UI is lk.lgaming.network; calls go to this host.
	lgamingHost = "lgdevunlock.com"
	// lgamingStatsPath is the only method of the public API: a statistics collection.
	lgamingStatsPath = "/api/dto/user/external/statistics"
	// lgamingPerPage is how many rows one request asks for. The cabinet example uses 100.
	lgamingPerPage = 100
	// lgamingMaxPages is the most pages one FetchStats call reads.
	lgamingMaxPages = 20
	// lgamingGroupDay is the grouping the day report asks for. The panel period is a range of days.
	lgamingGroupDay = "dateDay"
	// lgamingKeyMaxAge is the shortest gap between successful LGaming key probes of one cabinet.
	// The cabinet page says a token lasts 31 calendar days. The public spec states no request
	// limit, so this gap is what keeps a check from running again sooner.
	lgamingKeyMaxAge = 30 * 24 * time.Hour
	// lgamingTokenMax is the longest LGaming key. An RS256 JWT is three segments and is
	// longer than the short key other engines accept.
	lgamingTokenMax = 4096
)

// lgamingSites is the one known LGaming cabinet.
// id matches a network named lgaming. title matches the catalog template Lgaming.com.
// host is the API host the panel shows until the user saves another choice.
var lgamingSites = []struct{ id, title, host string }{
	{"lgaming", "Lgaming.com", lgamingHost},
}

// lgamingCountKeys are integer columns copied into StatRow.Extra.
// They are counts, not money, and are not added together.
var lgamingCountKeys = []string{
	"unique", "registrations", "approvedDeposits", "pendingDeposits", "declinedDeposits",
}

// lgamingRateKeys are rate columns copied as the cabinet wrote them, including a percent sign.
// They are not money and are not added together.
var lgamingRateKeys = []string{"uniqueToRegs", "regsToDeposits"}

// lgamingMoneyKeys are money columns copied into StatRow.Extra with two digits after the decimal.
// The public API has no currency code, so StatRow.Currency stays empty.
var lgamingMoneyKeys = []string{"totalDeposits", "epc"}

// lgamingExtraKeys is every StatRow.Extra name this driver copies, in write order.
var lgamingExtraKeys = []string{
	"unique", "uniqueToRegs", "registrations", "regsToDeposits",
	"totalDeposits", "epc", "approvedDeposits", "pendingDeposits", "declinedDeposits",
}

// lgamingDriver reads one LGaming partner cabinet.
// base replaces the origin. Empty means https plus the host of the chosen site.
// Tests set base to an httptest server. A user request never does.
type lgamingDriver struct {
	base string
}

var (
	_ Driver      = lgamingDriver{}
	_ StatsDriver = lgamingDriver{}
)

// Spec describes LGaming.
// The key is a bearer token. There is no login. The site carries the host lgdevunlock.com.
// The public API has statistics and no balance, conversion list or offer list.
func (lgamingDriver) Spec() DriverSpec {
	sites := make([]DriverSite, 0, len(lgamingSites))
	for _, s := range lgamingSites {
		sites = append(sites, DriverSite{ID: s.id, Title: s.title, Host: s.host})
	}
	return DriverSpec{
		ID:    lgamingID,
		Title: "LGaming",
		Auth:  AuthHeader,
		Stats: true,
		Sites: sites,
	}
}

// FetchBalance reports that the public API has no balance method.
// ctx and creds are ignored. It returns a zero BalanceSnap and ErrNoMethod and makes no HTTP call.
func (lgamingDriver) FetchBalance(context.Context, Creds) (BalanceSnap, error) {
	return BalanceSnap{}, ErrNoMethod
}

// FetchStats loads the day statistics for the inclusive days from through to.
// ctx cancels the call. creds.Token is the bearer token; lgamingToken cleans it before the call.
// creds.Login is not sent.
// The query is sortOrder=DESC, sortField=groupType, groupType=dateDay, dateFrom, dateTo, page and perPage.
// Date is the groupType of the row. Profit stays empty: the document has no commission field.
// totalDeposits and epc are money with two decimal digits. Rates stay as written. Counts stay integers.
// Currency stays empty because the document has no currency code.
// It returns an error when the period is reversed or wider than partnersStatsMaxDays, when the key
// or the site is missing, ErrFormat when an answer is not the documented array or the documented
// data object, or a row has no groupType or a money or count field is not a number,
// ErrPartnerAuth for HTTP 401 and 403, and a plain error for another HTTP status, including 400.
// No error text holds the key or the address.
func (d lgamingDriver) FetchStats(ctx context.Context, creds Creds, from, to time.Time) ([]StatRow, error) {
	first, last, err := lgamingSpan(from, to)
	if err != nil {
		return nil, err
	}
	token := lgamingToken(creds.Token)
	if token == "" {
		return nil, errors.New("lgaming: no key")
	}
	var out []StatRow
	seen := map[string]struct{}{}
	for page := 1; page <= lgamingMaxPages; page++ {
		rawURL, err := d.pageURL(creds, first, last, page)
		if err != nil {
			return nil, err
		}
		raw, err := lgamingGet(ctx, pdrvClient(d.base), rawURL, token)
		if err != nil {
			return nil, err
		}
		rows, total, known, err := lgamingParse(raw)
		if err != nil {
			return nil, err
		}
		fresh := 0
		for _, row := range rows {
			id := row.Extra["id"]
			if id != "" {
				if _, ok := seen[id]; ok {
					continue
				}
				seen[id] = struct{}{}
			}
			delete(row.Extra, "id")
			if len(row.Extra) == 0 {
				row.Extra = nil
			}
			out = append(out, row)
			fresh++
		}
		switch {
		case fresh == 0, known && len(out) >= total, len(rows) < lgamingPerPage:
			return out, nil
		}
	}
	return nil, errors.New("lgaming: page limit")
}

// lgamingTokenOK reports whether token is a printable LGaming key.
// token is the result of lgamingToken. It returns false when token is empty,
// longer than lgamingTokenMax, or contains a byte outside printable ASCII.
func lgamingTokenOK(token string) bool {
	if token == "" || len(token) > lgamingTokenMax {
		return false
	}
	for i := 0; i < len(token); i++ {
		if token[i] < 0x21 || token[i] > 0x7e {
			return false
		}
	}
	return true
}

// lgamingToken returns the JWT to store and to send.
// raw is the typed or stored key. Space at the ends is removed, one pair of
// matching quotes is removed, and one leading Bearer prefix is removed.
// Space left inside the key is removed, so a wrapped paste stays one token.
// It returns the cleaned key. An empty raw returns an empty string.
func lgamingToken(raw string) string {
	s := strings.TrimSpace(raw)
	s = lgamingUnquote(s)
	if rest, ok := lgamingCutBearer(s); ok {
		s = lgamingUnquote(strings.TrimSpace(rest))
	}
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, s)
}

// lgamingUnquote removes one pair of matching double or single quotes.
// s is the key. It returns s when that pair is absent.
func lgamingUnquote(s string) string {
	if len(s) >= 2 {
		if (s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'') {
			return s[1 : len(s)-1]
		}
	}
	return s
}

// lgamingCutBearer reports whether s starts with a Bearer prefix, and the rest of s.
// The match is case-insensitive and requires the space after the word.
// ok is false when the prefix is absent; rest is then s.
func lgamingCutBearer(s string) (rest string, ok bool) {
	const prefix = "bearer "
	if len(s) >= len(prefix) && strings.EqualFold(s[:len(prefix)], prefix) {
		return s[len(prefix):], true
	}
	return s, false
}

// lgamingGet reads one statistics URL.
// ctx cancels the call. client performs it. rawURL is the full address.
// token is the cleaned JWT. It is sent as Authorization Bearer and is not written into the URL.
// Accept and Content-Type are application/json. sortOrder and sortField travel in rawURL.
// It returns the body. HTTP 401 and 403 are ErrPartnerAuth. Any other status outside 200–299,
// including 400, is a plain error. The error text does not contain token.
func lgamingGet(ctx context.Context, client *http.Client, rawURL, token string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, errors.New(pdrvRedact("lgaming: request not built", token))
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	return pdrvRead(client, req, token, "lgaming")
}

// pageURL builds one statistics request.
// creds supplies the site. from and to are inclusive UTC days. page is 1-based.
// The token is not written into the URL.
// It returns the URL, or an error whose text does not contain the token, when the site or the test origin cannot be used.
func (d lgamingDriver) pageURL(creds Creds, from, to time.Time, page int) (string, error) {
	scheme, host, err := d.origin(creds)
	if err != nil {
		return "", errors.New(pdrvRedact("lgaming: "+err.Error(), creds.Token))
	}
	u := url.URL{Scheme: scheme, Host: host, Path: lgamingStatsPath}
	q := url.Values{}
	q.Set("sortOrder", "DESC")
	q.Set("sortField", "groupType")
	q.Set("groupType", lgamingGroupDay)
	q.Set("dateFrom", from.Format("2006-01-02"))
	q.Set("dateTo", to.Format("2006-01-02"))
	q.Set("page", strconv.Itoa(page))
	q.Set("perPage", strconv.Itoa(lgamingPerPage))
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// origin resolves the scheme and host of the call.
// d.base, when set, replaces the origin for tests. Otherwise creds.Site must be a known cabinet.
// It returns an error that does not include the origin when the site is not known.
func (d lgamingDriver) origin(creds Creds) (string, string, error) {
	if d.base != "" {
		scheme, host, err := pdrvOrigin(d.base, "")
		if err != nil {
			return "", "", errors.New("no base_url")
		}
		return scheme, host, nil
	}
	for _, s := range lgamingSites {
		if s.id == creds.Site {
			return "https", s.host, nil
		}
	}
	return "", "", errors.New("no base_url")
}

// lgamingSpan returns the inclusive UTC days of from and to.
// It returns an error when to is before from or the span is wider than partnersStatsMaxDays.
func lgamingSpan(from, to time.Time) (time.Time, time.Time, error) {
	first := from.UTC().Truncate(24 * time.Hour)
	last := to.UTC().Truncate(24 * time.Hour)
	if last.Before(first) || last.Sub(first) > partnersStatsMaxDays*24*time.Hour {
		return time.Time{}, time.Time{}, errors.New("lgaming: period is too long")
	}
	return first, last, nil
}

// lgamingParse decodes one statistics page.
// raw is the response body. The OpenAPI schema is an array. The cabinet example is an object
// with data, total, page and perPage. Both are accepted.
// It returns the rows, the total row count and whether that count was present.
// It returns ErrFormat when the body is neither shape, data is not an array, or a row is not the documented object.
func lgamingParse(raw []byte) ([]StatRow, int, bool, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return nil, 0, false, ErrFormat
	}
	if raw[0] == '[' {
		var items []map[string]json.RawMessage
		if err := json.Unmarshal(raw, &items); err != nil {
			return nil, 0, false, ErrFormat
		}
		rows, err := lgamingRows(items)
		return rows, 0, false, err
	}
	if raw[0] != '{' {
		return nil, 0, false, ErrFormat
	}
	var env map[string]json.RawMessage
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, 0, false, ErrFormat
	}
	data, ok := env["data"]
	data = bytes.TrimSpace(data)
	if !ok || len(data) == 0 || data[0] != '[' {
		return nil, 0, false, ErrFormat
	}
	var items []map[string]json.RawMessage
	if err := json.Unmarshal(data, &items); err != nil {
		return nil, 0, false, ErrFormat
	}
	rows, err := lgamingRows(items)
	if err != nil {
		return nil, 0, false, err
	}
	totalRaw, has := env["total"]
	if !has {
		return rows, 0, false, nil
	}
	text, ok := rawText(totalRaw)
	if !ok {
		return nil, 0, false, ErrFormat
	}
	textN, ok := lgamingInt(text)
	if !ok {
		return nil, 0, false, ErrFormat
	}
	n, err := strconv.Atoi(textN)
	if err != nil || n < 0 {
		return nil, 0, false, ErrFormat
	}
	return rows, n, true, nil
}

// lgamingRows maps the documented statistics objects to StatRows.
// items is one page. id is kept in Extra only so the caller can drop a repeated page, then removed.
// It returns ErrFormat when a row has no groupType or a present money or count field is not a number.
func lgamingRows(items []map[string]json.RawMessage) ([]StatRow, error) {
	out := make([]StatRow, 0, len(items))
	for _, item := range items {
		row, err := lgamingRow(item)
		if err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, nil
}

// lgamingRow maps one statistics object to a StatRow.
// item is one element. Date is groupType. Profit is empty. Currency is empty.
// It returns ErrFormat when groupType is missing or a present money or count field is not a number.
func lgamingRow(item map[string]json.RawMessage) (StatRow, error) {
	label, ok := rawText(item["groupType"])
	label = strings.TrimSpace(label)
	if !ok || label == "" {
		return StatRow{}, ErrFormat
	}
	extra := map[string]string{}
	if id, ok := rawText(item["id"]); ok {
		id = strings.TrimSpace(id)
		if id != "" {
			extra["id"] = id
		}
	}
	for _, key := range lgamingCountKeys {
		text, present, err := lgamingScalar(item[key])
		if err != nil {
			return StatRow{}, err
		}
		if !present {
			continue
		}
		n, ok := lgamingInt(text)
		if !ok {
			return StatRow{}, ErrFormat
		}
		extra[key] = n
	}
	for _, key := range lgamingRateKeys {
		text, present, err := lgamingScalar(item[key])
		if err != nil {
			return StatRow{}, err
		}
		if !present {
			continue
		}
		extra[key] = text
	}
	for _, key := range lgamingMoneyKeys {
		text, present, err := lgamingScalar(item[key])
		if err != nil {
			return StatRow{}, err
		}
		if !present {
			continue
		}
		money, ok := lgamingMoney(text)
		if !ok {
			return StatRow{}, ErrFormat
		}
		extra[key] = money
	}
	return StatRow{Date: label, Extra: extra}, nil
}

// lgamingScalar reads one JSON scalar as text.
// raw empty or null is absent. An object or array is ErrFormat.
// It returns the text and whether the field was present.
func lgamingScalar(raw json.RawMessage) (string, bool, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return "", false, nil
	}
	text, ok := rawText(raw)
	if !ok {
		return "", false, ErrFormat
	}
	return strings.TrimSpace(text), true, nil
}

// lgamingInt reads text as an integer and returns its decimal spelling.
// ok is false when text is empty, not a number, or not a whole number.
func lgamingInt(text string) (string, bool) {
	r, ok := new(big.Rat).SetString(strings.TrimSpace(text))
	if !ok || !r.IsInt() {
		return "", false
	}
	return r.FloatString(0), true
}

// lgamingMoney reads text as a decimal and writes it with two digits after the decimal.
// ok is false when text is empty or not a number. The result is not a binary float.
func lgamingMoney(text string) (string, bool) {
	r, ok := new(big.Rat).SetString(strings.TrimSpace(text))
	if !ok {
		return "", false
	}
	return r.FloatString(2), true
}

// lgamingKeyDue reports whether one LGaming cabinet should be probed.
// checked is the last successful probe; the zero time has never been checked.
// expired skips the probe so a refused key is not requested again until the token changes.
// now is the poller clock. A missing check is due, and so is one at least lgamingKeyMaxAge old.
func lgamingKeyDue(checked time.Time, expired bool, now time.Time) bool {
	if expired {
		return false
	}
	if checked.IsZero() {
		return true
	}
	return now.Sub(checked) >= lgamingKeyMaxAge
}

// lgamingRefreshKeys probes each LGaming cabinet whose key check is due.
// id is the network, set the settings from the start of this sync, d the engine and now the poller clock.
// prev is the snapshot already stored; a refusal keeps its amounts and sets auth_error.
// The probe is one UTC day of FetchStats, the same call the key checkmark uses.
// One request per due cabinet per pass. A cabinet already marked expired is not called.
// Success stores now. HTTP 401 or 403 marks that cabinet and leaves the token.
// probedOK is true when the first cabinet's probe succeeded. stop is true when that key is
// refused, so the caller does not call the API again in this pass. A cancelled ctx stops the pass.
func (s *Server) lgamingRefreshKeys(ctx context.Context, id string, set partnerSettings, d Driver, now time.Time, prev partnerSnap) (probedOK, stop bool) {
	if set.DriverID != lgamingID {
		return false, false
	}
	if _, ok := d.(StatsDriver); !ok {
		return false, false
	}
	if set.KeyExpired {
		s.lgamingProbeExtras(ctx, id, set, d, now)
		if ctx.Err() != nil {
			return false, true
		}
		snap := prev
		snap.FetchedAt = now
		snap.Status = partnerAuthError
		if snap.Error == "" {
			snap.Error = partnerErrText(ErrPartnerAuth, set.Token)
		}
		s.partnerSyncFinish(id, set, now, snap)
		return false, true
	}
	if lgamingKeyDue(set.KeyCheckedAt, set.KeyExpired, now) {
		ok, auth := s.lgamingProbeOne(ctx, d, now, set.creds())
		if ctx.Err() != nil {
			return false, true
		}
		if auth {
			s.partnerMarkKey(id, "", set.Token, time.Time{}, true)
			s.lgamingProbeExtras(ctx, id, set, d, now)
			if ctx.Err() != nil {
				return false, true
			}
			s.partnerSyncFinish(id, set, now, partnerAuthSnap(prev, now, ErrPartnerAuth, set.Token))
			return false, true
		}
		if ok {
			s.partnerMarkKey(id, "", set.Token, now, false)
			probedOK = true
		}
	}
	if ctx.Err() != nil {
		return probedOK, true
	}
	s.lgamingProbeExtras(ctx, id, set, d, now)
	return probedOK, ctx.Err() != nil
}

// lgamingProbeExtras probes each extra LGaming cabinet whose key check is due.
// id is the network, set its settings, d the engine and now the poller clock.
// A cabinet without a token, or one already marked expired, is skipped.
// Success stores now. HTTP 401 or 403 marks that cabinet and leaves its token.
// It returns nothing. A cancelled ctx stops the rest of the list.
func (s *Server) lgamingProbeExtras(ctx context.Context, id string, set partnerSettings, d Driver, now time.Time) {
	for _, c := range set.Cabinets {
		if ctx.Err() != nil {
			return
		}
		if strings.TrimSpace(c.Token) == "" || !lgamingKeyDue(c.KeyCheckedAt, c.KeyExpired, now) {
			continue
		}
		base := c.BaseURL
		if base == "" {
			base = set.BaseURL
		}
		ok, auth := s.lgamingProbeOne(ctx, d, now, Creds{Token: c.Token, Login: c.Login, Site: set.Site, BaseURL: base})
		if ctx.Err() != nil {
			return
		}
		if auth {
			s.partnerMarkKey(id, c.ID, c.Token, time.Time{}, true)
			continue
		}
		if ok {
			s.partnerMarkKey(id, c.ID, c.Token, now, false)
		}
	}
}

// lgamingProbeOne calls one UTC day of statistics, the same method as the key checkmark.
// d is the engine, now the poller clock and creds the cabinet. The token is not written into the URL.
// ok is true when the call succeeded. auth is true for HTTP 401 or 403.
// Any other error is neither: the date stays and the next sync may try once more.
func (s *Server) lgamingProbeOne(ctx context.Context, d Driver, now time.Time, creds Creds) (ok, auth bool) {
	sd, isStats := d.(StatsDriver)
	if s == nil || !isStats || strings.TrimSpace(creds.Token) == "" {
		return false, false
	}
	day := now.UTC().Truncate(24 * time.Hour)
	cctx, cancel := context.WithTimeout(ctx, partnersFetchTimeout)
	_, err := sd.FetchStats(cctx, creds, day, day)
	cancel()
	if ctx.Err() != nil {
		return false, false
	}
	if errors.Is(err, ErrPartnerAuth) {
		return false, true
	}
	if err != nil {
		return false, false
	}
	return true, false
}

// partnerMarkKey stores the LGaming key check of one cabinet.
// id is the network. cabID empty is the first cabinet; any other value is partnerCabinet.ID.
// token must still be the stored token, or the write is skipped. expired marks a refusal and
// does not clear the token. When expired is false, at is the successful check time.
// It writes partners.json. A write error is logged without the token.
func (s *Server) partnerMarkKey(id, cabID, token string, at time.Time, expired bool) {
	if s == nil || token == "" {
		return
	}
	p := &s.partners
	p.mu.Lock()
	defer p.mu.Unlock()
	set, ok := p.settings[id]
	if !ok {
		return
	}
	if cabID == "" {
		if set.Token != token {
			return
		}
		if expired {
			set.KeyExpired = true
		} else {
			set.KeyCheckedAt = at
			set.KeyExpired = false
		}
	} else {
		found := false
		for i := range set.Cabinets {
			if set.Cabinets[i].ID != cabID || set.Cabinets[i].Token != token {
				continue
			}
			if expired {
				set.Cabinets[i].KeyExpired = true
			} else {
				set.Cabinets[i].KeyCheckedAt = at
				set.Cabinets[i].KeyExpired = false
			}
			found = true
			break
		}
		if !found {
			return
		}
	}
	p.settings[id] = set
	if err := writePartnerFile(s.cfg.PartnersFile, p.settings); err != nil {
		s.logWarn("partners: settings were not saved")
	}
}

func init() {
	RegisterDriver(lgamingDriver{})
}

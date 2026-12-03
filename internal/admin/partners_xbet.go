package admin

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strconv"
	"time"
)

const (
	// xbetID is the id of the one engine of the 1xBet and Melbet partner systems, which share one API.
	xbetID = "xbet"
	// xbetReportPath is the report by subid.
	xbetReportPath = "/API/GetPostbackSubId"
	// xbetMaxDays is the most days one FetchStats call reads; the report is asked day by day.
	xbetMaxDays = 93
)

// xbetMerchants are the currencies of the report: the MerchantId the API asks for and the code
// stored in StatRow.Currency. The report has one currency per request.
var xbetMerchants = []struct {
	id       int
	currency string
}{
	{3, "RUB"},
	{6, "USD"},
}

// xbetExtraKeys maps a field of the report to the key of StatRow.Extra it is copied to.
var xbetExtraKeys = []struct{ field, key string }{
	{"SubID", "subid"}, {"DirectLink", "direct_link"}, {"Regs", "regs"}, {"SumDep", "sum_dep"},
	{"SumProf", "sum_prof"}, {"CountRegDep", "count_reg_dep"}, {"Countftd", "count_ftd"}, {"SumNewDep", "sum_new_dep"},
}

// xbetSite is one partner system: the id saved in partners.json, its caption and the API host.
type xbetSite struct{ id, title, host string }

// xbetSites lists the partner systems that use this API. The hosts come from the API descriptions
// of the two systems and are fixed here; no address ever comes from a user.
var xbetSites = []xbetSite{
	{"1xbet", "1xBet", "1xpartners.com"},
	{"melbet", "Melbet", "melbetpartners.com"},
}

// xbetDriver reads the subid report of the partner system chosen by Creds.Site.
// base replaces the origin and is set by tests only.
type xbetDriver struct {
	sites []xbetSite
	base  string
}

var (
	_ Driver      = (*xbetDriver)(nil)
	_ StatsDriver = (*xbetDriver)(nil)
)

// Spec describes the engine: the token is a query parameter, there is no login, no balance method
// and one statistics method. Its sites are the partner systems of d.sites.
func (d *xbetDriver) Spec() DriverSpec {
	sites := make([]DriverSite, 0, len(d.sites))
	for _, s := range d.sites {
		sites = append(sites, DriverSite{ID: s.id, Title: s.title, Host: s.host})
	}
	return DriverSpec{ID: xbetID, Title: "1xBet / Melbet", Auth: AuthQuery, Stats: true, Sites: sites}
}

// FetchBalance reports that the partner API has no balance method.
// ctx and creds are ignored. It returns a zero BalanceSnap and ErrNoMethod and makes no HTTP call.
func (d *xbetDriver) FetchBalance(context.Context, Creds) (BalanceSnap, error) {
	return BalanceSnap{}, ErrNoMethod
}

// reportURL builds the request for one day and one currency.
// creds supplies the token and the site, day is the UTC day, merchant the MerchantId.
// The report window is the whole day in Unix seconds. It returns an error when the token is empty
// or the site is not one of d.sites; the error holds neither the token nor an address.
func (d *xbetDriver) reportURL(creds Creds, day time.Time, merchant int) (string, error) {
	if creds.Token == "" {
		return "", errors.New("xbet: no token")
	}
	scheme, host := "https", ""
	if d.base != "" {
		var err error
		if scheme, host, err = pdrvOrigin(d.base, ""); err != nil {
			return "", errors.New("xbet: " + err.Error())
		}
	} else {
		for _, s := range d.sites {
			if s.id == creds.Site {
				host = s.host
			}
		}
		if host == "" {
			return "", errors.New("xbet: site is not chosen")
		}
	}
	start := day.Unix()
	q := url.Values{}
	q.Set("token", creds.Token)
	q.Set("MerchantId", strconv.Itoa(merchant))
	q.Set("dateStart", strconv.FormatInt(start, 10))
	q.Set("dateEnd", strconv.FormatInt(start+86399, 10))
	u := url.URL{Scheme: scheme, Host: host, Path: xbetReportPath, RawQuery: q.Encode()}
	return u.String(), nil
}

// FetchStats loads the report for every day from from through to, inclusive dates, in both currencies.
// A row is one subid of one day and one currency. Profit is the account commission (ItogComission);
// the other counters and amounts of the report are in Extra.
// It returns an error for a period over xbetMaxDays days, for an unknown site or an empty token,
// for a failed call (ErrPartnerAuth on HTTP 401 and 403) and ErrFormat when an answer is not a
// list of rows or a row has no commission. No error text holds the token.
func (d *xbetDriver) FetchStats(ctx context.Context, creds Creds, from, to time.Time) ([]StatRow, error) {
	first := from.UTC().Truncate(24 * time.Hour)
	last := to.UTC().Truncate(24 * time.Hour)
	if last.Before(first) || int(last.Sub(first).Hours()/24)+1 > xbetMaxDays {
		return nil, errors.New("xbet: period is too long")
	}
	var out []StatRow
	for day := first; !day.After(last); day = day.AddDate(0, 0, 1) {
		for _, m := range xbetMerchants {
			rawURL, err := d.reportURL(creds, day, m.id)
			if err != nil {
				return nil, err
			}
			raw, err := pdrvGet(ctx, pdrvClient(d.base), rawURL, creds.Token, "xbet")
			if err != nil {
				return nil, err
			}
			rows, err := parseXbetReport(raw, day.Format("2006-01-02"), m.currency)
			if err != nil {
				return nil, err
			}
			out = append(out, rows...)
		}
	}
	return out, nil
}

// parseXbetReport decodes one answer of the report.
// raw is the body, date the day asked for and currency the code of the MerchantId asked for.
// It returns ErrFormat when the body is not a list of objects or an object has no commission.
func parseXbetReport(raw []byte, date, currency string) ([]StatRow, error) {
	var list []map[string]json.RawMessage
	if json.Unmarshal(raw, &list) != nil {
		return nil, ErrFormat
	}
	out := make([]StatRow, 0, len(list))
	for _, row := range list {
		profit, ok := rawText(row["ItogComission"])
		if !ok {
			if profit, ok = rawText(row["ItogCommission"]); !ok {
				return nil, ErrFormat
			}
		}
		var extra map[string]string
		for _, f := range xbetExtraKeys {
			text, ok := rawText(row[f.field])
			if !ok {
				continue
			}
			if extra == nil {
				extra = make(map[string]string, len(xbetExtraKeys))
			}
			extra[f.key] = text
		}
		out = append(out, StatRow{Date: date, Currency: currency, Profit: profit, Extra: extra})
	}
	return out, nil
}

func init() {
	RegisterDriver(&xbetDriver{sites: xbetSites})
}

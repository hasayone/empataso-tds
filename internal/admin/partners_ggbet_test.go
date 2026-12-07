package admin

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strings"
	"testing"
	"time"
)

const ggbetTestKey = "em_example_ggbet_key"

var ggbetCreds = Creds{Token: ggbetTestKey, Login: "em_example_ggbet_login", Site: "ggbet"}

func ggbetTestServer(t *testing.T, h http.HandlerFunc) ggbetDriver {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return ggbetDriver{base: srv.URL}
}

func TestGgbetSpec(t *testing.T) {
	if ggbetHost != "demo-fireaff.com" || strings.Contains(ggbetHost, "/") || strings.Contains(ggbetHost, "://") {
		t.Fatalf("host %q", ggbetHost)
	}
	if burnHost != "mb-affiliates.com" || vpartnersHost != "v.partners" || burnHost == ggbetHost || vpartnersHost == ggbetHost ||
		strings.Contains(burnHost, "/") || strings.Contains(vpartnersHost, "/") || strings.Contains(burnHost, "://") || strings.Contains(vpartnersHost, "://") {
		t.Fatalf("burn %q v %q", burnHost, vpartnersHost)
	}
	d, ok := driverByID(ggbetID)
	if !ok {
		t.Fatal("GGBet is not registered")
	}
	spec := d.Spec()
	if spec.Title != "GGBet / Burn Partners / V Partners" || spec.Auth != AuthQuery || spec.NeedsLogin || spec.Balance || !spec.Stats || spec.Conversions || spec.Offers ||
		spec.BaseURLMode != "" || len(spec.Sites) != 7 ||
		spec.Sites[0].ID != "ggbetaff" || spec.Sites[0].Title != "GGBetAff" || spec.Sites[0].Host != ggbetHost ||
		spec.Sites[1].ID != "ggbet" || spec.Sites[1].Title != "GGBet" || spec.Sites[1].Host != ggbetHost ||
		spec.Sites[2].ID != "ggaff" || spec.Sites[2].Title != "GG Aff" || spec.Sites[2].Host != ggbetHost ||
		spec.Sites[3].ID != "fireaff" || spec.Sites[3].Title != "FireAff" || spec.Sites[3].Host != ggbetHost ||
		spec.Sites[4].ID != "burn-partners" || spec.Sites[4].Title != "Burn Partners" || spec.Sites[4].Host != burnHost ||
		spec.Sites[5].ID != "mb-affiliates" || spec.Sites[5].Title != "mb-affiliates" || spec.Sites[5].Host != burnHost ||
		spec.Sites[6].ID != "vpartners" || spec.Sites[6].Title != "V Partners" || spec.Sites[6].Host != vpartnersHost {
		t.Fatalf("spec %+v", spec)
	}
	if _, ok := d.(StatsDriver); !ok {
		t.Fatal("GGBet does not offer statistics")
	}
	if _, ok := d.(ConversionsDriver); ok {
		t.Fatal("GGBet offers conversions the instruction does not have")
	}
	if _, ok := d.(OffersDriver); ok {
		t.Fatal("GGBet offers an offer list the instruction does not have")
	}
}

func TestGgbetBalanceIsNotAMethod(t *testing.T) {
	var hits int
	srv := ggbetTestServer(t, func(http.ResponseWriter, *http.Request) { hits++ })
	if _, err := srv.FetchBalance(context.Background(), ggbetCreds); !errors.Is(err, ErrNoMethod) || hits != 0 {
		t.Fatalf("balance err %v hits %d", err, hits)
	}
}

func TestGgbetStatsSkipsACallWithoutAKeyOrASite(t *testing.T) {
	day := time.Date(2026, 8, 15, 12, 0, 0, 0, time.UTC)
	var hits int
	srv := ggbetTestServer(t, func(http.ResponseWriter, *http.Request) { hits++ })
	if _, err := srv.FetchStats(context.Background(), Creds{Site: "ggbet"}, day, day); err == nil || strings.Contains(err.Error(), ggbetTestKey) || hits != 0 {
		t.Fatalf("no key err %v hits %d", err, hits)
	}
	if _, err := (ggbetDriver{}).FetchStats(context.Background(), Creds{Token: ggbetTestKey, Login: "em_example_ggbet_login"}, day, day); err == nil || strings.Contains(err.Error(), ggbetTestKey) || strings.Contains(err.Error(), "em_example_ggbet_login") {
		t.Fatalf("no site err %v", err)
	}
	if _, err := srv.FetchStats(context.Background(), ggbetCreds, day, day.AddDate(0, 0, partnersStatsMaxDays+1)); err == nil || hits != 0 {
		t.Fatalf("period err %v hits %d", err, hits)
	}
}

func TestGgbetStatsReadsTheDocumentedXML(t *testing.T) {
	day := time.Date(2026, 8, 15, 0, 0, 0, 0, time.UTC)
	const body = `<stats><row>` +
		`<hits>2</hits><hosts>1</hosts><registrations>1</registrations>` +
		`<first_deposit_count>1</first_deposit_count><deposits>1</deposits>` +
		`<GGR>2</GGR><NGR>1</NGR><revshare_income>0</revshare_income>` +
		`<currency_name>EUR</currency_name><rotator>test</rotator>` +
		`<utm_sub_id>test</utm_sub_id><GEO>Poland</GEO><title>Test.casino</title>` +
		`<registrations_to_hosts_tds>50%</registrations_to_hosts_tds>` +
		`</row></stats>`
	d := ggbetTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != ggbetStatsPath {
			t.Errorf("request %s %s", r.Method, r.URL.Path)
		}
		q := r.URL.Query()
		if q.Get("token") != ggbetTestKey || q.Get("date") != "2026-08-15" || q.Get("date_from") != "" || q.Get("date_to") != "" {
			t.Errorf("query %s", q.Encode())
		}
		if r.URL.Query().Get("login") != "" || strings.Contains(r.URL.RawQuery, "em_example_ggbet_login") {
			t.Error("login was sent")
		}
		_, _ = io.WriteString(w, body)
	})
	rows, err := d.FetchStats(context.Background(), ggbetCreds, day, day)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatalf("rows %d", len(rows))
	}
	row := rows[0]
	if row.Date != "test" || row.Currency != "EUR" || row.Profit != "0" {
		t.Fatalf("row %+v", row)
	}
	if row.Extra["hits"] != "2" || row.Extra["hosts"] != "1" || row.Extra["registrations"] != "1" ||
		row.Extra["first_deposit_count"] != "1" || row.Extra["deposits"] != "1" ||
		row.Extra["GGR"] != "2" || row.Extra["NGR"] != "1" || row.Extra["revshare_income"] != "0" ||
		row.Extra["rotator"] != "test" || row.Extra["utm_sub_id"] != "test" ||
		row.Extra["GEO"] != "Poland" || row.Extra["title"] != "Test.casino" ||
		row.Extra["registrations_to_hosts_tds"] != "50%" {
		t.Fatalf("extra %+v", row.Extra)
	}
	if _, ok := row.Extra["currency_name"]; ok {
		t.Fatal("currency was copied into extra")
	}
}

func TestGgbetStatsPeriodAndIncome(t *testing.T) {
	from := time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC)
	to := time.Date(2026, 8, 15, 0, 0, 0, 0, time.UTC)
	d := ggbetTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("token") != ggbetTestKey || q.Get("date") != "" || q.Get("date_from") != "2026-08-01" || q.Get("date_to") != "2026-08-15" {
			t.Errorf("query %s", q.Encode())
		}
		_, _ = io.WriteString(w, `[{"rotator":"a","currency_name":"USD","web_cpa_income":"1.5","revshare_income":"2.25","reg2paid_percent":"10%"},{"hits":3,"title":"Only counts"}]`)
	})
	rows, err := d.FetchStats(context.Background(), Creds{Token: ggbetTestKey, Site: "fireaff"}, from, to)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].Date != "a" || rows[0].Currency != "USD" || rows[0].Profit != "3.75" || rows[0].Extra["reg2paid_percent"] != "10%" {
		t.Fatalf("income %+v", rows)
	}
	if rows[1].Profit != "" || rows[1].Date != "" || rows[1].Extra["hits"] != "3" || rows[1].Extra["title"] != "Only counts" {
		t.Fatalf("counts %+v", rows[1])
	}

	wrapped := ggbetTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"stats":{"row":{"rotator":"b","revshare_income":1,"web_cpa_income":2}}}`)
	})
	rows, err = wrapped.FetchStats(context.Background(), ggbetCreds, from, from)
	if err != nil || len(rows) != 1 || rows[0].Profit != "3" || rows[0].Date != "b" {
		t.Fatalf("wrapped %+v %v", rows, err)
	}
}

func TestGgbetStatsRejectsAChangedDocument(t *testing.T) {
	day := time.Date(2026, 8, 15, 0, 0, 0, 0, time.UTC)
	for _, body := range []string{
		`<html></html>`,
		`{"2026-08-15":[{"hits":1}]}`,
		`<stats><row><deposits>nope</deposits></row></stats>`,
		`<stats><row><hits>1.5</hits></row></stats>`,
		`not-a-document`,
	} {
		d := ggbetTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, body)
		})
		if _, err := d.FetchStats(context.Background(), ggbetCreds, day, day); !errors.Is(err, ErrFormat) {
			t.Fatalf("body %q err %v", body, err)
		}
	}
	empty := ggbetTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `<stats></stats>`)
	})
	rows, err := empty.FetchStats(context.Background(), ggbetCreds, day, day)
	if err != nil || len(rows) != 0 {
		t.Fatalf("empty %+v %v", rows, err)
	}
}

func TestGgbetStatsHidesTheKey(t *testing.T) {
	day := time.Date(2026, 8, 15, 0, 0, 0, 0, time.UTC)
	auth := ggbetTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, ggbetTestKey, http.StatusForbidden)
	})
	if _, err := auth.FetchStats(context.Background(), ggbetCreds, day, day); !errors.Is(err, ErrPartnerAuth) || strings.Contains(err.Error(), ggbetTestKey) {
		t.Fatalf("auth %v", err)
	}
	broken := ggbetTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, ggbetTestKey, http.StatusBadGateway)
	})
	if _, err := broken.FetchStats(context.Background(), ggbetCreds, day, day); err == nil || errors.Is(err, ErrPartnerAuth) || strings.Contains(err.Error(), ggbetTestKey) || strings.Contains(err.Error(), "://") {
		t.Fatalf("http %v", err)
	}
	base := ggbetTestServer(t, func(http.ResponseWriter, *http.Request) {}).base
	// The server is still open here; close it by using a client against a dead port after replacing base.
	dead := ggbetDriver{base: "http://127.0.0.1:1"}
	if _, err := dead.FetchStats(context.Background(), ggbetCreds, day, day); err == nil || strings.Contains(err.Error(), ggbetTestKey) || strings.Contains(err.Error(), "127.0.0.1") {
		t.Fatalf("transport %v", err)
	}
	if strings.Contains(base, ggbetTestKey) {
		t.Fatal("key in the test origin")
	}
}

// TestGgbetBurnJSONKeepsIncomeApartFromTheRest checks a JSON array of the Burn cabinet.
// Amounts arrive as numbers and as strings. Profit is web_cpa_income plus revshare_income.
// A missing income is not zero. A written zero stays zero. Rates and GGR are not added.
func TestGgbetBurnJSONKeepsIncomeApartFromTheRest(t *testing.T) {
	const body = `[
		{"landing_hits":"10","landing_hosts":4,"unique_clicks":"3","hits":8,"hosts":"2","registrations":1,
		"registrations_to_hosts_tds":"50%","withdrawals_count":"0","reg2paid_percent":"10%",
		"first_deposit_count":1,"first_deposit_amount":"20.5","deposits_count":2,"in-out":"15",
		"deposits":"100.00","web_rev_paid_rate":"1.5","rd_count":0,"rd":"0","withdrawals":"5","comppoints":"0",
		"GGR":"40","NGR":"30","web_cpa_income":"12.50","approved_cpa":1,"rejected_cpa":"0","revshare_income":7.25,
		"currency_name":"USD","rotator":"camp","utm_sub_id":"u1","sub_id_2":"s2","GEO":"DE","title":"Brand","qual_cpa_count":"1"},
		{"hits":0,"web_cpa_income":"0","currency_name":"USD","rotator":"zero","GGR":"99","reg2paid_percent":"25%"},
		{"title":"No income","currency_name":"EUR","deposits":50,"GGR":10,"reg2paid_percent":"5%"},
		{"web_cpa_income":"","revshare_income":null,"hits":1,"title":"Blank income"}
	]`
	rows, err := ggbetParse([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 4 {
		t.Fatalf("rows %d", len(rows))
	}
	paid := rows[0]
	if paid.Currency != "USD" || paid.Date != "camp" || paid.Profit != "19.75" {
		t.Fatalf("paid %+v", paid)
	}
	if paid.Profit == "189.75" || paid.Profit == "159.75" || strings.Contains(paid.Profit, "%") {
		t.Fatalf("profit counted a rate or GGR: %s", paid.Profit)
	}
	if paid.Extra["landing_hits"] != "10" || paid.Extra["landing_hosts"] != "4" || paid.Extra["unique_clicks"] != "3" ||
		paid.Extra["hits"] != "8" || paid.Extra["hosts"] != "2" || paid.Extra["registrations"] != "1" ||
		paid.Extra["registrations_to_hosts_tds"] != "50%" || paid.Extra["withdrawals_count"] != "0" ||
		paid.Extra["reg2paid_percent"] != "10%" || paid.Extra["first_deposit_count"] != "1" ||
		paid.Extra["first_deposit_amount"] != "20.5" || paid.Extra["deposits_count"] != "2" ||
		paid.Extra["in-out"] != "15" || paid.Extra["deposits"] != "100.00" || paid.Extra["web_rev_paid_rate"] != "1.5" ||
		paid.Extra["rd_count"] != "0" || paid.Extra["rd"] != "0" || paid.Extra["withdrawals"] != "5" ||
		paid.Extra["comppoints"] != "0" || paid.Extra["GGR"] != "40" || paid.Extra["NGR"] != "30" ||
		paid.Extra["web_cpa_income"] != "12.50" || paid.Extra["approved_cpa"] != "1" || paid.Extra["rejected_cpa"] != "0" ||
		paid.Extra["revshare_income"] != "7.25" || paid.Extra["rotator"] != "camp" || paid.Extra["utm_sub_id"] != "u1" ||
		paid.Extra["sub_id_2"] != "s2" || paid.Extra["GEO"] != "DE" || paid.Extra["title"] != "Brand" ||
		paid.Extra["qual_cpa_count"] != "1" {
		t.Fatalf("extra %+v", paid.Extra)
	}
	if _, ok := paid.Extra["currency_name"]; ok {
		t.Fatal("currency was copied into extra")
	}
	zero := rows[1]
	if zero.Profit != "0" || zero.Currency != "USD" || zero.Extra["hits"] != "0" || zero.Extra["web_cpa_income"] != "0" ||
		zero.Extra["GGR"] != "99" || zero.Extra["reg2paid_percent"] != "25%" {
		t.Fatalf("zero %+v", zero)
	}
	if _, ok := zero.Extra["revshare_income"]; ok {
		t.Fatal("a missing income was stored as zero")
	}
	empty := rows[2]
	if empty.Profit != "" || empty.Currency != "EUR" || empty.Extra["title"] != "No income" || empty.Extra["deposits"] != "50" ||
		empty.Extra["GGR"] != "10" || empty.Extra["reg2paid_percent"] != "5%" {
		t.Fatalf("empty %+v", empty)
	}
	if _, ok := empty.Extra["hits"]; ok {
		t.Fatal("a missing count was stored as zero")
	}
	if _, ok := empty.Extra["web_cpa_income"]; ok || empty.Extra["reg2paid_percent"] == zero.Extra["reg2paid_percent"] {
		t.Fatal("rates were summed or an income was invented")
	}
	blank := rows[3]
	if blank.Profit != "" || blank.Extra["hits"] != "1" || blank.Extra["title"] != "Blank income" {
		t.Fatalf("blank %+v", blank)
	}
	if _, ok := blank.Extra["web_cpa_income"]; ok {
		t.Fatal("an empty income was stored")
	}
	if _, ok := blank.Extra["revshare_income"]; ok {
		t.Fatal("a null income was stored")
	}
}

// TestGgbetNamesSelectBurnAndVPartners checks the names the form matches before Save.
// Burn Partners keeps mb-affiliates.com. V Partners keeps v.partners. Neither receives the GGBet host.
func TestGgbetNamesSelectBurnAndVPartners(t *testing.T) {
	day := time.Date(2026, 8, 15, 0, 0, 0, 0, time.UTC)
	const token = "tok_example"
	d := ggbetDriver{}
	drivers := Drivers()
	cases := []struct{ name, site, host string }{
		{"Burn Partners", "burn-partners", burnHost},
		{"burn-partners", "burn-partners", burnHost},
		{"mb-affiliates", "mb-affiliates", burnHost},
		{"mb-affiliates.com", "mb-affiliates", burnHost},
		{"V Partners", "vpartners", vpartnersHost},
		{"VPartners", "vpartners", vpartnersHost},
		{"GGBet", "ggbet", ggbetHost},
	}
	for _, c := range cases {
		driver, site, ok := ggbetLightBundle(c.name, drivers)
		if !ok || driver != ggbetID || site != c.site {
			t.Fatalf("name %q -> %s %s ok %v", c.name, driver, site, ok)
		}
		raw, err := d.statsURL(Creds{Token: token, Site: site}, day, day)
		if err != nil {
			t.Fatal(err)
		}
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		if u.Scheme != "https" || u.Host != c.host || u.Path != ggbetStatsPath || u.Query().Get("token") != token || u.Query().Get("date") != "2026-08-15" || u.Query().Get("date_from") != "" || u.Query().Get("date_to") != "" {
			t.Fatalf("name %q url %s", c.name, raw)
		}
		if c.host != ggbetHost && strings.Contains(u.Host, ggbetHost) {
			t.Fatalf("name %q took the GGBet host %s", c.name, raw)
		}
		if strings.Contains(raw, "em_example") {
			t.Fatal("a live key was built into the address")
		}
	}
}

// ggbetPlainName repeats partnerPlainName from the admin page.
// raw is a network name, a site id or a site title. It returns the comparable name.
func ggbetPlainName(raw string) string {
	s := strings.TrimSpace(strings.ToLower(raw))
	for _, tail := range []string{".com", ".co", ".network", ".io"} {
		if strings.HasSuffix(s, tail) {
			return strings.TrimSuffix(s, tail)
		}
	}
	return s
}

// ggbetLightBundle repeats partnerLightBundle from the admin page.
// name is the network name. drivers are the registered engine specs.
// It returns the engine id and the site id, and ok false when nothing matches or two matches share the top length.
func ggbetLightBundle(name string, drivers []DriverSpec) (string, string, bool) {
	plain := ggbetPlainName(name)
	if plain == "" {
		return "", "", false
	}
	type hit struct {
		driver, site string
		n            int
	}
	var hits []hit
	add := func(driver, site, label string) {
		if ggbetPlainName(label) != plain {
			return
		}
		hits = append(hits, hit{driver, site, len(strings.TrimSpace(label))})
	}
	fixed := map[string]bool{"vortex": true, "gambit": true}
	for _, d := range drivers {
		for _, s := range d.Sites {
			add(d.ID, s.ID, s.Title)
			if ggbetPlainName(s.ID) != ggbetPlainName(s.Title) {
				add(d.ID, s.ID, s.ID)
			}
		}
		if len(d.Sites) == 0 && fixed[d.ID] {
			title := d.Title
			if title == "" {
				title = d.ID
			}
			add(d.ID, "", title)
		}
	}
	if len(hits) == 0 {
		return "", "", false
	}
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].n != hits[j].n {
			return hits[i].n > hits[j].n
		}
		return hits[i].driver < hits[j].driver
	})
	top := hits[0]
	for _, h := range hits[1:] {
		if h.n == top.n && (h.driver != top.driver || h.site != top.site) {
			return "", "", false
		}
	}
	return top.driver, top.site, true
}

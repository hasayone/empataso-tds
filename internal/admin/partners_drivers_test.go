package admin

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/hasayone/empataso-tds/internal/security"
)

// TestRegisterStatsDrivers registers the statistics and stub drivers again.
// RegisterDriver replaces an id that init already stored. The base stays empty,
// so the registered value still points at the constant host.
func TestRegisterStatsDrivers(t *testing.T) {
	RegisterDriver(groweDriver{})
	RegisterDriver(maggicoDriver{})
	RegisterDriver(affilkaDriver{})
	RegisterDriver(advertiseDriver{})
}

// TestGroweMaggicoBalanceNoHTTP checks that a balance call never dials.
// The server fails the test if it receives a request.
func TestGroweMaggicoBalanceNoHTTP(t *testing.T) {
	hit := false
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		hit = true
	}))
	t.Cleanup(srv.Close)
	creds := Creds{Token: "fixture-token", Login: "user-1"}
	drivers := []Driver{groweDriver{base: srv.URL}, maggicoDriver{base: srv.URL}}
	for _, d := range drivers {
		_, err := d.FetchBalance(context.Background(), creds)
		if !errors.Is(err, ErrNoMethod) {
			t.Fatalf("%s balance: %v", d.Spec().ID, err)
		}
	}
	if hit {
		t.Fatal("balance call reached httptest")
	}
}

// TestGroweStatsPage reads one invented report page and the query the driver sends.
// Amounts are zeros plus a single non-zero row. affiliate_id is not copied.
func TestGroweStatsPage(t *testing.T) {
	const token = "fixture-token"
	const body = `{
		"data": [
			{
				"transaction_date": "2026-01-02",
				"affiliate_id": 4242,
				"currency": "EUR",
				"profit": "0",
				"brand": "Zero",
				"tracker_name": "track-zero",
				"ngr": "0.00",
				"deposits": "0",
				"ftd_count": 0,
				"registration": 0,
				"cpa_count": 0,
				"deposit_count": 0
			},
			{
				"transaction_date": "2026-01-03",
				"affiliate_id": 4242,
				"currency": "USD",
				"profit": "1.25",
				"brand": "One",
				"tracker_name": "track-one",
				"ngr": "2.50",
				"deposits": "3",
				"ftd_count": 1,
				"registration": 2,
				"cpa_count": 1,
				"deposit_count": 4
			}
		],
		"page": 1,
		"per_page": 100,
		"total_entries": 2,
		"total_pages": 1
	}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != groweStatsPath {
			t.Errorf("path %s", r.URL.Path)
		}
		q := r.URL.Query()
		if q.Get("token") != token || q.Get("start") != "2026-01-02" || q.Get("end") != "2026-01-03" || q.Get("page") != "1" {
			t.Errorf("query %s", q.Encode())
		}
		if q.Get("per_page") != "100" {
			t.Errorf("per_page %s", q.Get("per_page"))
		}
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)

	rows, err := (groweDriver{base: srv.URL}).FetchStats(context.Background(), Creds{Token: token},
		time.Date(2026, 1, 2, 15, 0, 0, 0, time.UTC),
		time.Date(2026, 1, 3, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("rows %d", len(rows))
	}
	if rows[0].Date != "2026-01-02" || rows[0].Currency != "EUR" || rows[0].Profit != "0" {
		t.Fatalf("zero row %+v", rows[0])
	}
	if rows[0].Extra["ngr"] != "0.00" || rows[0].Extra["deposits"] != "0" || rows[0].Extra["ftd_count"] != "0" {
		t.Fatalf("zero extra %+v", rows[0].Extra)
	}
	if _, ok := rows[0].Extra["affiliate_id"]; ok {
		t.Fatal("affiliate_id copied")
	}
	if rows[1].Profit != "1.25" || rows[1].Currency != "USD" || rows[1].Date != "2026-01-03" {
		t.Fatalf("nonzero row %+v", rows[1])
	}
	want := map[string]string{
		"brand": "One", "tracker_name": "track-one", "ngr": "2.50", "deposits": "3",
		"ftd_count": "1", "registration": "2", "cpa_count": "1", "deposit_count": "4",
	}
	for key, value := range want {
		if rows[1].Extra[key] != value {
			t.Fatalf("extra %s=%q", key, rows[1].Extra[key])
		}
	}
	if _, ok := rows[1].Extra["affiliate_id"]; ok {
		t.Fatal("affiliate_id copied")
	}

	spec := groweDriver{}.Spec()
	if spec.ID != "growe" || spec.Title != "Growe" || spec.Auth != AuthQuery || spec.NeedsLogin || spec.Balance || !spec.Stats {
		t.Fatalf("spec %+v", spec)
	}
}

// TestGroweStatsNoProfit checks that a row without profit is ErrFormat.
func TestGroweStatsNoProfit(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"data":[{"transaction_date":"2026-01-02","currency":"EUR"}],"total_pages":1}`)
	}))
	t.Cleanup(srv.Close)
	_, err := (groweDriver{base: srv.URL}).FetchStats(context.Background(), Creds{Token: "fixture-token"},
		time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC),
		time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC))
	if !errors.Is(err, ErrFormat) {
		t.Fatalf("err %v", err)
	}
}

// TestGroweStatsPages walks two pages and stops at the page ceiling.
func TestGroweStatsPages(t *testing.T) {
	t.Run("two", func(t *testing.T) {
		var pages []string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			page := r.URL.Query().Get("page")
			pages = append(pages, page)
			profit := "0"
			if page == "2" {
				profit = "7"
			}
			_, _ = io.WriteString(w, `{"data":[{"transaction_date":"2026-01-0`+page+`","currency":"EUR","profit":"`+profit+`"}],"total_pages":2}`)
		}))
		t.Cleanup(srv.Close)
		rows, err := (groweDriver{base: srv.URL}).FetchStats(context.Background(), Creds{Token: "fixture-token"},
			time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
			time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Join(pages, ",") != "1,2" {
			t.Fatalf("pages %v", pages)
		}
		if len(rows) != 2 || rows[0].Profit != "0" || rows[1].Profit != "7" {
			t.Fatalf("rows %+v", rows)
		}
	})
	t.Run("limit", func(t *testing.T) {
		hits := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits++
			_, _ = io.WriteString(w, `{"data":[{"transaction_date":"2026-01-01","currency":"EUR","profit":"0"}],"total_pages":21}`)
		}))
		t.Cleanup(srv.Close)
		rows, err := (groweDriver{base: srv.URL}).FetchStats(context.Background(), Creds{Token: "fixture-token"},
			time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
			time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
		if err == nil || rows != nil {
			t.Fatalf("rows %v err %v", rows, err)
		}
		if hits != groweMaxPages {
			t.Fatalf("hits %d", hits)
		}
		if strings.Contains(err.Error(), "fixture-token") || strings.Contains(err.Error(), "://") {
			t.Fatalf("leak %s", err)
		}
	})
}

// TestGroweTokenNotInError checks a dead server and an error page.
// The transport error includes the query token; the driver text must not.
func TestGroweTokenNotInError(t *testing.T) {
	const token = "fixture-token"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, token, http.StatusInternalServerError)
	}))
	base := srv.URL
	srv.Close()
	_, err := (groweDriver{base: base}).FetchStats(context.Background(), Creds{Token: token},
		time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC),
		time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC))
	if err == nil {
		t.Fatal("expected error")
	}
	if strings.Contains(err.Error(), token) || strings.Contains(err.Error(), "://") {
		t.Fatalf("leak %s", err)
	}

	live := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://api.growe.partners/away?token="+token, http.StatusFound)
	}))
	t.Cleanup(live.Close)
	_, err = (groweDriver{base: live.URL}).FetchStats(context.Background(), Creds{Token: token},
		time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC),
		time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC))
	if err == nil || !strings.Contains(err.Error(), "http 302") {
		t.Fatalf("redirect err %v", err)
	}
	if strings.Contains(err.Error(), token) || strings.Contains(err.Error(), "://") || strings.Contains(err.Error(), "api.growe.partners") {
		t.Fatalf("leak %s", err)
	}

	refused := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, token, http.StatusUnauthorized)
	}))
	t.Cleanup(refused.Close)
	_, err = (groweDriver{base: refused.URL}).FetchStats(context.Background(), Creds{Token: token},
		time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC),
		time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC))
	if !errors.Is(err, ErrPartnerAuth) {
		t.Fatalf("auth err %v", err)
	}
	if strings.Contains(err.Error(), token) {
		t.Fatalf("leak %s", err)
	}
}

// TestMaggicoStatsNumberAndString accepts a number and a string, and a bare array.
// A negative number stays negative. web_cpa_income wins over GGR when the field is present.
func TestMaggicoStatsNumberAndString(t *testing.T) {
	const token = "fixture-token"
	const period = `{
		"2026-01-03": [{
			"stats_date": "2026-01-03",
			"currency_name": "EUR",
			"web_cpa_income": "4.50",
			"GGR": 9
		}],
		"2026-01-02": [{
			"currency_name": "USD",
			"GGR": -1.5,
			"NGR": -0.25,
			"GEO": "DE",
			"rotator": "rot-a",
			"deposits": 0,
			"first_deposit_count": "2",
			"registrations": 3,
			"revshare_income": "-0.10"
		}]
	}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != maggicoStatsPath {
			t.Errorf("path %s", r.URL.Path)
		}
		q := r.URL.Query()
		if q.Get("token") != token || q.Get("date_from") != "2026-01-02" || q.Get("date_to") != "2026-01-03" {
			t.Errorf("query %s", q.Encode())
		}
		_, _ = io.WriteString(w, period)
	}))
	t.Cleanup(srv.Close)
	rows, err := (maggicoDriver{base: srv.URL}).FetchStats(context.Background(), Creds{Token: token},
		time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC),
		time.Date(2026, 1, 3, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("rows %d", len(rows))
	}
	if rows[0].Date != "2026-01-02" || rows[0].Currency != "USD" || rows[0].Profit != "-1.5" {
		t.Fatalf("number row %+v", rows[0])
	}
	if rows[0].Extra["NGR"] != "-0.25" || rows[0].Extra["GEO"] != "DE" || rows[0].Extra["rotator"] != "rot-a" {
		t.Fatalf("extra %+v", rows[0].Extra)
	}
	if rows[0].Extra["deposits"] != "0" || rows[0].Extra["first_deposit_count"] != "2" || rows[0].Extra["registrations"] != "3" || rows[0].Extra["revshare_income"] != "-0.10" {
		t.Fatalf("money extra %+v", rows[0].Extra)
	}
	if rows[1].Date != "2026-01-03" || rows[1].Currency != "EUR" || rows[1].Profit != "4.50" {
		t.Fatalf("string row %+v", rows[1])
	}

	arraySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `[{"stats_date":"2026-01-04","currency_name":"USD","GGR":"0","web_cpa_income":0,"NGR":"-2"}]`)
	}))
	t.Cleanup(arraySrv.Close)
	rows, err = (maggicoDriver{base: arraySrv.URL}).FetchStats(context.Background(), Creds{Token: token},
		time.Date(2026, 1, 4, 0, 0, 0, 0, time.UTC),
		time.Date(2026, 1, 4, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Profit != "0" || rows[0].Date != "2026-01-04" || rows[0].Extra["NGR"] != "-2" {
		t.Fatalf("array %+v", rows)
	}

	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `[{"stats_date":"2026-01-05","currency_name":"USD","GEO":"BR"}]`)
	}))
	t.Cleanup(bad.Close)
	_, err = (maggicoDriver{base: bad.URL}).FetchStats(context.Background(), Creds{Token: token},
		time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC),
		time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC))
	if !errors.Is(err, ErrFormat) {
		t.Fatalf("err %v", err)
	}

	spec := maggicoDriver{}.Spec()
	if spec.ID != "maggico" || spec.Title != "Maggico" || spec.Auth != AuthQuery || spec.NeedsLogin || spec.Balance || !spec.Stats {
		t.Fatalf("spec %+v", spec)
	}
}

// TestMaggicoTokenNotInError checks that a failed call does not repeat the query token.
func TestMaggicoTokenNotInError(t *testing.T) {
	const token = "fixture-token"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "no", http.StatusBadGateway)
	}))
	base := srv.URL
	srv.Close()
	_, err := (maggicoDriver{base: base}).FetchStats(context.Background(), Creds{Token: token},
		time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC),
		time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC))
	if err == nil {
		t.Fatal("expected error")
	}
	if strings.Contains(err.Error(), token) || strings.Contains(err.Error(), "://") {
		t.Fatalf("leak %s", err)
	}
}

// TestAffilkaAdvertiseNoMethod checks the stubs: no balance method and no statistics method.
func TestAffilkaAdvertiseNoMethod(t *testing.T) {
	drivers := []Driver{
		affilkaDriver{},
		advertiseDriver{},
	}
	for _, d := range drivers {
		if _, ok := d.(StatsDriver); ok {
			t.Fatalf("%s implements stats", d.Spec().ID)
		}
		_, err := d.FetchBalance(context.Background(), Creds{Token: "fixture-token", Login: "77"})
		if !errors.Is(err, ErrNoMethod) {
			t.Fatalf("%s: %v", d.Spec().ID, err)
		}
	}
	affilka := affilkaDriver{}.Spec()
	adv := advertiseDriver{}.Spec()
	if affilka.ID != "affilka" || affilka.Title != "Affilka" || affilka.Auth != AuthHeader || affilka.NeedsLogin || affilka.Balance || affilka.Stats {
		t.Fatalf("affilka spec %+v", affilka)
	}
	if len(affilka.Sites) != 2 || affilka.Sites[0] != (DriverSite{ID: "windice", Title: "Windice"}) || affilka.Sites[1] != (DriverSite{ID: "bigbetty", Title: "Bigbetty"}) {
		t.Fatalf("affilka sites %+v", affilka.Sites)
	}
	if adv.ID != "advertise" || adv.Title != "Advertise.net" || adv.Auth != AuthQuery || !adv.NeedsLogin || adv.Balance || adv.Stats {
		t.Fatalf("advertise %+v", adv)
	}
}

// TestPartnerHTTPBlocksLoopback checks that the production client refuses 127.0.0.1.
// The dial is rejected by GuardDial before a connection is opened.
func TestPartnerHTTPBlocksLoopback(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://127.0.0.1:1/", nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = pdrvHTTP.Do(req)
	if !errors.Is(err, security.ErrPrivateAddr) {
		t.Fatalf("err %v", err)
	}
}

// TestPdrvRedact checks that a query token is cut out of an error string.
func TestPdrvRedact(t *testing.T) {
	const token = "fixture-token"
	msg := `Get "https://api.growe.partners/data/affiliate_statistics/reports?page=1&token=` + token + `": dial tcp`
	got := pdrvRedact(msg, token)
	if strings.Contains(got, token) {
		t.Fatalf("token stayed in %s", got)
	}
	secret := "a b/c"
	got = pdrvRedact("token="+url.QueryEscape(secret)+"&raw="+secret, secret)
	if strings.Contains(got, secret) || strings.Contains(got, url.QueryEscape(secret)) {
		t.Fatalf("escaped token stayed in %s", got)
	}
	if pdrvRedact("abc", "") != "abc" {
		t.Fatal("empty secret changed the text")
	}
}

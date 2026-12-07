package admin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/hasayone/empataso-tds/internal/config"
	"github.com/hasayone/empataso-tds/internal/security"
)

const partnerTestToken = "tok-secret-4242"

// affiseServer starts a fake Affise cabinet. h answers every request after the request is
// recorded: seen holds the last method, path, raw query and API-Key header, and hits counts them.
type affiseServer struct {
	srv    *httptest.Server
	hits   atomic.Int32
	mu     sync.Mutex
	method string
	path   string
	query  string
	key    string
}

// newAffiseServer returns a server that answers with status and body.
func newAffiseServer(t *testing.T, status int, body string) *affiseServer {
	t.Helper()
	f := &affiseServer{}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.hits.Add(1)
		f.mu.Lock()
		f.method, f.path, f.query, f.key = r.Method, r.URL.Path, r.URL.RawQuery, r.Header.Get("API-Key")
		f.mu.Unlock()
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

// seen returns the last recorded request.
func (f *affiseServer) seen() (method, path, query, key string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.method, f.path, f.query, f.key
}

// affiseTestDriver returns an Affise driver aimed at base with an unguarded client.
func affiseTestDriver(base string) *affiseDriver {
	d := newAffiseDriver()
	d.base, d.client = base, newAffiseClient(nil)
	return d
}

const affiseGoodBody = `{"status":1,"balance":{"balance":{"usd":100.5,"EUR":"7"},"hold":{"USD":10},"available":{"USD":90.5,"RUB":3}}}`

func TestAffiseParsesBalanceAndExtraCurrency(t *testing.T) {
	f := newAffiseServer(t, 200, affiseGoodBody)
	snap, err := affiseTestDriver(f.srv.URL).FetchBalance(context.Background(), Creds{Token: partnerTestToken})
	if err != nil {
		t.Fatal(err)
	}
	if snap.Balance["USD"] != 100.5 || snap.Balance["EUR"] != 7 || len(snap.Balance) != 2 {
		t.Fatalf("balance %v", snap.Balance)
	}
	if snap.Hold["USD"] != 10 || len(snap.Hold) != 1 {
		t.Fatalf("hold %v", snap.Hold)
	}
	if snap.Available["USD"] != 90.5 || snap.Available["RUB"] != 3 {
		t.Fatalf("available %v", snap.Available)
	}
	method, path, query, key := f.seen()
	if method != http.MethodGet || path != "/3.0/balance" || query != "" || key != partnerTestToken {
		t.Fatalf("request %s %s ?%s key=%q", method, path, query, key)
	}
}

func TestAffiseEmptyArraysAreEmptyMaps(t *testing.T) {
	f := newAffiseServer(t, 200, `{"status":1,"balance":{"balance":[],"hold":[],"available":{}}}`)
	snap, err := affiseTestDriver(f.srv.URL).FetchBalance(context.Background(), Creds{Token: partnerTestToken})
	if err != nil || snap.Balance == nil || snap.Hold == nil || snap.Available == nil {
		t.Fatalf("snap %+v err %v", snap, err)
	}
}

func TestAffiseBalanceWithoutStatus(t *testing.T) {
	body := `{"balance":{"balance":{"USD":1},"hold":{"USD":0.5},"available":{"USD":0.5},"cpa_balance":{"USD":0}}}`
	f := newAffiseServer(t, 200, body)
	snap, err := affiseTestDriver(f.srv.URL).FetchBalance(context.Background(), Creds{Token: partnerTestToken})
	if err != nil {
		t.Fatal(err)
	}
	if snap.Balance["USD"] != 1 || snap.Hold["USD"] != 0.5 || snap.Available["USD"] != 0.5 {
		t.Fatalf("snap %+v", snap)
	}
}

// TestAffiseBalanceVerifyLive parses a saved GET /3.0/balance body when AFFISE_BALANCE_FILE points at it.
func TestAffiseBalanceVerifyLive(t *testing.T) {
	path := os.Getenv("AFFISE_BALANCE_FILE")
	if path == "" {
		t.Skip("AFFISE_BALANCE_FILE not set")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	snap, err := parseAffiseBalance(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Balance) == 0 || len(snap.Hold) == 0 || len(snap.Available) == 0 {
		t.Fatalf("snap %+v", snap)
	}
}

func TestAffiseMissingMapIsFormatError(t *testing.T) {
	bodies := map[string]string{
		"no available": `{"status":1,"balance":{"balance":{"USD":1},"hold":{"USD":0}}}`,
		"no hold":      `{"status":1,"balance":{"balance":{"USD":1},"available":{"USD":1}}}`,
		"null balance": `{"status":1,"balance":{"balance":null,"hold":{},"available":{}}}`,
		"no balance":   `{"status":1}`,
		"status 0":     `{"status":0,"balance":{"balance":{},"hold":{},"available":{}}}`,
		"not json":     `<html>maintenance</html>`,
		"bad amount":   `{"status":1,"balance":{"balance":{"USD":"abc"},"hold":{},"available":{}}}`,
	}
	for name, body := range bodies {
		f := newAffiseServer(t, 200, body)
		_, err := affiseTestDriver(f.srv.URL).FetchBalance(context.Background(), Creds{Token: partnerTestToken})
		if !errors.Is(err, ErrFormat) {
			t.Errorf("%s: err %v, want ErrFormat", name, err)
		}
	}
}

func TestAffiseKeyOnlyInHeaderAndNotInErrors(t *testing.T) {
	for _, status := range []int{500, 404, 302} {
		f := newAffiseServer(t, status, "boom "+partnerTestToken)
		_, err := affiseTestDriver(f.srv.URL).FetchBalance(context.Background(), Creds{Token: partnerTestToken})
		if err == nil {
			t.Fatalf("status %d: no error", status)
		}
		host := strings.TrimPrefix(f.srv.URL, "http://")
		if text := err.Error(); strings.Contains(text, partnerTestToken) || strings.Contains(text, host) || strings.Contains(text, "://") {
			t.Fatalf("status %d: error leaks: %q", status, text)
		}
		if _, _, query, key := f.seen(); query != "" || key != partnerTestToken {
			t.Fatalf("status %d: query %q key %q", status, query, key)
		}
	}
	f := newAffiseServer(t, 401, "")
	if _, err := affiseTestDriver(f.srv.URL).FetchBalance(context.Background(), Creds{Token: partnerTestToken}); !errors.Is(err, ErrPartnerAuth) {
		t.Fatalf("401: %v", err)
	}
	if _, err := affiseTestDriver(f.srv.URL).FetchBalance(context.Background(), Creds{}); err == nil {
		t.Fatal("an empty token was sent")
	}
	dead := httptest.NewServer(http.NotFoundHandler())
	base := dead.URL
	dead.Close()
	_, err := affiseTestDriver(base).FetchBalance(context.Background(), Creds{Token: partnerTestToken})
	if err == nil || strings.Contains(err.Error(), partnerTestToken) || strings.Contains(err.Error(), strings.TrimPrefix(base, "http://")) {
		t.Fatalf("transport error: %v", err)
	}
}

func TestAffiseDoesNotFollowRedirects(t *testing.T) {
	other := newAffiseServer(t, 200, affiseGoodBody)
	redir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.srv.URL+"/3.0/balance", http.StatusFound)
	}))
	t.Cleanup(redir.Close)
	if _, err := affiseTestDriver(redir.URL).FetchBalance(context.Background(), Creds{Token: partnerTestToken}); err == nil {
		t.Fatal("a redirect was accepted")
	}
	if other.hits.Load() != 0 {
		t.Fatal("the redirect target was requested")
	}
}

func TestAffiseDefaultClientRefusesPrivateAddress(t *testing.T) {
	f := newAffiseServer(t, 200, affiseGoodBody)
	d := newAffiseDriver()
	d.base = f.srv.URL
	if _, err := d.FetchBalance(context.Background(), Creds{Token: partnerTestToken}); err == nil {
		t.Fatal("a loopback address was dialed")
	}
	if f.hits.Load() != 0 {
		t.Fatal("the guarded client reached the loopback server")
	}
}

func TestAffiseIsOneEngineWithSites(t *testing.T) {
	hosts := map[string]string{
		"q3":          "api-nsqnetwork.affise.com",
		"gulfstream":  "api-gulfstream.affise.com",
		"kultra":      "api-kultra.affise.com",
		"3snet":       "api-3snet.affise.com",
		"limitedclub": "api-limitedclub.affise.com",
		"triangles":   "api-triangles.affise.com",
		"slotscity":   "api-slotscity.affise.com",
	}
	titles := map[string]string{
		"q3": "Q3", "gulfstream": "Gulfstream", "kultra": "Kultra", "3snet": "3snet",
		"limitedclub": "Limited Club", "triangles": "Triangles", "slotscity": "Affiliate City",
	}
	d, ok := driverByID("affise")
	if !ok {
		t.Fatal("affise is not registered")
	}
	spec := d.Spec()
	if spec.Title != "Affise" || spec.Auth != AuthHeader || spec.NeedsLogin || !spec.Balance || !spec.Stats || !spec.Conversions || !spec.Offers ||
		len(spec.StatsSlices) != 4 || len(spec.Sites) != len(hosts) {
		t.Fatalf("spec %+v", spec)
	}
	ad, isAffise := d.(*affiseDriver)
	if !isAffise {
		t.Fatalf("driver %T", d)
	}
	for _, site := range spec.Sites {
		host, known := hosts[site.ID]
		if !known || site.Title != titles[site.ID] || site.Host != host {
			t.Fatalf("site %+v", site)
		}
		got, err := ad.requestURL(site.ID, "", affiseBalancePath, nil)
		if err != nil || got != "https://"+host+"/3.0/balance" {
			t.Fatalf("%s url %q err %v", site.ID, got, err)
		}
	}
	for _, id := range []string{"affise-q3", "affise-gulfstream", "affise-kultra", "affise-3snet", "affise-com"} {
		if _, ok := driverByID(id); ok {
			t.Fatalf("%s is a driver of its own", id)
		}
	}
	for _, site := range []string{"", "other", "api-nsqnetwork.affise.com"} {
		if _, err := ad.requestURL(site, "", affiseBalancePath, nil); err == nil {
			t.Fatalf("site %q got an address", site)
		}
	}
}

func TestAffiseWithoutSiteMakesNoRequest(t *testing.T) {
	d := newAffiseDriver()
	d.client = newAffiseClient(func(string, string, syscall.RawConn) error {
		t.Error("a connection was made without a site")
		return errors.New("blocked")
	})
	if _, err := d.FetchBalance(context.Background(), Creds{Token: partnerTestToken}); err == nil {
		t.Fatal("balance without a site")
	}
	if _, err := d.FetchStats(context.Background(), Creds{Token: partnerTestToken, Site: "nope"}, time.Now(), time.Now()); err == nil {
		t.Fatal("stats with an unknown site")
	}
}

const affiseStatsBodyOK = `{"status":1,"stats":[
 {"slice":{"year":2026,"month":11,"day":30},"traffic":{"raw":"120","uniq":"100"},
  "actions":{"total":{"revenue":"12.5","charge":20,"earning":7.5,"null":0,"count":4},
             "confirmed":{"revenue":10,"charge":0,"earning":0,"null":0,"count":3},
             "pending":{"revenue":0,"count":0},"declined":{"revenue":2.5,"count":1},"hold":{"revenue":0,"count":0}}},
 {"slice":{"year":2026,"month":12,"day":1},"traffic":{"raw":"0","uniq":"0"},
  "actions":{"total":{"revenue":0,"charge":0,"earning":0,"count":0}}}],
 "pagination":{"per_page":100,"total_count":2,"page":1}}`

func TestAffiseFetchStatsRequestAndRows(t *testing.T) {
	f := newAffiseServer(t, 200, affiseStatsBodyOK)
	from := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
	to := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	rows, err := affiseTestDriver(f.srv.URL).FetchStats(context.Background(), Creds{Token: partnerTestToken, Site: "q3"}, from, to)
	if err != nil {
		t.Fatal(err)
	}
	method, path, query, key := f.seen()
	if method != http.MethodGet || path != "/3.0/stats/getbydate" || key != partnerTestToken {
		t.Fatalf("request %s %s key=%q", method, path, key)
	}
	vals, err := url.ParseQuery(query)
	if err != nil {
		t.Fatal(err)
	}
	want := url.Values{
		"filter[date_from]": {"2026-11-30"}, "filter[date_to]": {"2026-12-01"},
		"orderType": {"asc"}, "limit": {"100"}, "page": {"1"},
	}
	if vals.Encode() != want.Encode() || strings.Contains(query, partnerTestToken) {
		t.Fatalf("query %q", query)
	}
	if len(rows) != 2 || f.hits.Load() != 1 {
		t.Fatalf("rows %+v hits %d", rows, f.hits.Load())
	}
	day := rows[0]
	if day.Date != "2026-11-30" || day.Profit != "12.5" || day.Currency != "" {
		t.Fatalf("first row %+v", day)
	}
	for k, v := range map[string]string{
		"raw": "120", "uniq": "100", "charge": "20", "earning": "7.5", "count": "4",
		"confirmed_revenue": "10", "confirmed_count": "3", "declined_revenue": "2.5", "hold_count": "0",
	} {
		if day.Extra[k] != v {
			t.Errorf("extra %s = %q, want %q", k, day.Extra[k], v)
		}
	}
	if rows[1].Date != "2026-12-01" || rows[1].Profit != "0" {
		t.Fatalf("second row %+v", rows[1])
	}
}

func TestAffiseFetchStatsEmptyAndBadShapes(t *testing.T) {
	empty := newAffiseServer(t, 200, `{"status":1,"stats":[],"pagination":{"total_count":0}}`)
	rows, err := affiseTestDriver(empty.srv.URL).FetchStats(context.Background(), Creds{Token: partnerTestToken}, time.Now(), time.Now())
	if err != nil || len(rows) != 0 {
		t.Fatalf("empty period: %+v %v", rows, err)
	}
	for name, body := range map[string]string{
		"not json":    `<html>x</html>`,
		"status 0":    `{"status":0,"stats":[]}`,
		"no stats":    `{"status":1}`,
		"no total":    `{"status":1,"stats":[{"slice":{"year":2026,"month":1,"day":1},"actions":{}}]}`,
		"bad revenue": `{"status":1,"stats":[{"slice":{"year":2026,"month":1,"day":1},"actions":{"total":{"revenue":"abc"}}}]}`,
	} {
		f := newAffiseServer(t, 200, body)
		if _, err := affiseTestDriver(f.srv.URL).FetchStats(context.Background(), Creds{Token: partnerTestToken}, time.Now(), time.Now()); !errors.Is(err, ErrFormat) {
			t.Errorf("%s: err %v, want ErrFormat", name, err)
		}
	}
}

func TestAffiseFetchStatsErrorsLeakNothing(t *testing.T) {
	for _, status := range []int{500, 404, 302} {
		f := newAffiseServer(t, status, "boom "+partnerTestToken)
		_, err := affiseTestDriver(f.srv.URL).FetchStats(context.Background(), Creds{Token: partnerTestToken}, time.Now(), time.Now())
		if err == nil {
			t.Fatalf("status %d: no error", status)
		}
		host := strings.TrimPrefix(f.srv.URL, "http://")
		if text := err.Error(); strings.Contains(text, partnerTestToken) || strings.Contains(text, host) || strings.Contains(text, "://") {
			t.Fatalf("status %d: error leaks: %q", status, text)
		}
	}
	f := newAffiseServer(t, 403, "")
	if _, err := affiseTestDriver(f.srv.URL).FetchStats(context.Background(), Creds{Token: partnerTestToken}, time.Now(), time.Now()); !errors.Is(err, ErrPartnerAuth) {
		t.Fatalf("403: %v", err)
	}
	if _, err := affiseTestDriver(f.srv.URL).FetchStats(context.Background(), Creds{}, time.Now(), time.Now()); err == nil {
		t.Fatal("an empty token was sent")
	}
}

func TestAffiseFetchStatsDoesNotFollowRedirects(t *testing.T) {
	other := newAffiseServer(t, 200, affiseStatsBodyOK)
	redir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.srv.URL+"/3.0/stats/getbydate", http.StatusFound)
	}))
	t.Cleanup(redir.Close)
	if _, err := affiseTestDriver(redir.URL).FetchStats(context.Background(), Creds{Token: partnerTestToken}, time.Now(), time.Now()); err == nil {
		t.Fatal("a redirect was accepted")
	}
	if other.hits.Load() != 0 {
		t.Fatal("the redirect target was requested")
	}
}

func TestAffiseFetchStatsReadsNextPage(t *testing.T) {
	var pages atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := pages.Add(1)
		day := int(n)
		_, _ = io.WriteString(w, `{"status":1,"stats":[{"slice":{"year":2026,"month":1,"day":`+strconv.Itoa(day)+`},"actions":{"total":{"revenue":1}}}],"pagination":{"total_count":2}}`)
	}))
	t.Cleanup(srv.Close)
	rows, err := affiseTestDriver(srv.URL).FetchStats(context.Background(), Creds{Token: partnerTestToken}, time.Now(), time.Now())
	if err != nil || len(rows) != 2 || pages.Load() != 2 {
		t.Fatalf("rows %d pages %d err %v", len(rows), pages.Load(), err)
	}
}

func TestAffiseUnknownStatsSliceNoRequest(t *testing.T) {
	d := newAffiseDriver()
	d.client = newAffiseClient(func(string, string, syscall.RawConn) error {
		t.Error("unknown slice must not connect")
		return errors.New("blocked")
	})
	_, err := d.FetchStatsSlice(context.Background(), Creds{Token: partnerTestToken, Site: "q3"}, "getbyadvertiser", time.Now(), time.Now())
	if !errors.Is(err, ErrNoMethod) {
		t.Fatalf("err %v", err)
	}
}

func TestAffiseFetchStatsByHour(t *testing.T) {
	body := `{"status":1,"stats":[{"slice":{"year":2026,"month":12,"day":1,"hour":14},"actions":{"total":{"revenue":3}}}],"pagination":{"total_count":1}}`
	f := newAffiseServer(t, 200, body)
	rows, err := affiseTestDriver(f.srv.URL).FetchStatsSlice(context.Background(), Creds{Token: partnerTestToken}, "getbyhour", time.Now(), time.Now())
	if err != nil || len(rows) != 1 || rows[0].Date != "2026-12-01 14:00" {
		t.Fatalf("rows %+v err %v", rows, err)
	}
	_, path, _, _ := f.seen()
	if path != "/3.0/stats/getbyhour" {
		t.Fatalf("path %s", path)
	}
}

func TestAffiseFetchConversionsAndOffers(t *testing.T) {
	t.Run("conversions", func(t *testing.T) {
		body := `{"status":1,"conversions":[{"id":"a1","status":1,"currency":"USD","payouts":1.5,"created_at":"2026-12-01","country":"US","clickid":"c1","offer":{"id":9,"title":"O9"}}],"pagination":{"total_count":1}}`
		f := newAffiseServer(t, 200, body)
		rows, err := affiseTestDriver(f.srv.URL).FetchConversions(context.Background(), Creds{Token: partnerTestToken}, time.Now(), time.Now())
		if err != nil || len(rows) != 1 || rows[0].Status != "confirmed" || rows[0].Payouts != "1.5" || rows[0].OfferTitle != "O9" {
			t.Fatalf("%+v %v", rows, err)
		}
		_, path, query, key := f.seen()
		if path != "/3.0/stats/conversions" || key != partnerTestToken || strings.Contains(query, partnerTestToken) {
			t.Fatalf("%s %s %s", path, query, key)
		}
	})
	t.Run("offers", func(t *testing.T) {
		body := `{"status":1,"offers":[{"id":902,"title":"Offer","required_approval":false}],"pagination":{"total_count":1,"next_page":0}}`
		f := newAffiseServer(t, 200, body)
		rows, err := affiseTestDriver(f.srv.URL).FetchOffers(context.Background(), Creds{Token: partnerTestToken})
		if err != nil || len(rows) != 1 || rows[0].ID != 902 || rows[0].Status != "active" {
			t.Fatalf("%+v %v", rows, err)
		}
		_, path, _, _ := f.seen()
		if path != "/3.0/partner/offers" {
			t.Fatalf("path %s", path)
		}
	})
	t.Run("offers_data", func(t *testing.T) {
		body := `{"status":1,"data":[{"id":903,"title":"Data offer","status":1}],"pagination":{"total_count":1,"next_page":0}}`
		f := newAffiseServer(t, 200, body)
		rows, err := affiseTestDriver(f.srv.URL).FetchOffers(context.Background(), Creds{Token: partnerTestToken})
		if err != nil || len(rows) != 1 || rows[0].ID != 903 || rows[0].Status != "active" {
			t.Fatalf("%+v %v", rows, err)
		}
	})
	t.Run("conversions_3snet_shape", func(t *testing.T) {
		body := `{"status":1,"conversions":[{"id":"x","status":"pending","currency":"USD","revenue":0,"offer_id":42,"cbid":"c-9","created_at":"2026-12-01","country":"US"}],"pagination":{"total_count":1}}`
		rows, _, err := parseAffiseConversions([]byte(body))
		if err != nil || len(rows) != 1 || rows[0].Status != "pending" || rows[0].OfferID != "42" || rows[0].ClickID != "c-9" {
			t.Fatalf("%+v %v", rows, err)
		}
	})
}

// TestAffiseStatsAcceptsRealShapes covers the answers a cabinet gives that the first parser took
// for a changed format: no status, the list in data or offers, numbers written as texts, and an
// empty slice, traffic, actions or pagination written as a list.
func TestAffiseStatsAcceptsRealShapes(t *testing.T) {
	cases := []struct {
		name, body, date, profit string
		total                    int
	}{
		{"no status, list in data, empty actions and traffic as lists",
			`{"data":[{"slice":{"year":2026,"month":12,"day":1},"traffic":[],"actions":[]}],"pagination":[]}`,
			"2026-12-01", "0", 0},
		{"texts for numbers",
			`{"status":"1","stats":[{"slice":{"year":"2026","month":"12","day":"02"},"traffic":{"raw":5,"uniq":"4"},"actions":{"total":{"revenue":"3.5","count":"2"},"hold":[]}}],"pagination":{"total_count":"1"}}`,
			"2026-12-02", "3.5", 1},
		{"list in offers, sum as payouts",
			`{"status":1,"offers":[{"slice":{"year":2026,"month":12,"day":3},"actions":{"total":{"payouts":7,"count":1}}}]}`,
			"2026-12-03", "7", 0},
		{"custom report with the day as one text, empty sum as text",
			`{"status":1,"stats":[{"slice":{"day":"2026-12-04"},"actions":{"total":{"revenue":"","count":0}}}],"pagination":{"total_count":1,"per_page":100}}`,
			"2026-12-04", "0", 1},
		{"list one level down in data",
			`{"status":1,"data":{"stats":[{"slice":{"year":2026,"month":12,"day":5},"actions":null}],"pagination":{"total_count":1}}}`,
			"2026-12-05", "0", 0},
		{"slice written as a list",
			`{"status":1,"stats":[{"slice":[],"actions":{"total":{"revenue":2}}}]}`,
			"—", "2", 0},
	}
	for _, c := range cases {
		rows, total, err := parseAffiseStats([]byte(c.body))
		if err != nil || len(rows) != 1 || rows[0].Date != c.date || rows[0].Profit != c.profit || total != c.total {
			t.Errorf("%s: rows %+v total %d err %v", c.name, rows, total, err)
		}
	}
	rows, _, err := parseAffiseStats([]byte(cases[1].body))
	if err != nil || rows[0].Extra["raw"] != "5" || rows[0].Extra["uniq"] != "4" || rows[0].Extra["count"] != "2" {
		t.Fatalf("extra %+v %v", rows, err)
	}
}

// TestAffiseStatsRealFormatChange keeps ErrFormat for answers that have no known shape.
func TestAffiseStatsRealFormatChange(t *testing.T) {
	for name, body := range map[string]string{
		"status 2":           `{"status":2,"stats":[]}`,
		"no list":            `{"status":1,"message":"ok"}`,
		"list is an object":  `{"status":1,"stats":{"a":1}}`,
		"actions is a text":  `{"status":1,"stats":[{"slice":{"day":"2026-12-01"},"actions":"x"}]}`,
		"actions without total": `{"status":1,"stats":[{"slice":{"day":"2026-12-01"},"actions":{"hold":{"revenue":1}}}]}`,
		"total without sum":  `{"status":1,"stats":[{"slice":{"day":"2026-12-01"},"actions":{"total":{}}}]}`,
		"a day is a text":    `{"status":1,"stats":["x"]}`,
	} {
		if _, _, err := parseAffiseStats([]byte(body)); !errors.Is(err, ErrFormat) {
			t.Errorf("%s: err %v, want ErrFormat", name, err)
		}
	}
}

// TestAffiseFetchStatsCustomReadsDataList runs the custom slice through the driver against an answer
// that has no status and keeps the list in data.
func TestAffiseFetchStatsCustomReadsDataList(t *testing.T) {
	f := newAffiseServer(t, 200, `{"data":[{"slice":{"day":"2026-12-01"},"actions":{"total":{"revenue":4.25,"count":2}}}]}`)
	rows, err := affiseTestDriver(f.srv.URL).FetchStatsSlice(context.Background(), Creds{Token: partnerTestToken}, "custom", time.Now(), time.Now())
	if err != nil || len(rows) != 1 || rows[0].Date != "2026-12-01" || rows[0].Profit != "4.25" {
		t.Fatalf("rows %+v err %v", rows, err)
	}
	if _, path, query, _ := f.seen(); path != "/3.0/stats/custom" || !strings.Contains(query, "slice%5B0%5D=day") {
		t.Fatalf("request %s?%s", path, query)
	}
}

// TestAffiseConversionsAcceptsRealShapes covers conversions with numeric ids, texts for numbers,
// a goal and an offer written as objects or bare ids, no status and the list in data.
func TestAffiseConversionsAcceptsRealShapes(t *testing.T) {
	body := `{"data":[
	 {"id":1001,"status":"1","currency":"USD","payouts":"2.5","created_at":"2026-12-01 10:00:00","country":"US","clickid":123,"goal":{"id":4,"title":"Deposit"},"offer":{"id":9,"name":"Nine"}},
	 {"id":"1002","status":2,"currency":"EUR","revenue":3,"cbid":"cb-1","offer_id":"42","offer":"x","goal":"Reg"},
	 {"id":1003,"status":null,"offer":17}],
	 "pagination":[]}`
	rows, total, err := parseAffiseConversions([]byte(body))
	if err != nil || len(rows) != 3 || total != 3 {
		t.Fatalf("rows %+v total %d err %v", rows, total, err)
	}
	a, b, c := rows[0], rows[1], rows[2]
	if a.ID != "1001" || a.Status != "confirmed" || a.Payouts != "2.5" || a.ClickID != "123" || a.Goal != "Deposit" || a.OfferID != "9" || a.OfferTitle != "Nine" {
		t.Errorf("first %+v", a)
	}
	if b.ID != "1002" || b.Status != "pending" || b.Payouts != "3" || b.ClickID != "cb-1" || b.OfferID != "42" || b.Goal != "Reg" {
		t.Errorf("second %+v", b)
	}
	if c.ID != "1003" || c.Status != "" || c.OfferID != "17" {
		t.Errorf("third %+v", c)
	}
	for name, bad := range map[string]string{
		"status 0":  `{"status":0,"conversions":[]}`,
		"no list":   `{"status":1}`,
		"not json":  `<html>`,
		"row a text": `{"status":1,"conversions":["x"]}`,
	} {
		if _, _, err := parseAffiseConversions([]byte(bad)); !errors.Is(err, ErrFormat) {
			t.Errorf("%s: err %v, want ErrFormat", name, err)
		}
	}
}

// TestPartnersStatsFailureStatuses checks the status a failed statistics call answers with: 401 is a
// refused key, a 5xx of the cabinet a platform error and only an unknown shape a changed format.
func TestPartnersStatsFailureStatuses(t *testing.T) {
	e := newPartnersEnv(t)
	fake := registerFake(t, "test-p-statfail", true, true)
	e.put(t, "1", map[string]any{"driver_id": "test-p-statfail", "token": partnerTestToken})
	for name, c := range map[string]struct {
		err    error
		status string
	}{
		"key refused":    {ErrPartnerAuth, partnerAuthError},
		"cabinet 503":    {errors.New("partner: http status 503"), partnerPlatformError},
		"unknown shape":  {ErrFormat, partnerFormatChange},
	} {
		fake.mu.Lock()
		fake.statsErr = c.err
		fake.mu.Unlock()
		code, raw := e.do(t, http.MethodGet, "/api/partners/1/stats", nil)
		if code != http.StatusBadGateway || !strings.Contains(raw, `"partner_status":"`+c.status+`"`) {
			t.Errorf("%s: %d %s", name, code, raw)
		}
	}
}

func TestAffiseNeverCallsForbiddenPaths(t *testing.T) {
	for _, p := range []string{"/3.1/partner/me", "/3.0/admin/partners", "/3.1/partner/auth", "/3.1/payments"} {
		for _, path := range affiseStatSlices {
			if path == p {
				t.Fatalf("%s in slices", p)
			}
		}
	}
}

// fakePartner is a driver the tests register. It counts the calls and answers as configured.
type fakePartner struct {
	spec     DriverSpec
	mu       sync.Mutex
	calls    int
	snap     BalanceSnap
	err      error
	rows     []StatRow
	statsErr error
	creds    Creds
}

func (f *fakePartner) Spec() DriverSpec { return f.spec }

func (f *fakePartner) FetchBalance(ctx context.Context, c Creds) (BalanceSnap, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	f.creds = c
	return f.snap, f.err
}

func (f *fakePartner) FetchStats(ctx context.Context, c Creds, from, to time.Time) ([]StatRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.creds = c
	return f.rows, f.statsErr
}

// lastCreds returns the credentials of the latest call.
func (f *fakePartner) lastCreds() Creds {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.creds
}

// callCount returns how many times FetchBalance ran.
func (f *fakePartner) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

// setResult changes what the next FetchBalance returns.
func (f *fakePartner) setResult(snap BalanceSnap, err error) {
	f.mu.Lock()
	f.snap, f.err = snap, err
	f.mu.Unlock()
}

// dropDriverOnCleanup removes the drivers with the ids from the global registry when t ends,
// so a test driver never shows up in another test of the package.
func dropDriverOnCleanup(t *testing.T, ids ...string) {
	t.Helper()
	t.Cleanup(func() {
		driverRegistry.Lock()
		for _, id := range ids {
			delete(driverRegistry.byID, id)
		}
		driverRegistry.Unlock()
	})
}

// registerFake registers a fresh fake driver with the ID for the length of t and returns it.
func registerFake(t *testing.T, id string, balance, stats bool) *fakePartner {
	t.Helper()
	f := &fakePartner{
		spec: DriverSpec{ID: id, Title: "Fake " + id, Auth: AuthHeader, Balance: balance, Stats: stats},
		snap: BalanceSnap{Balance: map[string]float64{"USD": 10}, Hold: map[string]float64{"USD": 2}, Available: map[string]float64{"USD": 8}},
	}
	RegisterDriver(f)
	dropDriverOnCleanup(t, id)
	return f
}

func TestDriversAreSortedCopiesAndReplaceable(t *testing.T) {
	dropDriverOnCleanup(t, "test-sort-a", "test-sort-b", "test-sort-c")
	RegisterDriver(&fakePartner{spec: DriverSpec{ID: "test-sort-b", Title: "Zzz sort B"}})
	RegisterDriver(&fakePartner{spec: DriverSpec{ID: "test-sort-a", Title: "Zzz sort A"}})
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			RegisterDriver(&fakePartner{spec: DriverSpec{ID: "test-sort-c", Title: "Zzz sort C"}})
			_ = Drivers()
		}()
	}
	wg.Wait()
	before := Drivers()
	for i := 1; i < len(before); i++ {
		if before[i-1].Title > before[i].Title {
			t.Fatalf("not sorted by title: %q before %q", before[i-1].Title, before[i].Title)
		}
	}
	RegisterDriver(&fakePartner{spec: DriverSpec{ID: "test-sort-c", Title: "Zzz sort C2"}})
	RegisterDriver(nil)
	RegisterDriver(&fakePartner{})
	after := Drivers()
	if len(after) != len(before) {
		t.Fatalf("replace changed the count: %d -> %d", len(before), len(after))
	}
	titles := map[string]string{}
	for _, d := range after {
		titles[d.ID] = d.Title
	}
	if titles["test-sort-c"] != "Zzz sort C2" {
		t.Fatalf("the same ID did not replace: %q", titles["test-sort-c"])
	}
	after[0].Title = "changed"
	if Drivers()[0].Title == "changed" {
		t.Fatal("Drivers returns the registry itself, not copies")
	}
}

// partnerClock is a clock the partners tests move by hand; safe for the server goroutines that read it.
type partnerClock struct{ ns atomic.Int64 }

// newPartnerClock returns a clock set to a fixed day.
func newPartnerClock() *partnerClock {
	c := &partnerClock{}
	c.ns.Store(time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC).UnixNano())
	return c
}

// now returns the clock time.
func (c *partnerClock) now() time.Time { return time.Unix(0, c.ns.Load()).UTC() }

// advance moves the clock by d.
func (c *partnerClock) advance(d time.Duration) { c.ns.Add(int64(d)) }

// partnersEnv is an admin server with two networks and the partners files in a temp directory.
type partnersEnv struct {
	s     *Server
	srv   *httptest.Server
	dir   string
	clock *partnerClock
}

// partnersConfig returns the Config of a partners test server over dir.
func partnersConfig(t *testing.T, dir string) Config {
	t.Helper()
	hash, err := security.HashPassword("p@ss")
	if err != nil {
		t.Fatal(err)
	}
	return Config{
		AdminUser: "admin", PasswordHash: hash,
		Sessions: security.NewMemoryStore(), Stats: fakeStats{},
		Groups: &memGroups{}, Limiter: allowAll{}, SessionTTL: time.Hour,
		Networks:           NewJSONStore[config.AffiliateNetwork](filepath.Join(dir, "networks.json")),
		APIKeysFile:        filepath.Join(dir, "api-keys.json"),
		UsersFile:          filepath.Join(dir, "users.json"),
		PartnersFile:       filepath.Join(dir, "partners.json"),
		PartnerBalanceFile: filepath.Join(dir, "partner-balance.json"),
		Log:                noopLog{},
	}
}

// newPartnersEnv starts a server whose catalog holds the networks 1 "Q3.network" and 2 "Other".
func newPartnersEnv(t *testing.T) partnersEnv {
	t.Helper()
	dir := t.TempDir()
	cfg := partnersConfig(t, dir)
	nets := []config.AffiliateNetwork{{ID: "1", Name: "Q3.network"}, {ID: "2", Name: "Other"}}
	if err := cfg.Networks.Save(context.Background(), nets); err != nil {
		t.Fatal(err)
	}
	s, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	clock := newPartnerClock()
	s.partners.now = clock.now
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	return partnersEnv{s: s, srv: srv, dir: dir, clock: clock}
}

func (e partnersEnv) do(t *testing.T, method, path string, body any) (int, string) {
	t.Helper()
	c := newClient(t)
	code, csrf := login(t, c, e.srv.URL, "admin", "p@ss")
	if code != http.StatusOK {
		t.Fatalf("login %d", code)
	}
	resp := csrfDo(t, c, method, e.srv.URL+path, csrf, body)
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, string(raw)
}

// put saves the body for network id and fails the test unless the answer is 200.
func (e partnersEnv) put(t *testing.T, id string, body map[string]any) partnerRow {
	t.Helper()
	code, raw := e.do(t, http.MethodPut, "/api/partners/"+id, body)
	if code != http.StatusOK {
		t.Fatalf("put %v: %d %s", body, code, raw)
	}
	var row partnerRow
	if err := json.Unmarshal([]byte(raw), &row); err != nil {
		t.Fatal(err)
	}
	return row
}

// rows returns GET /api/partners by network id.
func (e partnersEnv) rows(t *testing.T) map[string]partnerRow {
	t.Helper()
	code, raw := e.do(t, http.MethodGet, "/api/partners", nil)
	if code != http.StatusOK {
		t.Fatalf("get partners %d %s", code, raw)
	}
	var list []partnerRow
	if err := json.Unmarshal([]byte(raw), &list); err != nil {
		t.Fatal(err)
	}
	out := map[string]partnerRow{}
	for _, r := range list {
		out[r.NetworkID] = r
	}
	return out
}

// tick runs one poll pass with no wait between two attempts of a network.
func (e partnersEnv) tick() { e.s.partnersTick(context.Background(), 0) }

func TestPartnersSavedFileIsPrivateAndTokenNeverReturned(t *testing.T) {
	e := newPartnersEnv(t)
	registerFake(t, "test-p-save", true, false)
	row := e.put(t, "1", map[string]any{"driver_id": "test-p-save", "token": partnerTestToken, "login": "u-77"})
	if !row.HasToken || !row.HasLogin || row.DriverID != "test-p-save" || row.DriverTitle != "Fake test-p-save" {
		t.Fatalf("row %+v", row)
	}
	path := filepath.Join(e.dir, "partners.json")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("mode %o", info.Mode().Perm())
	}
	for _, p := range []string{"/api/partners", "/api/affiliate-networks", "/api/partner-drivers"} {
		code, raw := e.do(t, http.MethodGet, p, nil)
		if code != http.StatusOK || strings.Contains(raw, partnerTestToken) || strings.Contains(raw, "u-77") || strings.Contains(raw, `"token"`) {
			t.Fatalf("GET %s leaks a secret: %d %s", p, code, raw)
		}
	}
	if got := e.rows(t)["1"]; !got.HasToken {
		t.Fatalf("has_token lost: %+v", got)
	}
	raw, _ := os.ReadFile(path)
	if !strings.Contains(string(raw), partnerTestToken) {
		t.Fatal("the token is not in the settings file")
	}
	next, err := New(partnersConfig(t, e.dir))
	if err != nil {
		t.Fatal(err)
	}
	if set := next.partners.settings["1"]; set.Token != partnerTestToken || set.DriverID != "test-p-save" {
		t.Fatalf("restart lost the settings: %+v", set)
	}
}

func TestPartnersEmptyPutKeepsSecrets(t *testing.T) {
	e := newPartnersEnv(t)
	registerFake(t, "test-p-keep", true, false)
	e.put(t, "1", map[string]any{"driver_id": "test-p-keep", "token": partnerTestToken, "login": "u-1"})
	for _, body := range []map[string]any{
		{}, {"token": ""}, {"token": "  "}, {"token": "****"}, {"login": ""}, {"login": "", "login_set": false}, {"show_balance": true},
	} {
		e.put(t, "1", body)
		if set := e.s.partners.settings["1"]; set.Token != partnerTestToken || set.Login != "u-1" || set.DriverID != "test-p-keep" {
			t.Fatalf("body %v changed the record: %+v", body, set)
		}
	}
	e.put(t, "1", map[string]any{"login": "", "login_set": true})
	if set := e.s.partners.settings["1"]; set.Login != "" || set.Token != partnerTestToken {
		t.Fatalf("login_set did not clear only the login: %+v", set)
	}
	e.put(t, "1", map[string]any{"token": "tok-other-5"})
	if set := e.s.partners.settings["1"]; set.Token != "tok-other-5" {
		t.Fatalf("token was not replaced: %+v", set)
	}
}

func TestPartnersPutValidation(t *testing.T) {
	e := newPartnersEnv(t)
	registerFake(t, "test-p-val", true, false)
	registerFake(t, "test-p-val2", true, false)
	for name, c := range map[string]struct {
		id   string
		body map[string]any
		want int
	}{
		"unknown driver":     {"1", map[string]any{"driver_id": "no-such-driver"}, 400},
		"token no driver":    {"1", map[string]any{"token": "tok-1"}, 400},
		"token, cleared":     {"1", map[string]any{"driver_id": "", "token": "tok-1"}, 400},
		"login no driver":    {"1", map[string]any{"login": "u-1"}, 400},
		"token with a space": {"1", map[string]any{"driver_id": "test-p-val", "token": "a b"}, 400},
		"bad slug":           {"1", map[string]any{"template_slug": "Bad Slug!"}, 400},
		"unknown network":    {"99", map[string]any{"driver_id": "test-p-val"}, 404},
	} {
		if code, raw := e.do(t, http.MethodPut, "/api/partners/"+c.id, c.body); code != c.want {
			t.Errorf("%s: %d %s, want %d", name, code, raw, c.want)
		}
	}
	if len(e.s.partners.settings) != 0 {
		t.Fatalf("a refused PUT stored something: %+v", e.s.partners.settings)
	}
	e.put(t, "1", map[string]any{"driver_id": "test-p-val", "token": partnerTestToken})
	e.put(t, "1", map[string]any{"driver_id": "test-p-val2"})
	if set := e.s.partners.settings["1"]; set.DriverID != "test-p-val2" || set.Token != "" {
		t.Fatalf("a driver change kept the key of the old driver: %+v", set)
	}
	e.put(t, "1", map[string]any{"driver_id": "test-p-val", "token": partnerTestToken})
	e.put(t, "1", map[string]any{"driver_id": ""})
	if set := e.s.partners.settings["1"]; set.DriverID != "" || set.Token != "" {
		t.Fatalf("clearing the driver kept the key: %+v", set)
	}
	if code, _ := e.do(t, http.MethodPut, "/api/partners/1", map[string]any{"driver_id": "test-p-val", "token": partnerTestToken}); code != 200 {
		t.Fatalf("re-choose: %d", code)
	}
}

func TestPartnersTemplateSlugHintIsNotSaved(t *testing.T) {
	e := newPartnersEnv(t)
	rows := e.rows(t)
	if rows["1"].TemplateSlug != "q3-network" || rows["1"].DriverID != "" || rows["1"].Status != partnerNoDriver {
		t.Fatalf("q3 row %+v", rows["1"])
	}
	if rows["2"].TemplateSlug != "" {
		t.Fatalf("a network without a catalog template got a slug: %+v", rows["2"])
	}
	if _, err := os.Stat(filepath.Join(e.dir, "partners.json")); err == nil {
		t.Fatal("reading the list wrote partners.json")
	}
	if len(e.s.partners.settings) != 0 {
		t.Fatal("the hint chose a driver by itself")
	}
}

func TestPartnersNoDriverAndNoTokenMakeNoRequest(t *testing.T) {
	e := newPartnersEnv(t)
	f := registerFake(t, "test-p-idle", true, false)
	e.tick()
	if rows := e.rows(t); rows["1"].Status != partnerNoDriver || rows["2"].Status != partnerNoDriver {
		t.Fatalf("rows %+v", rows)
	}
	e.put(t, "1", map[string]any{"driver_id": "test-p-idle"})
	e.tick()
	if got := e.rows(t)["1"]; got.Status != partnerNoToken || got.Balance != nil || got.Age != nil {
		t.Fatalf("row %+v", got)
	}
	if f.callCount() != 0 {
		t.Fatalf("FetchBalance ran %d times without a token or a driver", f.callCount())
	}
}

func TestPartnersDriverWithoutBalanceIsNoMethod(t *testing.T) {
	e := newPartnersEnv(t)
	f := registerFake(t, "test-p-nobal", false, false)
	e.put(t, "1", map[string]any{"driver_id": "test-p-nobal", "token": partnerTestToken})
	e.tick()
	if got := e.rows(t)["1"]; got.Status != partnerNoMethod || got.Caps.Balance {
		t.Fatalf("row %+v", got)
	}
	if f.callCount() != 0 {
		t.Fatal("a driver without a balance was asked for one")
	}
}

func TestPartnersShowBalanceOffIsDisabled(t *testing.T) {
	e := newPartnersEnv(t)
	f := registerFake(t, "test-p-off", true, false)
	e.put(t, "1", map[string]any{"driver_id": "test-p-off", "token": partnerTestToken, "show_balance": false})
	e.tick()
	got := e.rows(t)["1"]
	if got.Status != partnerStale || got.ShowBalance {
		t.Fatalf("row %+v", got)
	}
	if f.callCount() != 0 {
		t.Fatal("a switched-off balance was polled")
	}
	e.put(t, "1", map[string]any{"show_balance": true})
	e.tick()
	if f.callCount() != 1 || e.rows(t)["1"].Status != partnerOK {
		t.Fatalf("switching on did not poll: calls %d", f.callCount())
	}
}

func TestPartnersPollStoresBalanceAndKeepsItOnFailure(t *testing.T) {
	e := newPartnersEnv(t)
	f := registerFake(t, "test-p-poll", true, false)
	e.put(t, "1", map[string]any{"driver_id": "test-p-poll", "token": partnerTestToken})
	e.tick()
	got := e.rows(t)["1"]
	if got.Status != partnerOK || got.Balance["USD"] != 10 || got.Hold["USD"] != 2 || got.Available["USD"] != 8 || got.Age == nil || *got.Age != 0 {
		t.Fatalf("after a poll %+v", got)
	}
	info, err := os.Stat(filepath.Join(e.dir, "partner-balance.json"))
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("balance file mode %o", info.Mode().Perm())
	}
	raw, _ := os.ReadFile(filepath.Join(e.dir, "partner-balance.json"))
	if strings.Contains(string(raw), partnerTestToken) {
		t.Fatal("the token is in the balance file")
	}

	e.clock.advance(10 * time.Minute)
	f.setResult(BalanceSnap{}, errors.New("upstream said "+partnerTestToken))
	e.tick()
	got = e.rows(t)["1"]
	if got.Status != partnerStale || got.Balance["USD"] != 10 || got.Available["USD"] != 8 || got.Age == nil || *got.Age != 600 {
		t.Fatalf("after a failed poll the balance was lost or the status is wrong: %+v", got)
	}
	if strings.Contains(got.Error, partnerTestToken) || got.Error == "" {
		t.Fatalf("error text %q", got.Error)
	}

	f.setResult(BalanceSnap{}, ErrFormat)
	e.tick()
	if got = e.rows(t)["1"]; got.Status != partnerFormatChange || got.Balance["USD"] != 10 {
		t.Fatalf("format change %+v", got)
	}
}

func TestPartnersAuthErrorPausesUntilKeyChanges(t *testing.T) {
	e := newPartnersEnv(t)
	f := registerFake(t, "test-p-auth", true, false)
	f.setResult(BalanceSnap{}, ErrPartnerAuth)
	e.put(t, "1", map[string]any{"driver_id": "test-p-auth", "token": partnerTestToken})
	e.tick()
	if got := e.rows(t)["1"]; got.Status != partnerAuthError || got.Balance != nil {
		t.Fatalf("row %+v", got)
	}
	e.clock.advance(time.Hour)
	e.tick()
	if f.callCount() != 1 {
		t.Fatalf("a refused network was asked again inside the pause: %d calls", f.callCount())
	}
	e.put(t, "1", map[string]any{"token": "tok-new-9"})
	e.tick()
	if f.callCount() != 2 {
		t.Fatalf("a new key was not tried: %d calls", f.callCount())
	}
	e.clock.advance(partnersAuthPause + time.Minute)
	e.tick()
	if f.callCount() != 3 {
		t.Fatalf("the pause did not end: %d calls", f.callCount())
	}
}

func TestPartnersGapBetweenPolls(t *testing.T) {
	e := newPartnersEnv(t)
	f := registerFake(t, "test-p-gap", true, false)
	e.put(t, "1", map[string]any{"driver_id": "test-p-gap", "token": partnerTestToken})
	e.s.partnersTick(context.Background(), time.Hour)
	e.clock.advance(time.Minute)
	e.s.partnersTick(context.Background(), time.Hour)
	if f.callCount() != 1 {
		t.Fatalf("two passes inside the gap made %d calls", f.callCount())
	}
	e.clock.advance(time.Hour)
	e.s.partnersTick(context.Background(), time.Hour)
	if f.callCount() != 2 {
		t.Fatalf("a due network was skipped: %d calls", f.callCount())
	}
}

func TestPartnersStaleOkSnapshot(t *testing.T) {
	e := newPartnersEnv(t)
	registerFake(t, "test-p-old", true, false)
	e.put(t, "1", map[string]any{"driver_id": "test-p-old", "token": partnerTestToken})
	e.tick()
	e.clock.advance(partnersStaleFactor*partnersDefaultInterval + time.Minute)
	if got := e.rows(t)["1"]; got.Status != partnerOK || got.Balance["USD"] != 10 {
		t.Fatalf("a successful snapshot stays ok until the next failed sync: %+v", got)
	}
}

func TestPartnersNewKeyDropsOldBalance(t *testing.T) {
	e := newPartnersEnv(t)
	registerFake(t, "test-p-drop", true, false)
	e.put(t, "1", map[string]any{"driver_id": "test-p-drop", "token": partnerTestToken})
	e.tick()
	select {
	case <-e.s.partners.kick:
	default:
	}
	row := e.put(t, "1", map[string]any{"token": "tok-fresh-1"})
	if row.Balance != nil || row.Age != nil {
		t.Fatalf("the balance of the old key is shown: %+v", row)
	}
	select {
	case <-e.s.partners.kick:
	default:
		t.Fatal("a new key did not wake the poller")
	}
}

func TestPartnersPruneRemovedNetworks(t *testing.T) {
	e := newPartnersEnv(t)
	registerFake(t, "test-p-prune", true, false)
	for _, id := range []string{"1", "2"} {
		e.put(t, id, map[string]any{"driver_id": "test-p-prune", "token": partnerTestToken})
	}
	e.tick()
	if err := e.s.cfg.Networks.Save(context.Background(), []config.AffiliateNetwork{{ID: "1", Name: "Q3.network"}}); err != nil {
		t.Fatal(err)
	}
	e.tick()
	for _, name := range []string{"partners.json", "partner-balance.json"} {
		raw, err := os.ReadFile(filepath.Join(e.dir, name))
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]json.RawMessage
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatal(err)
		}
		if _, gone := m["2"]; gone || len(m) != 1 {
			t.Fatalf("%s keeps a removed network: %s", name, raw)
		}
	}
	if _, ok := e.s.partners.settings["2"]; ok {
		t.Fatal("memory keeps a removed network")
	}
}

func TestPartnersStatsRoute(t *testing.T) {
	e := newPartnersEnv(t)
	noStats := registerFake(t, "test-p-nostats", true, false)
	noStats.rows = []StatRow{{Date: "2026-12-01"}}
	e.put(t, "1", map[string]any{"driver_id": "test-p-nostats", "token": partnerTestToken})
	code, raw := e.do(t, http.MethodGet, "/api/partners/1/stats", nil)
	if code != http.StatusNotFound || !strings.Contains(raw, `"code":"no_method"`) {
		t.Fatalf("a driver without statistics: %d %s", code, raw)
	}
	if code, raw = e.do(t, http.MethodGet, "/api/partners/2/stats", nil); code != http.StatusNotFound || !strings.Contains(raw, `"code":"no_method"`) {
		t.Fatalf("a network without a driver: %d %s", code, raw)
	}
	if code, _ = e.do(t, http.MethodGet, "/api/partners/99/stats", nil); code != http.StatusNotFound {
		t.Fatalf("unknown network: %d", code)
	}
	withStats := registerFake(t, "test-p-stats", true, true)
	withStats.rows = []StatRow{{Date: "2026-12-01", Currency: "USD", Profit: "12.50"}}
	e.put(t, "2", map[string]any{"driver_id": "test-p-stats"})
	if code, _ = e.do(t, http.MethodGet, "/api/partners/2/stats", nil); code != http.StatusConflict {
		t.Fatalf("no token: %d", code)
	}
	e.put(t, "2", map[string]any{"token": partnerTestToken})
	code, raw = e.do(t, http.MethodGet, "/api/partners/2/stats?from=2026-11-25&to=2026-12-01", nil)
	if code != http.StatusOK || !strings.Contains(raw, `"profit":"12.50"`) || strings.Contains(raw, partnerTestToken) {
		t.Fatalf("stats: %d %s", code, raw)
	}
	for _, q := range []string{"from=nope", "to=2026-13-40", "from=2026-12-02&to=2026-12-01", "from=2020-01-01&to=2026-12-01"} {
		if code, _ = e.do(t, http.MethodGet, "/api/partners/2/stats?"+q, nil); code != http.StatusBadRequest {
			t.Errorf("%s: %d", q, code)
		}
	}
	withStats.mu.Lock()
	withStats.statsErr = errors.New("down " + partnerTestToken)
	withStats.mu.Unlock()
	if code, raw = e.do(t, http.MethodGet, "/api/partners/2/stats", nil); code != http.StatusBadGateway || strings.Contains(raw, partnerTestToken) {
		t.Fatalf("partner failure: %d %s", code, raw)
	}
}

func TestPartnerDriversRoute(t *testing.T) {
	e := newPartnersEnv(t)
	code, raw := e.do(t, http.MethodGet, "/api/partner-drivers", nil)
	if code != http.StatusOK {
		t.Fatalf("%d %s", code, raw)
	}
	var list []DriverSpec
	if err := json.Unmarshal([]byte(raw), &list); err != nil {
		t.Fatal(err)
	}
	got := map[string]DriverSpec{}
	for _, d := range list {
		got[d.ID] = d
	}
	aff := got["affise"]
	if aff.Title != "Affise" || !aff.Balance || !aff.Stats || !aff.Conversions || !aff.Offers || len(aff.StatsSlices) != 4 ||
		aff.Auth != AuthHeader || len(aff.Sites) != 7 {
		t.Fatalf("affise: %+v", aff)
	}
	ids := []string{}
	for _, s := range aff.Sites {
		ids = append(ids, s.ID+"="+s.Title)
	}
	if strings.Join(ids, ",") != "q3=Q3,gulfstream=Gulfstream,kultra=Kultra,3snet=3snet,limitedclub=Limited Club,triangles=Triangles,slotscity=Affiliate City" {
		t.Fatalf("affise sites %v", ids)
	}
	afk := got["affilka"]
	if afk.Title != "Affilka" || afk.Balance || afk.Stats || len(afk.Sites) != 2 || afk.Sites[0].ID != "windice" || afk.Sites[1].ID != "bigbetty" {
		t.Fatalf("affilka: %+v", afk)
	}
	for _, id := range []string{"growe", "maggico", "advertise"} {
		if d, ok := got[id]; !ok || len(d.Sites) != 0 {
			t.Fatalf("%s: %+v", id, d)
		}
	}
	for id := range got {
		if strings.HasPrefix(id, "affise-") || strings.HasPrefix(id, "affilka-") {
			t.Fatalf("a site is listed as an engine: %s", id)
		}
	}
	if aff.BaseURLMode != baseURLOptional {
		t.Fatalf("affise base url mode %q", aff.BaseURLMode)
	}
	sc := got["scaleo"]
	if sc.BaseURLMode != baseURLOptional || len(sc.Sites) != 4 || !sc.Balance || !sc.Offers || sc.Sites[0].Host != "cityaffiliate.sclapi.com" {
		t.Fatalf("scaleo %+v", sc)
	}
	cx := got["cellxpert"]
	if cx.Title != "Cellxpert" || cx.BaseURLMode != baseURLOptional || !cx.NeedsLogin || cx.Balance || !cx.Stats || !cx.Conversions || cx.Offers || len(cx.Sites) != 2 || cx.Sites[1].Host != "go.firstclass-partners.com" {
		t.Fatalf("cellxpert %+v", cx)
	}
	ab := got["alanbase"]
	if ab.Title != "Alanbase" || ab.BaseURLMode != baseURLOptional || ab.NeedsLogin || ab.Balance || !ab.Stats || !ab.Conversions || !ab.Offers || len(ab.Sites) != 1 || ab.Sites[0].Host != "firstclasspartners.api.alanbase.com" {
		t.Fatalf("alanbase %+v", ab)
	}
	wn := got["1win"]
	if wn.Title != "1win" || wn.BaseURLMode != "" || wn.NeedsLogin || wn.Balance || !wn.Stats || wn.Conversions || !wn.Offers || len(wn.Sites) != 1 || wn.Sites[0].Host != "1w.run" || wn.Sites[0].Title != "1win.run" {
		t.Fatalf("1win %+v", wn)
	}
	lg := got["lgaming"]
	if lg.Title != "LGaming" || lg.BaseURLMode != "" || lg.NeedsLogin || lg.Balance || !lg.Stats || lg.Conversions || lg.Offers || len(lg.Sites) != 1 || lg.Sites[0].Host != "lgdevunlock.com" || lg.Sites[0].Title != "Lgaming.com" || lg.Sites[0].ID != "lgaming" {
		t.Fatalf("lgaming %+v", lg)
	}
	gb := got["ggbet"]
	if gb.Title != "GGBet / Burn Partners / V Partners" || gb.BaseURLMode != "" || gb.NeedsLogin || gb.Balance || !gb.Stats || gb.Conversions || gb.Offers || len(gb.Sites) != 7 ||
		gb.Sites[0].ID != "ggbetaff" || gb.Sites[0].Title != "GGBetAff" || gb.Sites[0].Host != "demo-fireaff.com" || gb.Sites[1].ID != "ggbet" || gb.Sites[2].ID != "ggaff" || gb.Sites[2].Title != "GG Aff" || gb.Sites[3].ID != "fireaff" ||
		gb.Sites[4].ID != "burn-partners" || gb.Sites[4].Host != "mb-affiliates.com" || gb.Sites[5].ID != "mb-affiliates" || gb.Sites[6].ID != "vpartners" || gb.Sites[6].Host != "v.partners" {
		t.Fatalf("ggbet %+v", gb)
	}
	for _, id := range []string{"vortex", "gambit", "xbet", "growe", "maggico", "1win", "lgaming", "ggbet"} {
		if d := got[id]; d.BaseURLMode != "" {
			t.Fatalf("%s gained a cabinet url %q", id, d.BaseURLMode)
		}
	}
}

// registerFakeSites registers a fake engine that has the sites s1 and s2 for the length of t.
func registerFakeSites(t *testing.T, id string, balance, stats bool) *fakePartner {
	t.Helper()
	f := registerFake(t, id, balance, stats)
	f.spec.Sites = []DriverSite{{ID: "s1", Title: "S One"}, {ID: "s2", Title: "S Two"}}
	return f
}

func TestPartnersLegacyDriverIDIsReadAsEngineAndSite(t *testing.T) {
	e := newPartnersEnv(t)
	legacy := `{"1":{"driver_id":"affise-gulfstream","token":"` + partnerTestToken + `"},"2":{"driver_id":"affilka-bigbetty"}}`
	if err := os.WriteFile(filepath.Join(e.dir, "partners.json"), []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	next, err := New(partnersConfig(t, e.dir))
	if err != nil {
		t.Fatal(err)
	}
	if set := next.partners.settings["1"]; set.DriverID != "affise" || set.Site != "gulfstream" || set.Token != partnerTestToken || !set.enabled() {
		t.Fatalf("affise record %+v", set)
	}
	if set := next.partners.settings["2"]; set.DriverID != "affilka" || set.Site != "bigbetty" {
		t.Fatalf("affilka record %+v", set)
	}
	row := next.partnerRowFor(config.AffiliateNetwork{ID: "1", Name: "Q3.network"}, next.partnerNow())
	if row.DriverTitle != "Affise" || row.SiteTitle != "Gulfstream" || !row.Enabled || !row.HasToken || row.Status != partnerStale {
		t.Fatalf("row %+v", row)
	}

	row = e.put(t, "2", map[string]any{"driver_id": "affise-kultra", "token": partnerTestToken})
	if row.DriverID != "affise" || row.Site != "kultra" || row.SiteTitle != "Kultra" || !row.HasToken {
		t.Fatalf("a legacy id in a PUT: %+v", row)
	}
	row = e.put(t, "2", map[string]any{"driver_id": "affise-kultra"})
	if !row.HasToken {
		t.Fatal("the same legacy id wiped the key")
	}
	row = e.put(t, "2", map[string]any{"driver_id": "affise", "site": "3snet", "token": "tok-3snet-1"})
	if row.Site != "3snet" || row.SiteTitle != "3snet" {
		t.Fatalf("site change: %+v", row)
	}
}

func TestPartnersSiteRules(t *testing.T) {
	e := newPartnersEnv(t)
	f := registerFakeSites(t, "test-p-site", true, true)
	registerFake(t, "test-p-nosite", true, false)
	for name, c := range map[string]map[string]any{
		"unknown site":         {"driver_id": "test-p-site", "site": "s9"},
		"site on plain driver": {"driver_id": "test-p-nosite", "site": "s1"},
		"site without driver":  {"site": "s1"},
	} {
		if code, raw := e.do(t, http.MethodPut, "/api/partners/1", c); code != http.StatusBadRequest {
			t.Errorf("%s: %d %s", name, code, raw)
		}
	}
	if len(e.s.partners.settings) != 0 {
		t.Fatalf("a refused PUT stored something: %+v", e.s.partners.settings)
	}

	e.put(t, "1", map[string]any{"driver_id": "test-p-site", "token": partnerTestToken})
	e.tick()
	if got := e.rows(t)["1"]; got.Status != partnerNoSite || f.callCount() != 0 {
		t.Fatalf("no site: status %q calls %d", got.Status, f.callCount())
	}
	if code, _ := e.do(t, http.MethodGet, "/api/partners/1/stats", nil); code != http.StatusConflict {
		t.Fatalf("stats without a site: %d", code)
	}

	row := e.put(t, "1", map[string]any{"site": "s1", "token": partnerTestToken})
	if row.Site != "s1" || row.SiteTitle != "S One" {
		t.Fatalf("row %+v", row)
	}
	e.tick()
	if got := e.rows(t)["1"]; got.Status != partnerOK || f.lastCreds().Site != "s1" || f.lastCreds().Token != partnerTestToken {
		t.Fatalf("poll: %+v creds site %q", got, f.lastCreds().Site)
	}
	if code, raw := e.do(t, http.MethodGet, "/api/partners/1/stats", nil); code != http.StatusOK || f.lastCreds().Site != "s1" {
		t.Fatalf("stats: %d %s", code, raw)
	}

	row = e.put(t, "1", map[string]any{"site": "s2"})
	if row.HasToken || row.Balance != nil || row.Site != "s2" {
		t.Fatalf("a new site kept the key or the balance: %+v", row)
	}
	row = e.put(t, "1", map[string]any{"site": "s2", "token": partnerTestToken})
	if !row.HasToken {
		t.Fatal("the key was not saved for the new site")
	}
	row = e.put(t, "1", map[string]any{"driver_id": "test-p-nosite"})
	if row.Site != "" || row.SiteTitle != "" || row.HasToken {
		t.Fatalf("a new engine kept the site or the key: %+v", row)
	}
}

func TestPartnersIntegrationFlag(t *testing.T) {
	e := newPartnersEnv(t)
	f := registerFake(t, "test-p-flag", true, true)
	f.rows = []StatRow{{Date: "2026-12-01", Profit: "1"}}
	row := e.put(t, "1", map[string]any{"driver_id": "test-p-flag", "token": partnerTestToken})
	if !row.Enabled {
		t.Fatalf("a saved setup without the flag is off: %+v", row)
	}
	row = e.put(t, "1", map[string]any{"enabled": false})
	if row.Enabled || row.Status != partnerDisabled || !row.HasToken || row.DriverID != "test-p-flag" {
		t.Fatalf("switched off: %+v", row)
	}
	e.tick()
	if f.callCount() != 0 {
		t.Fatal("a network with the integration off was polled")
	}
	if code, raw := e.do(t, http.MethodGet, "/api/partners/1/stats", nil); code != http.StatusConflict || !strings.Contains(raw, "integration disabled") {
		t.Fatalf("stats while off: %d %s", code, raw)
	}
	raw, _ := os.ReadFile(filepath.Join(e.dir, "partners.json"))
	if !strings.Contains(string(raw), `"enabled":false`) {
		t.Fatalf("the flag is not in the file: %s", raw)
	}
	select {
	case <-e.s.partners.kick:
	default:
	}
	row = e.put(t, "1", map[string]any{"enabled": true})
	if !row.Enabled || row.Status != partnerStale {
		t.Fatalf("switched on: %+v", row)
	}
	select {
	case <-e.s.partners.kick:
	default:
		t.Fatal("switching the integration on did not wake the poller")
	}
	e.tick()
	if f.callCount() != 1 || e.rows(t)["1"].Status != partnerOK {
		t.Fatalf("after switching on: calls %d", f.callCount())
	}
	if code, _ := e.do(t, http.MethodGet, "/api/partners/1/stats", nil); code != http.StatusOK {
		t.Fatalf("stats while on: %d", code)
	}
	if rows := e.rows(t); rows["2"].Enabled {
		t.Fatalf("a network without settings is on: %+v", rows["2"])
	}
}

func TestPartnersStatsWithoutMethodMakeNoRequest(t *testing.T) {
	e := newPartnersEnv(t)
	for _, id := range []string{"affilka", "advertise"} {
		d, ok := driverByID(id)
		if !ok {
			t.Fatalf("%s is not registered", id)
		}
		if _, isStats := d.(StatsDriver); isStats || d.Spec().Stats {
			t.Fatalf("%s offers statistics", id)
		}
	}
	e.put(t, "1", map[string]any{"driver_id": "affilka", "site": "windice", "token": partnerTestToken})
	e.put(t, "2", map[string]any{"driver_id": "advertise", "token": partnerTestToken, "login": "77"})
	for _, id := range []string{"1", "2"} {
		if code, raw := e.do(t, http.MethodGet, "/api/partners/"+id+"/stats", nil); code != http.StatusNotFound || !strings.Contains(raw, `"code":"no_method"`) {
			t.Fatalf("network %s: %d %s", id, code, raw)
		}
	}
	e.tick()
	for id, row := range e.rows(t) {
		if row.Status != partnerNoMethod || row.Balance != nil {
			t.Fatalf("network %s: %+v", id, row)
		}
	}
}

func TestPartnersBalanceFailureNotMaskedByStats(t *testing.T) {
	e := newPartnersEnv(t)
	f := registerFake(t, "test-p-balstat", true, true)
	f.rows = []StatRow{{Date: "2026-01-01", Currency: "USD", Profit: "1"}}
	e.put(t, "1", map[string]any{"driver_id": "test-p-balstat", "token": partnerTestToken})
	e.tick()
	if got := e.rows(t)["1"]; got.Status != partnerOK {
		t.Fatalf("first sync %+v", got)
	}
	f.setResult(BalanceSnap{}, fmt.Errorf("partner: http status %d", http.StatusBadGateway))
	e.clock.advance(10 * time.Minute)
	e.tick()
	got := e.rows(t)["1"]
	if got.Status != partnerPlatformError {
		t.Fatalf("status %+v", got)
	}
	e.s.partners.mu.RLock()
	snap := e.s.partners.snaps["1"]
	e.s.partners.mu.RUnlock()
	if len(snap.WeekStats) == 0 {
		t.Fatal("week stats dropped")
	}
}

func TestPartnersBalanceRoutePlatformErrorParams(t *testing.T) {
	e := newPartnersEnv(t)
	f := registerFake(t, "test-p-bal502", true, false)
	e.put(t, "1", map[string]any{"driver_id": "test-p-bal502", "token": partnerTestToken})
	e.tick()
	f.setResult(BalanceSnap{}, fmt.Errorf("partner: http status %d", http.StatusBadGateway))
	code, raw := e.do(t, http.MethodGet, "/api/partners/1/balance", nil)
	if code != http.StatusBadGateway || !strings.Contains(raw, `"partner_status":"platform_error"`) {
		t.Fatalf("balance %d %s", code, raw)
	}
}

func TestPartnersBalanceRouteAuthNoZeros(t *testing.T) {
	e := newPartnersEnv(t)
	f := registerFake(t, "test-p-bal", true, false)
	e.put(t, "1", map[string]any{"driver_id": "test-p-bal", "token": partnerTestToken})
	code, raw := e.do(t, http.MethodGet, "/api/partners/1/balance", nil)
	if code != http.StatusOK || !strings.Contains(raw, `"status":"ok"`) {
		t.Fatalf("balance %d %s", code, raw)
	}
	f.setResult(BalanceSnap{}, ErrPartnerAuth)
	code, raw = e.do(t, http.MethodGet, "/api/partners/1/balance", nil)
	if code != http.StatusBadGateway || strings.Contains(raw, `"balance"`) || strings.Contains(raw, `"USD"`) {
		t.Fatalf("auth balance must not fake zeros: %d %s", code, raw)
	}
	e.put(t, "1", map[string]any{})
	if set := e.s.partners.settings["1"]; set.Token != partnerTestToken {
		t.Fatalf("empty PUT cleared token: %+v", set)
	}
	row := e.put(t, "1", map[string]any{})
	if !row.HasToken {
		t.Fatalf("row without token flag: %+v", row)
	}
}

func TestPartnersRouteAccess(t *testing.T) {
	for _, p := range []string{"GET /api/partner-drivers", "GET /api/partners"} {
		rule, ok := routeAccess[p]
		if !ok || rule.sec != secIntegrations || rule.admin || !rule.cookie {
			t.Errorf("%s: rule %+v ok=%v", p, rule, ok)
		}
	}
	if rule, ok := routeAccess["PUT /api/partners/{id}"]; !ok || rule.admin || rule.cookie || rule.cap != capPartnerAccounts {
		t.Errorf("PUT partners: rule %+v ok=%v", rule, ok)
	}
	if rule, ok := routeAccess["GET /api/partners/totals"]; !ok || rule.admin || !rule.cookie || len(rule.also) != 1 || rule.also[0] != secIntegrationsBalance {
		t.Errorf("totals: rule %+v ok=%v", rule, ok)
	}
	caps := map[string]section{
		"GET /api/partners/{id}/stats":       secIntegrationsStats,
		"GET /api/partners/{id}/conversions": secIntegrationsConversions,
		"GET /api/partners/{id}/offers":      secIntegrationsOffers,
		"GET /api/partners/{id}/balance":     secIntegrationsBalance,
	}
	for p, cap := range caps {
		rule, ok := routeAccess[p]
		if !ok || rule.sec != secIntegrations || rule.admin || len(rule.also) != 1 || rule.also[0] != cap {
			t.Errorf("%s: rule %+v ok=%v", p, rule, ok)
		}
	}
}

func TestWatchPartnersNeedsAFile(t *testing.T) {
	cfg := partnersConfig(t, t.TempDir())
	cfg.PartnersFile = ""
	s, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { s.WatchPartners(context.Background()); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("WatchPartners runs without a settings file")
	}
	if code := func() int {
		rec := httptest.NewRecorder()
		s.handlePartnerPut(rec, httptest.NewRequest(http.MethodPut, "/api/partners/1", strings.NewReader(`{}`)))
		return rec.Code
	}(); code != http.StatusServiceUnavailable {
		t.Fatalf("PUT without a file: %d", code)
	}
}

func TestWatchPartnersStopsWithContext(t *testing.T) {
	e := newPartnersEnv(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { e.s.WatchPartners(ctx); close(done) }()
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("WatchPartners ignores its context")
	}
}

// cabBalDriver answers FetchBalance from a map of tokens, so two cabinets can return different amounts.
type cabBalDriver struct {
	spec  DriverSpec
	mu    sync.Mutex
	calls int
	seen  []string
	by    map[string]BalanceSnap
}

func (d *cabBalDriver) Spec() DriverSpec { return d.spec }

// FetchBalance returns the amounts stored for c.Token.
// An unknown token is ErrNoMethod and is not turned into a zero balance.
func (d *cabBalDriver) FetchBalance(_ context.Context, c Creds) (BalanceSnap, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.calls++
	d.seen = append(d.seen, c.Token)
	if s, ok := d.by[c.Token]; ok {
		return s, nil
	}
	return BalanceSnap{}, ErrNoMethod
}

// TestPartnerCabinets checks several cabinets of one network: a legacy file stays one cabinet,
// two cabinets sum by currency, an engine without a balance stays a dash, and a session
// without the write right cannot store another cabinet.
func TestPartnerCabinets(t *testing.T) {
	e := newPartnersEnv(t)
	drv := &cabBalDriver{
		spec: DriverSpec{ID: "test-p-cabs", Title: "Cabs", Auth: AuthHeader, Balance: true, BaseURLMode: baseURLOptional},
		by: map[string]BalanceSnap{
			partnerTestToken: {Balance: map[string]float64{"USD": 10}, Hold: map[string]float64{"USD": 2}, Available: map[string]float64{"USD": 8}},
			"tok-cab-2":      {Balance: map[string]float64{"USD": 5}, Hold: map[string]float64{"USD": 1}, Available: map[string]float64{"USD": 4}},
		},
	}
	RegisterDriver(drv)
	dropDriverOnCleanup(t, "test-p-cabs", "test-p-nobal")

	legacy := []byte("{\"1\":{\"driver_id\":\"test-p-cabs\",\"token\":\"" + partnerTestToken + "\"}}\n")
	if err := os.WriteFile(filepath.Join(e.dir, "partners.json"), legacy, 0o600); err != nil {
		t.Fatal(err)
	}
	again, err := New(partnersConfig(t, e.dir))
	if err != nil {
		t.Fatal(err)
	}
	if set := again.partners.settings["1"]; set.Token != partnerTestToken || set.DriverID != "test-p-cabs" || len(set.Cabinets) != 0 {
		t.Fatalf("legacy file %+v", set)
	}

	one := e.put(t, "1", map[string]any{"driver_id": "test-p-cabs", "token": partnerTestToken})
	if len(one.Cabinets) != 0 || !one.HasToken {
		t.Fatalf("one cabinet %+v", one)
	}
	e.tick()
	got := e.rows(t)["1"]
	if got.Status != partnerOK || got.Balance["USD"] != 10 || got.Hold["USD"] != 2 || got.Available["USD"] != 8 || len(got.Cabinets) != 0 {
		t.Fatalf("one cabinet balance %+v", got)
	}

	two := e.put(t, "1", map[string]any{
		"cabinets": []any{map[string]any{"token": "tok-cab-2", "base_url": "https://other.example"}},
	})
	if len(two.Cabinets) != 1 || !two.Cabinets[0].HasToken || two.Cabinets[0].BaseURL != "https://other.example" || !two.HasToken {
		t.Fatalf("two cabinets %+v", two)
	}
	e.tick()
	got = e.rows(t)["1"]
	if got.Balance["USD"] != 15 || got.Hold["USD"] != 3 || got.Available["USD"] != 12 || len(got.Cabinets) != 1 {
		t.Fatalf("sum %+v", got)
	}
	_, raw := e.do(t, http.MethodGet, "/api/partners", nil)
	if strings.Contains(raw, "tok-cab-2") || strings.Contains(raw, partnerTestToken) {
		t.Fatal("cabinet key leaked")
	}
	code, totRaw := e.do(t, http.MethodGet, "/api/partners/totals", nil)
	if code != http.StatusOK {
		t.Fatalf("totals %d %s", code, totRaw)
	}
	var tot struct {
		BalanceUSD   *float64 `json:"balance_usd"`
		HoldUSD      *float64 `json:"hold_usd"`
		AvailableUSD *float64 `json:"available_usd"`
	}
	if err := json.Unmarshal([]byte(totRaw), &tot); err != nil {
		t.Fatal(err)
	}
	nearUSD(t, tot.BalanceUSD, 15)
	nearUSD(t, tot.HoldUSD, 3)
	nearUSD(t, tot.AvailableUSD, 12)

	partnerAddUser(t, e, "hidcabs", security.Access{
		Sections: []string{string(secIntegrations), string(secIntegrationsBalance)},
		Hidden:   []string{"profit"},
	})
	hc, hcsrf := partnerSession(t, e, "hidcabs")
	hid, ok := partnerRowByID(partnerList(t, e, hc, hcsrf), "1")
	if !ok || hid.Balance != nil || hid.Hold != nil || hid.Available != nil {
		t.Fatalf("hidden sum %+v", hid)
	}
	hcode, hraw := partnerCall(t, hc, e.srv.URL, hcsrf, http.MethodGet, "/api/partners/totals", nil)
	if hcode != http.StatusOK || !strings.Contains(string(hraw), `"balance_usd":null`) {
		t.Fatalf("hidden totals %d %s", hcode, hraw)
	}

	back := e.put(t, "1", map[string]any{"cabinets": []any{}})
	if len(back.Cabinets) != 0 || back.Balance["USD"] != 10 || back.Hold["USD"] != 2 || back.Available["USD"] != 8 {
		t.Fatalf("back to one %+v", back)
	}

	quiet := registerFake(t, "test-p-nobal", false, false)
	none := e.put(t, "2", map[string]any{
		"driver_id": "test-p-nobal", "token": partnerTestToken,
		"cabinets":  []any{map[string]any{"token": "tok-cab-2"}},
	})
	e.tick()
	none = e.rows(t)["2"]
	if none.Status != partnerNoMethod || none.Balance != nil || none.Hold != nil || none.Available != nil || none.Caps.Balance {
		t.Fatalf("no balance method %+v", none)
	}
	if quiet.callCount() != 0 {
		t.Fatalf("engine without a balance was called %d", quiet.callCount())
	}

	partnerAddUser(t, e, "nocab", security.Access{Sections: []string{string(secIntegrations)}})
	nc, ncsrf := partnerSession(t, e, "nocab")
	pcode, praw := partnerCall(t, nc, e.srv.URL, ncsrf, http.MethodPut, "/api/partners/1", map[string]any{
		"cabinets": []any{map[string]any{"token": "tok-cab-2"}},
	})
	if pcode != http.StatusForbidden {
		t.Fatalf("put without the right %d %s", pcode, praw)
	}
	if set := e.s.partners.settings["1"]; set.Token != partnerTestToken || len(set.Cabinets) != 0 {
		t.Fatalf("put without the right stored a cabinet %+v", set)
	}
	partnerAddUser(t, e, "rocab", security.Access{
		Sections: []string{string(secIntegrations)}, ReadOnly: true, ManagePartnerAccounts: true,
	})
	rc, rcsrf := partnerSession(t, e, "rocab")
	pcode, praw = partnerCall(t, rc, e.srv.URL, rcsrf, http.MethodPut, "/api/partners/1", map[string]any{
		"cabinets": []any{map[string]any{"token": "tok-cab-2"}},
	})
	if pcode != http.StatusForbidden {
		t.Fatalf("read_only put %d %s", pcode, praw)
	}
	if set := e.s.partners.settings["1"]; set.Token != partnerTestToken || len(set.Cabinets) != 0 {
		t.Fatalf("read_only stored a cabinet %+v", set)
	}
}

func TestPartnersIntervalFloor(t *testing.T) {
	s := &Server{}
	for in, want := range map[time.Duration]time.Duration{
		0: partnersDefaultInterval, time.Second: partnersMinInterval, 20 * time.Minute: 20 * time.Minute,
	} {
		s.cfg.PartnersInterval = in
		if got := s.partnersInterval(); got != want {
			t.Errorf("%v: %v, want %v", in, got, want)
		}
	}
}

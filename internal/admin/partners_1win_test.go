package admin

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

const winTestKey = "em_example_1win_key"

var winCreds = Creds{Token: winTestKey, Login: "em_example_1win_login", Site: "1win"}

func winTestServer(t *testing.T, h http.HandlerFunc) winDriver {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return winDriver{base: srv.URL}
}

func winWrite(w http.ResponseWriter, body string) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = io.WriteString(w, body)
}

func winSeen(t *testing.T, r *http.Request) {
	t.Helper()
	blob := r.URL.String() + " " + r.Header.Get("Authorization")
	if strings.Contains(blob, winTestKey) || strings.Contains(blob, "em_example_1win_login") {
		t.Errorf("secret left the token header: %s", r.URL.String())
	}
	if r.Header.Get("token") != winTestKey {
		t.Errorf("token header %q", r.Header.Get("token"))
	}
}

func TestWinSpecAndBalance(t *testing.T) {
	if winHost != "1w.run" || strings.Contains(winHost, "/") || strings.Contains(winHost, "://") {
		t.Fatalf("host %q", winHost)
	}
	d, ok := driverByID(winID)
	if !ok {
		t.Fatal("1win is not registered")
	}
	spec := d.Spec()
	if spec.Title != "1win" || spec.Auth != AuthHeader || spec.NeedsLogin || spec.Balance || !spec.Stats || spec.Conversions || !spec.Offers ||
		spec.BaseURLMode != "" || len(spec.Sites) != 1 || spec.Sites[0].ID != "1win" || spec.Sites[0].Title != "1win.run" || spec.Sites[0].Host != "1w.run" {
		t.Fatalf("spec %+v", spec)
	}
	if !slices.Equal(spec.StatsSlices, []string{"days", "countries", "sources", "links", "total"}) {
		t.Fatalf("slices %v", spec.StatsSlices)
	}
	if _, ok := d.(StatsSliceDriver); !ok {
		t.Fatal("1win does not offer its slices")
	}
	if _, ok := d.(ConversionsDriver); ok {
		t.Fatal("1win offers conversions the API does not have")
	}
	hits := 0
	srv := winTestServer(t, func(http.ResponseWriter, *http.Request) { hits++ })
	if _, err := srv.FetchBalance(context.Background(), winCreds); !errors.Is(err, ErrNoMethod) || hits != 0 {
		t.Fatalf("balance %v hits %d", err, hits)
	}
	if _, err := (winDriver{}).FetchOffers(context.Background(), Creds{Site: "1win"}); err == nil || strings.Contains(err.Error(), winTestKey) {
		t.Fatalf("empty key %v", err)
	}
	if _, err := (winDriver{}).FetchStats(context.Background(), Creds{Token: winTestKey}, time.Now(), time.Now()); err == nil || strings.Contains(err.Error(), winTestKey) {
		t.Fatalf("missing site %v", err)
	}
	if _, err := srv.FetchStatsSlice(context.Background(), winCreds, "hours", time.Now(), time.Now()); err == nil || hits != 0 {
		t.Fatalf("unknown slice %v hits %d", err, hits)
	}
}

func TestWinLinks(t *testing.T) {
	d := winTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		winSeen(t, r)
		if r.Method != http.MethodGet || r.URL.Path != winLinksPath || r.URL.Query().Get("p") != "1" || r.URL.Query().Get("rows") != "100" || r.URL.Query().Has("rowa") {
			t.Errorf("request %s %s", r.Method, r.URL.String())
		}
		winWrite(w, `{"links":[{"id":7,"link":"https://track.example/hidden","link_name":"Demo","is_cpa":true,"direct_link":null}],"total":1,"totalCount":1}`)
	})
	rows, err := d.FetchOffers(context.Background(), winCreds)
	if err != nil || len(rows) != 1 || rows[0].ID != 7 || rows[0].Title != "Demo" || rows[0].Status != "cpa" || strings.Contains(rows[0].Title, "hidden") {
		t.Fatalf("links %+v err %v", rows, err)
	}
}

// TestWinLinksPages checks that total, which the cabinet fills with the page count, does not stop the read
// and that totalCount, the number of links, does.
func TestWinLinksPages(t *testing.T) {
	var page1 strings.Builder
	page1.WriteString(`{"links":[`)
	for i := 1; i <= winLinksPage; i++ {
		if i > 1 {
			page1.WriteByte(',')
		}
		page1.WriteString(`{"id":` + strconv.Itoa(i) + `,"link":"https://track.example/hidden","link_name":"L","is_cpa":true}`)
	}
	page1.WriteString(`],"total":2,"totalCount":` + strconv.Itoa(winLinksPage+1) + `}`)
	calls := 0
	d := winTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		winSeen(t, r)
		calls++
		switch r.URL.Query().Get("p") {
		case "1":
			winWrite(w, page1.String())
		case "2":
			winWrite(w, `{"links":[{"id":101,"link_name":"Tail","is_cpa":false}],"total":2,"totalCount":101}`)
		default:
			t.Errorf("page %s", r.URL.Query().Get("p"))
		}
	})
	rows, err := d.FetchOffers(context.Background(), winCreds)
	if err != nil || len(rows) != winLinksPage+1 || rows[0].Title != "L" || rows[0].Status != "cpa" || strings.Contains(rows[0].Title, "hidden") || rows[winLinksPage].ID != 101 || rows[winLinksPage].Status != "" || calls != 2 {
		t.Fatalf("pages %d err %v calls %d", len(rows), err, calls)
	}
}

// TestWinLinksNoCount checks the stop rules without totalCount: a short page ends the read,
// and a page that repeats known ids ends it too.
func TestWinLinksNoCount(t *testing.T) {
	calls := 0
	d := winTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		winWrite(w, `{"links":[{"id":1,"link_name":"A"},{"id":2,"link_name":"B"}]}`)
	})
	rows, err := d.FetchOffers(context.Background(), winCreds)
	if err != nil || len(rows) != 2 || calls != 1 {
		t.Fatalf("short page %+v err %v calls %d", rows, err, calls)
	}
	var full strings.Builder
	full.WriteString(`{"links":[`)
	for i := 1; i <= winLinksPage; i++ {
		if i > 1 {
			full.WriteByte(',')
		}
		full.WriteString(`{"id":` + strconv.Itoa(i) + `,"link_name":"L"}`)
	}
	full.WriteString(`]}`)
	calls = 0
	again := winTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		winWrite(w, full.String())
	})
	rows, err = again.FetchOffers(context.Background(), winCreds)
	if err != nil || len(rows) != winLinksPage || calls != 2 {
		t.Fatalf("repeated page %d err %v calls %d", len(rows), err, calls)
	}
}

func TestWinLinksEmptyAndPages(t *testing.T) {
	pages := 0
	d := winTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		winSeen(t, r)
		pages++
		if r.URL.Query().Get("p") == "1" && pages == 1 {
			winWrite(w, `{"links":[],"total":0,"totalCount":0}`)
			return
		}
		t.Errorf("extra page %s", r.URL.RawQuery)
	})
	rows, err := d.FetchOffers(context.Background(), winCreds)
	if err != nil || len(rows) != 0 || pages != 1 {
		t.Fatalf("empty %+v err %v pages %d", rows, err, pages)
	}
}

// winStatsServer answers the basic and the detailed report of path with the two bodies.
// It records the request bodies by path.
func winStatsServer(t *testing.T, path, basic, detailed string, bodies map[string]string) winDriver {
	t.Helper()
	return winTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		winSeen(t, r)
		raw, _ := io.ReadAll(r.Body)
		if r.Method != http.MethodPost || r.URL.RawQuery != "" {
			t.Errorf("request %s %s", r.Method, r.URL.String())
		}
		bodies[r.URL.Path] = string(raw)
		switch r.URL.Path {
		case path:
			winWrite(w, basic)
		case path + "/detailed":
			winWrite(w, detailed)
		default:
			t.Errorf("path %s", r.URL.Path)
		}
	})
}

// TestWinStats checks the day slice: milliseconds, both reports joined by date, the income fields added to
// profit_total_sum, the loss left out of the profit, and the rows sorted by date.
func TestWinStats(t *testing.T) {
	from := time.Date(2026, 1, 1, 15, 0, 0, 0, time.UTC)
	to := time.Date(2026, 1, 3, 0, 0, 0, 0, time.UTC)
	bodies := map[string]string{}
	d := winStatsServer(t, winStatsPath,
		`{"error":false,"days":[
			{"date":"2026-01-02","visits":1,"profit_total_sum":1,"loss_total_sum":0.5},
			{"date":"2026-01-01","visits":4,"regs":2,"new_deposit":1,"deposits_amount":3,"deposits_sum":40,"profit_total_sum":12.5,"loss_total_sum":2,"difference":10.5,"cpa_profit":3,"rs_profit":9.5,"epc":1}]}`,
		`{"error":false,"days":[
			{"date":"2026-01-01","poker_rake_profit":1.25,"fantasy_rake":100,"fantasy_rake_profit":0.25,"profit_trading_sum":50,"loss_trading_sum":7,"trading_profit":2},
			{"date":"2026-01-03","poker_rake_profit":4}]}`,
		bodies)
	rows, err := d.FetchStats(context.Background(), winCreds, from, to)
	if err != nil || len(rows) != 3 {
		t.Fatalf("stats %+v err %v", rows, err)
	}
	if rows[0].Date != "2026-01-01" || rows[0].Currency != "" || rows[0].Profit != "16" ||
		rows[0].Extra["visits"] != "4" || rows[0].Extra["regs"] != "2" || rows[0].Extra["new_deposit"] != "1" || rows[0].Extra["deposits_amount"] != "3" ||
		rows[0].Extra["deposits_sum"] != "40" || rows[0].Extra["loss_total_sum"] != "2" || rows[0].Extra["difference"] != "10.5" ||
		rows[0].Extra["cpa_profit"] != "3" || rows[0].Extra["rs_profit"] != "9.5" || rows[0].Extra["epc"] != "" ||
		rows[0].Extra["poker_rake_profit"] != "1.25" || rows[0].Extra["fantasy_rake_profit"] != "0.25" || rows[0].Extra["trading_profit"] != "2" ||
		rows[0].Extra["fantasy_rake"] != "" || rows[0].Extra["loss_trading_sum"] != "" || rows[0].Extra["profit_trading_sum"] != "" {
		t.Fatalf("day one %+v", rows[0])
	}
	if rows[1].Date != "2026-01-02" || rows[1].Profit != "1" || rows[1].Extra["loss_total_sum"] != "0.5" {
		t.Fatalf("day two %+v", rows[1])
	}
	if rows[2].Date != "2026-01-03" || rows[2].Profit != "4" || rows[2].Extra["poker_rake_profit"] != "4" {
		t.Fatalf("day three %+v", rows[2])
	}
	wantFrom := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).UnixMilli()
	wantTo := time.Date(2026, 1, 4, 0, 0, 0, 0, time.UTC).UnixMilli() - 1
	for _, path := range []string{winStatsPath, winStatsPath + "/detailed"} {
		var body map[string]int64
		if json.Unmarshal([]byte(bodies[path]), &body) != nil || len(body) != 2 || body["dateFrom"] != wantFrom || body["dateTo"] != wantTo {
			t.Errorf("body of %s: %s", path, bodies[path])
		}
	}
}

// TestWinStatsMissingFields checks that an account without the detailed income fields still reports its profit.
func TestWinStatsMissingFields(t *testing.T) {
	bodies := map[string]string{}
	d := winStatsServer(t, winStatsPath,
		`{"error":false,"days":[{"date":"2026-01-01","profit_total_sum":"7.10"}]}`,
		`{"error":false,"days":[{"date":"2026-01-01"}]}`, bodies)
	rows, err := d.FetchStats(context.Background(), winCreds, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	if err != nil || len(rows) != 1 || rows[0].Profit != "7.1" || rows[0].Extra != nil {
		t.Fatalf("rows %+v err %v", rows, err)
	}
}

// TestWinStatsSlices checks the other reports: the caption of a row, the join with the detailed twin and
// the total slice, whose values are an object in one report and an array in the other.
func TestWinStatsSlices(t *testing.T) {
	day := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	cases := []struct {
		slice, path, basic, detailed string
		label                        string
		profit                       string
		period                       bool
	}{
		{"countries", "/api/v3/stats/by-countries",
			`{"error":false,"countries":[{"country":"DE","visits":5,"profit_total_sum":2}]}`,
			`{"error":false,"countries":[{"country":"DE","trading_profit":1}]}`, "DE", "3", true},
		{"sources", "/api/v3/stats/by-source",
			`{"error":false,"sources":[{"source":9,"source_name":"Blog","profit_total_sum":2}]}`,
			`{"error":false,"sources":[{"source":9,"source_name":"Blog","fantasy_rake_profit":0.5}]}`, "Blog", "2.5", true},
		{"links", "/api/v3/stats/by-hash",
			`{"error":false,"hashes":[{"hash":12,"link":{"name":"Promo","is_promo":true,"is_deleted":false},"profit_total_sum":2}]}`,
			`{"error":false,"hashes":[{"hash":12,"link":{"name":"Promo"},"poker_rake_profit":3}]}`, "Promo", "5", true},
		{"links", "/api/v3/stats/by-hash",
			`{"error":false,"hashes":[{"hash":12,"link":{"name":null},"profit_total_sum":2}]}`,
			`{"error":false,"hashes":[]}`, "12", "2", true},
		{"total", "/api/v3/stats/all",
			`{"error":false,"values":{"visits":8,"profit_total_sum":6}}`,
			`{"error":false,"values":[{"poker_rake_profit":1}]}`, "total", "7", false},
		{"total", "/api/v3/stats/all",
			`{"error":false,"values":[{"visits":8,"profit_total_sum":6}]}`,
			`{"error":false,"values":{"trading_profit":2}}`, "total", "8", false},
	}
	for _, c := range cases {
		bodies := map[string]string{}
		d := winStatsServer(t, c.path, c.basic, c.detailed, bodies)
		rows, err := d.FetchStatsSlice(context.Background(), winCreds, c.slice, day, day)
		if err != nil || len(rows) != 1 || rows[0].Date != c.label || rows[0].Profit != c.profit {
			t.Errorf("%s: rows %+v err %v", c.slice, rows, err)
			continue
		}
		if has := strings.Contains(bodies[c.path], "dateFrom"); has != c.period {
			t.Errorf("%s: period in body is %v: %s", c.slice, has, bodies[c.path])
		}
	}
}

func TestWinAuthAndFormat(t *testing.T) {
	d := winTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		winSeen(t, r)
		if r.URL.Path == winLinksPath {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		winWrite(w, `{"error":true}`)
	})
	if _, err := d.FetchOffers(context.Background(), winCreds); !errors.Is(err, ErrPartnerAuth) || strings.Contains(err.Error(), winTestKey) {
		t.Fatalf("auth %v", err)
	}
	if _, err := d.FetchStats(context.Background(), winCreds, time.Now(), time.Now()); err == nil || !strings.Contains(err.Error(), "report rejected") || strings.Contains(err.Error(), winTestKey) {
		t.Fatalf("rejected %v", err)
	}
	bad := winTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		winSeen(t, r)
		winWrite(w, `{"meta":{}}`)
	})
	if _, err := bad.FetchStats(context.Background(), winCreds, time.Now(), time.Now()); !errors.Is(err, ErrFormat) {
		t.Fatalf("stats format %v", err)
	}
	if _, err := bad.FetchOffers(context.Background(), winCreds); !errors.Is(err, ErrFormat) {
		t.Fatalf("links format %v", err)
	}
	if _, err := (winDriver{}).FetchStats(context.Background(), winCreds, time.Now(), time.Now().AddDate(0, 0, -1)); err == nil {
		t.Fatal("reversed period was accepted")
	}
	noProfit := winTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		winWrite(w, `{"error":false,"days":[{"date":"2026-01-01","visits":1}]}`)
	})
	if _, err := noProfit.FetchStats(context.Background(), winCreds, time.Now(), time.Now()); !errors.Is(err, ErrFormat) {
		t.Fatalf("missing profit %v", err)
	}
	badIncome := winTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/detailed") {
			winWrite(w, `{"error":false,"days":[{"date":"2026-01-01","poker_rake_profit":"x"}]}`)
			return
		}
		winWrite(w, `{"error":false,"days":[{"date":"2026-01-01","profit_total_sum":1}]}`)
	})
	if _, err := badIncome.FetchStats(context.Background(), winCreds, time.Now(), time.Now()); !errors.Is(err, ErrFormat) {
		t.Fatalf("income not a number %v", err)
	}
}

// TestWinErrorEnvelope checks the documented errors: a missing partner or token is an authorization
// failure, any other failure names the status and the errorCode and never the body or the key.
func TestWinErrorEnvelope(t *testing.T) {
	answer := func(status int, body string) winDriver {
		return winTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(status)
			_, _ = io.WriteString(w, body)
		})
	}
	for _, body := range []string{
		`{"errorCode":"PRST02","errorMessage":"User ApiToken not found","timestamp":1}`,
		`{"errorCode":"PRST02","errorMessage":"Partner not found","timestamp":1}`,
	} {
		if _, err := answer(404, body).FetchOffers(context.Background(), winCreds); !errors.Is(err, ErrPartnerAuth) {
			t.Errorf("404 %s: %v", body, err)
		}
	}
	for _, c := range []struct {
		status int
		body   string
		want   string
	}{
		{404, `{"errorCode":"PRST02","errorMessage":"Not found"}`, "1win: http 404 PRST02"},
		{400, `{"errorCode":"PRST05","errorMessage":"Validation error ` + winTestKey + `"}`, "1win: http 400 PRST05"},
		{412, `{"errorCode":"PRST18","errorMessage":"The partner has an inappropriate collaboration model"}`, "1win: http 412 PRST18"},
		{500, `<html>oops</html>`, "1win: http 500"},
	} {
		_, err := answer(c.status, c.body).FetchOffers(context.Background(), winCreds)
		if err == nil || err.Error() != c.want || errors.Is(err, ErrPartnerAuth) {
			t.Errorf("%d: %v, want %q", c.status, err, c.want)
		}
	}
	if _, err := answer(403, `{"errorCode":"PRST04","errorMessage":"Deactivated token"}`).FetchOffers(context.Background(), winCreds); !errors.Is(err, ErrPartnerAuth) {
		t.Errorf("403: %v", err)
	}
}

// TestWinRateGate checks the limit of the document: a route holds at most limit calls per window, a call
// over it waits for the window to pass, another route is not slowed, and a cancelled wait ends with an error.
func TestWinRateGate(t *testing.T) {
	window := 120 * time.Millisecond
	gate := newWinGate(2, window)
	ctx := context.Background()
	start := time.Now()
	for i := 0; i < 2; i++ {
		if err := gate.wait(ctx, "/a"); err != nil {
			t.Fatal(err)
		}
	}
	if err := gate.wait(ctx, "/b"); err != nil {
		t.Fatal(err)
	}
	if time.Since(start) >= window/2 {
		t.Fatalf("free calls waited %v", time.Since(start))
	}
	if err := gate.wait(ctx, "/a"); err != nil {
		t.Fatal(err)
	}
	if got := time.Since(start); got < window {
		t.Fatalf("third call of a route waited only %v", got)
	}
	one := newWinGate(1, time.Minute)
	if err := one.wait(ctx, "/x"); err != nil {
		t.Fatal(err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if err := one.wait(cancelled, "/x"); err == nil || strings.Contains(err.Error(), "/x") {
		t.Fatalf("cancelled wait %v", err)
	}
}

// TestWinCallsAreGated checks that the driver sends no more calls of one route inside the window than the gate allows.
func TestWinCallsAreGated(t *testing.T) {
	var times []time.Time
	d := winTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		times = append(times, time.Now())
		winWrite(w, `{"links":[],"total":0,"totalCount":0}`)
	})
	window := 100 * time.Millisecond
	d.gate = newWinGate(3, window)
	for i := 0; i < 4; i++ {
		if _, err := d.FetchOffers(context.Background(), winCreds); err != nil {
			t.Fatal(err)
		}
	}
	if len(times) != 4 || times[3].Sub(times[0]) < window*3/4 {
		t.Fatalf("calls %d, fourth after %v", len(times), times[len(times)-1].Sub(times[0]))
	}
	if winLimit.limit != winRateMax || winLimit.window != winRateWindow || winRateMax >= 10 || winRateWindow != 15*time.Second {
		t.Fatalf("production gate %d per %v", winLimit.limit, winLimit.window)
	}
}

// TestWinMoneyRoundsFloatTail checks that a JSON number with a binary tail is stored with two fraction digits.
func TestWinMoneyRoundsFloatTail(t *testing.T) {
	cases := []struct{ in, want string }{
		{"20625.239999999998", "20625.24"},
		{"12944.449999999999", "12944.45"},
		{"11768.06", "11768.06"},
		{"-48.33999999999833", "-48.34"},
		{"16", "16"},
		{"7.10", "7.1"},
	}
	for _, c := range cases {
		r, ok := new(big.Rat).SetString(c.in)
		if !ok {
			t.Fatalf("not a number %s", c.in)
		}
		if got := winMoney(r); got != c.want {
			t.Fatalf("%s -> %s, want %s", c.in, got, c.want)
		}
	}
}

// TestWinCabinets checks that an engine without a balance reads every extra cabinet that has a token,
// adds the day rows and joins the links, and that an engine with a balance keeps reading only the first cabinet.
func TestWinCabinets(t *testing.T) {
	seen := map[string]int{}
	srv := winTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		key := r.Header.Get("token")
		seen[key]++
		n := map[string]string{"first": "1", "second": "2"}[key]
		switch r.URL.Path {
		case winLinksPath:
			winWrite(w, `{"links":[{"id":`+n+`,"link_name":"L`+n+`"}],"totalCount":1}`)
		case winStatsPath:
			winWrite(w, `{"days":[{"date":"2026-01-0`+n+`","visits":`+n+`,"profit_total_sum":`+n+`},{"date":"2026-01-09","visits":`+n+`,"profit_total_sum":0.5}]}`)
		default:
			winWrite(w, `{"days":[]}`)
		}
	})
	set := partnerSettings{DriverID: winID, Site: "1win", Token: "first", Cabinets: []partnerCabinet{{ID: "a", Token: "second"}, {ID: "b"}}}
	if got := partnerReadCreds(srv, set); len(got) != 2 || got[0].Token != "first" || got[1].Token != "second" || got[1].Site != "1win" {
		t.Fatalf("creds %+v", got)
	}
	from := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	rows, err := partnerFetchStats(context.Background(), srv, set, "days", from, from.AddDate(0, 0, 10))
	if err != nil || len(rows) != 3 || rows[0].Date != "2026-01-01" || rows[1].Date != "2026-01-02" || rows[2].Date != "2026-01-09" {
		t.Fatalf("days %+v err %v", rows, err)
	}
	if rows[2].Profit != "1" || rows[2].Extra == nil || rows[0].Profit != "1" || rows[1].Profit != "2" {
		t.Fatalf("sums %+v", rows)
	}
	offers, err := partnerFetchOffers(context.Background(), srv, set)
	if err != nil || len(offers) != 2 || offers[0].ID != 1 || offers[1].ID != 2 {
		t.Fatalf("offers %+v err %v", offers, err)
	}
	if seen["first"] == 0 || seen["second"] == 0 {
		t.Fatalf("calls %v", seen)
	}
	single := partnerSettings{DriverID: winID, Site: "1win", Token: "first"}
	if one, err := partnerFetchOffers(context.Background(), srv, single); err != nil || len(one) != 1 {
		t.Fatalf("one cabinet %+v err %v", one, err)
	}
	growe, ok := driverByID("growe")
	if !ok {
		t.Fatal("growe is not registered")
	}
	if got := partnerReadCreds(growe, partnerSettings{DriverID: "growe", Token: "first", Cabinets: []partnerCabinet{{ID: "a", Token: "second"}}}); len(got) != 1 {
		t.Fatalf("balance engine reads %d cabinets", len(got))
	}
}

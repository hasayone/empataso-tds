package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// gambitTestKey is a made-up key; it never reaches a real cabinet.
const gambitTestKey = "em_example_gambit_key"

// gambitTestLogin is a made-up login. The reports API does not read it, and the tests check it is not sent.
const gambitTestLogin = "em_example_gambit_login"

// gambitCreds are the credentials the Gambit tests hand to the driver.
var gambitCreds = Creds{Token: gambitTestKey, Login: gambitTestLogin}

// gambitTestServer starts an httptest server that answers every request with h and returns a driver
// pointed at it. The server closes with the test.
func gambitTestServer(t *testing.T, h http.HandlerFunc) gambitDriver {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return gambitDriver{base: srv.URL}
}

// gambitWrite writes body as a 200 JSON answer.
func gambitWrite(w http.ResponseWriter, body string) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = io.WriteString(w, body)
}

// gambitRead reads the body and checks the key stays in the Api-Key header and the login is not sent.
// It returns the body. The request body is replaced so the caller can read it again.
func gambitRead(t *testing.T, r *http.Request) []byte {
	t.Helper()
	raw, _ := io.ReadAll(r.Body)
	r.Body = io.NopCloser(bytes.NewReader(raw))
	blob := r.URL.String() + "\n" + string(raw)
	if strings.Contains(blob, gambitTestKey) || strings.Contains(blob, gambitTestLogin) {
		t.Errorf("secret left the header: %s %s", r.Method, blob)
	}
	if r.Header.Get("Api-Key") != gambitTestKey {
		t.Errorf("Api-Key %q", r.Header.Get("Api-Key"))
	}
	return raw
}

// TestGambitSpecAndRegistry checks the registered engine, its host and the methods it does not offer.
func TestGambitSpecAndRegistry(t *testing.T) {
	if gambitHost != "api.gambeat.network" || strings.Contains(gambitHost, "/") || strings.Contains(gambitHost, "://") {
		t.Fatalf("host %q", gambitHost)
	}
	d, ok := driverByID(gambitID)
	if !ok {
		t.Fatal("gambit is not registered")
	}
	spec := d.Spec()
	if spec.Title != "Gambit" || spec.Auth != AuthHeader || spec.NeedsLogin || spec.Balance || !spec.Stats || !spec.Conversions || spec.Offers ||
		len(spec.Sites) != 0 || len(spec.StatsSlices) != 0 {
		t.Fatalf("spec %+v", spec)
	}
	if _, ok := d.(StatsDriver); !ok {
		t.Fatal("gambit is not a StatsDriver")
	}
	if _, ok := d.(ConversionsDriver); !ok {
		t.Fatal("gambit is not a ConversionsDriver")
	}
	if _, ok := d.(OffersDriver); ok {
		t.Fatal("gambit offers a method the reports API does not have")
	}
	raw, err := (gambitDriver{}).pageURL(Creds{Token: gambitTestKey}, gambitStatsPath, 2)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(raw, "https://api.gambeat.network/ext-api/v2/reports/statistics-flat?") ||
		strings.Contains(raw, gambitTestKey) || !strings.Contains(raw, "page=2") || !strings.Contains(raw, "perPage=1000") {
		t.Fatalf("url %s", raw)
	}
}

// TestGambitBalanceNoMethod checks that balance is ErrNoMethod and that no request is made.
func TestGambitBalanceNoMethod(t *testing.T) {
	hits := 0
	d := gambitTestServer(t, func(http.ResponseWriter, *http.Request) { hits++ })
	if _, err := d.FetchBalance(context.Background(), gambitCreds); !errors.Is(err, ErrNoMethod) || hits != 0 {
		t.Fatalf("err %v hits %d", err, hits)
	}
	if _, err := (gambitDriver{}).FetchBalance(context.Background(), Creds{}); !errors.Is(err, ErrNoMethod) {
		t.Fatalf("err %v", err)
	}
}

// TestGambitNoKeyNoRequest checks that an empty key makes no request and names neither a secret nor a host.
func TestGambitNoKeyNoRequest(t *testing.T) {
	hits := 0
	d := gambitTestServer(t, func(http.ResponseWriter, *http.Request) { hits++ })
	now := time.Now()
	if _, err := d.FetchStats(context.Background(), Creds{Login: gambitTestLogin}, now, now); err == nil || hits != 0 {
		t.Fatalf("stats err %v hits %d", err, hits)
	}
	if _, err := d.FetchConversions(context.Background(), Creds{}, now, now); err == nil || hits != 0 {
		t.Fatalf("conversions err %v hits %d", err, hits)
	}
}

// TestGambitStats checks the statistics request and the mapping of a flat row.
func TestGambitStats(t *testing.T) {
	d := gambitTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		raw := gambitRead(t, r)
		var body struct {
			RangeFrom  string   `json:"rangeFrom"`
			RangeTo    string   `json:"rangeTo"`
			Timezone   string   `json:"timezone"`
			DataType   string   `json:"dataType"`
			Breakdowns []string `json:"breakdowns"`
			Columns    []string `json:"columns"`
			Page       *int     `json:"page"`
		}
		if json.Unmarshal(raw, &body) != nil {
			t.Fatalf("body %s", raw)
		}
		q := r.URL.Query()
		if r.Method != http.MethodPost || r.URL.Path != gambitStatsPath || q.Get("page") != "1" || q.Get("perPage") != "1000" ||
			q.Get("api-key") != "" || q.Get("token") != "" || body.Page != nil ||
			body.RangeFrom != "2026-01-01" || body.RangeTo != "2026-01-03" || body.Timezone != "UTC" || body.DataType != "conversion" ||
			strings.Join(body.Breakdowns, ",") != "day,currency" || !strings.Contains(string(raw), `"approved_payout"`) ||
			r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("request %s %s %s", r.Method, r.URL.String(), raw)
		}
		gambitWrite(w, `{"status":"success","code":200,"name":"OK","info":{"timezone":"UTC","pagination":{"page":1,"perPage":1000,"hasMore":false,"totalCount":2,"pageCount":1},"rows":[
			{"date":"2026-01-01","currency":"USD","clicks":10,"unique_clicks":7,"cv_approved":2,"approved_payout":12.5,"cv_pending":1,"pending_payout":"3.00","cv_rejected":0,"rejected_payout":0},
			{"day":{"value":"2026-01-02"},"currency":{"id":1,"value":"EUR"},"approved_payout":{"value":"4.0000"}}
		]}}`)
	})
	rows, err := d.FetchStats(context.Background(), gambitCreds, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 1, 3, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("rows %+v", rows)
	}
	first, second := rows[0], rows[1]
	if first.Date != "2026-01-01" || first.Currency != "USD" || first.Profit != "12.5" || first.Extra["clicks"] != "10" ||
		first.Extra["pending_payout"] != "3.00" || first.Extra["cv_approved"] != "2" || first.Extra["rejected_payout"] != "0" {
		t.Fatalf("first %+v", first)
	}
	if _, ok := first.Extra["approved_payout"]; ok {
		t.Fatalf("profit copied into extra %+v", first.Extra)
	}
	if second.Date != "2026-01-02" || second.Currency != "EUR" || second.Profit != "4.0000" || second.Extra != nil {
		t.Fatalf("second %+v", second)
	}
}

// TestGambitStatsPages checks that hasMore asks for the next page and a short page ends the walk.
func TestGambitStatsPages(t *testing.T) {
	calls := 0
	d := gambitTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		more := "true"
		if r.URL.Query().Get("page") == "2" {
			more = "false"
		}
		gambitWrite(w, `{"info":{"pagination":{"hasMore":`+more+`},"rows":[{"date":"2026-01-01","approved_payout":1}]}}`)
	})
	rows, err := d.FetchStats(context.Background(), gambitCreds, time.Now(), time.Now())
	if err != nil || len(rows) != 2 || calls != 2 {
		t.Fatalf("rows %d calls %d err %v", len(rows), calls, err)
	}
}

// TestGambitStatsPageLimit checks that an endless report is an error and returns no rows.
func TestGambitStatsPageLimit(t *testing.T) {
	calls := 0
	d := gambitTestServer(t, func(w http.ResponseWriter, _ *http.Request) {
		calls++
		gambitWrite(w, `{"info":{"pagination":{"hasMore":true},"rows":[{"approved_payout":1}]}}`)
	})
	rows, err := d.FetchStats(context.Background(), gambitCreds, time.Now(), time.Now())
	if err == nil || rows != nil || calls != gambitMaxPages || strings.Contains(err.Error(), gambitTestKey) {
		t.Fatalf("rows %d calls %d err %v", len(rows), calls, err)
	}
}

// TestGambitStatsFormat checks that a nested list, a missing payout and a missing page are ErrFormat.
func TestGambitStatsFormat(t *testing.T) {
	for name, body := range map[string]string{
		"no info":    `{"status":"success"}`,
		"nested":     `{"info":{"pagination":{"hasMore":false},"rows":{"rows":[{"approved_payout":1}]}}}`,
		"no payout":  `{"info":{"pagination":{"hasMore":false},"rows":[{"date":"2026-01-01"}]}}`,
		"no page":    `{"info":{"rows":[{"approved_payout":1}]}}`,
		"not a list": `{"info":{"pagination":{"hasMore":false},"rows":null}}`,
		"not json":   `<html>`,
	} {
		d := gambitTestServer(t, func(w http.ResponseWriter, _ *http.Request) { gambitWrite(w, body) })
		if _, err := d.FetchStats(context.Background(), gambitCreds, time.Now(), time.Now()); !errors.Is(err, ErrFormat) {
			t.Fatalf("%s: err %v", name, err)
		}
	}
}

// TestGambitConversions checks the conversions request and the mapping of a transaction.
func TestGambitConversions(t *testing.T) {
	d := gambitTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		raw := gambitRead(t, r)
		if r.Method != http.MethodPost || r.URL.Path != gambitConversionsPath || r.URL.Query().Get("perPage") != "1000" ||
			!strings.Contains(string(raw), `"rangeFrom":"2026-02-01"`) || !strings.Contains(string(raw), `"aff_click_id"`) ||
			strings.Contains(string(raw), `"dataType"`) || strings.Contains(string(raw), `"breakdowns"`) {
			t.Errorf("request %s %s %s", r.Method, r.URL.String(), raw)
		}
		gambitWrite(w, `{"status":"success","info":{"timezone":"UTC","pagination":{"hasMore":false,"page":1,"perPage":1000,"totalCount":1,"pageCount":1},"transactions":[
			{"added_timestamp":"2026-02-01 13:38:13","transaction_id":"tx-1","conversion_status":"Approved","offer":{"id":1133,"value":"Offer One"},
			 "geo":{"country_code":"UA","country":"Ukraine"},"aff_click_id":"click-9","goal":{"id":5,"value":"reg"},"currency":"EUR","payout":"3.9100"}
		]}}`)
	})
	rows, err := d.FetchConversions(context.Background(), gambitCreds, time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 2, 2, 0, 0, 0, 0, time.UTC))
	if err != nil || len(rows) != 1 {
		t.Fatalf("rows %+v err %v", rows, err)
	}
	want := ConversionRow{ID: "tx-1", Status: "Approved", CreatedAt: "2026-02-01 13:38:13", Currency: "EUR", Payouts: "3.9100",
		Goal: "reg", OfferID: "1133", OfferTitle: "Offer One", Country: "UA", ClickID: "click-9"}
	got, _ := json.Marshal(rows[0])
	need, _ := json.Marshal(want)
	if string(got) != string(need) {
		t.Fatalf("row %s", got)
	}
}

// TestGambitConversionsFormat checks that a missing list and a transaction without an id are ErrFormat.
func TestGambitConversionsFormat(t *testing.T) {
	for name, body := range map[string]string{
		"no list": `{"info":{"pagination":{"hasMore":false},"rows":[]}}`,
		"no id":   `{"info":{"pagination":{"hasMore":false},"transactions":[{"payout":"1"}]}}`,
		"scalar":  `{"info":{"pagination":{"hasMore":false},"transactions":"tx"}}`,
	} {
		d := gambitTestServer(t, func(w http.ResponseWriter, _ *http.Request) { gambitWrite(w, body) })
		if _, err := d.FetchConversions(context.Background(), gambitCreds, time.Now(), time.Now()); !errors.Is(err, ErrFormat) {
			t.Fatalf("%s: err %v", name, err)
		}
	}
}

// TestGambitHTTPErrors checks the mapping of HTTP statuses and that the key never appears in an error.
func TestGambitHTTPErrors(t *testing.T) {
	for _, code := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		d := gambitTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Api-Key") != gambitTestKey || strings.Contains(r.URL.RawQuery, gambitTestKey) {
				t.Errorf("request %s", r.URL.String())
			}
			w.WriteHeader(code)
		})
		if _, err := d.FetchStats(context.Background(), gambitCreds, time.Now(), time.Now()); !errors.Is(err, ErrPartnerAuth) {
			t.Fatalf("%d: err %v", code, err)
		}
	}
	d := gambitTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom "+r.Header.Get("Api-Key"), http.StatusInternalServerError)
	})
	_, err := d.FetchConversions(context.Background(), gambitCreds, time.Now(), time.Now())
	if err == nil || strings.Contains(err.Error(), gambitTestKey) || strings.Contains(err.Error(), gambitTestLogin) ||
		errors.Is(err, ErrPartnerAuth) || errors.Is(err, ErrFormat) || strings.Contains(err.Error(), "://") {
		t.Fatalf("err %v", err)
	}
	bad := gambitDriver{base: "not a url"}
	_, err = bad.FetchStats(context.Background(), gambitCreds, time.Now(), time.Now())
	if err == nil || strings.Contains(err.Error(), gambitTestKey) || strings.Contains(err.Error(), "not a url") {
		t.Fatalf("origin err %v", err)
	}
}

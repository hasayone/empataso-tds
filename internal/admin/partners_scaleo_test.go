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
	"strings"
	"testing"
	"time"
)

// scaleoTestKey is a made-up key; it never reaches a real cabinet.
const scaleoTestKey = "em_example_scaleo_key"

// scaleoTestServer starts an httptest server that answers every request with h and returns a driver
// pointed at it. The server closes with the test.
func scaleoTestServer(t *testing.T, h http.HandlerFunc) *scaleoDriver {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return &scaleoDriver{base: srv.URL}
}

// scaleoWrite writes body as a 200 JSON answer.
func scaleoWrite(w http.ResponseWriter, body string) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = io.WriteString(w, body)
}

// scaleoCreds are the credentials every Scaleo test hands to the driver.
var scaleoCreds = Creds{Token: scaleoTestKey}

// TestScaleoSpecAndRegistry checks the registered engine and that sites come from the site table.
func TestScaleoSpecAndRegistry(t *testing.T) {
	d, ok := driverByID(scaleoID)
	if !ok {
		t.Fatal("scaleo is not registered")
	}
	spec := d.Spec()
	if spec.Title != "Scaleo" || spec.Auth != AuthQuery || spec.NeedsLogin || !spec.Balance || !spec.Stats || !spec.Conversions || !spec.Offers ||
		spec.BaseURLMode != baseURLOptional || len(spec.Sites) != 4 || spec.Sites[0].Host != "cityaffiliate.sclapi.com" {
		t.Fatalf("spec %+v", spec)
	}
	if _, ok := d.(StatsDriver); !ok {
		t.Fatal("scaleo is not a StatsDriver")
	}
	custom := (&scaleoDriver{sites: []scaleoSite{{"a", "A", "a.example"}, {"b", "B", "b.example"}}}).Spec()
	if len(custom.Sites) != 2 || custom.Sites[0].ID != "a" || custom.Sites[1].Title != "B" {
		t.Fatalf("sites %+v", custom.Sites)
	}
	if len(scaleoSites) != 4 || scaleoSites[2].host != "kingspartner.sclapi.com" || scaleoSites[3].host != "snakex.sclapi.com" {
		t.Fatalf("scaleo hosts %+v", scaleoSites)
	}
	raw, err := (&scaleoDriver{}).scaleoURL(Creds{Token: scaleoTestKey, BaseURL: "https://City.Example/"}, scaleoBalancePath, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host != "city.example" || u.Path != scaleoBalancePath || u.Query().Get("api-key") != scaleoTestKey {
		t.Fatalf("url %s", raw)
	}
	if _, err = (&scaleoDriver{}).scaleoURL(Creds{Token: scaleoTestKey, BaseURL: "http://city.example"}, scaleoBalancePath, 0, 0); err == nil || strings.Contains(err.Error(), scaleoTestKey) {
		t.Fatalf("http origin err %v", err)
	}
	if _, err = (&scaleoDriver{}).scaleoURL(scaleoCreds, scaleoBalancePath, 0, 0); err == nil || strings.Contains(err.Error(), "http") {
		t.Fatalf("missing origin err %v", err)
	}
}

// TestScaleoNoSiteNoRequest checks that an unknown site makes no request and leaks no key.
func TestScaleoNoSiteNoRequest(t *testing.T) {
	d := &scaleoDriver{sites: []scaleoSite{{"a", "A", "a.example"}}}
	_, err := d.FetchBalance(context.Background(), Creds{Token: scaleoTestKey, Site: "zzz"})
	if err == nil || strings.Contains(err.Error(), scaleoTestKey) || strings.Contains(err.Error(), "a.example") {
		t.Fatalf("err %v", err)
	}
	if _, err = d.FetchOffers(context.Background(), Creds{Site: "a"}); err == nil {
		t.Fatal("an empty key was accepted")
	}
}

// TestScaleoBalance checks the balance request and its mapping.
func TestScaleoBalance(t *testing.T) {
	d := scaleoTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/v2/affiliate/aff-billing/balances" || r.URL.Query().Get("api-key") != scaleoTestKey {
			t.Errorf("request %s %s", r.Method, r.URL.String())
		}
		scaleoWrite(w, `{"status":"success","code":200,"name":"OK","message":"Billing Affiliate Balance","info":{"billing-affiliate-balance":{"currency":"USD","approved_balance":"801.12","pending_balance":"1725.65","balance_due":"0.00","balance_due_by_currencies":[],"available_advance":0,"referral_balance":"0.00"}}}`)
	})
	snap, err := d.FetchBalance(context.Background(), scaleoCreds)
	if err != nil {
		t.Fatal(err)
	}
	if snap.Balance["USD"] != 801.12 || snap.Hold["USD"] != 1725.65 || snap.Available["USD"] != 0 || len(snap.Balance) != 1 {
		t.Fatalf("snap %+v", snap)
	}
}

// TestScaleoBalanceFormat checks that an answer without the balance object is ErrFormat.
func TestScaleoBalanceFormat(t *testing.T) {
	for name, body := range map[string]string{
		"no info":     `{"status":"success"}`,
		"no object":   `{"info":{"other":{}}}`,
		"no currency": `{"info":{"billing-affiliate-balance":{"approved_balance":"1"}}}`,
		"no approved": `{"info":{"billing-affiliate-balance":{"currency":"USD"}}}`,
		"not json":    `<html>`,
	} {
		d := scaleoTestServer(t, func(w http.ResponseWriter, _ *http.Request) { scaleoWrite(w, body) })
		if _, err := d.FetchBalance(context.Background(), scaleoCreds); !errors.Is(err, ErrFormat) {
			t.Fatalf("%s: err %v", name, err)
		}
	}
}

// TestScaleoStats checks the statistics request body and row mapping.
func TestScaleoStats(t *testing.T) {
	d := scaleoTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]string
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Errorf("body %q", raw)
		}
		q := r.URL.Query()
		if r.Method != http.MethodPost || r.URL.Path != "/api/v2/affiliate/reports/statistics-flat" ||
			q.Get("api-key") != scaleoTestKey || q.Get("page") != "1" || q.Get("perPage") != "1000" ||
			body["rangeFrom"] != "2026-01-01" || body["rangeTo"] != "2026-01-03" || body["breakdowns"] != "day,currency" ||
			!strings.Contains(body["columns"], "approved_payout") || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("request %s %s %s", r.Method, r.URL.String(), raw)
		}
		scaleoWrite(w, `{"status":"success","info":{"timezone":"UTC","rows":{"rows":[
			{"date":"2026-01-01","currency":"USD","clicks":10,"unique_clicks":7,"cv_approved":2,"approved_payout":12.5,"cv_pending":1,"pending_payout":"3.00","cv_rejected":0,"rejected_payout":0},
			{"day":{"value":"2026-01-02"},"currency":{"id":1,"value":"EUR"},"approved_payout":"4.0000"}
		],"totals":{"clicks":10}}}}`)
	})
	rows, err := d.FetchStats(context.Background(), scaleoCreds, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 1, 3, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("rows %+v", rows)
	}
	first, second := rows[0], rows[1]
	if first.Date != "2026-01-01" || first.Currency != "USD" || first.Profit != "12.5" || first.Extra["clicks"] != "10" ||
		first.Extra["pending_payout"] != "3.00" || first.Extra["cv_approved"] != "2" {
		t.Fatalf("first %+v", first)
	}
	if second.Date != "2026-01-02" || second.Currency != "EUR" || second.Profit != "4.0000" || second.Extra != nil {
		t.Fatalf("second %+v", second)
	}
}

// TestScaleoStatsPages checks that a full page asks for the next one and a short page ends the walk.
func TestScaleoStatsPages(t *testing.T) {
	calls := 0
	d := scaleoTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		n := scaleoReportPage
		if r.URL.Query().Get("page") == "2" {
			n = 1
		}
		rows := make([]string, n)
		for i := range rows {
			rows[i] = `{"date":"2026-01-01","approved_payout":1}`
		}
		scaleoWrite(w, `{"info":{"rows":{"rows":[`+strings.Join(rows, ",")+`]}}}`)
	})
	rows, err := d.FetchStats(context.Background(), scaleoCreds, time.Now(), time.Now())
	if err != nil || len(rows) != scaleoReportPage+1 || calls != 2 {
		t.Fatalf("rows %d calls %d err %v", len(rows), calls, err)
	}
}

// TestScaleoStatsPageLimit checks that an endless report is an error with no rows.
func TestScaleoStatsPageLimit(t *testing.T) {
	calls := 0
	d := scaleoTestServer(t, func(w http.ResponseWriter, _ *http.Request) {
		calls++
		rows := make([]string, scaleoReportPage)
		for i := range rows {
			rows[i] = `{"approved_payout":1}`
		}
		scaleoWrite(w, `{"info":{"rows":{"rows":[`+strings.Join(rows, ",")+`]}}}`)
	})
	rows, err := d.FetchStats(context.Background(), scaleoCreds, time.Now(), time.Now())
	if err == nil || rows != nil || calls != scaleoMaxPages || strings.Contains(err.Error(), scaleoTestKey) {
		t.Fatalf("rows %d calls %d err %v", len(rows), calls, err)
	}
}

// TestScaleoStatsFormat checks that a row without a payout and a changed shape are ErrFormat.
func TestScaleoStatsFormat(t *testing.T) {
	for name, body := range map[string]string{
		"no payout": `{"info":{"rows":{"rows":[{"date":"2026-01-01"}]}}}`,
		"tree":      `{"info":{"rows":[{"offer":{"id":1}}]}}`,
		"no rows":   `{"info":{}}`,
	} {
		d := scaleoTestServer(t, func(w http.ResponseWriter, _ *http.Request) { scaleoWrite(w, body) })
		if _, err := d.FetchStats(context.Background(), scaleoCreds, time.Now(), time.Now()); !errors.Is(err, ErrFormat) {
			t.Fatalf("%s: err %v", name, err)
		}
	}
}

// TestScaleoConversions checks the conversions request and the mapping of a transaction.
func TestScaleoConversions(t *testing.T) {
	d := scaleoTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if r.Method != http.MethodPost || r.URL.Path != "/api/v2/affiliate/reports/conversions" ||
			!strings.Contains(string(raw), `"rangeFrom":"2026-02-01"`) || !strings.Contains(string(raw), "aff_click_id") {
			t.Errorf("request %s %s %s", r.Method, r.URL.String(), raw)
		}
		scaleoWrite(w, `{"status":"success","info":{"timezone":"Europe/Berlin","transactions":[
			{"added_timestamp":"2026-02-01 13:38:13","transaction_id":"tx-1","conversion_status":"Approved","offer":{"id":1133,"value":"Offer One"},
			 "geo":{"country_code":"UA","country":"Ukraine"},"aff_click_id":"click-9","goal":{"id":5,"value":"reg"},"currency":"EUR","payout":"3.9100"}
		]}}`)
	})
	rows, err := d.FetchConversions(context.Background(), scaleoCreds, time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 2, 2, 0, 0, 0, 0, time.UTC))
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

// TestScaleoConversionsFormat checks that a list without transactions and a transaction without id are ErrFormat.
func TestScaleoConversionsFormat(t *testing.T) {
	for name, body := range map[string]string{
		"no list": `{"info":{"rows":[]}}`,
		"no id":   `{"info":{"transactions":[{"payout":"1"}]}}`,
	} {
		d := scaleoTestServer(t, func(w http.ResponseWriter, _ *http.Request) { scaleoWrite(w, body) })
		if _, err := d.FetchConversions(context.Background(), scaleoCreds, time.Now(), time.Now()); !errors.Is(err, ErrFormat) {
			t.Fatalf("%s: err %v", name, err)
		}
	}
}

// TestScaleoOffers checks the offers request, the numeric id and the paging.
func TestScaleoOffers(t *testing.T) {
	pages := 0
	d := scaleoTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		pages++
		q := r.URL.Query()
		if r.Method != http.MethodGet || r.URL.Path != "/api/v2/affiliate/offers" || q.Get("perPage") != "100" || q.Get("api-key") != scaleoTestKey {
			t.Errorf("request %s %s", r.Method, r.URL.String())
		}
		if q.Get("page") == "1" {
			offers := make([]string, scaleoOffersPage)
			for i := range offers {
				offers[i] = fmt.Sprintf(`{"id":%d,"title":"Offer %d","description":"long"}`, i+1, i+1)
			}
			scaleoWrite(w, `{"info":{"offers":[`+strings.Join(offers, ",")+`]}}`)
			return
		}
		scaleoWrite(w, `{"info":{"offers":[{"id":"900","title":"Last"}]}}`)
	})
	rows, err := d.FetchOffers(context.Background(), scaleoCreds)
	if err != nil || pages != 2 || len(rows) != scaleoOffersPage+1 {
		t.Fatalf("rows %d pages %d err %v", len(rows), pages, err)
	}
	if rows[0] != (OfferRow{ID: 1, Title: "Offer 1"}) || rows[len(rows)-1] != (OfferRow{ID: 900, Title: "Last"}) {
		t.Fatalf("rows %+v ... %+v", rows[0], rows[len(rows)-1])
	}
}

// TestScaleoOffersFormat checks that a non-numeric offer id is ErrFormat.
func TestScaleoOffersFormat(t *testing.T) {
	d := scaleoTestServer(t, func(w http.ResponseWriter, _ *http.Request) {
		scaleoWrite(w, `{"info":{"offers":[{"id":{"x":1},"title":"T"}]}}`)
	})
	if _, err := d.FetchOffers(context.Background(), scaleoCreds); !errors.Is(err, ErrFormat) {
		t.Fatalf("err %v", err)
	}
}

// TestScaleoHTTPErrors checks the mapping of HTTP statuses and that the key never appears in an error.
func TestScaleoHTTPErrors(t *testing.T) {
	for _, code := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		d := scaleoTestServer(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(code) })
		if _, err := d.FetchOffers(context.Background(), scaleoCreds); !errors.Is(err, ErrPartnerAuth) {
			t.Fatalf("%d: err %v", code, err)
		}
	}
	d := scaleoTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom "+r.URL.Query().Get("api-key"), http.StatusInternalServerError)
	})
	_, err := d.FetchStats(context.Background(), scaleoCreds, time.Now(), time.Now())
	if err == nil || strings.Contains(err.Error(), scaleoTestKey) || errors.Is(err, ErrPartnerAuth) || errors.Is(err, ErrFormat) {
		t.Fatalf("err %v", err)
	}
}

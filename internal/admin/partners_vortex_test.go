package admin

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

// vortexTestKey is a made-up bearer token. It never reaches a real cabinet.
const vortexTestKey = "em_example_vortex_jwt"

// vortexCreds are the credentials every Vortex test hands to the driver.
var vortexCreds = Creds{Token: vortexTestKey, Login: "login-not-sent"}

// vortexTestServer starts an httptest server that answers every request with h and returns a driver
// pointed at it. The server closes with the test.
func vortexTestServer(t *testing.T, h http.HandlerFunc) vortexDriver {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return vortexDriver{base: srv.URL}
}

// vortexWrite writes body as a 200 JSON answer.
func vortexWrite(w http.ResponseWriter, body string) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = io.WriteString(w, body)
}

// vortexCheckAuth fails the test when the request is not a bearer GET without the token in the URL.
func vortexCheckAuth(t *testing.T, r *http.Request) {
	t.Helper()
	if r.Method != http.MethodGet {
		t.Errorf("method %s", r.Method)
	}
	if r.Header.Get("Authorization") != "Bearer "+vortexTestKey {
		t.Errorf("authorization %q", r.Header.Get("Authorization"))
	}
	if strings.Contains(r.URL.String(), vortexTestKey) || strings.Contains(r.URL.String(), "login-not-sent") {
		t.Errorf("secret in url %s", r.URL.Path)
	}
	if r.Header.Get("API-Key") != "" {
		t.Error("API-Key was sent")
	}
}

// TestVortexSpec checks the registered engine: one host, bearer header, and the four methods.
func TestVortexSpec(t *testing.T) {
	d, ok := driverByID(vortexID)
	if !ok {
		t.Fatal("vortex is not registered")
	}
	spec := d.Spec()
	if spec.ID != vortexID || spec.Title != "Vortex" || spec.Auth != AuthHeader || spec.NeedsLogin ||
		!spec.Balance || !spec.Stats || !spec.Conversions || !spec.Offers || len(spec.Sites) != 0 || len(spec.StatsSlices) != 0 {
		t.Fatalf("spec %+v", spec)
	}
	if _, ok := d.(StatsDriver); !ok {
		t.Fatal("vortex is not a StatsDriver")
	}
	if _, ok := d.(ConversionsDriver); !ok {
		t.Fatal("vortex is not a ConversionsDriver")
	}
	if _, ok := d.(OffersDriver); !ok {
		t.Fatal("vortex is not an OffersDriver")
	}
	if vortexHost != "api.partner.vortexads.io" || strings.Contains(vortexHost, "/") || strings.Contains(vortexHost, ":") {
		t.Fatalf("host %q", vortexHost)
	}
}

// TestVortexNoToken checks that an empty token makes no request and names no address.
func TestVortexNoToken(t *testing.T) {
	d := vortexTestServer(t, func(http.ResponseWriter, *http.Request) {
		t.Error("request without a token")
	})
	ctx := context.Background()
	empty := Creds{Login: "login-not-sent"}
	if _, err := d.FetchBalance(ctx, empty); err == nil || strings.Contains(err.Error(), vortexHost) {
		t.Fatalf("balance %v", err)
	}
	if _, err := d.FetchStats(ctx, empty, time.Now(), time.Now()); err == nil {
		t.Fatal("stats accepted an empty token")
	}
	if _, err := d.FetchConversions(ctx, empty, time.Now(), time.Now()); err == nil {
		t.Fatal("conversions accepted an empty token")
	}
	if _, err := d.FetchOffers(ctx, empty); err == nil {
		t.Fatal("offers accepted an empty token")
	}
}

// TestVortexBalance checks the balance request and that the amount is stored without a currency.
func TestVortexBalance(t *testing.T) {
	d := vortexTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		vortexCheckAuth(t, r)
		if r.URL.Path != vortexBalancePath || r.URL.RawQuery != "" {
			t.Errorf("url %s", r.URL.String())
		}
		vortexWrite(w, `{"balance":12.5}`)
	})
	snap, err := d.FetchBalance(context.Background(), vortexCreds)
	if err != nil {
		t.Fatal(err)
	}
	if snap.Balance[""] != 12.5 || len(snap.Balance) != 1 || len(snap.Hold) != 0 || len(snap.Available) != 0 {
		t.Fatalf("snap %+v", snap)
	}
}

// TestVortexBalanceAuth checks that 401 and 403 are ErrPartnerAuth and the token stays out of the error.
func TestVortexBalanceAuth(t *testing.T) {
	for _, code := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		d := vortexTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			vortexCheckAuth(t, r)
			w.WriteHeader(code)
			_, _ = io.WriteString(w, vortexTestKey)
		})
		_, err := d.FetchBalance(context.Background(), vortexCreds)
		if !errors.Is(err, ErrPartnerAuth) || strings.Contains(err.Error(), vortexTestKey) {
			t.Fatalf("code %d err %v", code, err)
		}
	}
}

// TestVortexBalanceFormat checks that a body without a numeric balance is ErrFormat.
func TestVortexBalanceFormat(t *testing.T) {
	for name, body := range map[string]string{
		"html":    `<html>`,
		"no key":  `{}`,
		"null":    `{"balance":null}`,
		"string":  `{"balance":"12.5"}`,
		"object":  `{"balance":{"amount":1}}`,
	} {
		d := vortexTestServer(t, func(w http.ResponseWriter, _ *http.Request) { vortexWrite(w, body) })
		if _, err := d.FetchBalance(context.Background(), vortexCreds); !errors.Is(err, ErrFormat) {
			t.Fatalf("%s: err %v", name, err)
		}
	}
}

// TestVortexRedirectNotFollowed checks that a redirect is not followed and the token is not copied onward.
func TestVortexRedirectNotFollowed(t *testing.T) {
	hits := 0
	d := vortexTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		hits++
		if strings.Contains(r.URL.String(), vortexTestKey) {
			t.Error("token in url")
		}
		w.Header().Set("Location", "http://127.0.0.1/nope?token="+vortexTestKey)
		w.WriteHeader(http.StatusFound)
	})
	_, err := d.FetchBalance(context.Background(), vortexCreds)
	if err == nil || errors.Is(err, ErrPartnerAuth) || strings.Contains(err.Error(), vortexTestKey) || hits != 1 {
		t.Fatalf("hits %d err %v", hits, err)
	}
}

// TestVortexStats checks the report window and the mapping of payout. A null payout is skipped.
func TestVortexStats(t *testing.T) {
	day := time.Date(2026, 1, 2, 15, 0, 0, 0, time.UTC)
	start := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	d := vortexTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		vortexCheckAuth(t, r)
		q := r.URL.Query()
		if r.URL.Path != vortexReportsPath ||
			q.Get("from") != strconv.FormatInt(start.Unix(), 10) ||
			q.Get("to") != strconv.FormatInt(start.Unix()+86399, 10) ||
			q.Get("limit") != strconv.Itoa(vortexReportLimit) {
			t.Errorf("url %s", r.URL.String())
		}
		vortexWrite(w, `{"items":[
			{"affiliate":7,"clicks":10,"uniqueClicks":4,"approvedLeads":1,"approvedSales":2,"holdLeads":0,"holdSales":1,"payout":12.5,"holdPayout":3,"crClicks":1.2,"epc":0.4},
			{"affiliate":8,"payout":null,"clicks":1}
		]}`)
	})
	rows, err := d.FetchStats(context.Background(), vortexCreds, day, day)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatalf("rows %+v", rows)
	}
	row := rows[0]
	if row.Date != "2026-01-02" || row.Currency != "" || row.Profit != "12.5" ||
		row.Extra["affiliate"] != "7" || row.Extra["clicks"] != "10" || row.Extra["holdPayout"] != "3" || row.Extra["approvedSales"] != "2" {
		t.Fatalf("row %+v", row)
	}
	if _, ok := row.Extra["payout"]; ok {
		t.Fatal("payout copied into extra")
	}
}

// TestVortexStatsRange checks that several days are one request labelled with the whole range.
func TestVortexStatsRange(t *testing.T) {
	from := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	to := time.Date(2026, 1, 3, 0, 0, 0, 0, time.UTC)
	calls := 0
	d := vortexTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		q := r.URL.Query()
		if q.Get("from") != strconv.FormatInt(from.Unix(), 10) || q.Get("to") != strconv.FormatInt(to.Unix()+86399, 10) {
			t.Errorf("window %s", r.URL.RawQuery)
		}
		vortexWrite(w, `{"items":[{"payout":1}]}`)
	})
	rows, err := d.FetchStats(context.Background(), vortexCreds, from, to)
	if err != nil || calls != 1 || len(rows) != 1 || rows[0].Date != "2026-01-01/2026-01-03" || rows[0].Profit != "1" {
		t.Fatalf("calls %d rows %+v err %v", calls, rows, err)
	}
}

// TestVortexStatsPeriod checks that a reversed or too wide period makes no request.
func TestVortexStatsPeriod(t *testing.T) {
	d := vortexTestServer(t, func(http.ResponseWriter, *http.Request) {
		t.Error("request for a bad period")
	})
	from := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	ctx := context.Background()
	if _, err := d.FetchStats(ctx, vortexCreds, from.AddDate(0, 0, 1), from); err == nil || strings.Contains(err.Error(), vortexTestKey) {
		t.Fatalf("reversed %v", err)
	}
	if _, err := d.FetchStats(ctx, vortexCreds, from, from.AddDate(0, 0, partnersStatsMaxDays+1)); err == nil {
		t.Fatal("a long period was accepted")
	}
	if _, err := d.FetchConversions(ctx, vortexCreds, from, from.AddDate(0, 0, partnersStatsMaxDays+1)); err == nil {
		t.Fatal("a long conversion period was accepted")
	}
}

// TestVortexStatsFormat checks that a changed report shape and a non-numeric payout are ErrFormat.
func TestVortexStatsFormat(t *testing.T) {
	for name, body := range map[string]string{
		"no items": `{}`,
		"null":     `{"items":null}`,
		"object":   `{"items":{"payout":1}}`,
		"payout":   `{"items":[{"payout":"12.5"}]}`,
		"html":     `<html>`,
	} {
		d := vortexTestServer(t, func(w http.ResponseWriter, _ *http.Request) { vortexWrite(w, body) })
		if _, err := d.FetchStats(context.Background(), vortexCreds, time.Now(), time.Now()); !errors.Is(err, ErrFormat) {
			t.Fatalf("%s: err %v", name, err)
		}
	}
}

// TestVortexConversions checks the conversion window, paging, and that a bare click is left out.
func TestVortexConversions(t *testing.T) {
	from := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	to := time.Date(2026, 2, 2, 0, 0, 0, 0, time.UTC)
	calls := 0
	d := vortexTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		vortexCheckAuth(t, r)
		q := r.URL.Query()
		if r.URL.Path != vortexClicksPath ||
			q.Get("conversionFrom") != strconv.FormatInt(from.Unix(), 10) ||
			q.Get("conversionTo") != strconv.FormatInt(to.Unix()+86399, 10) ||
			q.Get("limit") != strconv.Itoa(vortexPageLimit) ||
			q.Get("clickFrom") != "" || q.Get("page") != strconv.Itoa(calls) {
			t.Errorf("url %s", r.URL.String())
		}
		if calls == 1 {
			vortexWrite(w, `{"items":[
				{"id":"c-1","time":1769900000,"offer":15,"payout":4.5,"country":"DE","conversionTime":1769904000,"conversionStatus":"Approved","goals":["reg","sale"]},
				{"id":"c-bare","time":1769900000,"offer":15,"payout":1,"country":"DE","goals":[]}
			],"meta":{"total":2,"page":1,"limit":100,"totalPages":2,"hasNext":true,"hasPrevious":false}}`)
			return
		}
		vortexWrite(w, `{"items":[
			{"id":"c-2","time":1769900000,"offer":9,"payout":1,"country":"FR","conversionStatus":"Hold","goals":["lead"]}
		],"meta":{"total":2,"page":2,"limit":100,"totalPages":2,"hasNext":false,"hasPrevious":true}}`)
	})
	rows, err := d.FetchConversions(context.Background(), vortexCreds, from, to)
	if err != nil {
		t.Fatal(err)
	}
	if calls != 2 || len(rows) != 2 {
		t.Fatalf("calls %d rows %+v", calls, rows)
	}
	if rows[0].ID != "c-1" || rows[0].ClickID != "c-1" || rows[0].Status != "Approved" || rows[0].Payouts != "4.5" ||
		rows[0].OfferID != "15" || rows[0].OfferTitle != "" || rows[0].Country != "DE" || rows[0].Goal != "reg,sale" ||
		rows[0].Currency != "" || rows[0].CreatedAt != time.Unix(1769904000, 0).UTC().Format(time.RFC3339) {
		t.Fatalf("first %+v", rows[0])
	}
	if rows[1].ID != "c-2" || rows[1].Status != "Hold" || rows[1].Goal != "lead" || rows[1].OfferID != "9" ||
		rows[1].CreatedAt != time.Unix(1769900000, 0).UTC().Format(time.RFC3339) {
		t.Fatalf("second %+v", rows[1])
	}
}

// TestVortexConversionsFormat checks that a page without meta.hasNext is ErrFormat.
func TestVortexConversionsFormat(t *testing.T) {
	for name, body := range map[string]string{
		"no meta": `{"items":[]}`,
		"no flag": `{"items":[],"meta":{"page":1}}`,
		"html":    `<html>`,
	} {
		d := vortexTestServer(t, func(w http.ResponseWriter, _ *http.Request) { vortexWrite(w, body) })
		if _, err := d.FetchConversions(context.Background(), vortexCreds, time.Now(), time.Now()); !errors.Is(err, ErrFormat) {
			t.Fatalf("%s: err %v", name, err)
		}
	}
}

// TestVortexOffers checks paging and the id, title and status of an offer.
func TestVortexOffers(t *testing.T) {
	calls := 0
	d := vortexTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		vortexCheckAuth(t, r)
		q := r.URL.Query()
		if r.URL.Path != vortexOffersPath || q.Get("page") != strconv.Itoa(calls) || q.Get("limit") != "100" {
			t.Errorf("url %s", r.URL.String())
		}
		if calls == 1 {
			vortexWrite(w, `{"items":[{"id":4,"title":"Alpha","status":"Active","category":"x","paymentModel":"CPA","accessLevel":"Public","photo":null,"trackingDomain":"t.example","description":"d","trafficSources":[],"caps":{"global":null,"personal":[]},"payments":{"general":[]},"landings":[]}],"meta":{"total":2,"page":1,"limit":100,"totalPages":2,"hasNext":true,"hasPrevious":false}}`)
			return
		}
		vortexWrite(w, `{"items":[{"id":5,"title":"Beta","status":"Paused"}],"meta":{"total":2,"page":2,"limit":100,"totalPages":2,"hasNext":false,"hasPrevious":true}}`)
	})
	rows, err := d.FetchOffers(context.Background(), vortexCreds)
	if err != nil || calls != 2 || len(rows) != 2 || rows[0].ID != 4 || rows[0].Title != "Alpha" || rows[0].Status != "Active" || rows[1].ID != 5 || rows[1].Status != "Paused" {
		t.Fatalf("calls %d rows %+v err %v", calls, rows, err)
	}
}

// TestVortexOffersPageLimit checks that an endless list is an error and no rows are returned.
func TestVortexOffersPageLimit(t *testing.T) {
	calls := 0
	d := vortexTestServer(t, func(w http.ResponseWriter, _ *http.Request) {
		calls++
		vortexWrite(w, `{"items":[{"id":1,"title":"A","status":"Active"}],"meta":{"total":1,"page":1,"limit":100,"totalPages":99,"hasNext":true,"hasPrevious":false}}`)
	})
	rows, err := d.FetchOffers(context.Background(), vortexCreds)
	if err == nil || rows != nil || calls != vortexMaxPages || strings.Contains(err.Error(), vortexTestKey) {
		t.Fatalf("calls %d rows %v err %v", calls, rows, err)
	}
}

// TestVortexOffersFormat checks that an offer without a numeric id is ErrFormat.
func TestVortexOffersFormat(t *testing.T) {
	d := vortexTestServer(t, func(w http.ResponseWriter, _ *http.Request) {
		vortexWrite(w, `{"items":[{"title":"No id","status":"Active"}],"meta":{"hasNext":false}}`)
	})
	if _, err := d.FetchOffers(context.Background(), vortexCreds); !errors.Is(err, ErrFormat) {
		t.Fatalf("err %v", err)
	}
}

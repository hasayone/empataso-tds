package admin

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const alanbaseTestKey = "em_example_alanbase_key"

var alanbaseCreds = Creds{Token: alanbaseTestKey, Login: "em_example_alanbase_login", BaseURL: "https://cabinet.example"}

func alanbaseTestServer(t *testing.T, h http.HandlerFunc) alanbaseDriver {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return alanbaseDriver{base: srv.URL}
}

func alanbaseWrite(w http.ResponseWriter, body string) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = io.WriteString(w, body)
}

func alanbaseSeen(t *testing.T, r *http.Request) {
	t.Helper()
	blob := r.URL.String()
	if strings.Contains(blob, alanbaseTestKey) || strings.Contains(blob, "em_example_alanbase_login") {
		t.Errorf("secret left the header: %s", blob)
	}
	if r.Header.Get("API-KEY") != alanbaseTestKey {
		t.Errorf("API-KEY %q", r.Header.Get("API-KEY"))
	}
}

func TestAlanbaseSpecAndOrigin(t *testing.T) {
	d, ok := driverByID(alanbaseID)
	if !ok {
		t.Fatal("alanbase is not registered")
	}
	spec := d.Spec()
	if spec.Title != "Alanbase" || spec.Auth != AuthHeader || spec.NeedsLogin || spec.Balance || !spec.Stats || !spec.Conversions || !spec.Offers ||
		len(spec.Sites) != 1 || spec.Sites[0].ID != "fcp-latam" || spec.Sites[0].Host != "firstclasspartners.api.alanbase.com" || spec.BaseURLMode != baseURLOptional {
		t.Fatalf("spec %+v", spec)
	}
	scheme, host, err := (alanbaseDriver{}).origin(Creds{BaseURL: "https://Partner.Example/"})
	if err != nil || scheme != "https" || host != "partner.example" {
		t.Fatalf("origin %s %s %v", scheme, host, err)
	}
	scheme, host, err = (alanbaseDriver{}).origin(Creds{Site: "fcp-latam"})
	if err != nil || scheme != "https" || host != "firstclasspartners.api.alanbase.com" {
		t.Fatalf("site origin %s %s %v", scheme, host, err)
	}
	scheme, host, err = (alanbaseDriver{}).origin(Creds{BaseURL: "https://FirstClassPartners.Partner.Alanbase.com"})
	if err != nil || scheme != "https" || host != "firstclasspartners.api.alanbase.com" {
		t.Fatalf("panel origin %s %s %v", scheme, host, err)
	}
	if _, err = (alanbaseDriver{}).FetchBalance(context.Background(), alanbaseCreds); !errors.Is(err, ErrNoMethod) {
		t.Fatalf("balance %v", err)
	}
	if _, err = (alanbaseDriver{}).FetchStats(context.Background(), Creds{Token: alanbaseTestKey}, time.Now(), time.Now()); err == nil || strings.Contains(err.Error(), alanbaseTestKey) {
		t.Fatalf("missing origin %v", err)
	}
}

func TestAlanbaseStatsConversionsOffers(t *testing.T) {
	d := alanbaseTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		alanbaseSeen(t, r)
		q := r.URL.Query()
		if r.Method != http.MethodGet || q.Get("page") != "1" {
			t.Errorf("request %s %s", r.Method, r.URL.String())
		}
		switch r.URL.Path {
		case alanbaseStatsPath:
			if q.Get("group_by") != "day" || q.Get("timezone") != "UTC" || q.Get("currency_code") != "USD" ||
				q.Get("date_from") != "2026-01-01 00:00" || q.Get("date_to") != "2026-01-03 23:59" || q.Get("per_page") != "500" {
				t.Errorf("stats query %s", r.URL.RawQuery)
			}
			alanbaseWrite(w, `{"data":[{"group_fields":[{"group_field":"day","id":"2026-01-01","label":"2026-01-01"}],"click_count":4,"click_unique_count":2,"conversions":{"confirmed":{"count":1,"payout":12.5},"pending":{"payout":1},"total":{"payout":13.5}}}]}`)
		case alanbaseConversionsPath:
			if q.Get("date_from") != "2026-01-01 00:00:00" || q.Get("date_to") != "2026-01-03 23:59:59" || q.Get("currency_code") != "" {
				t.Errorf("conversions query %s", r.URL.RawQuery)
			}
			alanbaseWrite(w, `{"data":[{"conversion_id":"c1","status":"CONFIRMED","conversion_datetime":"2026-01-01 01:02:03","payout":9,"payout_currency":"EUR","click_id":"ck","country":"DE","goal":{"key":"reg","name":"Registration"},"offer":{"id":7,"name":"Demo"},"partner":{"email":"hidden@example"}}],"meta":{"last_page":1}}`)
		case alanbaseOffersPath:
			alanbaseWrite(w, `{"data":[{"id":7,"name":"Demo","is_avaliable":true,"descriptions":[{"description":"<p>x</p>"}]}],"meta":{"last_page":1}}`)
		default:
			t.Errorf("path %s", r.URL.Path)
			http.NotFound(w, r)
		}
	})
	from := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	to := time.Date(2026, 1, 3, 0, 0, 0, 0, time.UTC)
	rows, err := d.FetchStats(context.Background(), alanbaseCreds, from, to)
	if err != nil || len(rows) != 1 || rows[0].Date != "2026-01-01" || rows[0].Currency != "USD" || rows[0].Profit != "12.5" || rows[0].Extra["clicks"] != "4" || rows[0].Extra["pending_payout"] != "1" {
		t.Fatalf("stats %+v err %v", rows, err)
	}
	convs, err := d.FetchConversions(context.Background(), alanbaseCreds, from, to)
	if err != nil || len(convs) != 1 || convs[0].ID != "c1" || convs[0].Currency != "EUR" || convs[0].Payouts != "9" || convs[0].Goal != "reg" || convs[0].OfferID != "7" || convs[0].OfferTitle != "Demo" || convs[0].ClickID != "ck" {
		t.Fatalf("conversions %+v err %v", convs, err)
	}
	offers, err := d.FetchOffers(context.Background(), alanbaseCreds)
	if err != nil || len(offers) != 1 || offers[0].ID != 7 || offers[0].Title != "Demo" || offers[0].Status != "available" {
		t.Fatalf("offers %+v err %v", offers, err)
	}
}

func TestAlanbaseFormatAndAuth(t *testing.T) {
	d := alanbaseTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		alanbaseSeen(t, r)
		if r.URL.Path == alanbaseOffersPath {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		alanbaseWrite(w, `{"meta":{}}`)
	})
	if _, err := d.FetchStats(context.Background(), alanbaseCreds, time.Now(), time.Now()); !errors.Is(err, ErrFormat) {
		t.Fatalf("format %v", err)
	}
	if _, err := d.FetchOffers(context.Background(), alanbaseCreds); !errors.Is(err, ErrPartnerAuth) || strings.Contains(err.Error(), alanbaseTestKey) {
		t.Fatalf("auth %v", err)
	}
	if _, err := (alanbaseDriver{}).FetchOffers(context.Background(), Creds{BaseURL: "https://cabinet.example"}); err == nil {
		t.Fatal("empty key was accepted")
	}
}

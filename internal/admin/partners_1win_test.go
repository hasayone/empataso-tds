package admin

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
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
}

func TestWinLinks(t *testing.T) {
	d := winTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		winSeen(t, r)
		if r.Method != http.MethodGet || r.URL.Path != winLinksPath || r.URL.Query().Get("p") != "1" || r.URL.Query().Get("rowa") != "100" {
			t.Errorf("request %s %s", r.Method, r.URL.String())
		}
		winWrite(w, `{"links":[{"id":7,"link":"https://track.example/hidden","link_name":"Demo","is_cpa":true,"direct_link":null}],"total":1}`)
	})
	rows, err := d.FetchOffers(context.Background(), winCreds)
	if err != nil || len(rows) != 1 || rows[0].ID != 7 || rows[0].Title != "Demo" || rows[0].Status != "cpa" || strings.Contains(rows[0].Title, "hidden") {
		t.Fatalf("links %+v err %v", rows, err)
	}
}

func TestWinLinksPages(t *testing.T) {
	var page1 strings.Builder
	page1.WriteString(`{"links":[`)
	for i := 1; i <= winLinksPage; i++ {
		if i > 1 {
			page1.WriteByte(',')
		}
		page1.WriteString(`{"id":` + strconv.Itoa(i) + `,"link":"https://track.example/hidden","link_name":"L","is_cpa":true}`)
	}
	page1.WriteString(`],"total":` + strconv.Itoa(winLinksPage+1) + `}`)
	d := winTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		winSeen(t, r)
		switch r.URL.Query().Get("p") {
		case "1":
			winWrite(w, page1.String())
		case "2":
			winWrite(w, `{"links":[{"id":101,"link_name":"Tail","is_cpa":false}],"total":101}`)
		default:
			t.Errorf("page %s", r.URL.Query().Get("p"))
		}
	})
	rows, err := d.FetchOffers(context.Background(), winCreds)
	if err != nil || len(rows) != winLinksPage+1 || rows[0].Title != "L" || rows[0].Status != "cpa" || strings.Contains(rows[0].Title, "hidden") || rows[winLinksPage].ID != 101 || rows[winLinksPage].Status != "" {
		t.Fatalf("pages %d err %v", len(rows), err)
	}
}

func TestWinLinksEmptyAndPages(t *testing.T) {
	pages := 0
	d := winTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		winSeen(t, r)
		pages++
		if r.URL.Query().Get("p") == "1" && pages == 1 {
			winWrite(w, `{"links":[],"total":0}`)
			return
		}
		t.Errorf("extra page %s", r.URL.RawQuery)
	})
	rows, err := d.FetchOffers(context.Background(), winCreds)
	if err != nil || len(rows) != 0 || pages != 1 {
		t.Fatalf("empty %+v err %v pages %d", rows, err, pages)
	}
}

func TestWinStats(t *testing.T) {
	from := time.Date(2026, 1, 1, 15, 0, 0, 0, time.UTC)
	to := time.Date(2026, 1, 3, 0, 0, 0, 0, time.UTC)
	d := winTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		winSeen(t, r)
		if r.Method != http.MethodPost || r.URL.Path != winStatsPath || r.URL.RawQuery != "" {
			t.Errorf("request %s %s", r.Method, r.URL.String())
		}
		raw, _ := io.ReadAll(r.Body)
		var body map[string]int64
		if json.Unmarshal(raw, &body) != nil || body["dateFrom"] != from.UTC().Truncate(24*time.Hour).UnixMilli() ||
			body["dateTo"] != to.UTC().Truncate(24*time.Hour).Add(24*time.Hour-time.Millisecond).UnixMilli() {
			t.Errorf("body %s", raw)
		}
		winWrite(w, `{"error":false,"days":[{"date":"2026-01-01","visits":4,"regs":2,"new_deposit":1,"profit_total_sum":12.5,"cpa_profit":3,"rs_profit":9.5,"epc":1}]}`)
	})
	rows, err := d.FetchStats(context.Background(), winCreds, from, to)
	if err != nil || len(rows) != 1 || rows[0].Date != "2026-01-01" || rows[0].Currency != "" || rows[0].Profit != "12.5" ||
		rows[0].Extra["visits"] != "4" || rows[0].Extra["regs"] != "2" || rows[0].Extra["cpa_profit"] != "3" || rows[0].Extra["rs_profit"] != "9.5" || rows[0].Extra["epc"] != "" {
		t.Fatalf("stats %+v err %v", rows, err)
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
}

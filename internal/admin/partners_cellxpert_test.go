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

const (
	cellxpertTestKey   = "em_example_cellxpert_key"
	cellxpertTestLogin = "em_example_cellxpert_login"
)

var cellxpertCreds = Creds{Token: cellxpertTestKey, Login: cellxpertTestLogin, BaseURL: "https://track.example"}

func cellxpertTestServer(t *testing.T, h http.HandlerFunc) cellxpertDriver {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return cellxpertDriver{base: srv.URL}
}

func cellxpertWrite(w http.ResponseWriter, body string) {
	w.Header().Set("Content-Type", "application/xml")
	_, _ = io.WriteString(w, body)
}

func cellxpertSeen(t *testing.T, r *http.Request) {
	t.Helper()
	if strings.Contains(r.URL.RawQuery, cellxpertTestKey) || strings.Contains(r.URL.RawQuery, cellxpertTestLogin) {
		t.Errorf("secret in the query: %s", r.URL.RawQuery)
	}
	if r.Header.Get("x-api-key") != cellxpertTestKey || r.Header.Get("affiliateid") != cellxpertTestLogin {
		t.Errorf("headers key %q login %q", r.Header.Get("x-api-key"), r.Header.Get("affiliateid"))
	}
}

func TestCellxpertSpecAndOrigin(t *testing.T) {
	d, ok := driverByID(cellxpertID)
	if !ok {
		t.Fatal("cellxpert is not registered")
	}
	spec := d.Spec()
	if !spec.NeedsLogin || spec.Auth != AuthHeader || spec.Balance || !spec.Stats || !spec.Conversions || spec.Offers || len(spec.Sites) != 2 || spec.BaseURLMode != baseURLOptional || spec.Sites[0].Host != "track.coolaffs.com" || spec.Sites[1].Host != "go.firstclass-partners.com" {
		t.Fatalf("spec %+v", spec)
	}
	if _, ok := d.(OffersDriver); ok {
		t.Fatal("cellxpert offers a method the collection does not have")
	}
	scheme, host, err := (cellxpertDriver{}).origin(Creds{BaseURL: "https://Track.Example.com/"})
	if err != nil || scheme != "https" || host != "track.example.com" {
		t.Fatalf("origin %s %s %v", scheme, host, err)
	}
	hits := 0
	if _, err = (cellxpertDriver{}).FetchStats(context.Background(), Creds{Token: cellxpertTestKey, Login: cellxpertTestLogin}, time.Now(), time.Now()); err == nil || hits != 0 {
		t.Fatalf("missing origin err %v", err)
	}
	if _, err = (cellxpertDriver{}).FetchBalance(context.Background(), cellxpertCreds); !errors.Is(err, ErrNoMethod) {
		t.Fatalf("balance %v", err)
	}
}

func TestCellxpertStatsAndConversions(t *testing.T) {
	var commands []string
	d := cellxpertTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		cellxpertSeen(t, r)
		if r.Method != http.MethodGet || r.URL.Path != "/api/" {
			t.Errorf("request %s %s", r.Method, r.URL.Path)
		}
		q := r.URL.Query()
		commands = append(commands, q.Get("command"))
		switch q.Get("command") {
		case cellxpertCmdMedia:
			if q.Get("Day") != "1" || q.Get("json") != "" || q.Get("fromdate") != "2026-01-01" || q.Get("todate") != "2026-01-02" {
				t.Errorf("media %s", r.URL.RawQuery)
			}
			cellxpertWrite(w, `<ResultSet><row><Day>2026/01/01</Day><Brand>demo</Brand><Commission>12.5</Commission><Visitors>3</Visitors><FTD>1</FTD></row></ResultSet>`)
		case cellxpertCmdCommissions:
			if q.Get("json") != "" {
				t.Errorf("commissions json %s", r.URL.RawQuery)
			}
			cellxpertWrite(w, `<?xml version="1.0"?><ResultSet><Commission><id>91</id><CommissionType>CPA</CommissionType><Commission>4</Commission><created>2026-01-01</created><TrackingCode>click-1</TrackingCode></Commission></ResultSet>`)
		case cellxpertCmdRegistrations:
			if q.Get("json") != "1" {
				t.Errorf("registrations %s", r.URL.RawQuery)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"registrations":[{"User_ID":"u-1","Registration_Date":"2026-01-02","Tracking_Code":"click-2","Status":"New","Country":"DE","Commission":0}]}`)
		default:
			t.Errorf("command %q", q.Get("command"))
			http.Error(w, "no", http.StatusBadRequest)
		}
	})
	from := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	to := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	rows, err := d.FetchStats(context.Background(), cellxpertCreds, from, to)
	if err != nil || len(rows) != 1 || rows[0].Date != "2026/01/01" || rows[0].Profit != "12.5" || rows[0].Extra["Visitors"] != "3" || rows[0].Extra["FTD"] != "1" || rows[0].Extra["Commission"] != "" {
		t.Fatalf("stats %+v err %v", rows, err)
	}
	convs, err := d.FetchConversions(context.Background(), cellxpertCreds, from, to)
	if err != nil || len(convs) != 2 {
		t.Fatalf("conversions %+v err %v", convs, err)
	}
	if convs[0].ID != "91" || convs[0].Payouts != "4" || convs[0].Goal != "CPA" || convs[0].ClickID != "click-1" {
		t.Fatalf("commission %+v", convs[0])
	}
	if convs[1].ID != "u-1" || convs[1].Goal != "registration" || convs[1].Country != "DE" || convs[1].ClickID != "click-2" {
		t.Fatalf("registration %+v", convs[1])
	}
	if strings.Join(commands, ",") != "mediareport,commissions,registrations" {
		t.Fatalf("commands %v", commands)
	}
}

func TestCellxpertAuthAndEmptyKey(t *testing.T) {
	hits := 0
	d := cellxpertTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		hits++
		cellxpertSeen(t, r)
		_, _ = io.WriteString(w, "Bad Authentication Key")
	})
	now := time.Now()
	if _, err := d.FetchStats(context.Background(), cellxpertCreds, now, now); !errors.Is(err, ErrPartnerAuth) || hits != 1 {
		t.Fatalf("auth err %v hits %d", err, hits)
	}
	if _, err := d.FetchConversions(context.Background(), Creds{Login: cellxpertTestLogin}, now, now); err == nil || hits != 1 {
		t.Fatalf("empty key err %v hits %d", err, hits)
	}
	if _, err := d.FetchStats(context.Background(), Creds{Token: cellxpertTestKey}, now, now); err == nil || hits != 1 || strings.Contains(err.Error(), cellxpertTestKey) {
		t.Fatalf("empty login err %v", err)
	}
}

func TestCellxpertChunksAndFormat(t *testing.T) {
	var froms []string
	d := cellxpertTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		froms = append(froms, r.URL.Query().Get("fromdate")+".."+r.URL.Query().Get("todate"))
		cellxpertWrite(w, `<ResultSet></ResultSet>`)
	})
	from := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	to := from.AddDate(0, 0, 40)
	rows, err := d.FetchStats(context.Background(), cellxpertCreds, from, to)
	if err != nil || len(rows) != 0 || len(froms) != 2 || froms[0] != "2026-01-01..2026-01-31" || froms[1] != "2026-02-01..2026-02-10" {
		t.Fatalf("chunks %v rows %d err %v", froms, len(rows), err)
	}
	bad := cellxpertTestServer(t, func(w http.ResponseWriter, _ *http.Request) {
		cellxpertWrite(w, `<ResultSet><row><Day>2026/01/01</Day></row></ResultSet>`)
	})
	if _, err := bad.FetchStats(context.Background(), cellxpertCreds, from, from); !errors.Is(err, ErrFormat) {
		t.Fatalf("format %v", err)
	}
}

package admin

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

const (
	cellxpertTestKey   = "em_example_cellxpert_key"
	cellxpertTestLogin = "10001"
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

func TestCellxpertInvalidAffiliateID(t *testing.T) {
	d := cellxpertTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		cellxpertSeen(t, r)
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, "Invalid Affiliate Id")
	})
	now := time.Now()
	_, err := d.FetchStats(context.Background(), cellxpertCreds, now, now)
	if err == nil || errors.Is(err, ErrFormat) || errors.Is(err, ErrPartnerAuth) || !strings.Contains(err.Error(), "invalid affiliate id") || strings.Contains(err.Error(), cellxpertTestKey) || strings.Contains(err.Error(), cellxpertTestLogin) {
		t.Fatalf("stats %v", err)
	}
	_, err = d.FetchConversions(context.Background(), cellxpertCreds, now, now)
	if err == nil || errors.Is(err, ErrFormat) || strings.Contains(err.Error(), cellxpertTestKey) || strings.Contains(err.Error(), cellxpertTestLogin) {
		t.Fatalf("conversions %v", err)
	}
	rec := httptest.NewRecorder()
	partnerFail(rec, &Server{}, "71", partnerSettings{DriverID: cellxpertID, Token: cellxpertTestKey}, err)
	if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), "invalid_affiliate_id") || strings.Contains(rec.Body.String(), "format") || strings.Contains(rec.Body.String(), cellxpertTestKey) {
		t.Fatalf("affiliate http %d %s", rec.Code, rec.Body.String())
	}
	rows, err := parseCellxpertRegistrations([]byte(`{"registrations":null}`))
	if err != nil || len(rows) != 0 {
		t.Fatalf("null registrations %+v %v", rows, err)
	}
	doc := `<ResultSet xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance"><row><Day>2026/01/02</Day><Brand>demo</Brand><Impressions>0</Impressions><Visitors>1</Visitors><Commission>90</Commission></row></ResultSet>`
	stats, err := parseCellxpertMedia([]byte(doc))
	if err != nil || len(stats) != 1 || stats[0].Date != "2026/01/02" || stats[0].Profit != "90" || stats[0].Extra["Visitors"] != "1" {
		t.Fatalf("doc media %+v %v", stats, err)
	}
}

func TestCellxpertIPNotAuthenticated(t *testing.T) {
	d := cellxpertTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		cellxpertSeen(t, r)
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, "IP Not Authenticated: 203.0.113.10")
	})
	now := time.Now()
	_, err := d.FetchStats(context.Background(), cellxpertCreds, now, now)
	if err == nil || errors.Is(err, ErrFormat) || errors.Is(err, ErrPartnerAuth) || !strings.Contains(err.Error(), "ip not authenticated") || strings.Contains(err.Error(), "203.0.113.10") || strings.Contains(err.Error(), cellxpertTestKey) {
		t.Fatalf("stats %v", err)
	}
	_, err = d.FetchConversions(context.Background(), cellxpertCreds, now, now)
	if err == nil || errors.Is(err, ErrFormat) || strings.Contains(err.Error(), "203.0.113.10") {
		t.Fatalf("conversions %v", err)
	}
	rec := httptest.NewRecorder()
	partnerFail(rec, &Server{}, "71", partnerSettings{DriverID: cellxpertID, Token: cellxpertTestKey}, err)
	if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), "ip_not_authenticated") || !strings.Contains(rec.Body.String(), "203.0.113.10") || strings.Contains(rec.Body.String(), cellxpertTestKey) || strings.Contains(rec.Body.String(), "format") {
		t.Fatalf("ip http %d %s", rec.Code, rec.Body.String())
	}
}

func TestCellxpertNumericLoginAndEmptyRegistrations(t *testing.T) {
	hits := 0
	d := cellxpertTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		hits++
		if r.Header.Get("affiliateid") != "10001" || strings.Contains(r.URL.RawQuery, "10001") || strings.Contains(r.URL.RawQuery, cellxpertTestKey) {
			t.Errorf("affiliate header or query %s", r.URL.RawQuery)
		}
		switch r.URL.Query().Get("command") {
		case cellxpertCmdMedia:
			cellxpertWrite(w, `<ResultSet><row><Day>2026/12/01</Day><Impressions>2</Impressions><Unique_Visitors>1</Unique_Visitors><Registrations>4</Registrations><QFTD>0</QFTD><Commission>3</Commission></row></ResultSet>`)
		case cellxpertCmdCommissions:
			cellxpertWrite(w, `<ResultSet><Commission><id>7</id><TraderId>42</TraderId><afp></afp><TrackingCode>c</TrackingCode><CommissionType>CPA</CommissionType><Commission>5</Commission></Commission></ResultSet>`)
		default:
			cellxpertWrite(w, `{"registrations":[{"User_ID":"u1","Status":"active","Registration_Date":"2026-12-01","Commission":"1.5","Country":"BR","Tracking_Code":"sub","Position_Count":"2","PL":"3.25","Net_PL":"1","Deposits":"10","Deposit_Count":"4"}]}`)
		}
	})
	now := time.Now()
	letters := Creds{Token: cellxpertTestKey, Login: "notanumber", BaseURL: "https://track.example"}
	_, err := d.FetchStats(context.Background(), letters, now, now)
	if err == nil || errors.Is(err, ErrFormat) || hits != 0 || !strings.Contains(err.Error(), "affiliate id must be numeric") || strings.Contains(err.Error(), cellxpertTestKey) {
		t.Fatalf("letters %v hits %d", err, hits)
	}
	rec := httptest.NewRecorder()
	partnerFail(rec, &Server{}, "71", partnerSettings{DriverID: cellxpertID, Token: cellxpertTestKey}, err)
	if !strings.Contains(rec.Body.String(), "affiliate_id_numeric") || strings.Contains(rec.Body.String(), "format") {
		t.Fatalf("numeric http %s", rec.Body.String())
	}
	num := Creds{Token: cellxpertTestKey, Login: "10001", BaseURL: "https://track.example"}
	rows, err := d.FetchStats(context.Background(), num, now, now)
	if err != nil || len(rows) != 1 || rows[0].Profit != "3" || rows[0].Extra["Unique_Visitors"] != "1" || rows[0].Extra["QFTD"] != "0" || rows[0].Extra["Registrations"] != "4" {
		t.Fatalf("media %+v %v", rows, err)
	}
	convs, err := d.FetchConversions(context.Background(), num, now, now)
	if err != nil || len(convs) != 2 || convs[0].ID != "7" || convs[0].Payouts != "5" || convs[0].Extra["TraderId"] != "42" {
		t.Fatalf("conversions %+v %v", convs, err)
	}
	reg := convs[1]
	if reg.ID != "u1" || reg.Goal != "registration" || reg.Extra["Position_Count"] != "2" || reg.Extra["PL"] != "3.25" || reg.Extra["Deposit_Count"] != "4" || reg.Extra["Deposits"] != "10" {
		t.Fatalf("registration %+v", reg)
	}
	hidden := stripConvMoney([]ConversionRow{reg})
	if hidden[0].Payouts != "" || hidden[0].Extra["PL"] != "" || hidden[0].Extra["Deposits"] != "" || hidden[0].Extra["Position_Count"] != "2" || hidden[0].Extra["Deposit_Count"] != "4" {
		t.Fatalf("hidden %+v", hidden[0])
	}
	empty, err := parseCellxpertRegistrations(nil)
	if err != nil || len(empty) != 0 {
		t.Fatalf("empty registrations %+v %v", empty, err)
	}
	flag := cellxpertLoginNumeric(cellxpertID, "notanumber")
	if flag == nil || *flag {
		t.Fatalf("flag %v", flag)
	}
	if cellxpertLoginNumeric("growe", "12") != nil {
		t.Fatal("other engine")
	}
	html, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	page := string(html)
	for _, needle := range []string{"pt.cx.ip", "pt.cx.ip.known", "pt.cx.login", "data-pt-cx", "affiliate_id_numeric"} {
		if !strings.Contains(page, needle) {
			t.Fatalf("missing %s", needle)
		}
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

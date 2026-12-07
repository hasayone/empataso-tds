package admin

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hasayone/empataso-tds/internal/config"
)

const lgamingTestKey = "em_example_lgaming_key"

var lgamingCreds = Creds{Token: lgamingTestKey, Login: "em_example_lgaming_login", Site: "lgaming"}

func lgamingTestServer(t *testing.T, h http.HandlerFunc) lgamingDriver {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return lgamingDriver{base: srv.URL}
}

func lgamingSeen(t *testing.T, r *http.Request) {
	t.Helper()
	blob := r.URL.String() + " " + r.Header.Get("Authorization") + " " + r.Header.Get("token")
	if strings.Contains(blob, lgamingTestKey) && !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
		t.Errorf("key left the bearer header: %s", r.URL.String())
	}
	if strings.Contains(r.URL.String(), lgamingTestKey) || strings.Contains(r.URL.String(), "em_example_lgaming_login") {
		t.Errorf("secret in the URL: %s", r.URL.Path)
	}
	if r.Header.Get("Authorization") != "Bearer "+lgamingTestKey {
		t.Errorf("authorization %q", r.Header.Get("Authorization"))
	}
	if strings.Contains(blob, "em_example_lgaming_login") {
		t.Errorf("login was sent")
	}
}

func TestLgamingSpecAndBalance(t *testing.T) {
	if lgamingHost != "lgdevunlock.com" || strings.Contains(lgamingHost, "/") || strings.Contains(lgamingHost, "://") {
		t.Fatalf("host %q", lgamingHost)
	}
	d, ok := driverByID(lgamingID)
	if !ok {
		t.Fatal("LGaming is not registered")
	}
	spec := d.Spec()
	if spec.Title != "LGaming" || spec.Auth != AuthHeader || spec.NeedsLogin || spec.Balance || !spec.Stats || spec.Conversions || spec.Offers ||
		spec.BaseURLMode != "" || len(spec.Sites) != 1 || spec.Sites[0].ID != "lgaming" || spec.Sites[0].Title != "Lgaming.com" || spec.Sites[0].Host != "lgdevunlock.com" {
		t.Fatalf("spec %+v", spec)
	}
	if _, ok := d.(StatsSliceDriver); ok {
		t.Fatal("LGaming offers slices the API does not have")
	}
	if _, ok := d.(ConversionsDriver); ok {
		t.Fatal("LGaming offers conversions the API does not have")
	}
	if _, ok := d.(OffersDriver); ok {
		t.Fatal("LGaming offers an offer list the API does not have")
	}
	hits := 0
	srv := lgamingTestServer(t, func(http.ResponseWriter, *http.Request) { hits++ })
	if _, err := srv.FetchBalance(context.Background(), lgamingCreds); !errors.Is(err, ErrNoMethod) || hits != 0 {
		t.Fatalf("balance %v hits %d", err, hits)
	}
	day := time.Date(2026, 12, 5, 15, 0, 0, 0, time.UTC)
	if _, err := srv.FetchStats(context.Background(), Creds{Site: "lgaming"}, day, day); err == nil || strings.Contains(err.Error(), lgamingTestKey) || hits != 0 {
		t.Fatalf("empty key %v hits %d", err, hits)
	}
	if _, err := (lgamingDriver{}).FetchStats(context.Background(), Creds{Token: lgamingTestKey}, day, day); err == nil || strings.Contains(err.Error(), lgamingTestKey) {
		t.Fatalf("missing site %v", err)
	}
	if _, err := srv.FetchStats(context.Background(), lgamingCreds, day, day.AddDate(0, 0, partnersStatsMaxDays+1)); err == nil || hits != 0 {
		t.Fatalf("long period %v hits %d", err, hits)
	}
}

func TestLgamingStatsWrapped(t *testing.T) {
	d := lgamingTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		lgamingSeen(t, r)
		if r.Method != http.MethodGet || r.URL.Path != lgamingStatsPath {
			t.Errorf("request %s %s", r.Method, r.URL.Path)
		}
		q := r.URL.Query()
		if q.Get("sortOrder") != "DESC" || q.Get("sortField") != "groupType" || q.Get("groupType") != "dateDay" ||
			q.Get("dateFrom") != "2026-12-05" || q.Get("dateTo") != "2026-12-05" || q.Get("page") != "1" || q.Get("perPage") != "100" {
			t.Errorf("query %s", r.URL.RawQuery)
		}
		if r.Header.Get("Accept") != "application/json" || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("accept %q content-type %q", r.Header.Get("Accept"), r.Header.Get("Content-Type"))
		}
		_, _ = io.WriteString(w, `{
			"data": [{
				"id": "row-1",
				"groupType": "day",
				"unique": 1547,
				"uniqueToRegs": "18.5%",
				"registrations": 287,
				"regsToDeposits": "12.8%",
				"totalDeposits": "542.3",
				"epc": "3.51",
				"approvedDeposits": 23,
				"pendingDeposits": 7,
				"declinedDeposits": 4
			}],
			"total": 1,
			"page": 1,
			"perPage": 10
		}`)
	})
	day := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)
	rows, err := d.FetchStats(context.Background(), lgamingCreds, day, day)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatalf("rows %d", len(rows))
	}
	row := rows[0]
	if row.Date != "day" || row.Currency != "" || row.Profit != "" {
		t.Fatalf("row %+v", row)
	}
	if _, ok := row.Extra["id"]; ok {
		t.Fatal("row id was copied")
	}
	if row.Extra["unique"] != "1547" || row.Extra["registrations"] != "287" || row.Extra["approvedDeposits"] != "23" ||
		row.Extra["pendingDeposits"] != "7" || row.Extra["declinedDeposits"] != "4" {
		t.Fatalf("counts %+v", row.Extra)
	}
	if row.Extra["uniqueToRegs"] != "18.5%" || row.Extra["regsToDeposits"] != "12.8%" {
		t.Fatalf("rates %+v", row.Extra)
	}
	if row.Extra["totalDeposits"] != "542.30" || row.Extra["epc"] != "3.51" {
		t.Fatalf("money %+v", row.Extra)
	}
}

func TestLgamingStatsArrayAndEmpty(t *testing.T) {
	var calls int
	d := lgamingTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		lgamingSeen(t, r)
		calls++
		if calls == 1 {
			_, _ = io.WriteString(w, `[{"id":"a","groupType":"2026-12-05","unique":1,"totalDeposits":"10","epc":"0.1"}]`)
			return
		}
		t.Errorf("second call %s", r.URL.RawQuery)
	})
	day := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)
	rows, err := d.FetchStats(context.Background(), lgamingCreds, day, day)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Date != "2026-12-05" || rows[0].Extra["totalDeposits"] != "10.00" || rows[0].Extra["epc"] != "0.10" || rows[0].Extra["unique"] != "1" {
		t.Fatalf("rows %+v", rows)
	}
	empty := lgamingTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		lgamingSeen(t, r)
		_, _ = io.WriteString(w, `{"data":[],"total":0,"page":1,"perPage":100}`)
	})
	rows, err = empty.FetchStats(context.Background(), lgamingCreds, day, day)
	if err != nil || len(rows) != 0 {
		t.Fatalf("empty %+v %v", rows, err)
	}
}

func TestLgamingStatsPages(t *testing.T) {
	d := lgamingTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		lgamingSeen(t, r)
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		type item struct {
			ID            string `json:"id"`
			GroupType     string `json:"groupType"`
			Unique        int    `json:"unique"`
			TotalDeposits string `json:"totalDeposits"`
			EPC           string `json:"epc"`
		}
		var items []item
		switch page {
		case 1:
			items = make([]item, lgamingPerPage)
			for i := range items {
				items[i] = item{ID: "p1-" + strconv.Itoa(i), GroupType: "2026-12-05", Unique: i, TotalDeposits: "1.00", EPC: "0.00"}
			}
		case 2:
			items = []item{{ID: "p2-0", GroupType: "2026-12-04", Unique: 1, TotalDeposits: "2.5", EPC: "1"}}
		default:
			t.Errorf("page %d", page)
		}
		body, err := json.Marshal(map[string]any{"data": items, "total": lgamingPerPage + 1, "page": page, "perPage": lgamingPerPage})
		if err != nil {
			t.Errorf("marshal %v", err)
			return
		}
		_, _ = w.Write(body)
	})
	day := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)
	rows, err := d.FetchStats(context.Background(), lgamingCreds, day, day)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != lgamingPerPage+1 {
		t.Fatalf("rows %d", len(rows))
	}
	last := rows[len(rows)-1]
	if last.Date != "2026-12-04" || last.Extra["totalDeposits"] != "2.50" || last.Extra["epc"] != "1.00" {
		t.Fatalf("last %+v", last)
	}
}

func TestLgamingAuthAndFormat(t *testing.T) {
	day := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)
	auth := lgamingTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		lgamingSeen(t, r)
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"message":"`+lgamingTestKey+`"}`)
	})
	if _, err := auth.FetchStats(context.Background(), lgamingCreds, day, day); !errors.Is(err, ErrPartnerAuth) || strings.Contains(err.Error(), lgamingTestKey) {
		t.Fatalf("auth %v", err)
	}
	bad := lgamingTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		lgamingSeen(t, r)
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, lgamingTestKey)
	})
	if _, err := bad.FetchStats(context.Background(), lgamingCreds, day, day); err == nil || errors.Is(err, ErrPartnerAuth) || strings.Contains(err.Error(), lgamingTestKey) {
		t.Fatalf("http %v", err)
	}
	broken := lgamingTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		lgamingSeen(t, r)
		_, _ = io.WriteString(w, `{"data":[{"unique":1}]}`)
	})
	if _, err := broken.FetchStats(context.Background(), lgamingCreds, day, day); !errors.Is(err, ErrFormat) {
		t.Fatalf("format %v", err)
	}
	money := lgamingTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		lgamingSeen(t, r)
		_, _ = io.WriteString(w, `{"data":[{"groupType":"day","totalDeposits":"nope"}],"total":1}`)
	})
	if _, err := money.FetchStats(context.Background(), lgamingCreds, day, day); !errors.Is(err, ErrFormat) {
		t.Fatalf("money %v", err)
	}
}

// lgamingSeedKey stores set for network 1 and a snapshot whose week report is already today's,
// so partnerSyncOne does not start the seven-day statistics on top of the key probe.
func lgamingSeedKey(e partnersEnv, set partnerSettings) {
	e.s.partners.mu.Lock()
	e.s.partners.settings["1"] = set
	today := e.clock.now().UTC().Format("2006-01-02")
	e.s.partners.snaps["1"] = partnerSnap{WeekSynced: today, FetchedAt: e.clock.now(), Status: partnerOK}
	e.s.partners.mu.Unlock()
}

// lgamingStored reads the settings of network 1.
func lgamingStored(e partnersEnv) partnerSettings {
	e.s.partners.mu.RLock()
	defer e.s.partners.mu.RUnlock()
	return e.s.partners.settings["1"]
}

// TestLgamingKeyCheck covers the 30-day LGaming key probe inside the existing partner sync.
// A cabinet older than 30 days is requested once. A younger cabinet is not requested.
// HTTP 401 marks the cabinet, leaves the token, and the next sync does not call the API.
func TestLgamingKeyCheck(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	if !lgamingKeyDue(time.Time{}, false, now) {
		t.Fatal("a cabinet without a date must be due")
	}
	if !lgamingKeyDue(now.Add(-lgamingKeyMaxAge), false, now) || lgamingKeyDue(now.Add(-lgamingKeyMaxAge+time.Hour), false, now) {
		t.Fatal("the gap is 30 days")
	}
	if lgamingKeyDue(time.Time{}, true, now) || lgamingKeyDue(now.Add(-31*24*time.Hour), true, now) {
		t.Fatal("a refused key must not be due")
	}

	var hits atomic.Int32
	var refuse atomic.Bool
	e := newPartnersEnv(t)
	day := e.clock.now().UTC().Format("2006-01-02")
	d := lgamingTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		lgamingSeen(t, r)
		q := r.URL.Query()
		if r.URL.Path != lgamingStatsPath || q.Get("sortOrder") != "DESC" || q.Get("sortField") != "groupType" ||
			q.Get("groupType") != lgamingGroupDay || q.Get("dateFrom") != day || q.Get("dateTo") != day {
			t.Errorf("probe %s?%s", r.URL.Path, r.URL.RawQuery)
		}
		if r.Header.Get("Content-Type") != "application/json" || r.Header.Get("Accept") != "application/json" {
			t.Errorf("accept %q content-type %q", r.Header.Get("Accept"), r.Header.Get("Content-Type"))
		}
		if refuse.Load() {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = io.WriteString(w, `{"data":[],"total":0}`)
	})
	RegisterDriver(d)
	t.Cleanup(func() { RegisterDriver(lgamingDriver{}) })

	old := e.clock.now().Add(-31 * 24 * time.Hour)
	lgamingSeedKey(e, partnerSettings{DriverID: lgamingID, Site: "lgaming", Token: lgamingTestKey, KeyCheckedAt: old})
	e.s.partnerSyncOne(context.Background(), "1")
	if hits.Load() != 1 {
		t.Fatalf("old cabinet hits %d", hits.Load())
	}
	got := lgamingStored(e)
	if !got.KeyCheckedAt.Equal(e.clock.now()) || got.KeyExpired || got.Token != lgamingTestKey {
		t.Fatalf("checked %s expired %v token kept %v", got.KeyCheckedAt.Format(time.RFC3339), got.KeyExpired, got.Token == lgamingTestKey)
	}
	raw, err := os.ReadFile(filepath.Join(e.dir, "partners.json"))
	if err != nil {
		t.Fatal(err)
	}
	var file map[string]partnerSettings
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatal(err)
	}
	if file["1"].Token != lgamingTestKey || file["1"].KeyExpired || !file["1"].KeyCheckedAt.Equal(e.clock.now()) {
		t.Fatal("partners.json did not keep the token and the check time")
	}

	hits.Store(0)
	young := e.clock.now().Add(-29 * 24 * time.Hour)
	lgamingSeedKey(e, partnerSettings{DriverID: lgamingID, Site: "lgaming", Token: lgamingTestKey, KeyCheckedAt: young})
	e.s.partnerSyncOne(context.Background(), "1")
	if hits.Load() != 0 {
		t.Fatalf("young cabinet hits %d", hits.Load())
	}
	got = lgamingStored(e)
	if !got.KeyCheckedAt.Equal(young) || got.KeyExpired || got.Token != lgamingTestKey {
		t.Fatal("a young cabinet was changed")
	}

	hits.Store(0)
	lgamingSeedKey(e, partnerSettings{DriverID: lgamingID, Site: "lgaming", Token: lgamingTestKey})
	e.s.partnerSyncOne(context.Background(), "1")
	if hits.Load() != 1 || !lgamingStored(e).KeyCheckedAt.Equal(e.clock.now()) {
		t.Fatalf("cabinet without a date hits %d", hits.Load())
	}

	hits.Store(0)
	primary := e.clock.now().Add(-24 * time.Hour)
	lgamingSeedKey(e, partnerSettings{
		DriverID: lgamingID, Site: "lgaming", Token: lgamingTestKey, KeyCheckedAt: primary,
		Cabinets: []partnerCabinet{{ID: "c2", Token: lgamingTestKey, KeyCheckedAt: old}},
	})
	e.s.partnerSyncOne(context.Background(), "1")
	got = lgamingStored(e)
	if hits.Load() != 1 || !got.KeyCheckedAt.Equal(primary) || len(got.Cabinets) != 1 || !got.Cabinets[0].KeyCheckedAt.Equal(e.clock.now()) || got.Cabinets[0].KeyExpired {
		t.Fatalf("extra cabinet hits %d", hits.Load())
	}

	refuse.Store(true)
	hits.Store(0)
	lgamingSeedKey(e, partnerSettings{DriverID: lgamingID, Site: "lgaming", Token: lgamingTestKey, KeyCheckedAt: old})
	e.s.partnerSyncOne(context.Background(), "1")
	got = lgamingStored(e)
	if hits.Load() != 1 || !got.KeyExpired || got.Token != lgamingTestKey || !got.KeyCheckedAt.Equal(old) {
		t.Fatalf("401 expired %v token kept %v checked %s", got.KeyExpired, got.Token == lgamingTestKey, got.KeyCheckedAt.Format(time.RFC3339))
	}
	e.s.partners.mu.RLock()
	row := e.s.partnerRowFor(config.AffiliateNetwork{ID: "1", Name: "Q3.network"}, e.clock.now())
	snap := e.s.partners.snaps["1"]
	e.s.partners.mu.RUnlock()
	if !row.KeyExpired || !row.HasToken || snap.Status != partnerAuthError {
		t.Fatalf("row expired %v token %v status %s", row.KeyExpired, row.HasToken, snap.Status)
	}
	hits.Store(0)
	e.s.partnerSyncOne(context.Background(), "1")
	if hits.Load() != 0 || !lgamingStored(e).KeyExpired || lgamingStored(e).Token != lgamingTestKey {
		t.Fatalf("refused key was called again: %d", hits.Load())
	}

	hits.Store(0)
	if _, stop := e.s.lgamingRefreshKeys(context.Background(), "1", partnerSettings{DriverID: "1win", Token: lgamingTestKey}, d, e.clock.now(), partnerSnap{}); stop || hits.Load() != 0 {
		t.Fatal("another engine was probed")
	}

	cur := partnerSettings{DriverID: lgamingID, Site: "lgaming", Token: lgamingTestKey, KeyExpired: true, KeyCheckedAt: old}
	next, msg := mergePartner(cur, partnerPut{Token: "em_example_lgaming_new"})
	if msg != "" || next.KeyExpired || !next.KeyCheckedAt.IsZero() || next.Token != "em_example_lgaming_new" {
		t.Fatalf("new key did not clear the mark: %s", msg)
	}
	kept, msg := mergePartner(cur, partnerPut{Token: ""})
	if msg != "" || !kept.KeyExpired || kept.Token != lgamingTestKey {
		t.Fatalf("keeping the key cleared the mark: %s", msg)
	}
}

// lgamingStubJWT is a fake three-segment key longer than a short partner key.
// It is not a cabinet token.
func lgamingStubJWT() string {
	return "eyJhbGciOiJSUzI1NiJ9." + strings.Repeat("a", 400) + "." + strings.Repeat("b", 200)
}

// TestLgamingJWTRequest checks that a long JWT is stored and sent as Bearer with the required query.
// A leading Bearer prefix, quotes and a wrapped line are removed before the call.
func TestLgamingJWTRequest(t *testing.T) {
	jwt := lgamingStubJWT()
	if len(jwt) <= 512 || strings.Count(jwt, ".") != 2 {
		t.Fatalf("stub len %d", len(jwt))
	}
	if !partnerTokenOK(lgamingID, jwt) || partnerTokenOK("affise", jwt) {
		t.Fatal("JWT acceptance")
	}
	atMax := strings.Repeat("c", lgamingTokenMax)
	if !partnerTokenOK(lgamingID, atMax) || partnerTokenOK(lgamingID, atMax+"c") {
		t.Fatal("LGaming length")
	}
	if !partnerTokenOK("affise", strings.Repeat("d", 512)) || partnerTokenOK("affise", strings.Repeat("d", 513)) {
		t.Fatal("short key length")
	}

	id, site := lgamingID, "lgaming"
	wrapped := "Bearer \"" + jwt[:40] + "\n" + jwt[40:] + "\""
	next, msg := mergePartner(partnerSettings{}, partnerPut{DriverID: &id, Site: &site, Token: wrapped})
	if msg != "" || next.Token != jwt {
		t.Fatalf("save msg %q len %d want %d", msg, len(next.Token), len(jwt))
	}
	cabs, cabMsg := mergePartnerCabinets(next, nil, &[]partnerCabinetPut{{Token: "'" + jwt + "'"}}, false, false, false)
	if cabMsg != "" || len(cabs) != 1 || cabs[0].Token != jwt {
		t.Fatalf("cabinet msg %q n %d", cabMsg, len(cabs))
	}

	day := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)
	d := lgamingTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.Method != http.MethodGet || r.URL.Path != lgamingStatsPath {
			t.Errorf("request %s %s", r.Method, r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer "+jwt {
			t.Error("authorization is not Bearer plus the cleaned key")
		}
		if strings.Contains(r.Header.Get("Authorization"), "\"") || strings.Contains(r.Header.Get("Authorization"), "\n") {
			t.Error("quotes or a line break stayed in the header")
		}
		if q.Get("sortOrder") != "DESC" || q.Get("sortField") != "groupType" {
			t.Errorf("query %s", r.URL.RawQuery)
		}
		if r.Header.Get("Accept") != "application/json" || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("accept %q content-type %q", r.Header.Get("Accept"), r.Header.Get("Content-Type"))
		}
		if r.Host == "" || strings.Contains(r.URL.String(), jwt) {
			t.Error("key in the URL")
		}
		_, _ = io.WriteString(w, `{"data":[],"total":0}`)
	})
	rows, err := d.FetchStats(context.Background(), Creds{Token: wrapped, Site: "lgaming"}, day, day)
	if err != nil || len(rows) != 0 || (err != nil && strings.Contains(err.Error(), jwt)) {
		leak := err != nil && strings.Contains(err.Error(), jwt)
		t.Fatalf("fetch rows %d leak %v", len(rows), leak)
	}
}

// TestLgamingBadRequestKeepsKey checks that HTTP 400 does not mark the key expired and does not clear it.
// The cabinet text "token is not valid" on that status is a refused request, not a refused key.
func TestLgamingBadRequestKeepsKey(t *testing.T) {
	e := newPartnersEnv(t)
	var hits atomic.Int32
	d := lgamingTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		lgamingSeen(t, r)
		q := r.URL.Query()
		if q.Get("sortOrder") != "DESC" || q.Get("sortField") != "groupType" {
			t.Errorf("query %s", r.URL.RawQuery)
		}
		if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
			t.Error("authorization is missing Bearer")
		}
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"message":"token is not valid"}`)
	})
	RegisterDriver(d)
	t.Cleanup(func() { RegisterDriver(lgamingDriver{}) })
	old := e.clock.now().Add(-31 * 24 * time.Hour)
	lgamingSeedKey(e, partnerSettings{DriverID: lgamingID, Site: "lgaming", Token: lgamingTestKey, KeyCheckedAt: old})
	e.s.partnerSyncOne(context.Background(), "1")
	got := lgamingStored(e)
	if hits.Load() != 1 || got.KeyExpired || got.Token != lgamingTestKey || !got.KeyCheckedAt.Equal(old) {
		t.Fatalf("400 expired %v token kept %v hits %d", got.KeyExpired, got.Token == lgamingTestKey, hits.Load())
	}
}

// TestLgamingStatsTabAfterAcceptedKey checks that a saved LGaming key opens the statistics tab
// before the snapshot is ok, that a refused key does not, and that the documented row keeps
// rates as text and money at two decimals. There is no balance tab: the public spec has no balance method.
// It skips the node part when node is absent.
func TestLgamingStatsTabAfterAcceptedKey(t *testing.T) {
	html := spaSource()
	keyFn := spaFunctionLine(html, "partnerKeyAccepted")
	must(t, keyFn, "r.key_expired", "a refused LGaming key does not open data tabs")
	mustNot(t, keyFn, "return r.status==='ok'", "a saved key opens tabs before the sync is ok")
	must(t, html, "opt.gateTabs&&el.ptKeyOk) loadStat.click()", "an accepted key loads statistics when the snapshot has no rows yet")
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not found — skipping the LGaming tab check")
	}
	var src strings.Builder
	src.WriteString(`const tr=k=>k;
const esc=s=>String(s==null?'':s).replace(/&/g,'&amp;').replace(/</g,'&lt;').replace(/>/g,'&gt;').replace(/"/g,'&quot;');
let ME=null;
function partnerLightBundle(){return null}
`)
	for _, name := range []string{
		"curKey", "curSign", "moneyUnits", "moneyText", "partnerStatAmount",
		"isIPv4Address", "isIPv6Address", "isIPAddress", "ipLinkHTML",
		"partnerStatsSheet", "partnerStatsTable", "intSortHead",
		"partnerHint", "partnerEffectiveDriver", "partnerEffectiveCaps",
		"partnerKeyAccepted", "partnerTabDefs",
	} {
		fn := spaFunctionLine(html, name)
		if fn == "" {
			t.Fatalf("%s not found in SPA", name)
		}
		src.WriteString(fn + "\n")
	}
	src.WriteString(`
let failed=0;
const eq=(a,b,w)=>{ if(a!==b){ failed++; console.log('FAIL '+w+': got '+a+', want '+b); } };
const has=(s,part,w)=>{ if(!s.includes(part)){ failed++; console.log('FAIL '+w+': '+part); } };
const drivers=[{id:'lgaming',balance:false,stats:true,conversions:false,offers:false,sites:[{id:'lgaming'}]}];
const base={driver_id:'lgaming',has_token:true,status:'stale',key_expired:false,name:'Lgaming.com'};
const ids=row=>{
  const ok=partnerKeyAccepted(row);
  return partnerTabDefs(row, drivers, '', 'lgaming', {gateTabs:true}, ok).map(t=>t.id).join(',');
};
eq(ids(base), 'conn,stat', 'a stale saved key still has the statistics tab');
eq(ids(Object.assign({}, base, {status:'ok'})), 'conn,stat', 'an ok key keeps the statistics tab');
eq(ids(Object.assign({}, base, {status:'auth_error'})), 'conn', 'a refused key stays on settings');
eq(ids(Object.assign({}, base, {status:'ok', key_expired:true})), 'conn', 'an expired key stays on settings');
eq(ids(Object.assign({}, base, {has_token:false, status:'ok'})), 'conn', 'a missing key stays on settings');
if(ids(base).includes('bal')){ failed++; console.log('FAIL balance tab'); }
const empty=partnerStatsTable([]);
has(empty, 'pt.stats.empty', 'an empty period says there are no rows');
const table=partnerStatsTable([{date:'day', currency:'', profit:'', extra:{
  unique:'1547', uniqueToRegs:'18.5%', registrations:'287', regsToDeposits:'12.8%',
  totalDeposits:'542.30', epc:'3.51', approvedDeposits:'23', pendingDeposits:'7', declinedDeposits:'4'
}}]);
has(table, '18.5%', 'uniqueToRegs stays the cabinet text');
has(table, '12.8%', 'regsToDeposits stays the cabinet text');
has(table, '542.30', 'totalDeposits keeps two decimals');
has(table, '3.51', 'epc keeps two decimals');
has(table, '>1547<', 'a count is not turned into money');
if(table.includes('pt.col.profit')||table.includes('pt.col.currency')||table.includes('31.3')){
  failed++; console.log('FAIL blank profit, blank currency, or a summed rate');
}
if(failed) process.exit(1);
`)
	file := filepath.Join(t.TempDir(), "lgaming-tabs.js")
	if err := os.WriteFile(file, []byte(src.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(node, file).CombinedOutput(); err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
}

package admin

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// xbetTestToken is a made-up token; it never reaches a real partner system.
const xbetTestToken = "em_example_xbet_token"

// xbetTestServer starts an httptest server that answers every request with h and returns a driver
// pointed at it. The server closes with the test.
func xbetTestServer(t *testing.T, h http.HandlerFunc) *xbetDriver {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return &xbetDriver{sites: xbetSites, base: srv.URL}
}

// TestXbetSpecAndRegistry checks the registered engine, its two sites and their fixed hosts.
func TestXbetSpecAndRegistry(t *testing.T) {
	d, ok := driverByID(xbetID)
	if !ok {
		t.Fatal("xbet is not registered")
	}
	spec := d.Spec()
	if spec.Auth != AuthQuery || spec.NeedsLogin || spec.Balance || !spec.Stats || spec.Conversions || spec.Offers {
		t.Fatalf("spec %+v", spec)
	}
	if len(spec.Sites) != 2 || spec.Sites[0].ID != "1xbet" || spec.Sites[0].Title != "1xBet" || spec.Sites[0].Host != "1xpartners.com" || spec.Sites[1].ID != "melbet" || spec.Sites[1].Title != "Melbet" || spec.Sites[1].Host != "melbetpartners.com" {
		t.Fatalf("sites %+v", spec.Sites)
	}
	hosts := map[string]string{}
	for _, s := range xbetSites {
		hosts[s.id] = s.host
	}
	if hosts["1xbet"] != "1xpartners.com" || hosts["melbet"] != "melbetpartners.com" {
		t.Fatalf("hosts %v", hosts)
	}
	if _, err := d.FetchBalance(context.Background(), Creds{}); !errors.Is(err, ErrNoMethod) {
		t.Fatalf("balance: %v", err)
	}
}

// TestXbetStats checks one request per day and currency, the window in Unix seconds and the mapping.
func TestXbetStats(t *testing.T) {
	var mu sync.Mutex
	var got []string
	d := xbetTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		mu.Lock()
		got = append(got, q.Get("MerchantId")+"@"+q.Get("dateStart")+"-"+q.Get("dateEnd"))
		mu.Unlock()
		if r.Method != http.MethodGet || r.URL.Path != "/API/GetPostbackSubId" || q.Get("token") != xbetTestToken {
			t.Errorf("request %s %s", r.Method, r.URL.String())
		}
		w.Header().Set("Content-Type", "application/json")
		if q.Get("MerchantId") == "6" && q.Get("dateStart") == strconv.FormatInt(time.Date(2026, 3, 2, 0, 0, 0, 0, time.UTC).Unix(), 10) {
			_, _ = io.WriteString(w, `[{"SubID":"banner","DirectLink":4,"Regs":3,"SumDep":100.5,"SumProf":20,"ItogComission":7.25,"CountRegDep":2,"Countftd":1,"SumNewDep":50}]`)
			return
		}
		_, _ = io.WriteString(w, `[]`)
	})
	rows, err := d.FetchStats(context.Background(), Creds{Token: xbetTestToken, Site: "melbet"}, time.Date(2026, 3, 1, 15, 0, 0, 0, time.UTC), time.Date(2026, 3, 2, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	day1 := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC).Unix()
	day2 := day1 + 86400
	want := []string{
		"3@" + strconv.FormatInt(day1, 10) + "-" + strconv.FormatInt(day1+86399, 10),
		"6@" + strconv.FormatInt(day1, 10) + "-" + strconv.FormatInt(day1+86399, 10),
		"3@" + strconv.FormatInt(day2, 10) + "-" + strconv.FormatInt(day2+86399, 10),
		"6@" + strconv.FormatInt(day2, 10) + "-" + strconv.FormatInt(day2+86399, 10),
	}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("requests %v want %v", got, want)
	}
	if len(rows) != 1 {
		t.Fatalf("rows %+v", rows)
	}
	r := rows[0]
	if r.Date != "2026-03-02" || r.Currency != "USD" || r.Profit != "7.25" || r.Extra["subid"] != "banner" ||
		r.Extra["regs"] != "3" || r.Extra["sum_dep"] != "100.5" || r.Extra["sum_prof"] != "20" || r.Extra["count_ftd"] != "1" ||
		r.Extra["direct_link"] != "4" || r.Extra["count_reg_dep"] != "2" || r.Extra["sum_new_dep"] != "50" {
		t.Fatalf("row %+v", r)
	}
}

// TestXbetCommissionSpelling checks that the spelling of the description ItogCommission is read too.
func TestXbetCommissionSpelling(t *testing.T) {
	rows, err := parseXbetReport([]byte(`[{"SubID":"x","ItogCommission":1.5}]`), "2026-03-01", "RUB")
	if err != nil || len(rows) != 1 || rows[0].Profit != "1.5" || rows[0].Currency != "RUB" {
		t.Fatalf("rows %+v err %v", rows, err)
	}
}

// TestXbetFormat checks that a changed answer is ErrFormat.
func TestXbetFormat(t *testing.T) {
	for name, body := range map[string]string{
		"object":        `{"error":"bad token"}`,
		"no commission": `[{"SubID":"x"}]`,
		"empty":         ``,
	} {
		d := xbetTestServer(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, body) })
		_, err := d.FetchStats(context.Background(), Creds{Token: xbetTestToken, Site: "1xbet"}, time.Now(), time.Now())
		if !errors.Is(err, ErrFormat) {
			t.Fatalf("%s: err %v", name, err)
		}
	}
}

// TestXbetGuards checks the refusals that make no request: an unknown site, an empty token and a long period.
func TestXbetGuards(t *testing.T) {
	var hits atomic.Int32
	d := xbetTestServer(t, func(http.ResponseWriter, *http.Request) { hits.Add(1) })
	now := time.Now()
	if _, err := d.FetchStats(context.Background(), Creds{Token: xbetTestToken}, now, now); !errors.Is(err, ErrFormat) {
		t.Fatalf("a test base does not need a site: %v", err)
	}
	hits.Store(0)
	if _, err := d.FetchStats(context.Background(), Creds{Site: "1xbet"}, now, now); err == nil || hits.Load() != 0 {
		t.Fatalf("empty token: err %v hits %d", err, hits.Load())
	}
	if _, err := d.FetchStats(context.Background(), Creds{Token: xbetTestToken, Site: "1xbet"}, now.AddDate(0, 0, -xbetMaxDays), now); err == nil || hits.Load() != 0 {
		t.Fatalf("long period: err %v hits %d", err, hits.Load())
	}
	if _, err := d.FetchStats(context.Background(), Creds{Token: xbetTestToken, Site: "1xbet"}, now, now.AddDate(0, 0, -1)); err == nil || hits.Load() != 0 {
		t.Fatalf("reversed period: err %v hits %d", err, hits.Load())
	}
	prod := &xbetDriver{sites: xbetSites}
	_, err := prod.FetchStats(context.Background(), Creds{Token: xbetTestToken, Site: "nope"}, now, now)
	if err == nil || strings.Contains(err.Error(), xbetTestToken) {
		t.Fatalf("unknown site: %v", err)
	}
}

// TestXbetHTTPErrors checks the mapping of HTTP statuses and that the token never appears in an error.
func TestXbetHTTPErrors(t *testing.T) {
	for _, code := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		d := xbetTestServer(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(code) })
		_, err := d.FetchStats(context.Background(), Creds{Token: xbetTestToken, Site: "1xbet"}, time.Now(), time.Now())
		if !errors.Is(err, ErrPartnerAuth) {
			t.Fatalf("%d: err %v", code, err)
		}
	}
	d := xbetTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom "+r.URL.Query().Get("token"), http.StatusBadGateway)
	})
	_, err := d.FetchStats(context.Background(), Creds{Token: xbetTestToken, Site: "1xbet"}, time.Now(), time.Now())
	if err == nil || strings.Contains(err.Error(), xbetTestToken) {
		t.Fatalf("err %v", err)
	}
}

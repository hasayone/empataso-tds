package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// gambeatTestKey is the stub key. It never reaches a real cabinet.
const gambeatTestKey = "tok_example"

// gambeatTestLogin is a made-up login. The reports API does not read it, and the tests check it is not sent.
const gambeatTestLogin = "em_example_gambeat_login"

// gambeatCreds are the credentials the Gambeat tests hand to the driver.
var gambeatCreds = Creds{Token: gambeatTestKey, Login: gambeatTestLogin, Site: gambeatSiteID}

// gambeatTestServer starts an httptest server that answers every request with h and returns a driver
// pointed at it. The server closes with the test.
func gambeatTestServer(t *testing.T, h http.HandlerFunc) gambeatDriver {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return gambeatDriver{base: srv.URL}
}

// gambeatWrite writes body as a 200 JSON answer.
func gambeatWrite(w http.ResponseWriter, body string) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = io.WriteString(w, body)
}

// gambeatRead reads the body and checks the key stays in the Api-Key header and the login is not sent.
// It returns the body. The request body is replaced so the caller can read it again.
func gambeatRead(t *testing.T, r *http.Request) []byte {
	t.Helper()
	raw, _ := io.ReadAll(r.Body)
	r.Body = io.NopCloser(bytes.NewReader(raw))
	blob := r.URL.String() + "\n" + string(raw)
	if strings.Contains(blob, gambeatTestKey) || strings.Contains(blob, gambeatTestLogin) {
		t.Errorf("secret left the header: %s %s", r.Method, blob)
	}
	if r.Header.Get("Api-Key") != gambeatTestKey {
		t.Errorf("Api-Key %q", r.Header.Get("Api-Key"))
	}
	return raw
}

// gambeatStatsFixture is the documented statistics envelope.
// The row uses the columns of the statistics example. offer is an Ezra id and value.
const gambeatStatsFixture = `{"status":"success","code":200,"name":"OK","info":{"timezone":"UTC","pagination":{"page":1,"perPage":100,"hasMore":false,"totalCount":1,"pageCount":1},"rows":[{"day":"2026-10-01","offer":{"id":17,"value":"Offer One"},"clicks":12,"hosts":9,"conversionApproved":2}]}}`

// gambeatConvFixture is the documented conversions envelope.
// The transaction uses the columns of the conversions example. goal is an Ezra id and value.
// conversionStatus 2 is the documented alias of Approved.
const gambeatConvFixture = `{"status":"success","code":200,"name":"OK","info":{"timezone":"UTC","pagination":{"page":1,"perPage":100,"hasMore":false,"totalCount":1,"pageCount":1},"transactions":[{"id":"tx-7","createdAt":"2026-10-02T08:15:00Z","conversionStatus":2,"goal":{"id":5,"value":"reg"}}]}}`

// TestGambeatSpecAndHost checks the registered engine, its host and the methods the reports API does not offer.
func TestGambeatSpecAndHost(t *testing.T) {
	if gambeatHost != "api.gambeat.network" || strings.Contains(gambeatHost, "/") || strings.Contains(gambeatHost, "://") {
		t.Fatalf("host %q", gambeatHost)
	}
	if gambeatKeyPage != "https://gambeat.network/settings/api-key" || strings.Contains(gambeatKeyPage, gambeatTestKey) {
		t.Fatalf("key page %q", gambeatKeyPage)
	}
	d, ok := driverByID(gambeatID)
	if !ok {
		t.Fatal("gambeat is not registered")
	}
	spec := d.Spec()
	if spec.Title != "Gambeat" || spec.Auth != AuthHeader || spec.NeedsLogin || spec.Balance || !spec.Stats || !spec.Conversions || spec.Offers ||
		len(spec.Sites) != 1 || spec.Sites[0].ID != gambeatSiteID || spec.Sites[0].Title != "Gambeat" || spec.Sites[0].Host != gambeatHost {
		t.Fatalf("spec %+v", spec)
	}
	if _, ok := d.(StatsDriver); !ok {
		t.Fatal("gambeat is not a StatsDriver")
	}
	if _, ok := d.(ConversionsDriver); !ok {
		t.Fatal("gambeat is not a ConversionsDriver")
	}
	if _, ok := d.(OffersDriver); ok {
		t.Fatal("gambeat offers a method the reports API does not have")
	}
	raw, err := (gambeatDriver{}).endpoint(gambeatStatsPath)
	if err != nil {
		t.Fatal(err)
	}
	if raw != "https://api.gambeat.network/ext-api/v2/reports/statistics-flat" || strings.Contains(raw, "?") || strings.Contains(raw, gambeatTestKey) {
		t.Fatalf("url %s", raw)
	}
	conv, err := (gambeatDriver{}).endpoint(gambeatConversionsPath)
	if err != nil || conv != "https://api.gambeat.network/ext-api/v2/reports/conversions" {
		t.Fatalf("conversions url %s err %v", conv, err)
	}
}

// TestGambeatBalanceNoMethod checks that balance is ErrNoMethod and that no request is made.
func TestGambeatBalanceNoMethod(t *testing.T) {
	hits := 0
	d := gambeatTestServer(t, func(http.ResponseWriter, *http.Request) { hits++ })
	if _, err := d.FetchBalance(context.Background(), gambeatCreds); !errors.Is(err, ErrNoMethod) || hits != 0 {
		t.Fatalf("err %v hits %d", err, hits)
	}
	if _, err := (gambeatDriver{}).FetchBalance(context.Background(), Creds{}); !errors.Is(err, ErrNoMethod) {
		t.Fatalf("err %v", err)
	}
}

// TestGambeatNoKeyNoRequest checks that an empty key makes no request and names neither a secret nor a host.
func TestGambeatNoKeyNoRequest(t *testing.T) {
	hits := 0
	d := gambeatTestServer(t, func(http.ResponseWriter, *http.Request) { hits++ })
	day := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	if _, err := d.FetchStats(context.Background(), Creds{Login: gambeatTestLogin, Site: gambeatSiteID}, day, day); err == nil || hits != 0 || strings.Contains(err.Error(), gambeatTestLogin) {
		t.Fatalf("stats err %v hits %d", err, hits)
	}
	if _, err := d.FetchConversions(context.Background(), Creds{}, day, day); err == nil || hits != 0 {
		t.Fatalf("conversions err %v hits %d", err, hits)
	}
}

// TestGambeatPosts checks the Api-Key header and the bodies of the two documented POSTs.
func TestGambeatPosts(t *testing.T) {
	from := time.Date(2026, 10, 1, 15, 0, 0, 0, time.UTC)
	to := time.Date(2026, 10, 31, 0, 0, 0, 0, time.UTC)
	seen := map[string]bool{}
	d := gambeatTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		raw := gambeatRead(t, r)
		if r.Method != http.MethodPost || r.URL.RawQuery != "" || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("request %s %s", r.Method, r.URL.String())
		}
		var body map[string]any
		if json.Unmarshal(raw, &body) != nil {
			t.Fatalf("body %s", raw)
		}
		if body["rangeFrom"] != "2026-10-01" || body["rangeTo"] != "2026-10-31" || body["timezone"] != "UTC" ||
			body["page"] != float64(1) || body["perPage"] != float64(100) {
			t.Errorf("range %s", raw)
		}
		if _, ok := body["filters"]; ok || body["dataType"] != nil || body["currency"] != nil {
			t.Errorf("extra fields %s", raw)
		}
		switch r.URL.Path {
		case gambeatStatsPath:
			seen["stats"] = true
			if strings.Join(stringList(t, body["breakdowns"]), ",") != "day,offer" ||
				strings.Join(stringList(t, body["columns"]), ",") != "clicks,hosts,conversionApproved" ||
				body["showHidden"] != nil {
				t.Errorf("stats body %s", raw)
			}
			gambeatWrite(w, gambeatStatsFixture)
		case gambeatConversionsPath:
			seen["conv"] = true
			if strings.Join(stringList(t, body["columns"]), ",") != "id,createdAt,conversionStatus,goal" ||
				body["showHidden"] != false || body["breakdowns"] != nil {
				t.Errorf("conversions body %s", raw)
			}
			gambeatWrite(w, gambeatConvFixture)
		default:
			t.Errorf("path %s", r.URL.Path)
			http.NotFound(w, r)
		}
	})
	rows, err := d.FetchStats(context.Background(), gambeatCreds, from, to)
	if err != nil || len(rows) != 1 {
		t.Fatalf("stats %+v err %v", rows, err)
	}
	if rows[0].Date != "2026-10-01" || rows[0].Profit != "" || rows[0].Currency != "" ||
		rows[0].Extra["clicks"] != "12" || rows[0].Extra["hosts"] != "9" ||
		rows[0].Extra["conversionApproved"] != "2" || rows[0].Extra["offer"] != "Offer One" {
		t.Fatalf("row %+v", rows[0])
	}
	convs, err := d.FetchConversions(context.Background(), gambeatCreds, from, to)
	if err != nil || len(convs) != 1 {
		t.Fatalf("conversions %+v err %v", convs, err)
	}
	want := ConversionRow{ID: "tx-7", Status: "2", CreatedAt: "2026-10-02T08:15:00Z", Goal: "reg"}
	got, _ := json.Marshal(convs[0])
	need, _ := json.Marshal(want)
	if string(got) != string(need) {
		t.Fatalf("conversion %s", got)
	}
	if !seen["stats"] || !seen["conv"] {
		t.Fatalf("seen %+v", seen)
	}
}

// TestGambeatAuthKeepsKey checks that HTTP 401 and 403 are ErrPartnerAuth and the key stays out of the error.
func TestGambeatAuthKeepsKey(t *testing.T) {
	day := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	for _, code := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		d := gambeatTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Api-Key") != gambeatTestKey || strings.Contains(r.URL.RawQuery, gambeatTestKey) {
				t.Errorf("request %s", r.URL.String())
			}
			http.Error(w, gambeatTestKey, code)
		})
		_, err := d.FetchStats(context.Background(), gambeatCreds, day, day)
		if !errors.Is(err, ErrPartnerAuth) || strings.Contains(err.Error(), gambeatTestKey) {
			t.Fatalf("%d: err %v", code, err)
		}
	}
	bad := gambeatTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "no "+r.Header.Get("Api-Key"), http.StatusUnprocessableEntity)
	})
	_, err := bad.FetchConversions(context.Background(), gambeatCreds, day, day)
	if err == nil || errors.Is(err, ErrPartnerAuth) || errors.Is(err, ErrFormat) || strings.Contains(err.Error(), gambeatTestKey) || !strings.Contains(err.Error(), "422") {
		t.Fatalf("422 err %v", err)
	}
}

// TestGambeatNamePicksEngine checks that a network named gambeat or gambeat.network selects this engine
// before anything is saved, and that a saved engine is left as it is.
func TestGambeatNamePicksEngine(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal("node not found")
	}
	html := spaSource()
	var b strings.Builder
	for _, name := range []string{"PARTNER_FIXED_HOST"} {
		line := spaConstAssign(html, name)
		if line == "" {
			t.Fatalf("%s missing", name)
		}
		b.WriteString(line)
		b.WriteByte('\n')
	}
	for _, name := range []string{"partnerPlainName", "partnerLightBundle", "partnerHint", "partnerDriverReady", "partnerHttpsOrigin", "partnerAffiseApiHost", "partnerKeyPageURL"} {
		fn := spaFunctionLine(html, name)
		if fn == "" {
			t.Fatalf("%s missing", name)
		}
		b.WriteString(fn)
		b.WriteByte('\n')
	}
	b.WriteString(gambeatNameChecks)
	f := filepath.Join(t.TempDir(), "gambeat-name.js")
	if err := os.WriteFile(f, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(node, f).CombinedOutput(); err != nil {
		t.Fatalf("name check failed:\n%s", out)
	}
}

const gambeatNameChecks = `
const drivers = [
  {id:'gambit', title:'Gambit', stats:true, conversions:true, sites:[]},
  {id:'gambeat', title:'Gambeat', balance:false, stats:true, conversions:true, sites:[{id:'gambeat', title:'Gambeat', host:'api.gambeat.network'}]}
];
function same(a, b, msg) {
  const ja = JSON.stringify(a), jb = JSON.stringify(b);
  if (ja !== jb) { console.error(msg + '\n' + ja + '\n' + jb); process.exit(1); }
}
const pick = {driver:'gambeat', site:'gambeat'};
same(partnerLightBundle('gambeat', drivers), pick, 'gambeat');
same(partnerLightBundle('gambeat.network', drivers), pick, 'gambeat.network');
same(partnerLightBundle('Gambeat.Network', drivers), pick, 'case');
same(partnerLightBundle('Gambeat.io', drivers), pick, 'Gambeat.io');
same(partnerLightBundle('Gambit', drivers), {driver:'gambit', site:''}, 'gambit stays');
same(partnerLightBundle('other', drivers), null, 'other');
same(partnerHint({name:'gambeat.network'}, drivers), pick, 'hint before save');
same(partnerHint({driver_id:'affise', name:'gambeat'}, drivers), null, 'saved engine stays');
const page = partnerKeyPageURL({id:'gambeat', stats:true}, '');
if (page !== 'https://gambeat.network/settings/api-key') { console.error('key page ' + page); process.exit(1); }
if (partnerKeyPageURL({id:'gambeat', stats:true}, 'https://evil.example/?k=tok_example') !== page) { console.error('key rode in the form'); process.exit(1); }
if (page.indexOf('tok_example') >= 0) { console.error('key in the page'); process.exit(1); }
`

// spaConstAssign returns one const declaration from the SPA source.
// name is the const name. It returns an empty string when the declaration is missing.
func spaConstAssign(html, name string) string {
	needle := "const " + name + "="
	i := strings.Index(html, needle)
	if i < 0 {
		return ""
	}
	rest := html[i:]
	end := strings.Index(rest, "\n")
	if end < 0 {
		return rest
	}
	return rest[:end]
}

// stringList reads a JSON array of strings from a decoded body field.
// v is the field. It fails the test when v is not an array of strings.
func stringList(t *testing.T, v any) []string {
	t.Helper()
	raw, ok := v.([]any)
	if !ok {
		t.Fatalf("list %T", v)
	}
	out := make([]string, len(raw))
	for i, item := range raw {
		s, ok := item.(string)
		if !ok {
			t.Fatalf("item %T", item)
		}
		out[i] = s
	}
	return out
}

package cron

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hasayone/empataso-tds/internal/config"
	"github.com/hasayone/empataso-tds/internal/store"
)

// env is a runner over a temp directory with Telegram and VirusTotal pointed
// at a local server.
type env struct {
	t    *testing.T
	r    *Runner
	dir  string
	srv  *httptest.Server
	mu   sync.Mutex
	sent []string // Telegram messages, in order
	mux  *http.ServeMux
}

func newEnv(t *testing.T) *env {
	t.Helper()
	e := &env{t: t, dir: t.TempDir(), mux: http.NewServeMux()}
	e.mux.HandleFunc("/botTOKEN/sendMessage", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		e.mu.Lock()
		e.sent = append(e.sent, r.Form.Get("text"))
		e.mu.Unlock()
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
	e.srv = httptest.NewServer(e.mux)
	t.Cleanup(e.srv.Close)
	for _, d := range []string{"data", "keys"} {
		if err := os.Mkdir(filepath.Join(e.dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	e.r = New(Paths{
		Config:  filepath.Join(e.dir, "cron.json"),
		DataDir: filepath.Join(e.dir, "data"),
		KeysDir: filepath.Join(e.dir, "keys"),
		Groups:  filepath.Join(e.dir, "groups.json"),
		CityDB:  filepath.Join(e.dir, "city.mmdb"),
		ASNDB:   filepath.Join(e.dir, "asn.mmdb"),
	}, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	e.r.telegramBase, e.r.vtBase, e.r.vtPause = e.srv.URL, e.srv.URL, 0
	e.r.probeIP = asnProbeIP(t)
	return e
}

func (e *env) messages() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.sent...)
}

func (e *env) serve(path, body string) string {
	e.mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, body) })
	return e.srv.URL + path
}

func (e *env) list(name string) string {
	b, err := os.ReadFile(filepath.Join(e.dir, "data", name+".dat"))
	if err != nil {
		return ""
	}
	return string(b)
}

var tg = Telegram{Token: "TOKEN", ChatID: "1"}

// ---------- config ----------

func TestLoadMissingFileGivesDefaults(t *testing.T) {
	c, err := Load(filepath.Join(t.TempDir(), "nope.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, j := range Jobs {
		if c.Enabled(j) != (j == JobBotSignatures) {
			t.Errorf("%s on = %v by default; a fresh install refreshes only the bot signatures until told to", j, c.Enabled(j))
		}
	}
	if err := c.Validate(); err != nil {
		t.Errorf("defaults must validate: %v", err)
	}
}

func TestIntervalHasAFloor(t *testing.T) {
	c := Default()
	c.VirusTotal.EveryMinutes = 0
	c.GeoDB.EveryMinutes = -5
	if got := c.Interval(JobVirusTotal); got != 30*time.Minute {
		t.Errorf("virustotal interval = %v; want the 30 min floor", got)
	}
	if got := c.Interval(JobGeoDB); got != time.Hour {
		t.Errorf("geo interval = %v; want the 1 h floor", got)
	}
}

func TestValidate(t *testing.T) {
	bad := []func(*Config){
		func(c *Config) { c.IPLists.Sources = []IPSource{{URL: "file:///etc/passwd", Target: "ip_x"}} },
		func(c *Config) { c.IPLists.Sources = []IPSource{{URL: "https://x.example/a", Target: "../etc/x"}} },
		func(c *Config) {
			c.IPLists.Sources = []IPSource{{URL: "https://x.example/a", Target: "ip_x", Mode: "wipe"}}
		},
		func(c *Config) { c.GeoDB.Sources = []GeoSource{{Kind: "weather", URL: "https://x.example/a"}} },
		func(c *Config) { c.GeoDB.Sources = []GeoSource{{Kind: "city", URL: "ftp://x.example/a"}} },
		func(c *Config) { c.VirusTotal.Domains = []string{"https://x.example/path"} },
		func(c *Config) { c.Disk.MinFreePercent = 100 },
	}
	for i, f := range bad {
		c := Default()
		f(&c)
		if c.Validate() == nil {
			t.Errorf("case %d must be rejected", i)
		}
	}
}

// The admin API never returns a stored secret, and sending the mask back
// keeps what is stored — matched by source, not by row number.
func TestSecretsAreMaskedAndKept(t *testing.T) {
	stored := Default()
	stored.Telegram.Token = "bot-secret"
	stored.VirusTotal.APIKey = "vt-secret"
	stored.GeoDB.Sources = []GeoSource{
		{Kind: "city", URL: "https://a.example/city", User: "1", Password: "city-key"},
		{Kind: "asn", URL: "https://a.example/asn", User: "1", Password: "asn-key"},
	}
	red := stored.Redacted()
	b, _ := json.Marshal(red)
	for _, secret := range []string{"bot-secret", "vt-secret", "city-key", "asn-key"} {
		if strings.Contains(string(b), secret) {
			t.Errorf("redacted config leaks %q", secret)
		}
	}
	if stored.GeoDB.Sources[0].Password != "city-key" {
		t.Fatal("Redacted modified the original")
	}

	// The client removed the first source and added a new one in its place.
	edited := red
	edited.GeoDB.Sources = []GeoSource{
		{Kind: "asn", URL: "https://a.example/asn", User: "1", Password: SecretMask},
		{Kind: "city", URL: "https://evil.example/city", Password: SecretMask},
	}
	edited.Telegram.Token = "new-token"
	got := edited.KeepSecrets(stored)
	if got.GeoDB.Sources[0].Password != "asn-key" {
		t.Errorf("asn source must keep its key, got %q", got.GeoDB.Sources[0].Password)
	}
	if got.GeoDB.Sources[1].Password != "" {
		t.Errorf("a different URL must not inherit a stored key, got %q", got.GeoDB.Sources[1].Password)
	}
	if got.Telegram.Token != "new-token" || got.VirusTotal.APIKey != "vt-secret" {
		t.Errorf("token %q, vt key %q", got.Telegram.Token, got.VirusTotal.APIKey)
	}
}

func TestSaveIsOwnerOnly(t *testing.T) {
	p := filepath.Join(t.TempDir(), "cron.json")
	if err := Save(p, Default()); err != nil {
		t.Fatal(err)
	}
	fi, _ := os.Stat(p)
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v; the file holds tokens", fi.Mode().Perm())
	}
}

// ---------- ip lists ----------

func TestIPListFromCrawlerJSON(t *testing.T) {
	e := newEnv(t)
	u := e.serve("/googlebot.json", `{"creationTime":"x","prefixes":[{"ipv4Prefix":"66.249.64.0/27"},{"ipv6Prefix":"2001:4860:4801:10::/64"}]}`)
	msg, err := e.r.runIPLists(context.Background(), IPLists{Sources: []IPSource{{URL: u, Target: "ip_google"}}})
	if err != nil {
		t.Fatal(err)
	}
	if got := e.list("ip_google"); got != "66.249.64.0/27\n2001:4860:4801:10::/64\n" {
		t.Errorf("ip_google.dat = %q", got)
	}
	if msg != "ip_google: 2" {
		t.Errorf("message = %q", msg)
	}
}

func TestIPListSections(t *testing.T) {
	e := newEnv(t)
	u := e.serve("/all.txt", "junk before any section\n1.1.1.1\n# google\n66.249.64.0/27\nnot an ip\n# Yandex\n5.45.192.0/18\n5.255.192.0-5.255.255.255\n# ../evil\n9.9.9.9\n")
	if _, err := e.r.runIPLists(context.Background(), IPLists{Sources: []IPSource{{URL: u}}}); err != nil {
		t.Fatal(err)
	}
	if got := e.list("ip_google"); got != "66.249.64.0/27\n" {
		t.Errorf("ip_google = %q", got)
	}
	if got := e.list("ip_yandex"); got != "5.45.192.0/18\n5.255.192.0-5.255.255.255\n" {
		t.Errorf("ip_yandex = %q", got)
	}
	entries, _ := os.ReadDir(filepath.Join(e.dir, "data"))
	if len(entries) != 2 {
		t.Errorf("only the two named sections may be written, got %d files", len(entries))
	}
}

// A target list keeps its "# label" lines: that is how wap.dat names operators.
func TestIPListTargetKeepsLabels(t *testing.T) {
	e := newEnv(t)
	u := e.serve("/wap.txt", "# beeline\n217.118.64.0/18\n<html>oops</html>\n# mts\n213.87.0.0/16\n")
	if _, err := e.r.runIPLists(context.Background(), IPLists{Sources: []IPSource{{URL: u, Target: "wap"}}}); err != nil {
		t.Fatal(err)
	}
	if got := e.list("wap"); got != "# beeline\n217.118.64.0/18\n# mts\n213.87.0.0/16\n" {
		t.Errorf("wap.dat = %q", got)
	}
}

func TestIPListMergeKeepsWhatIsThere(t *testing.T) {
	e := newEnv(t)
	p := filepath.Join(e.dir, "data", "ip_others.dat")
	if err := os.WriteFile(p, []byte("10.0.0.1\n10.0.0.2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	u := e.serve("/o.txt", "10.0.0.2\n10.0.0.3\n")
	if _, err := e.r.runIPLists(context.Background(), IPLists{Sources: []IPSource{{URL: u, Target: "ip_others", Mode: "merge"}}}); err != nil {
		t.Fatal(err)
	}
	if got := e.list("ip_others"); got != "10.0.0.1\n10.0.0.2\n10.0.0.3\n" {
		t.Errorf("merged list = %q", got)
	}
}

// Two sources that write one file report that file once, with the count
// after the later write.
func TestIPListsReportsEachFileOnce(t *testing.T) {
	e := newEnv(t)
	first := e.serve("/proxy-a.txt", "10.0.0.1\n10.0.0.2\n")
	second := e.serve("/proxy-b.txt", "10.0.0.3\n10.0.0.4\n")
	msg, err := e.r.runIPLists(context.Background(), IPLists{Sources: []IPSource{
		{URL: first, Target: "ip_proxy", Mode: "replace"},
		{URL: second, Target: "ip_proxy", Mode: "merge"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if msg != "ip_proxy: 4" || strings.Count(msg, "ip_proxy") != 1 {
		t.Errorf("message = %q; want a single ip_proxy: 4", msg)
	}
	if got := e.list("ip_proxy"); got != "10.0.0.1\n10.0.0.2\n10.0.0.3\n10.0.0.4\n" {
		t.Errorf("ip_proxy.dat = %q", got)
	}
}

// A source that answers 200 with nothing usable must leave the list alone,
// and one bad source must not stop the others.
func TestIPListRefusesToEmptyAList(t *testing.T) {
	e := newEnv(t)
	p := filepath.Join(e.dir, "data", "ip_google.dat")
	if err := os.WriteFile(p, []byte("66.249.64.0/27\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	empty := e.serve("/empty", "<html>maintenance</html>")
	good := e.serve("/bing", `{"prefixes":[{"ipv4Prefix":"157.55.39.0/24"}]}`)
	e.mux.HandleFunc("/gone", func(w http.ResponseWriter, r *http.Request) { http.Error(w, "no", http.StatusNotFound) })
	msg, err := e.r.runIPLists(context.Background(), IPLists{Sources: []IPSource{
		{URL: empty, Target: "ip_google"},
		{URL: e.srv.URL + "/gone", Target: "ip_yandex"},
		{URL: good, Target: "ip_bing"},
	}})
	if err == nil || !strings.Contains(err.Error(), "no addresses") || !strings.Contains(err.Error(), "HTTP 404") {
		t.Errorf("err = %v; want both failures reported", err)
	}
	if got := e.list("ip_google"); got != "66.249.64.0/27\n" {
		t.Errorf("the working list was overwritten: %q", got)
	}
	if msg != "ip_bing: 1" || e.list("ip_bing") != "157.55.39.0/24\n" {
		t.Errorf("the good source must still be applied: msg %q", msg)
	}
}

// ---------- geo databases ----------

func testDB(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "geo", "testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func gz(b []byte) []byte {
	var buf bytes.Buffer
	w := gzip.NewWriter(&buf)
	_, _ = w.Write(b)
	_ = w.Close()
	return buf.Bytes()
}

func tarGz(files map[string][]byte) []byte {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	for name, b := range files {
		_ = tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(b)), Typeflag: tar.TypeReg})
		_, _ = tw.Write(b)
	}
	_ = tw.Close()
	_ = zw.Close()
	return buf.Bytes()
}

func TestGeoDBFormats(t *testing.T) {
	city := testDB(t, "GeoLite2-City-Test.mmdb")
	for name, payload := range map[string][]byte{
		"raw":    city,
		"gzip":   gz(city),
		"tar.gz": tarGz(map[string][]byte{"GeoLite2-City_20260901/LICENSE.txt": []byte("x"), "GeoLite2-City_20260901/GeoLite2-City.mmdb": city}),
	} {
		e := newEnv(t)
		u := e.serve("/db", string(payload))
		msg, err := e.r.runGeoDB(context.Background(), GeoDB{Sources: []GeoSource{{Kind: "city", URL: u}}})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		got, _ := os.ReadFile(e.r.paths.CityDB)
		if !bytes.Equal(got, city) {
			t.Errorf("%s: installed file differs from the database", name)
		}
		if msg != "city: GeoLite2-City updated" {
			t.Errorf("%s: message %q", name, msg)
		}
		// Same build again: nothing to do, the file is not touched.
		before, _ := os.Stat(e.r.paths.CityDB)
		msg, err = e.r.runGeoDB(context.Background(), GeoDB{Sources: []GeoSource{{Kind: "city", URL: u}}})
		after, _ := os.Stat(e.r.paths.CityDB)
		if err != nil || msg != "city: GeoLite2-City is up to date" || !after.ModTime().Equal(before.ModTime()) {
			t.Errorf("%s: second run: %q, %v", name, msg, err)
		}
		left, _ := filepath.Glob(filepath.Join(e.dir, ".city.mmdb.tmp*"))
		if len(left) != 0 {
			t.Errorf("%s: temp files left behind: %v", name, left)
		}
	}
}

// What is installed is checked first: a wrong or broken download must leave
// the database the engine is using where it is.
func TestGeoDBRejectsWhatItCannotUse(t *testing.T) {
	e := newEnv(t)
	good := testDB(t, "GeoLite2-City-Test.mmdb")
	if err := os.WriteFile(e.r.paths.CityDB, good, 0o644); err != nil {
		t.Fatal(err)
	}
	cases := map[string]string{
		"an ASN database for the city slot": string(testDB(t, "GeoLite2-ASN-Test.mmdb")),
		"an HTML error page":                "<html>Invalid license key</html>",
		"an archive without a database":     string(tarGz(map[string][]byte{"README": []byte("hi")})),
		"a truncated database":              string(good[:len(good)/2]),
	}
	i := 0
	for name, payload := range cases {
		i++
		u := e.serve(fmt.Sprintf("/bad%d", i), payload)
		if _, err := e.r.runGeoDB(context.Background(), GeoDB{Sources: []GeoSource{{Kind: "city", URL: u}}}); err == nil {
			t.Errorf("%s must be rejected", name)
		}
		if got, _ := os.ReadFile(e.r.paths.CityDB); !bytes.Equal(got, good) {
			t.Fatalf("%s replaced the working database", name)
		}
	}
}

func TestGeoDBSendsBasicAuthAndNeedsATarget(t *testing.T) {
	e := newEnv(t)
	asn := testDB(t, "GeoLite2-ASN-Test.mmdb")
	e.mux.HandleFunc("/asn", func(w http.ResponseWriter, r *http.Request) {
		if u, p, ok := r.BasicAuth(); !ok || u != "12345" || p != "license" {
			http.Error(w, "no", http.StatusUnauthorized)
			return
		}
		_, _ = w.Write(asn)
	})
	src := GeoSource{Kind: "asn", URL: e.srv.URL + "/asn", User: "12345", Password: "license"}
	if msg, err := e.r.runGeoDB(context.Background(), GeoDB{Sources: []GeoSource{src}}); err != nil || msg != "asn: GeoLite2-ASN updated" {
		t.Errorf("%q, %v", msg, err)
	}
	e.r.paths.ASNDB = ""
	if _, err := e.r.runGeoDB(context.Background(), GeoDB{Sources: []GeoSource{src}}); err == nil || !strings.Contains(err.Error(), "EMTDS_ASN_DB") {
		t.Errorf("no target path: err = %v; want it to name the variable", err)
	}
}

// ---------- virustotal ----------

func vtBody(malicious, suspicious int) string {
	return fmt.Sprintf(`{"data":{"attributes":{"last_analysis_stats":{"malicious":%d,"suspicious":%d,"harmless":60}}}}`, malicious, suspicious)
}

func (e *env) writeGroups(groups []config.Group) {
	b, _ := json.Marshal(groups)
	if err := os.WriteFile(e.r.paths.Groups, b, 0o644); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) readGroups() []config.Group {
	var g []config.Group
	b, _ := os.ReadFile(e.r.paths.Groups)
	_ = json.Unmarshal(b, &g)
	return g
}

func TestVirusTotal(t *testing.T) {
	e := newEnv(t)
	verdict := map[string]string{"bad.example": vtBody(3, 1), "good.example": vtBody(0, 0), "extra.example": vtBody(0, 0)}
	var keys []string
	e.mux.HandleFunc("/api/v3/domains/", func(w http.ResponseWriter, r *http.Request) {
		keys = append(keys, r.Header.Get("x-apikey"))
		body, ok := verdict[strings.TrimPrefix(r.URL.Path, "/api/v3/domains/")]
		if !ok {
			http.Error(w, "quota", http.StatusTooManyRequests)
			return
		}
		_, _ = io.WriteString(w, body)
	})
	e.writeGroups([]config.Group{{ID: "promo", Status: true, Out: "https://good.example/fallback", Streams: []config.Stream{
		{Name: "a", Status: true, Out: config.Output{Redirect: "http_redirect", Out: "https://BAD.example/?k=[KEY]|||https://good.example/x"}},
		{Name: "b", Status: true, Out: config.Output{Redirect: "http_redirect", Out: "https://good.example/?c=[COUNTRY]"}},
		{Name: "macro", Status: true, Out: config.Output{Redirect: "http_redirect", Out: "https://[PAR-1].example/"}},
		{Name: "text", Status: true, Out: config.Output{Redirect: "show_text", Out: "no url here"}},
	}}})

	cfg := Default()
	cfg.Telegram = tg
	cfg.VirusTotal = VirusTotal{APIKey: "VTKEY", FromGroups: true, Domains: []string{"extra.example"}, Threshold: 2, DisableStreams: true}

	msg, err := e.r.runVirusTotal(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if want := "3 domain(s) checked, 1 flagged: bad.example (4); switched off: promo/a"; msg != want {
		t.Errorf("message = %q; want %q", msg, want)
	}
	for _, k := range keys {
		if k != "VTKEY" {
			t.Errorf("api key header = %q", k)
		}
	}
	g := e.readGroups()[0]
	if g.Streams[0].Status || !g.Streams[1].Status || !g.Streams[2].Status || !g.Streams[3].Status {
		t.Errorf("only the stream sending to the flagged domain may be switched off: %+v", g.Streams)
	}
	if m := e.messages(); len(m) != 1 || !strings.Contains(m[0], "bad.example (4)") || !strings.Contains(m[0], "promo/a") {
		t.Errorf("telegram = %q", m)
	}

	// Second run, same verdicts: the operator has been told already.
	if _, err := e.r.runVirusTotal(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	if m := e.messages(); len(m) != 1 {
		t.Errorf("a domain that stays flagged must not alert again: %q", m)
	}

	// The API fails for the flagged domain: it keeps its state, so its
	// recovery next time does not look like a fresh detection.
	delete(verdict, "bad.example")
	if _, err := e.r.runVirusTotal(context.Background(), cfg); err == nil {
		t.Error("an API failure must be reported")
	}
	verdict["bad.example"] = vtBody(3, 1)
	if _, err := e.r.runVirusTotal(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	if m := e.messages(); len(m) != 1 {
		t.Errorf("an API hiccup must not cause a repeat alert: %q", m)
	}
}

func TestVirusTotalBelowThresholdAndNoKey(t *testing.T) {
	e := newEnv(t)
	e.mux.HandleFunc("/api/v3/domains/", func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, vtBody(1, 0)) })
	cfg := Default()
	cfg.Telegram = tg
	cfg.VirusTotal = VirusTotal{APIKey: "k", Domains: []string{"one.example"}, Threshold: 2}
	msg, err := e.r.runVirusTotal(context.Background(), cfg)
	if err != nil || msg != "1 domain(s) checked, 0 flagged" || len(e.messages()) != 0 {
		t.Errorf("%q, %v, messages %q", msg, err, e.messages())
	}
	cfg.VirusTotal.APIKey = ""
	if _, err := e.r.runVirusTotal(context.Background(), cfg); err == nil {
		t.Error("no API key must be an error, not a silent no-op")
	}
}

// ---------- disk ----------

func TestDiskAlertsOnceEachWay(t *testing.T) {
	e := newEnv(t)
	free := uint64(50)
	e.r.disk = func(string) (uint64, uint64, error) { return free << 30, 100 << 30, nil }
	cfg := Default()
	cfg.Telegram = tg
	cfg.Disk = Disk{MinFreePercent: 10, Paths: []string{"/data"}}
	run := func() string {
		msg, err := e.r.runDisk(context.Background(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		return msg
	}
	if msg := run(); msg != "/data: 50% free (50.0 GiB of 100.0 GiB)" || len(e.messages()) != 0 {
		t.Errorf("healthy: %q, messages %q", msg, e.messages())
	}
	free = 5
	if msg := run(); !strings.HasSuffix(msg, "— LOW") {
		t.Errorf("low: %q", msg)
	}
	run()
	run()
	if m := e.messages(); len(m) != 1 || !strings.Contains(m[0], "low disk space on /data — 5% free") {
		t.Fatalf("three low runs must alert once: %q", m)
	}
	free = 40
	run()
	run()
	if m := e.messages(); len(m) != 2 || !strings.Contains(m[1], "back to 40% free") {
		t.Errorf("recovery must be announced once: %q", m)
	}
}

func TestDiskErrorAndDefaultPath(t *testing.T) {
	e := newEnv(t)
	var asked string
	e.r.disk = func(p string) (uint64, uint64, error) { asked = p; return 0, 0, errors.New("no such file") }
	if _, err := e.r.runDisk(context.Background(), Default()); err == nil {
		t.Error("an unreadable path must be an error")
	}
	if asked != e.r.paths.DataDir {
		t.Errorf("default path = %q; want the data directory", asked)
	}
	// The real probe works on this platform for a directory that exists.
	if free, total, err := DiskFree(e.dir); err != nil || total == 0 || free > total {
		t.Errorf("DiskFree = %d, %d, %v", free, total, err)
	}
}

// ---------- cleanup ----------

func TestCleanupRemovesOnlyOldKeywordFiles(t *testing.T) {
	e := newEnv(t)
	dir := filepath.Join(e.dir, "keys", "promo")
	_ = os.MkdirAll(dir, 0o755)
	old := time.Now().Add(-40 * 24 * time.Hour)
	mk := func(name string, mod time.Time) string {
		p := filepath.Join(dir, name)
		_ = os.WriteFile(p, []byte("kw\n"), 0o644)
		_ = os.Chtimes(p, mod, mod)
		return p
	}
	stale, fresh, other := mk("2026-08-01.dat", old), mk("2026-09-29.dat", time.Now()), mk("notes.txt", old)
	msg, err := e.r.runCleanup(Cleanup{KeysDays: 30})
	if err != nil || !strings.HasPrefix(msg, "1 keyword file(s)") {
		t.Errorf("%q, %v", msg, err)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Error("the old .dat must be gone")
	}
	for _, p := range []string{fresh, other} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("%s must stay", filepath.Base(p))
		}
	}
	if msg, _ := e.r.runCleanup(Cleanup{KeysDays: 0}); !strings.HasPrefix(msg, "nothing to clean") {
		t.Errorf("no retention: %q", msg)
	}
}

// ---------- conversions ----------

type fakePB struct {
	rows     []store.PostbackRow
	from, to time.Time
	calls    []fakePBCall
	err      error
}

// fakePBCall is one PostbacksExcluding invocation.
type fakePBCall struct {
	from, to time.Time
	exclude  string
}

func (f *fakePB) PostbacksExcluding(_ context.Context, from, to time.Time, _ string, limit int, excludeDomain string) ([]store.PostbackRow, float64, error) {
	f.from, f.to = from, to
	f.calls = append(f.calls, fakePBCall{from, to, excludeDomain})
	if f.err != nil {
		return nil, 0, f.err
	}
	var out []store.PostbackRow
	var sum float64
	for _, r := range f.rows {
		if excludeDomain != "" && r.Domain == excludeDomain {
			continue
		}
		if !r.TS.Before(from) && r.TS.Before(to) {
			out = append(out, r)
			sum += r.Profit
		}
	}
	// Like the store: the page is capped at limit, the sum covers every match.
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, sum, nil
}

// PostbackBreakdowns sums the rows of the period by dimension, like the store
// does over the whole match and not over a page.
func (f *fakePB) PostbackBreakdowns(_ context.Context, q store.PostbackQuery, dims []string, top int) (map[string]store.DimBreakdown, error) {
	if f.err != nil {
		return nil, f.err
	}
	var in []store.PostbackRow
	for _, r := range f.rows {
		if q.ExcludeDomain != "" && r.Domain == q.ExcludeDomain {
			continue
		}
		if !r.TS.Before(q.From) && r.TS.Before(q.To) {
			in = append(in, r)
		}
	}
	out := map[string]store.DimBreakdown{}
	for _, dim := range dims {
		out[dim] = breakdownOf(in, dim, top)
	}
	return out, nil
}

func TestConversionsSkipsKeitaroImportDomain(t *testing.T) {
	e := newEnv(t)
	pb := &fakePB{}
	e.r.pb = pb
	groups := filepath.Join(e.dir, "groups.json")
	if err := os.WriteFile(groups, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	e.r.paths.Groups = groups
	if err := os.WriteFile(filepath.Join(e.dir, "keitaro-import.json"), []byte(`{"host":"import.host"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	clock := time.Date(2026, 9, 30, 12, 0, 0, 0, time.UTC)
	e.r.now = func() time.Time { return clock }
	cfg := Default()
	cfg.Telegram = tg
	_, _ = e.r.runConversions(context.Background(), cfg)
	t1 := clock.Add(10 * time.Second)
	pb.rows = []store.PostbackRow{
		{TS: t1, Domain: "import.host", Profit: 99},
		{TS: t1, Domain: "own", Profit: 1},
	}
	clock = clock.Add(time.Minute)
	if msg, err := e.r.runConversions(context.Background(), cfg); err != nil || !strings.HasPrefix(msg, "1 new conversion(s)") {
		t.Fatalf("%q %v", msg, err)
	}
}

func TestConversions(t *testing.T) {
	t.Setenv("EMTDS_ALERT_LANG", "en")
	e := newEnv(t)
	pb := &fakePB{}
	e.r.pb = pb
	clock := time.Date(2026, 9, 30, 12, 0, 0, 500e6, time.UTC)
	e.r.now = func() time.Time { return clock }
	cfg := Default()
	cfg.Telegram = tg
	cfg.Conversions.Template = "[PROFIT] [GROUP]/[STREAM] [COUNTRY] [DEVICE] [CID]"

	// History from before the first run is not announced line by line.
	// The period profit still goes out, once.
	pb.rows = []store.PostbackRow{{TS: clock.Add(-time.Hour), Profit: 9}}
	if msg, err := e.r.runConversions(context.Background(), cfg); err != nil || !strings.Contains(msg, "watching for new conversions") || len(e.messages()) != 1 {
		t.Fatalf("first run: %q, %v, %q", msg, err, e.messages())
	}
	if m := e.messages(); m[0] != "Earned today\n9.00 $" || strings.Contains(m[0], "Profit for today") {
		t.Fatalf("first summary: %q", m)
	}

	// Two new ones, returned newest first by the store, announced oldest first.
	t1, t2 := clock.Add(10*time.Second).Truncate(time.Second), clock.Add(20*time.Second).Truncate(time.Second)
	pb.rows = []store.PostbackRow{
		{TS: t2, Group: "Promo", Stream: "us_all", Country: "us", Device: "phone", Profit: 2.5, CID: "c2"},
		{TS: t1, Group: "Promo", Stream: "ru_mobile", Country: "ru", Device: "phone", Profit: 1, CID: "c1"},
	}
	clock = clock.Add(time.Minute)
	e.mu.Lock()
	e.sent = nil
	e.mu.Unlock()
	if msg, err := e.r.runConversions(context.Background(), cfg); err != nil || !strings.HasPrefix(msg, "2 new conversion(s)") {
		t.Fatalf("%q, %v", msg, err)
	}
	sum := profitSummaryText("today", time.Time{}, time.Time{}, 3.5, sectionsOf(pb.rows), "en")
	want := []string{"1.00 Promo/ru_mobile RU phone c1", "2.50 Promo/us_all US phone c2", sum}
	if m := e.messages(); len(m) != 3 || m[0] != want[0] || m[1] != want[1] || m[2] != want[2] || strings.Contains(strings.Join(m, "\n"), "Profit for today") || !strings.Contains(sum, "3.50") {
		t.Errorf("messages = %q; want %q", m, want)
	}
	var incrTo time.Time
	for _, c := range pb.calls {
		if c.exclude == "" && c.to.Nanosecond() == 0 {
			incrTo = c.to
		}
	}
	if incrTo.IsZero() {
		t.Fatal("incremental window end must be a whole second")
	}

	// Nothing new: the window starts where the previous one ended, and the summary is sent once.
	prevTo := incrTo
	nCall := len(pb.calls)
	clock = clock.Add(time.Minute)
	e.mu.Lock()
	e.sent = nil
	e.mu.Unlock()
	msg, _ := e.r.runConversions(context.Background(), cfg)
	if !strings.HasPrefix(msg, "0 new conversion(s)") || len(pb.calls) < nCall+2 || !pb.calls[nCall].from.Equal(prevTo) {
		t.Errorf("%q; from %v, want %v", msg, pb.calls[nCall].from, prevTo)
	}
	if m := e.messages(); len(m) != 1 || m[0] != sum || strings.Contains(m[0], "Profit for today") {
		t.Errorf("quiet run: %q", m)
	}
}

func TestConversionsTelegramPartialAdvance(t *testing.T) {
	t.Setenv("EMTDS_ALERT_LANG", "en")
	e := newEnv(t)
	pb := &fakePB{}
	e.r.pb = pb
	calls := 0
	failOn := 0
	e.srv.Close()
	e.mux = http.NewServeMux()
	e.mux.HandleFunc("/botTOKEN/sendMessage", func(w http.ResponseWriter, r *http.Request) {
		calls++
		if failOn > 0 && calls == failOn {
			http.Error(w, "telegram down", http.StatusInternalServerError)
			return
		}
		_ = r.ParseForm()
		e.mu.Lock()
		e.sent = append(e.sent, r.Form.Get("text"))
		e.mu.Unlock()
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
	e.srv = httptest.NewServer(e.mux)
	t.Cleanup(e.srv.Close)
	e.r.telegramBase = e.srv.URL

	clock := time.Date(2026, 9, 30, 12, 0, 0, 0, time.UTC)
	e.r.now = func() time.Time { return clock }
	cfg := Default()
	cfg.Telegram = tg
	_, _ = e.r.runConversions(context.Background(), cfg)

	t1 := clock.Add(10 * time.Second).Truncate(time.Second)
	t2 := clock.Add(20 * time.Second).Truncate(time.Second)
	t3 := clock.Add(30 * time.Second).Truncate(time.Second)
	pb.rows = []store.PostbackRow{
		{TS: t3, Profit: 3, CID: "c3"},
		{TS: t2, Profit: 2, CID: "c2"},
		{TS: t1, Profit: 1, CID: "c1"},
	}
	clock = clock.Add(time.Minute)
	failOn, calls = 2, 0
	if _, err := e.r.runConversions(context.Background(), cfg); err == nil {
		t.Fatal("second telegram must fail")
	}
	var since time.Time
	e.r.state(func(st *Status) { since = st.ConvSince })
	if !since.Equal(t1.Add(time.Second)) {
		t.Fatalf("ConvSince = %v want %v", since, t1.Add(time.Second))
	}
	clock = clock.Add(time.Minute)
	failOn, calls = 0, 0
	e.mu.Lock()
	e.sent = nil
	e.mu.Unlock()
	if msg, err := e.r.runConversions(context.Background(), cfg); err != nil || !strings.HasPrefix(msg, "2 new conversion(s)") {
		t.Fatalf("%q %v", msg, err)
	}
	if m := e.messages(); len(m) != 3 || strings.Count(strings.Join(m, "\n"), "Earned today") != 1 || strings.Contains(strings.Join(m, "\n"), "Profit for today") {
		t.Fatalf("messages = %q", m)
	}
}

func TestConversionsBacklogAndFailure(t *testing.T) {
	t.Setenv("EMTDS_ALERT_LANG", "en")
	e := newEnv(t)
	pb := &fakePB{}
	e.r.pb = pb
	clock := time.Date(2026, 9, 30, 12, 0, 0, 0, time.UTC)
	e.r.now = func() time.Time { return clock }
	cfg := Default()
	cfg.Telegram = tg
	_, _ = e.r.runConversions(context.Background(), cfg)
	e.mu.Lock()
	e.sent = nil
	e.mu.Unlock()

	for i := 0; i < 25; i++ { // newest first
		pb.rows = append(pb.rows, store.PostbackRow{TS: clock.Add(time.Duration(30-i) * time.Second), Profit: 1})
	}
	clock = clock.Add(time.Minute)
	if _, err := e.r.runConversions(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	m := e.messages()
	joined := strings.Join(m, "\n")
	if len(m) != maxAnnounce+2 || !strings.Contains(m[maxAnnounce], "5 more conversions, 5.00 in total") || strings.Count(joined, "Earned today") != 1 || strings.Contains(joined, "Profit for today") {
		t.Errorf("%d messages, last %q", len(m), m[len(m)-1])
	}

	// A store error leaves the window where it was, so nothing is skipped.
	var since time.Time
	e.r.state(func(st *Status) { since = st.ConvSince })
	pb.err = errors.New("clickhouse down")
	clock = clock.Add(time.Minute)
	if _, err := e.r.runConversions(context.Background(), cfg); err == nil {
		t.Fatal("store error must surface")
	}
	e.r.state(func(st *Status) {
		if !st.ConvSince.Equal(since) {
			t.Error("the window advanced past conversions that were never read")
		}
	})

	e.r.pb = nil
	if _, err := e.r.runConversions(context.Background(), cfg); err == nil || !strings.Contains(err.Error(), "EMTDS_CLICKHOUSE_ADDR") {
		t.Errorf("no store: %v", err)
	}
}

func TestConversionsScheduleNext(t *testing.T) {
	loc, err := time.LoadLocation("Europe/Warsaw")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 1, 15, 8, 0, 0, 0, loc)
	iv := Conversions{Schedule: "interval", EveryMinutes: 15, Timezone: "Europe/Warsaw", AtHour: 9, AtMinute: 15}
	if got := iv.NextSummary(now, 15*time.Minute); !got.Equal(now.Add(15 * time.Minute)) {
		t.Fatalf("interval next = %v", got)
	}
	daily := Conversions{Schedule: "daily", AtHour: 9, AtMinute: 15, Timezone: "Europe/Warsaw", EveryMinutes: 1}
	slot := time.Date(2026, 1, 15, 9, 15, 0, 0, loc)
	if got := daily.NextSummary(now, time.Minute); !got.Equal(slot) {
		t.Fatalf("before the clock: %v want %v", got, slot)
	}
	if got := daily.NextSummary(slot, time.Minute); !got.Equal(slot.AddDate(0, 0, 1)) {
		t.Fatalf("on the clock: %v want the next day", got)
	}
	if got := daily.NextSummary(slot.Add(time.Minute), time.Minute); !got.Equal(slot.AddDate(0, 0, 1)) {
		t.Fatalf("after the clock: %v", got)
	}

	cfg := Default()
	cfg.Conversions = daily
	placed, changed := cfg.placeConversions(now, JobStatus{})
	if !changed || !placed.NextRun.Equal(slot) {
		t.Fatalf("empty next = %v changed %v", placed.NextRun, changed)
	}
	kept, changed := cfg.placeConversions(slot.Add(time.Minute), JobStatus{NextRun: slot})
	if changed || !kept.NextRun.Equal(slot) {
		t.Fatalf("a due clock must stay, got %v changed %v", kept.NextRun, changed)
	}
	cfg.Conversions.Schedule = "interval"
	cfg.Conversions.EveryMinutes = 1
	pulled, changed := cfg.placeConversions(now, JobStatus{NextRun: slot.AddDate(0, 0, 1)})
	if !changed || !pulled.NextRun.Equal(now.Add(time.Minute)) {
		t.Fatalf("leaving daily: %v changed %v", pulled.NextRun, changed)
	}

	bad := Default()
	bad.Conversions.Schedule = "weekly"
	if err := bad.Validate(); err == nil {
		t.Fatal("weekly schedule must be rejected")
	}
	bad.Conversions.Schedule = "daily"
	bad.Conversions.AtHour = 24
	if err := bad.Validate(); err == nil {
		t.Fatal("hour 24 must be rejected")
	}
	bad.Conversions.AtHour, bad.Conversions.AtMinute = 9, 15
	bad.Conversions.Timezone = "Europe/Warsaw"
	if err := bad.Validate(); err != nil {
		t.Fatal(err)
	}

	path := filepath.Join(t.TempDir(), "cron.json")
	saved := Default()
	saved.Conversions.Schedule = "daily"
	saved.Conversions.AtHour = 9
	saved.Conversions.AtMinute = 15
	saved.Conversions.EveryMinutes = 5
	saved.Conversions.Timezone = "Europe/Warsaw"
	if err := Save(path, saved); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	got := loaded.Conversions
	if got.Schedule != "daily" || got.AtHour != 9 || got.AtMinute != 15 || got.EveryMinutes != 5 || got.Timezone != "Europe/Warsaw" {
		t.Fatalf("saved schedule = %+v", got)
	}
}

func TestConversionsDailySummary(t *testing.T) {
	t.Setenv("EMTDS_ALERT_LANG", "en")
	e := newEnv(t)
	pb := &fakePB{}
	e.r.pb = pb
	loc, err := time.LoadLocation("Europe/Warsaw")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	clock := time.Date(2026, 1, 15, 8, 0, 0, 0, loc)
	e.r.now = func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return clock
	}
	set := func(t time.Time) {
		mu.Lock()
		clock = t
		mu.Unlock()
	}
	cfg := Default()
	cfg.Telegram = tg
	cfg.Conversions.Enabled = true
	cfg.Conversions.EveryMinutes = 1
	cfg.Conversions.Schedule = "daily"
	cfg.Conversions.AtHour = 9
	cfg.Conversions.AtMinute = 15
	cfg.Conversions.Timezone = "Europe/Warsaw"
	cfg.Conversions.Period = "today"
	e.saveConfig(cfg)

	e.r.Tick(context.Background())
	e.r.Wait()
	if len(e.messages()) != 0 {
		t.Fatalf("before the clock, no summary: %q", e.messages())
	}
	slot := time.Date(2026, 1, 15, 9, 15, 0, 0, loc)
	if got := e.status().Jobs[JobConversions].NextRun; !got.Equal(slot) {
		t.Fatalf("next = %v want %v", got, slot)
	}

	set(time.Date(2026, 1, 15, 8, 2, 0, 0, loc))
	pb.rows = []store.PostbackRow{{
		TS: time.Date(2026, 1, 15, 8, 0, 30, 0, loc), Profit: 4, CID: "c1",
		Group: "G", Stream: "S", Country: "pl", Device: "phone",
	}}
	e.r.Tick(context.Background())
	e.r.Wait()
	if m := e.messages(); len(m) != 1 || strings.Contains(m[0], "Profit") {
		t.Fatalf("conversion only: %q", m)
	}
	if got := e.status().Jobs[JobConversions].NextRun; !got.Equal(slot) {
		t.Fatalf("a conversion poll moved the summary to %v", got)
	}

	set(slot)
	e.mu.Lock()
	e.sent = nil
	e.mu.Unlock()
	e.r.Tick(context.Background())
	e.r.Wait()
	if n := strings.Count(strings.Join(e.messages(), "\n"), "Earned today"); n != 1 || strings.Contains(strings.Join(e.messages(), "\n"), "Profit for today") {
		t.Fatalf("slot messages: %q", e.messages())
	}
	tomorrow := slot.AddDate(0, 0, 1)
	if got := e.status().Jobs[JobConversions].NextRun; !got.Equal(tomorrow) {
		t.Fatalf("after the slot next = %v want %v", got, tomorrow)
	}

	set(time.Date(2026, 1, 15, 9, 17, 0, 0, loc))
	e.mu.Lock()
	e.sent = nil
	e.mu.Unlock()
	e.r.Tick(context.Background())
	e.r.Wait()
	if st := e.status().Jobs[JobConversions]; st.LastRun.Before(time.Date(2026, 1, 15, 9, 17, 0, 0, loc)) {
		t.Fatalf("the poll after the summary did not run: %+v", st)
	}
	if strings.Contains(strings.Join(e.messages(), "\n"), "Profit") {
		t.Fatalf("summary repeated: %q", e.messages())
	}

	if err := RequestRun(e.r.paths.Config, JobConversions); err != nil {
		t.Fatal(err)
	}
	e.mu.Lock()
	e.sent = nil
	e.mu.Unlock()
	e.r.Tick(context.Background())
	e.r.Wait()
	if n := strings.Count(strings.Join(e.messages(), "\n"), "Earned today"); n != 1 || strings.Contains(strings.Join(e.messages(), "\n"), "Profit for today") {
		t.Fatalf("run now: %q", e.messages())
	}
	loaded, err := Load(e.r.paths.Config)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Conversions.Schedule != "daily" || loaded.Conversions.AtHour != 9 || loaded.Conversions.AtMinute != 15 || loaded.Conversions.EveryMinutes != 1 {
		t.Fatalf("run now changed the schedule: %+v", loaded.Conversions)
	}
	if got := e.status().Jobs[JobConversions].NextRun; !got.Equal(tomorrow) {
		t.Fatalf("run now moved the next summary to %v", got)
	}
}

func TestConvPeriodMatchesReport(t *testing.T) {
	now := time.Date(2026, 10, 13, 15, 0, 0, 0, time.UTC)
	from, to := convPeriod(Conversions{Period: "today"}, now)
	if !from.Equal(time.Date(2026, 10, 13, 0, 0, 0, 0, time.UTC)) || !to.Equal(now) {
		t.Fatalf("today %v %v", from, to)
	}
	kyivNow := time.Date(2026, 10, 13, 10, 0, 0, 0, time.UTC)
	from, _ = convPeriod(Conversions{Period: "today", Timezone: "Europe/Kyiv"}, kyivNow)
	if got := from.UTC().Format(time.RFC3339); got != "2026-10-12T21:00:00Z" {
		t.Fatalf("kyiv today %s", got)
	}
	from, to = convPeriod(Conversions{Period: "dates", Timezone: "UTC", From: "2026-10-01T00:00", To: "2026-10-02T00:00"}, now)
	if !from.Equal(time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)) || !to.Equal(time.Date(2026, 10, 2, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("dates %v %v", from, to)
	}
	if err := (Conversions{Period: "nope"}).validate(); err == nil {
		t.Fatal("unknown period must be refused")
	}
	if got := profitSummaryText("today", from, to, 12.5, nil, "ru"); got != "Профит за сегодня\n12.50 $" || strings.Contains(got, "Profit for today") {
		t.Fatalf("ru summary %q", got)
	}
}

func TestConversionsManualProfitOnce(t *testing.T) {
	t.Setenv("EMTDS_ALERT_LANG", "en")
	e := newEnv(t)
	pb := &fakePB{}
	e.r.pb = pb
	clock := time.Date(2026, 9, 30, 18, 0, 0, 0, time.UTC)
	e.r.now = func() time.Time { return clock }
	cfg := Default()
	cfg.Telegram = tg
	cfg.Conversions.Period = "today"
	pb.rows = []store.PostbackRow{{TS: clock.Add(-2 * time.Hour), Profit: 4.5, CID: "old"}}
	if msg, err := e.r.runConversions(context.Background(), cfg); err != nil || !strings.Contains(msg, "profit 4.50") {
		t.Fatalf("manual: %q %v", msg, err)
	}
	m := e.messages()
	if len(m) != 1 || m[0] != "Earned today\n4.50 $" || strings.Contains(m[0], "Profit for today") {
		t.Fatalf("one summary, no replay: %q", m)
	}
	pb.rows = append(pb.rows, store.PostbackRow{TS: clock.Add(time.Minute), Profit: 1, CID: "new"})
	clock = clock.Add(2 * time.Minute)
	e.mu.Lock()
	e.sent = nil
	e.mu.Unlock()
	if _, err := e.r.runConversions(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	m = e.messages()
	nProfit := 0
	for _, line := range m {
		if strings.HasPrefix(line, "Earned today") {
			nProfit++
		}
	}
	if nProfit != 1 || len(m) != 2 || m[1] != "Earned today\n5.50 $" || strings.Contains(strings.Join(m, "\n"), "Profit for today") {
		t.Fatalf("summary once beside the new line: %q", m)
	}
}

func TestConvSummaryFollowsRussianProfile(t *testing.T) {
	t.Setenv("EMTDS_ALERT_LANG", "en")
	e := newEnv(t)
	pb := &fakePB{}
	e.r.pb = pb
	raw := `[{"id":"u1","login":"owner","type":"ADMIN","enabled":true,"prefs":{"lang":"ru"}}]`
	if err := os.WriteFile(filepath.Join(e.dir, "users.json"), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	clock := time.Date(2026, 9, 30, 12, 0, 0, 0, time.UTC)
	e.r.now = func() time.Time { return clock }
	cfg := Default()
	cfg.Telegram = tg
	cfg.Conversions.Period = "today"
	pb.rows = []store.PostbackRow{{
		TS: clock.Add(-time.Hour), Profit: 12.5, Group: "Promo", Stream: "ru_mobile",
		Country: "ru", Device: "phone", Keyword: "shoes", CID: "c1",
	}}
	if msg, err := e.r.runConversions(context.Background(), cfg); err != nil || !strings.Contains(msg, "profit 12.50") {
		t.Fatalf("manual: %q %v", msg, err)
	}
	m := e.messages()
	if len(m) != 1 || strings.Contains(m[0], "Profit for today") || !strings.Contains(m[0], "Профит за сегодня") || !strings.Contains(m[0], "12.50") {
		t.Fatalf("summary: %q", m)
	}
	want := profitSummaryText("today", time.Time{}, time.Time{}, 12.5, sectionsOf(pb.rows), "ru")
	if m[0] != want || !strings.Contains(m[0], "Promo — 12.50 $") {
		t.Fatalf("got\n%s\nwant\n%s", m[0], want)
	}
}

func TestConvProfileLang(t *testing.T) {
	t.Setenv("EMTDS_ALERT_LANG", "en")
	dir := t.TempDir()
	groups := filepath.Join(dir, "groups.json")
	body := `[{"type":"USER","enabled":true,"prefs":{"lang":"en"}},{"type":"ADMIN","enabled":true,"prefs":{"lang":"ru"}}]`
	if err := os.WriteFile(filepath.Join(dir, "users.json"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := profileLang(groups); got != "ru" {
		t.Fatalf("admins %q", got)
	}
	if err := os.WriteFile(filepath.Join(dir, "admin.json"), []byte(`{"login":"owner","lang":"uk"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := summaryLang(groups); got != "uk" {
		t.Fatalf("admin profile %q", got)
	}
	if got := summaryLang(""); got != "en" {
		t.Fatalf("fallback %q", got)
	}
}

// ---------- telegram ----------

func TestTelegramErrorsDoNotCarryTheToken(t *testing.T) {
	e := newEnv(t)
	secret := Telegram{Token: "123456:SECRET-TOKEN", ChatID: "1"}
	// Wrong token → the server answers 404.
	err := e.r.notify(context.Background(), secret, "hi")
	if err == nil || strings.Contains(err.Error(), "SECRET") {
		t.Errorf("HTTP error: %v", err)
	}
	// Unreachable server → a transport error, which net/http words with the URL.
	e.srv.Close()
	err = e.r.notify(context.Background(), secret, "hi")
	if err == nil || strings.Contains(err.Error(), "SECRET") {
		t.Errorf("transport error leaks the token: %v", err)
	}
	if err := e.r.notify(context.Background(), Telegram{}, "hi"); err == nil {
		t.Error("an unconfigured bot must be an error")
	}
}

// ---------- runner ----------

// saveConfig writes c as the runner's config with the bot signature job off,
// so a test of another job does not download the real signature sources.
// Tests of that job write their config with Save.
func (e *env) saveConfig(c Config) {
	c.BotSignatures.Enabled = false
	if err := Save(e.r.paths.Config, c); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) status() Status {
	st, err := ReadStatus(StatusPath(e.r.paths.Config))
	if err != nil {
		e.t.Fatal(err)
	}
	return st
}

func TestRunnerSchedulesAndPersists(t *testing.T) {
	e := newEnv(t)
	clock := time.Date(2026, 9, 30, 12, 0, 0, 0, time.UTC)
	e.r.now = func() time.Time { return clock }
	e.r.disk = func(string) (uint64, uint64, error) { return 50, 100, nil }
	cfg := Default()
	cfg.Disk.Enabled = true
	cfg.Disk.EveryMinutes = 10
	e.saveConfig(cfg)

	e.r.Tick(context.Background())
	e.r.Wait()
	st := e.status()
	d := st.Jobs[JobDisk]
	if !d.OK || d.Running || !d.LastRun.Equal(clock) || !d.NextRun.Equal(clock.Add(10*time.Minute)) {
		t.Fatalf("disk status = %+v", d)
	}
	if len(st.Jobs) != 1 {
		t.Errorf("disabled jobs must not run: %v", st.Jobs)
	}
	if !st.Heartbeat.Equal(clock) {
		t.Errorf("heartbeat = %v", st.Heartbeat)
	}

	// Not due yet.
	clock = clock.Add(9 * time.Minute)
	e.r.Tick(context.Background())
	e.r.Wait()
	if got := e.status().Jobs[JobDisk].LastRun; !got.Equal(clock.Add(-9 * time.Minute)) {
		t.Errorf("ran before its interval: last run %v", got)
	}
	// Due.
	clock = clock.Add(time.Minute)
	e.r.Tick(context.Background())
	e.r.Wait()
	if got := e.status().Jobs[JobDisk].LastRun; !got.Equal(clock) {
		t.Errorf("did not run when due: last run %v", got)
	}

	// A restarted service reads the schedule back instead of running everything at once.
	r2 := New(e.r.paths, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	r2.now = func() time.Time { return clock.Add(time.Minute) }
	ran := false
	r2.disk = func(string) (uint64, uint64, error) { ran = true; return 50, 100, nil }
	r2.Tick(context.Background())
	r2.Wait()
	if ran {
		t.Error("a restart must not re-run a job that is not due")
	}
}

func TestJobStatusWithoutErrorField(t *testing.T) {
	p := filepath.Join(t.TempDir(), "status.json")
	body := []byte(`{"jobs":{"disk":{"ok":false,"message":"partial"}}}`)
	if err := os.WriteFile(p, body, 0o644); err != nil {
		t.Fatal(err)
	}
	st, err := ReadStatus(p)
	if err != nil {
		t.Fatal(err)
	}
	js := st.Jobs["disk"]
	if js.OK || js.Message != "partial" || js.Error != "" {
		t.Errorf("status without error = %+v", js)
	}
}

func TestRunnerRunNowAndFailure(t *testing.T) {
	e := newEnv(t)
	e.saveConfig(Default()) // everything disabled

	if err := RequestRun(e.r.paths.Config, "rm -rf"); err == nil {
		t.Error("an unknown job name must be refused")
	}
	if err := RequestRun(e.r.paths.Config, JobVirusTotal); err != nil {
		t.Fatal(err)
	}
	if err := RequestRun(e.r.paths.Config, JobTelegramTest); err != nil {
		t.Fatal(err)
	}
	e.r.Tick(context.Background())
	e.r.Wait()
	st := e.status()
	if vt := st.Jobs[JobVirusTotal]; vt.OK || !strings.Contains(vt.Error, "API key") || strings.Contains(vt.Message, "API key") {
		t.Errorf("a requested job runs even when disabled and reports its failure: %+v", vt)
	}
	if tt := st.Jobs[JobTelegramTest]; tt.OK || !tt.NextRun.IsZero() {
		t.Errorf("telegram test without a bot: %+v", tt)
	}
	if _, err := os.Stat(TriggerPath(e.r.paths.Config)); !os.IsNotExist(err) {
		t.Error("the request file must be consumed")
	}

	cfg := Default()
	cfg.Telegram = tg
	e.saveConfig(cfg)
	_ = RequestRun(e.r.paths.Config, JobTelegramTest)
	e.r.Tick(context.Background())
	e.r.Wait()
	if m := e.messages(); len(m) != 1 || !e.status().Jobs[JobTelegramTest].OK {
		t.Errorf("test message: %q, %+v", m, e.status().Jobs[JobTelegramTest])
	}
}

// A config that does not parse or validate stops the schedule instead of
// running on half-understood settings; the heartbeat keeps going so the panel
// can tell "broken config" from "service down".
func TestRunnerBadConfig(t *testing.T) {
	e := newEnv(t)
	ran := false
	e.r.disk = func(string) (uint64, uint64, error) { ran = true; return 1, 1, nil }
	if err := os.WriteFile(e.r.paths.Config, []byte(`{"disk":{"enabled":true,"min_free_percent":250}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	e.r.Tick(context.Background())
	e.r.Wait()
	if ran {
		t.Error("an invalid config must not run jobs")
	}
	if e.status().Heartbeat.IsZero() {
		t.Error("no heartbeat")
	}
}

func TestRunStopsWithContext(t *testing.T) {
	e := newEnv(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { e.r.Run(ctx, time.Millisecond); close(done) }()
	time.Sleep(20 * time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
}

// ---------- refinements ----------

// A source that supports it is asked "anything newer?" instead of being
// downloaded again; the question is only asked when there is a file to keep
// and the URL is the one the answer came from.
func TestGeoDBConditionalDownload(t *testing.T) {
	e := newEnv(t)
	city := testDB(t, "GeoLite2-City-Test.mmdb")
	const stamp = "Tue, 01 Sep 2026 01:38:01 GMT"
	var full, notModified int
	handler := func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("If-Modified-Since") == stamp {
			notModified++
			w.WriteHeader(http.StatusNotModified)
			return
		}
		full++
		w.Header().Set("Last-Modified", stamp)
		_, _ = w.Write(city)
	}
	e.mux.HandleFunc("/city", handler)
	e.mux.HandleFunc("/city-mirror", handler)
	run := func(path string) string {
		t.Helper()
		msg, err := e.r.runGeoDB(context.Background(), GeoDB{Sources: []GeoSource{{Kind: "city", URL: e.srv.URL + path}}})
		if err != nil {
			t.Fatal(err)
		}
		return msg
	}

	if msg := run("/city"); msg != "city: GeoLite2-City updated" || full != 1 {
		t.Fatalf("first run: %q, %d full downloads", msg, full)
	}
	if msg := run("/city"); msg != "city: not modified since "+stamp || full != 1 || notModified != 1 {
		t.Errorf("second run: %q (full %d, 304 %d); want a conditional request answered 304", msg, full, notModified)
	}
	// Another URL: what the first source said does not apply to it.
	if msg := run("/city-mirror"); full != 2 || msg != "city: GeoLite2-City is up to date" {
		t.Errorf("new URL: %q, %d full downloads; want an unconditional download", msg, full)
	}
	// The file is gone: a 304 would leave the engine without a database.
	if err := os.Remove(e.r.paths.CityDB); err != nil {
		t.Fatal(err)
	}
	if msg := run("/city-mirror"); full != 3 || msg != "city: GeoLite2-City updated" {
		t.Errorf("missing file: %q, %d full downloads; want the database back", msg, full)
	}
}

// A domain VirusTotal has never seen is clean as far as it knows; a refused
// key or a spent quota ends the pass at once instead of waiting out every
// remaining domain.
func TestVirusTotalUnknownDomainAndQuota(t *testing.T) {
	e := newEnv(t)
	status := map[string]int{"a.example": http.StatusNotFound, "b.example": http.StatusOK}
	var asked []string
	e.mux.HandleFunc("/api/v3/domains/", func(w http.ResponseWriter, r *http.Request) {
		d := strings.TrimPrefix(r.URL.Path, "/api/v3/domains/")
		asked = append(asked, d)
		code, ok := status[d]
		if !ok {
			code = http.StatusTooManyRequests
		}
		if code != http.StatusOK {
			w.WriteHeader(code)
			return
		}
		_, _ = io.WriteString(w, vtBody(0, 0))
	})
	cfg := Default()
	cfg.Telegram = tg
	cfg.VirusTotal = VirusTotal{APIKey: "k", Domains: []string{"a.example", "b.example"}, Threshold: 1}
	msg, err := e.r.runVirusTotal(context.Background(), cfg)
	if err != nil || msg != "2 domain(s) checked, 0 flagged" {
		t.Errorf("unknown domain: %q, %v; want it counted as checked and clean", msg, err)
	}

	asked = nil
	cfg.VirusTotal.Domains = []string{"a.example", "c.example", "d.example", "e.example"}
	e.r.state(func(st *Status) { st.Flagged = map[string]int{"e.example": 3} })
	msg, err = e.r.runVirusTotal(context.Background(), cfg)
	if err == nil || !strings.Contains(err.Error(), "quota") {
		t.Errorf("quota: err = %v", err)
	}
	if strings.Join(asked, ",") != "a.example,c.example" {
		t.Errorf("asked %v; the pass must stop at the first 429", asked)
	}
	if msg != "1 domain(s) checked, 0 flagged" {
		t.Errorf("message = %q", msg)
	}
	// e.example was never reached: it keeps the state it had, so it does not
	// alert again when the quota is back.
	e.r.state(func(st *Status) {
		if st.Flagged["e.example"] != 3 {
			t.Errorf("flagged state after an aborted pass = %v", st.Flagged)
		}
	})
	if len(e.messages()) != 0 {
		t.Errorf("no alert expected, got %q", e.messages())
	}
}

// The interval counts from the end of a run.
func TestNextRunCountsFromTheEnd(t *testing.T) {
	e := newEnv(t)
	clock := time.Date(2026, 9, 30, 12, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	e.r.now = func() time.Time { mu.Lock(); defer mu.Unlock(); return clock }
	e.r.disk = func(string) (uint64, uint64, error) {
		mu.Lock()
		clock = clock.Add(25 * time.Minute) // the run itself takes 25 minutes
		mu.Unlock()
		return 50, 100, nil
	}
	cfg := Default()
	cfg.Disk.Enabled, cfg.Disk.EveryMinutes = true, 10
	e.saveConfig(cfg)
	e.r.Tick(context.Background())
	e.r.Wait()
	d := e.status().Jobs[JobDisk]
	if want := time.Date(2026, 9, 30, 12, 35, 0, 0, time.UTC); !d.NextRun.Equal(want) {
		t.Errorf("next run = %v; want %v (end of the run + interval)", d.NextRun, want)
	}
	if d.DurationMS != (25 * time.Minute).Milliseconds() {
		t.Errorf("duration = %d ms", d.DurationMS)
	}
}

// A long message is cut on a character boundary: half a rune is invalid UTF-8
// and the API rejects the whole message.
func TestTelegramCutsOnARuneBoundary(t *testing.T) {
	e := newEnv(t)
	if err := e.r.notify(context.Background(), tg, strings.Repeat("ж", 5000)); err != nil {
		t.Fatal(err)
	}
	m := e.messages()[0]
	if got := []rune(m); len(got) != 4001 || got[4000] != '…' || got[3999] != 'ж' {
		t.Errorf("message is %d runes, ends %q", len(got), string(got[len(got)-2:]))
	}
}

// The status file must never be a step behind the state: the heartbeat and a
// finishing job both write it.
func TestStatusFileIsNeverStale(t *testing.T) {
	for i := 0; i < 40; i++ {
		e := newEnv(t)
		e.r.disk = func(string) (uint64, uint64, error) { return 50, 100, nil }
		cfg := Default()
		cfg.Disk.Enabled = true
		e.saveConfig(cfg)
		e.r.Tick(context.Background())
		e.r.Wait()
		if d := e.status().Jobs[JobDisk]; d.Running || d.LastRun.IsZero() || d.NextRun.IsZero() {
			t.Fatalf("round %d: status file after the run = %+v", i, d)
		}
	}
}

// A job interrupted by shutdown keeps its place in the schedule: after the
// restart it is still due, instead of waiting out a full interval.
func TestInterruptedJobStaysDue(t *testing.T) {
	e := newEnv(t)
	started := make(chan struct{})
	e.mux.HandleFunc("/slow", func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-r.Context().Done() // hold the download until the client gives up
	})
	cfg := Default()
	cfg.GeoDB = GeoDB{Enabled: true, EveryMinutes: 3 * 24 * 60, Sources: []GeoSource{{Kind: "city", URL: e.srv.URL + "/slow"}}}
	e.saveConfig(cfg)

	ctx, cancel := context.WithCancel(context.Background())
	e.r.Tick(ctx)
	<-started
	if !e.status().Jobs[JobGeoDB].Running {
		t.Error("the status file must show the job running")
	}
	cancel()
	e.r.Wait()
	st := e.status().Jobs[JobGeoDB]
	if st.Running || !st.LastRun.IsZero() || !st.NextRun.IsZero() {
		t.Fatalf("after an interrupted run: %+v; want it untouched", st)
	}

	// The next process finds it due.
	r2 := New(e.r.paths, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	ran := make(chan struct{}, 1)
	e.mux.HandleFunc("/quick", func(w http.ResponseWriter, r *http.Request) {
		ran <- struct{}{}
		_, _ = w.Write(testDB(t, "GeoLite2-City-Test.mmdb"))
	})
	cfg.GeoDB.Sources[0].URL = e.srv.URL + "/quick"
	e.saveConfig(cfg)
	r2.Tick(context.Background())
	r2.Wait()
	select {
	case <-ran:
	default:
		t.Error("the interrupted job was not retried after the restart")
	}
}

// A broken config is reported once, not on every tick; a request queued while
// the config is broken is still there when it is fixed.
func TestBadConfigIsReportedOnceAndRequestsSurvive(t *testing.T) {
	e := newEnv(t)
	var logged bytes.Buffer
	e.r.log = slog.New(slog.NewTextHandler(&logged, nil))
	e.r.disk = func(string) (uint64, uint64, error) { return 50, 100, nil }
	if err := os.WriteFile(e.r.paths.Config, []byte(`{not json`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := RequestRun(e.r.paths.Config, JobDisk); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		e.r.Tick(context.Background())
	}
	if n := strings.Count(logged.String(), "config not usable"); n != 1 {
		t.Errorf("the config error was logged %d times in 5 ticks; want once", n)
	}
	e.saveConfig(Default())
	e.r.Tick(context.Background())
	e.r.Wait()
	if d := e.status().Jobs[JobDisk]; !d.OK || d.LastRun.IsZero() {
		t.Errorf("the request made while the config was broken was lost: %+v", d)
	}
	if _, err := os.Stat(TriggerPath(e.r.paths.Config) + ".taken"); !os.IsNotExist(err) {
		t.Error("the taken request file was left behind")
	}
}

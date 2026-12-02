package admin

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hasayone/empataso-tds/internal/security"
)

// TestTurnstileOnRecovery checks the captcha gate on password recovery: off leaves the form
// working, on refuses a missing or rejected token before the password changes, an empty save
// keeps the secret, and login does not ask for a token.
func TestTurnstileOnRecovery(t *testing.T) {
	const siteKey = "0xEXAMPLE0000000000000000"
	const secret = "turnstile-secret-example"
	const goodToken = "widget-token-example-ok"
	const badToken = "widget-token-example-no"

	mode := "ok"
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Errorf("siteverify form: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if r.PostForm.Get("secret") != secret {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		switch mode {
		case "down":
			w.WriteHeader(http.StatusBadGateway)
		case "ok":
			_ = json.NewEncoder(w).Encode(map[string]bool{"success": r.PostForm.Get("response") == goodToken})
		default:
			_ = json.NewEncoder(w).Encode(map[string]bool{"success": false})
		}
	}))
	t.Cleanup(fake.Close)

	turnstileMu.Lock()
	prevURL, prevClient := turnstileVerifyURL, turnstileHTTP
	turnstileVerifyURL = fake.URL
	turnstileHTTP = func() *http.Client { return fake.Client() }
	turnstileMu.Unlock()
	t.Cleanup(func() {
		turnstileMu.Lock()
		turnstileVerifyURL, turnstileHTTP = prevURL, prevClient
		turnstileMu.Unlock()
	})

	var logs bytes.Buffer
	hash, err := security.HashPassword("p@ss")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	pw := filepath.Join(dir, "admin.hash")
	s, err := New(Config{
		AdminUser: "admin", PasswordHash: hash, PasswordFile: pw,
		CloudflareFile: filepath.Join(dir, "cloudflare.json"),
		Sessions:       security.NewMemoryStore(), Limiter: allowAll{}, SessionTTL: time.Hour,
		Log: slog.New(slog.NewJSONHandler(&logs, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)

	if code, raw := getCaptcha(t, srv.URL); code != http.StatusOK || strings.Contains(raw, `"enabled":true`) || strings.Contains(raw, secret) {
		t.Fatalf("captcha off: %d", code)
	}

	s.cfMu.Lock()
	s.cfAcct = cfAccount{Token: cfTestToken, AccountID: cfTestAccount, Turnstile: true, TurnstileSiteKey: siteKey, TurnstileSecret: secret}
	s.cfMu.Unlock()

	code, raw := getCaptcha(t, srv.URL)
	if code != http.StatusOK || !strings.Contains(raw, `"enabled":true`) || !strings.Contains(raw, siteKey) || strings.Contains(raw, secret) {
		t.Fatalf("captcha on leaked or skipped the site key: %d", code)
	}

	var out bytes.Buffer
	if err := IssueRecoveryCode(&out, "admin", pw, time.Now()); err != nil {
		t.Fatal(err)
	}
	recCode := strings.TrimSpace(out.String())
	if postRecoverToken(t, srv.URL, recCode, "") != http.StatusBadRequest {
		t.Fatal("missing token was accepted")
	}
	hashStill(t, pw, "p@ss")
	mode = "no"
	if postRecoverToken(t, srv.URL, recCode, badToken) != http.StatusBadRequest {
		t.Fatal("rejected token was accepted")
	}
	hashStill(t, pw, "p@ss")
	mode = "down"
	if postRecoverToken(t, srv.URL, recCode, goodToken) != http.StatusServiceUnavailable {
		t.Fatal("a failed check changed the password")
	}
	hashStill(t, pw, "p@ss")
	mode = "ok"
	if postRecoverToken(t, srv.URL, recCode, goodToken) != http.StatusOK {
		t.Fatal("accepted token was refused")
	}
	hashStill(t, pw, "n3w-pw-1")

	loginBody := `{"login":"admin","password":"n3w-pw-1"}`
	loginResp, err := http.Post(srv.URL+"/api/login", "application/json", strings.NewReader(loginBody))
	if err != nil {
		t.Fatal(err)
	}
	loginResp.Body.Close()
	if loginResp.StatusCode != http.StatusOK {
		t.Fatalf("login without a captcha token: %d", loginResp.StatusCode)
	}

	put := httptest.NewRequest(http.MethodPut, "/api/cloudflare", strings.NewReader(`{"token":"","account_id":"","turnstile_secret":"","turnstile_site_key":""}`))
	rr := httptest.NewRecorder()
	s.handleCloudflarePut(rr, put)
	if rr.Code != http.StatusOK {
		t.Fatalf("empty save: %d", rr.Code)
	}
	if strings.Contains(rr.Body.String(), secret) || strings.Contains(rr.Body.String(), cfTestToken) {
		t.Fatal("settings response contains a secret")
	}
	if got := s.cloudflareAccount(); got.TurnstileSecret != secret || got.TurnstileSiteKey != siteKey || !got.Turnstile || got.Token != cfTestToken {
		t.Fatal("empty save wiped a stored field")
	}

	text := logs.String()
	if strings.Contains(text, secret) || strings.Contains(text, goodToken) || strings.Contains(text, badToken) || strings.Contains(text, recCode) {
		t.Fatal("a captcha secret reached the log")
	}
}

// TestTurnstileWidgetOnRecovery checks the sign-in screen and the recovery form draw the widget,
// the login request stays login and password, and the page never embeds the secret or siteverify.
func TestTurnstileWidgetOnRecovery(t *testing.T) {
	html := spaSource()
	login := spaFunctionLine(html, "loginView")
	must(t, login, "paintTurnstile(q('#recover',el))", "widget beside recover")
	must(t, login, "call('POST','/api/login',{login:q('#l').value,password:q('#p').value})", "login stays without captcha")
	rec := spaFunctionLine(html, "recoverView")
	must(t, rec, "paintTurnstile(q('#rsave',el))", "widget before submit")
	must(t, rec, "body.turnstile=TS_TOKEN", "recover sends the token")
	panel := spaFunctionLine(html, "cloudflarePanel")
	must(t, panel, `id="cf-turnstile"`, "switch in the Cloudflare card")
	mustNot(t, panel, "cur.turnstile_secret", "the secret is not read back")
	mustNot(t, html, "challenges.cloudflare.com/turnstile/v0/siteverify", "siteverify stays on the server")
}

func getCaptcha(t *testing.T, base string) (int, string) {
	t.Helper()
	resp, err := http.Get(base + "/api/recover/captcha")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, string(raw)
}

func postRecoverToken(t *testing.T, base, code, token string) int {
	t.Helper()
	body := map[string]string{"login": "admin", "code": code, "password": "n3w-pw-1"}
	if token != "" {
		body["turnstile"] = token
	}
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.Post(base+"/api/recover", "application/json", bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

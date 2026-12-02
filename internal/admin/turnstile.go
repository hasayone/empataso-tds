package admin

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/hasayone/empataso-tds/internal/security"
)

const turnstileVerifyDefault = "https://challenges.cloudflare.com/turnstile/v0/siteverify"

var (
	errTurnstileReject = errors.New("turnstile rejected")
	errTurnstileDown   = errors.New("turnstile unavailable")

	turnstileMu        sync.Mutex
	turnstileVerifyURL = turnstileVerifyDefault
	turnstileHTTP      = defaultTurnstileClient
)

// turnstileCaptcha is the public answer of GET /api/recover/captcha.
// Enabled is false unless the Cloudflare account is connected and Turnstile is fully set.
// SiteKey is sent only then. The secret is never a field.
type turnstileCaptcha struct {
	Enabled bool   `json:"enabled"`
	SiteKey string `json:"site_key,omitempty"`
}

// handleRecoverCaptcha tells the sign-in page whether to draw Turnstile and, if so, the site key.
// It is mounted without a session. The secret stays on the server. A disabled or incomplete
// captcha answers {"enabled": false} and the recovery form stays as it is.
func (s *Server) handleRecoverCaptcha(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	a := s.cloudflareAccount()
	if !a.turnstileReady() {
		writeJSON(w, http.StatusOK, turnstileCaptcha{})
		return
	}
	writeJSON(w, http.StatusOK, turnstileCaptcha{Enabled: true, SiteKey: a.TurnstileSiteKey})
}

// checkTurnstile checks the recovery token when captcha is on.
// ctx bounds the call to siteverify. token is the widget value from the body; ip is the
// client address sent as remoteip. It returns nil when captcha is off, or when siteverify
// accepts the token. A missing or rejected token is errTurnstileReject. A failed call to
// siteverify is errTurnstileDown. The token and the secret are not logged.
func (s *Server) checkTurnstile(ctx context.Context, token, ip string) error {
	a := s.cloudflareAccount()
	if !a.turnstileReady() {
		return nil
	}
	token = strings.TrimSpace(token)
	if !turnstileTokenOK(token) {
		return errTurnstileReject
	}
	return verifyTurnstile(ctx, a.TurnstileSecret, token, ip)
}

// turnstileTokenOK reports whether token can be sent to siteverify.
// An empty value and anything outside the widget alphabet is refused before the call.
func turnstileTokenOK(token string) bool {
	if len(token) < 20 || len(token) > 2048 {
		return false
	}
	for _, r := range token {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '.' || r == '_' || r == '-':
		default:
			return false
		}
	}
	return true
}

// verifyTurnstile posts secret and token to the Turnstile siteverify endpoint.
// secret is the account secret and is sent only in the form body. token is the widget
// value. ip is optional and omitted when empty. It returns nil when Cloudflare answers
// success. A definite rejection is errTurnstileReject. Any other failure, including a
// private address, is errTurnstileDown. The response body is not returned.
func verifyTurnstile(ctx context.Context, secret, token, ip string) error {
	turnstileMu.Lock()
	rawURL := turnstileVerifyURL
	client := turnstileHTTP()
	turnstileMu.Unlock()
	if !turnstileURLAllowed(rawURL) || client == nil {
		return errTurnstileDown
	}
	form := url.Values{}
	form.Set("secret", secret)
	form.Set("response", token)
	if ip != "" {
		form.Set("remoteip", ip)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, rawURL, strings.NewReader(form.Encode()))
	if err != nil {
		return errTurnstileDown
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := client.Do(req)
	if err != nil {
		return errTurnstileDown
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if err != nil || resp.StatusCode != http.StatusOK {
		return errTurnstileDown
	}
	var out struct {
		Success bool `json:"success"`
	}
	if json.Unmarshal(raw, &out) != nil {
		return errTurnstileDown
	}
	if !out.Success {
		return errTurnstileReject
	}
	return nil
}

// turnstileURLAllowed reports whether raw is the siteverify address we may call.
// https is allowed. http is allowed only for the loopback address the tests use.
func turnstileURLAllowed(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return false
	}
	if u.Scheme == "https" {
		return true
	}
	host := u.Hostname()
	return u.Scheme == "http" && (host == "127.0.0.1" || host == "localhost" || host == "::1")
}

// defaultTurnstileClient returns the client that calls siteverify.
// It dials only public addresses and does not follow redirects, so the secret cannot be
// sent to a private host or to a second URL.
func defaultTurnstileClient() *http.Client {
	dialer := &net.Dialer{Timeout: 8 * time.Second, Control: security.GuardDial}
	return &http.Client{
		Timeout: 10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
		Transport: &http.Transport{
			DialContext:           dialer.DialContext,
			ResponseHeaderTimeout: 8 * time.Second,
			MaxIdleConns:          2,
			IdleConnTimeout:       30 * time.Second,
		},
	}
}

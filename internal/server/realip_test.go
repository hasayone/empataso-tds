package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func newRealIP(t *testing.T) *RealIP {
	t.Helper()
	r, err := NewRealIP([]string{"10.0.0.0/8", "173.245.48.0/20"})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestRealIP_UntrustedPeerIgnoresHeaders(t *testing.T) {
	r := newRealIP(t)
	// The peer is NOT trusted — XFF must be ignored (anti-spoofing).
	h := http.Header{"X-Forwarded-For": {"1.2.3.4"}}
	got := r.From("8.8.8.8:5555", h)
	if got.String() != "8.8.8.8" {
		t.Errorf("expected peer address 8.8.8.8, got %s", got)
	}
}

func TestRealIP_TrustedPeerUsesXFF(t *testing.T) {
	r := newRealIP(t)
	// The peer is trusted (10.x). The real client is the rightmost untrusted one in XFF.
	h := http.Header{"X-Forwarded-For": {"203.0.113.7, 10.0.0.5"}}
	got := r.From("10.0.0.5:443", h)
	if got.String() != "203.0.113.7" {
		t.Errorf("expected client 203.0.113.7, got %s", got)
	}
}

func TestRealIP_CloudflareHeader(t *testing.T) {
	r := newRealIP(t)
	// The peer is Cloudflare (trusted). CF-Connecting-IP takes priority over XFF.
	h := http.Header{
		"Cf-Connecting-Ip": {"198.51.100.22"},
		"X-Forwarded-For":  {"1.2.3.4"},
	}
	got := r.From("173.245.48.10:443", h)
	if got.String() != "198.51.100.22" {
		t.Errorf("expected CF-Connecting-IP 198.51.100.22, got %s", got)
	}
}

func TestRealIP_SpoofedXFFFromUntrusted(t *testing.T) {
	r := newRealIP(t)
	// The client itself sends CF-Connecting-IP, but the peer is untrusted — don't trust it.
	h := http.Header{"Cf-Connecting-Ip": {"10.0.0.1"}}
	got := r.From("8.8.8.8:1", h)
	if got.String() != "8.8.8.8" {
		t.Errorf("spoofing must not pass; got %s", got)
	}
}

// ViaTrustedProxy is what gates CDN headers about the visitor: true only when
// the immediate peer is a configured proxy, whatever headers the request has.
func TestViaTrustedProxy(t *testing.T) {
	r, err := NewRealIP([]string{"10.0.0.0/8"})
	if err != nil {
		t.Fatal(err)
	}
	cases := map[string]bool{"10.1.2.3:443": true, "203.0.113.9:443": false, "garbage": false}
	for peer, want := range cases {
		var got bool
		h := r.Middleware(http.HandlerFunc(func(_ http.ResponseWriter, req *http.Request) {
			got = ViaTrustedProxy(req.Context())
		}))
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.RemoteAddr = peer
		req.Header.Set("X-Forwarded-For", "10.9.9.9") // a header cannot make a peer trusted
		h.ServeHTTP(httptest.NewRecorder(), req)
		if got != want {
			t.Errorf("peer %s: via trusted proxy = %v; want %v", peer, got, want)
		}
	}
	if ViaTrustedProxy(context.Background()) {
		t.Error("a bare context is not a trusted request")
	}
}

// TestRealIP_WorkerFetch checks the Cloudflare Worker fetch address: a trusted
// peer may take the visitor from X-Real-IP or X-Forwarded-For, and only then.
func TestRealIP_WorkerFetch(t *testing.T) {
	r := newRealIP(t)
	const (
		worker   = "2a06:98c0:3600::103"
		expanded = "2a06:98c0:3600:0:0:0:0:103"
		trusted  = "10.0.0.5:443"
		direct   = "8.8.8.8:5555"
	)
	tests := []struct {
		name, peer, cf, realIP, xff, want string
	}{
		{name: "x-real-ip ipv4", peer: trusted, cf: worker, realIP: "203.0.113.8", xff: "198.51.100.9", want: "203.0.113.8"},
		{name: "x-real-ip ipv6", peer: trusted, cf: expanded, realIP: "2001:db8:1::10", want: "2001:db8:1::10"},
		{name: "x-real-ip mapped ipv4", peer: trusted, cf: "2A06:98C0:3600::103", realIP: "::ffff:203.0.113.8", want: "203.0.113.8"},
		{name: "xff only", peer: trusted, cf: worker, xff: "not-an-ip, 203.0.113.50", want: "203.0.113.50"},
		{name: "xff skips worker address", peer: trusted, cf: worker, xff: worker + ", 203.0.113.60", want: "203.0.113.60"},
		{name: "ordinary cf ignores x-real-ip", peer: trusted, cf: "198.51.100.22", realIP: "203.0.113.8", xff: "1.2.3.4", want: "198.51.100.22"},
		{name: "untrusted ignores spoofed worker", peer: direct, cf: worker, realIP: "203.0.113.8", xff: "203.0.113.9", want: "8.8.8.8"},
		{name: "worker x-real-ip not substituted", peer: trusted, cf: worker, realIP: expanded, xff: "203.0.113.51, 198.51.100.1", want: "203.0.113.51"},
		{name: "empty and garbage keep cf", peer: trusted, cf: expanded, realIP: "not-an-ip", xff: "also-bad, " + worker, want: worker},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h := make(http.Header)
			if tc.cf != "" {
				h.Set("CF-Connecting-IP", tc.cf)
			}
			if tc.realIP != "" {
				h.Set("X-Real-IP", tc.realIP)
			}
			if tc.xff != "" {
				h.Set("X-Forwarded-For", tc.xff)
			}
			got := r.From(tc.peer, h)
			if got.String() != tc.want {
				t.Errorf("got %s, want %s", got, tc.want)
			}
		})
	}
}

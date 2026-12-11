// Package server — the engine's HTTP layer: middleware and resolution of the client's real IP.
package server

import (
	"context"
	"net"
	"net/http"
	"net/netip"
	"strings"

	"github.com/hasayone/empataso-tds/internal/ipindex"
)

// cloudflareWorkerFetchIP is the CF-Connecting-IP Cloudflare writes when a Worker
// in another zone fetches this host. The visitor address is then in X-Real-IP
// or X-Forwarded-For. Different textual forms of this address are one address.
var cloudflareWorkerFetchIP = netip.MustParseAddr("2a06:98c0:3600::103")

// RealIP determines the client's real IP, trusting the proxy headers
// (X-Forwarded-For / CF-Connecting-IP) ONLY if the immediate peer is in
// the trusted proxies list (trusted_proxies). This closes IP spoofing:
// headers from an untrusted peer are ignored.
type RealIP struct {
	trusted *ipindex.Index
}

// NewRealIP builds a resolver from a list of trusted CIDR/IP (same format as in .dat).
func NewRealIP(cidrs []string) (*RealIP, error) {
	idx, err := ipindex.Parse(strings.NewReader(strings.Join(cidrs, "\n")))
	if err != nil {
		return nil, err
	}
	return &RealIP{trusted: idx}, nil
}

func (r *RealIP) isTrusted(a netip.Addr) bool {
	_, ok := r.trusted.Lookup(a)
	return ok
}

// From computes the client IP from the peer address and request headers.
// remoteAddr is the immediate peer, host or host:port. h carries the proxy headers.
// An untrusted peer yields that peer address; its headers are ignored.
// A trusted peer uses CF-Connecting-IP when it parses. Only the Cloudflare Worker
// fetch address is replaced, by the visitor from X-Real-IP or X-Forwarded-For.
// Any other CF-Connecting-IP is returned as-is. Without it, X-Forwarded-For is
// walked right to left for the first untrusted address. Invalid header text is
// skipped. There is no error return.
func (r *RealIP) From(remoteAddr string, h http.Header) netip.Addr {
	peer := parseHostAddr(remoteAddr)
	if !peer.IsValid() || !r.isTrusted(peer) {
		return peer
	}
	// The peer is a trusted edge. CF-Connecting-IP is more reliable (Cloudflare overwrites it).
	if cf := strings.TrimSpace(h.Get("CF-Connecting-IP")); cf != "" {
		if a, err := netip.ParseAddr(cf); err == nil {
			a = a.Unmap()
			if a == cloudflareWorkerFetchIP {
				if visitor, ok := workerVisitor(h); ok {
					return visitor
				}
			}
			return a
		}
	}
	// XFF: go right to left, the first UNtrusted address is the real client.
	parts := splitXFF(h.Values("X-Forwarded-For"))
	for i := len(parts) - 1; i >= 0; i-- {
		a, err := netip.ParseAddr(parts[i])
		if err != nil {
			continue
		}
		a = a.Unmap()
		if !r.isTrusted(a) {
			return a
		}
	}
	return peer
}

// Middleware puts the computed client IP into the request context.
func (r *RealIP) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		ip := r.From(req.RemoteAddr, req.Header)
		ctx := context.WithValue(req.Context(), clientIPKey{}, ip)
		if peer := parseHostAddr(req.RemoteAddr); peer.IsValid() && r.isTrusted(peer) {
			ctx = context.WithValue(ctx, viaProxyKey{}, true)
		}
		next.ServeHTTP(w, req.WithContext(ctx))
	})
}

type clientIPKey struct{}
type viaProxyKey struct{}

// ViaTrustedProxy reports whether the request arrived through a trusted proxy.
// Headers a CDN adds about the visitor (CF-IPCountry and the like) mean
// something only then: from anyone else they are whatever the client typed.
func ViaTrustedProxy(ctx context.Context) bool {
	ok, _ := ctx.Value(viaProxyKey{}).(bool)
	return ok
}

// ClientIP retrieves the client IP from the context (check validity via IsValid).
func ClientIP(ctx context.Context) netip.Addr {
	if a, ok := ctx.Value(clientIPKey{}).(netip.Addr); ok {
		return a
	}
	return netip.Addr{}
}

func parseHostAddr(remoteAddr string) netip.Addr {
	host := remoteAddr
	if h, _, err := net.SplitHostPort(remoteAddr); err == nil {
		host = h
	}
	a, err := netip.ParseAddr(strings.TrimSpace(host))
	if err != nil {
		return netip.Addr{}
	}
	return a.Unmap()
}

// workerVisitor returns the visitor a Cloudflare Worker fetch left in the headers.
// h is the request headers. X-Real-IP is used when it parses as an IP other than
// cloudflareWorkerFetchIP; otherwise the leftmost X-Forwarded-For entry that parses
// and is not that address. The bool is false when neither header has such an
// address. Invalid text is skipped and does not produce an error.
func workerVisitor(h http.Header) (netip.Addr, bool) {
	if a, ok := parseHeaderIP(h.Get("X-Real-IP")); ok {
		return a, true
	}
	for _, p := range splitXFF(h.Values("X-Forwarded-For")) {
		if a, ok := parseHeaderIP(p); ok {
			return a, true
		}
	}
	return netip.Addr{}, false
}

// parseHeaderIP parses one proxy-header address.
// s is a single field, not a comma-separated list. The address is returned unmapped.
// ok is false when s is empty, not an IP, or equal to cloudflareWorkerFetchIP.
// A parse failure is reported as ok false, not as an error.
func parseHeaderIP(s string) (netip.Addr, bool) {
	a, err := netip.ParseAddr(strings.TrimSpace(s))
	if err != nil {
		return netip.Addr{}, false
	}
	a = a.Unmap()
	if a == cloudflareWorkerFetchIP {
		return netip.Addr{}, false
	}
	return a, true
}

// splitXFF splits X-Forwarded-For values (possibly several headers,
// each a comma-separated list) into a flat slice of strings.
func splitXFF(values []string) []string {
	var out []string
	for _, v := range values {
		for _, p := range strings.Split(v, ",") {
			if p = strings.TrimSpace(p); p != "" {
				out = append(out, p)
			}
		}
	}
	return out
}

package admin

import (
	"crypto/x509"
	"regexp"
	"strings"
	"time"

	"github.com/hasayone/empataso-tds/internal/config"
)

// certNameRe matches a lowercase DNS name with at least two labels whose top label starts with a
// letter, so an IP address never matches. deploy/apply-edge.sh (edge_cert_name_ok) uses the same rule.
var certNameRe = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]([a-z0-9-]{0,61}[a-z0-9])?$`)

// certTarget is one name the schedule may hold a certificate for: the host of a stored row, or
// admin.<host> of an admin domain (admin is true then). row is the stored row the name belongs to.
type certTarget struct {
	host  string
	row   config.Domain
	admin bool
}

// certTargets returns the names of list that may hold a certificate, in list order, the host of a
// row before its admin.<host>. list is domains.json. A row certHost refuses gives no name; an admin
// domain (config.IsAdminDomain) also gives admin.<host> when certNameOK accepts it.
func certTargets(list []config.Domain) []certTarget {
	out := make([]certTarget, 0, len(list))
	for _, d := range list {
		host, ok := certHost(d)
		if !ok {
			continue
		}
		out = append(out, certTarget{host: host, row: d})
		if admin := "admin." + host; config.IsAdminDomain(d) && certNameOK(admin) {
			out = append(out, certTarget{host: admin, row: d, admin: true})
		}
	}
	return out
}

// certHost returns the name a certificate would be ordered for and whether d may have one.
// d is the stored row. A row with a Cloudflare zone, a port, an IP address or a name certNameOK
// refuses gives false, and so does a row named admin.*: such a name gets a certificate only as
// the admin host of its domain (certTargets).
func certHost(d config.Domain) (string, bool) {
	if d.CfZoneID != "" {
		return "", false
	}
	host := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(d.Host)), ".")
	if strings.HasPrefix(host, "admin.") || !certNameOK(host) {
		return "", false
	}
	return host, true
}

// certNameOK reports whether host is a DNS name of at most 253 characters matching certNameRe.
func certNameOK(host string) bool {
	return len(host) <= 253 && certNameRe.MatchString(host)
}

// certWanted reports whether t needs an order now, ignoring the retry time and DNS.
// held is the certificate stored for t.host or nil and now the current time. A held certificate
// is renewed when renewDue says so. Without one, the row must be enabled. The host of a row is then
// ordered when the check found it on this server with an untrusted certificate, or for a Namecheap
// purchase that is not OK. An admin host is ordered when its own check is not OK while the check
// of the row found this server (OK, or untrusted).
func certWanted(t certTarget, held *x509.Certificate, now time.Time) bool {
	if held != nil {
		return renewDue(held, now)
	}
	d := t.row
	if d.Disabled {
		return false
	}
	if t.admin {
		return !d.AdminOK && (d.OK || d.Reason == reasonUntrusted)
	}
	return d.Reason == reasonUntrusted || (d.Registrar == namecheapRegistrar && !d.OK)
}

// checkedOK reports whether the last domain check passed for t: AdminOK of the row for an admin
// host, OK of the row otherwise.
func (t certTarget) checkedOK() bool {
	if t.admin {
		return t.row.AdminOK
	}
	return t.row.OK
}

// renewDue reports whether c should be ordered again at now: its remaining time is below
// certRenewBefore, or below a third of its lifetime when that is shorter, so a short-lived
// certificate is not ordered again on every tick.
func renewDue(c *x509.Certificate, now time.Time) bool {
	before := certRenewBefore
	if third := c.NotAfter.Sub(c.NotBefore) / 3; third < before {
		before = third
	}
	return c.NotAfter.Sub(now) < before
}

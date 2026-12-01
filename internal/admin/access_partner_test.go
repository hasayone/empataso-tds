package admin

import (
	"net/http"
	"testing"

	"github.com/hasayone/empataso-tds/internal/security"
)

// TestAccessPartnerCapabilityRoutes pins partner API rules to integrations plus one capability.
func TestAccessPartnerCapabilityRoutes(t *testing.T) {
	caps := map[string]section{
		"GET /api/partners/{id}/stats":       secIntegrationsStats,
		"GET /api/partners/{id}/conversions": secIntegrationsConversions,
		"GET /api/partners/{id}/offers":      secIntegrationsOffers,
		"GET /api/partners/{id}/balance":     secIntegrationsBalance,
	}
	for p, cap := range caps {
		rule, ok := routeAccess[p]
		if !ok || rule.sec != secIntegrations || rule.admin || len(rule.also) != 1 || rule.also[0] != cap {
			t.Errorf("%s: rule %+v ok=%v", p, rule, ok)
		}
	}
}

// TestAccessPartnerHTTP403 refuses balance and allows stats when only stats is granted.
func TestAccessPartnerHTTP403(t *testing.T) {
	e := newPartnersEnv(t)
	if _, err := e.s.createUser(userDraft{
		Login: "statsonly", Password: "statsonly", Type: security.UserRegular, Enabled: true,
		Access: security.Access{
			Sections: []string{"integrations", "integrations_stats"},
			Grants:   map[string]security.Grant{},
		},
	}); err != nil {
		t.Fatal(err)
	}
	c := newClient(t)
	code, csrf := login(t, c, e.srv.URL, "statsonly", "statsonly")
	if code != http.StatusOK {
		t.Fatalf("login %d", code)
	}
	if resp := csrfDo(t, c, http.MethodGet, e.srv.URL+"/api/partners/1/balance", csrf, nil); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("balance %d want 403", resp.StatusCode)
	}
	resp := csrfDo(t, c, http.MethodGet, e.srv.URL+"/api/partners/1/stats", csrf, nil)
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusForbidden {
		t.Fatalf("stats forbidden")
	}
}
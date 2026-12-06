package admin

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hasayone/empataso-tds/internal/config"
	"github.com/hasayone/empataso-tds/internal/security"
)

const (
	savedOfferURL   = "https://saved-offer.example/go"
	savedLandingURL = "https://saved-landing.example/page"
	typedOfferURL   = "https://typed-offer.example/no"
)

// catalogDepsServer is an admin with users, boards and the catalogs the simulator
// and board transfer read. The directory is temporary.
func catalogDepsServer(t *testing.T) (*httptest.Server, *Server) {
	t.Helper()
	dir := t.TempDir()
	hash, err := security.HashPassword("p@ss")
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(Config{
		AdminUser: "admin", PasswordHash: hash,
		Sessions:  security.NewMemoryStore(),
		UsersFile: filepath.Join(dir, "users.json"),
		DataDir:   dir,
		Groups:    &memGroups{},
		Boards:    NewJSONStore[config.Board](filepath.Join(dir, "boards.json")),
		Offers:    NewJSONStore[config.Offer](filepath.Join(dir, "offers.json")),
		Landings:  NewJSONStore[config.Landing](filepath.Join(dir, "landings.json")),
		Sources:   NewJSONStore[config.TrafficSource](filepath.Join(dir, "sources.json")),
		Networks:  NewJSONStore[config.AffiliateNetwork](filepath.Join(dir, "networks.json")),
		Limiter:   allowAll{}, SessionTTL: time.Hour, CookieSecure: false,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := s.cfg.Boards.Save(ctx, []config.Board{
		{ID: config.MainBoardID, Name: mainBoardName},
		{ID: "seo", Name: "SEO"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.cfg.Offers.Save(ctx, []config.Offer{{
		ID: "9", Name: "Saved offer", URL: savedOfferURL, Status: true, BoardID: config.MainBoardID,
	}}); err != nil {
		t.Fatal(err)
	}
	if err := s.cfg.Landings.Save(ctx, []config.Landing{{
		ID: "8", Name: "Saved landing", URL: savedLandingURL, Status: true, BoardID: config.MainBoardID,
	}}); err != nil {
		t.Fatal(err)
	}
	if err := s.cfg.Sources.Save(ctx, []config.TrafficSource{{
		ID: "sa", Name: "Saved source", BoardID: config.MainBoardID,
		Parameters: map[string]string{"sub_id_1": "secretkey"},
	}}); err != nil {
		t.Fatal(err)
	}
	hs := httptest.NewServer(s.Handler())
	t.Cleanup(hs.Close)
	return hs, s
}

// catalogDepsUser creates a regular user who may open every board, with access,
// and returns the login session. base is the server URL.
func catalogDepsUser(t *testing.T, s *Server, base string, access security.Access) (*http.Client, string) {
	t.Helper()
	u, err := s.createUser(userDraft{
		Login: "narrow", Password: "secret1", Type: security.UserRegular, Enabled: true, Access: access,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.users.Update(u.ID, func(user *security.User) error {
		user.AllBoards = true
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.persistUsers(); err != nil {
		t.Fatal(err)
	}
	c := newClient(t)
	code, csrf := login(t, c, base, "narrow", "secret1")
	if code != http.StatusOK || csrf == "" {
		t.Fatalf("login %d", code)
	}
	return c, csrf
}

// setCatalogAccess replaces the stored access of login and keeps AllBoards.
func setCatalogAccess(t *testing.T, s *Server, login string, access security.Access) {
	t.Helper()
	u, ok := s.users.ByLogin(login)
	if !ok {
		t.Fatalf("no user %s", login)
	}
	if err := s.users.Update(u.ID, func(user *security.User) error {
		user.Access = access
		user.AllBoards = true
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func toolsOnlyAccess() security.Access {
	full := security.Grant{Mode: security.ModeFull}
	return security.Access{
		Sections: []string{string(secTools)},
		Grants: map[string]security.Grant{
			resOffers: full, resLandings: full, resSources: full,
		},
	}
}

func toolsAndCatalogsAccess() security.Access {
	acc := toolsOnlyAccess()
	acc.Sections = []string{string(secTools), string(secOffers), string(secLandings), string(secSources)}
	return acc
}

func simGroupsForCatalogs() []config.Group {
	vip := config.Rules{SubIDs: map[string]config.SubIDFilter{
		"sub_id_1": {Flag: config.FlagB, Values: []string{"vip"}},
	}}
	return []config.Group{
		{ID: "og", Status: true, Redirect: "show_text", Out: "FALLBACK", Streams: []config.Stream{{
			Name: "go", Status: true,
			Out:  config.Output{Offers: []config.ShareRef{{ID: "9", Share: 1}}},
		}}},
		{ID: "lg", Status: true, Redirect: "show_text", Out: "FALLBACK", Streams: []config.Stream{{
			Name: "go", Status: true,
			Out:  config.Output{Landings: []config.ShareRef{{ID: "8", Share: 1}}},
		}}},
		{ID: "sg", Status: true, SourceID: "sa", Redirect: "show_text", Out: "PLAIN", Streams: []config.Stream{{
			Name: "vip", Status: true, Rules: vip,
			Out: config.Output{Redirect: "show_text", Out: "VIP"},
		}}},
	}
}

// postSimulate posts one simulation and returns the status and the raw body.
func postSimulate(t *testing.T, c *http.Client, base, csrf string, req simRequest) (int, string) {
	t.Helper()
	raw, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	httpReq, err := http.NewRequest(http.MethodPost, base+"/api/simulate", strings.NewReader(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("X-CSRF-Token", csrf)
	resp, err := c.Do(httpReq)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, string(body)
}

func simRequestFor(group, query string, offers []config.Offer) simRequest {
	var req simRequest
	req.Groups, req.Group = simGroupsForCatalogs(), group
	req.Visitor.IP, req.Visitor.UserAgent, req.Visitor.Query = "8.8.8.8", uaDesktop, query
	req.Offers = offers
	return req
}

// TestSimulateCatalogSections checks that a tools role without the offer,
// landing or source sections does not receive saved catalog addresses, and
// does once those sections are open.
func TestSimulateCatalogSections(t *testing.T) {
	hs, s := catalogDepsServer(t)
	c, csrf := catalogDepsUser(t, s, hs.URL, toolsOnlyAccess())

	code, body := postSimulate(t, c, hs.URL, csrf, simRequestFor("og", "", nil))
	if code != http.StatusOK || strings.Contains(body, savedOfferURL) {
		t.Fatalf("saved offer without the section: %d %s", code, body)
	}
	code, body = postSimulate(t, c, hs.URL, csrf, simRequestFor("lg", "", nil))
	if code != http.StatusOK || strings.Contains(body, savedLandingURL) {
		t.Fatalf("saved landing without the section: %d %s", code, body)
	}
	typed := simRequestFor("og", "", []config.Offer{{ID: "9", URL: typedOfferURL, Status: true}})
	code, body = postSimulate(t, c, hs.URL, csrf, typed)
	if code != http.StatusOK || strings.Contains(body, typedOfferURL) || strings.Contains(body, savedOfferURL) {
		t.Fatalf("typed offer without the section: %d %s", code, body)
	}
	code, body = postSimulate(t, c, hs.URL, csrf, simRequestFor("sg", "?secretkey=vip", nil))
	if code != http.StatusOK || strings.Contains(body, `"selected":"vip"`) {
		t.Fatalf("stored source applied without the section: %d %s", code, body)
	}

	setCatalogAccess(t, s, "narrow", toolsAndCatalogsAccess())
	code, body = postSimulate(t, c, hs.URL, csrf, simRequestFor("og", "", nil))
	if code != http.StatusOK || !strings.Contains(body, savedOfferURL) {
		t.Fatalf("saved offer with the section: %d %s", code, body)
	}
	code, body = postSimulate(t, c, hs.URL, csrf, simRequestFor("lg", "", nil))
	if code != http.StatusOK || !strings.Contains(body, savedLandingURL) {
		t.Fatalf("saved landing with the section: %d %s", code, body)
	}
	code, body = postSimulate(t, c, hs.URL, csrf, simRequestFor("sg", "?secretkey=vip", nil))
	if code != http.StatusOK || !strings.Contains(body, `"selected":"vip"`) {
		t.Fatalf("stored source with the section: %d %s", code, body)
	}
}

// TestBoardTransferRequiresOfferSection refuses import and move of an offer
// list when the grant is full but the offers section is closed, and allows
// the import once the section is open. An s2s list follows the flows section.
func TestBoardTransferRequiresOfferSection(t *testing.T) {
	hs, s := catalogDepsServer(t)
	c, csrf := catalogDepsUser(t, s, hs.URL, toolsOnlyAccess())
	offerPick := boardPickBody{From: "main", Offers: []string{"9"}}
	resp, raw := boardJSON(t, c, http.MethodPost, hs.URL+"/api/boards/import", "seo", csrf, offerPick)
	if resp.StatusCode != http.StatusForbidden || !strings.Contains(string(raw), `"forbidden"`) {
		t.Fatalf("import without offers: %d %s", resp.StatusCode, raw)
	}
	resp, raw = boardJSON(t, c, http.MethodPost, hs.URL+"/api/boards/move", "seo", csrf, boardPickBody{To: "main", Offers: []string{"9"}})
	if resp.StatusCode != http.StatusForbidden || !strings.Contains(string(raw), `"forbidden"`) {
		t.Fatalf("move without offers: %d %s", resp.StatusCode, raw)
	}

	closedS2S := viewer{
		sections: map[string]bool{string(secOffers): true},
		grants:   map[string]security.Grant{resS2S: {Mode: security.ModeFull}, resOffers: {Mode: security.ModeFull}},
	}
	if msg := boardTransferCreateAccess(closedS2S, boardPickBody{S2S: []string{"pb"}}); msg != "forbidden" {
		t.Fatalf("s2s without flows: %q", msg)
	}
	closedS2S.sections[string(secFlows)] = true
	if msg := boardTransferCreateAccess(closedS2S, boardPickBody{S2S: []string{"pb"}}); msg != "" {
		t.Fatalf("s2s with flows: %q", msg)
	}
	if msg := boardTransferCreateAccess(closedS2S, boardPickBody{}); msg != "" {
		t.Fatalf("empty pick: %q", msg)
	}

	setCatalogAccess(t, s, "narrow", toolsAndCatalogsAccess())
	resp, raw = boardJSON(t, c, http.MethodPost, hs.URL+"/api/boards/import", "seo", csrf, offerPick)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("import with offers: %d %s", resp.StatusCode, raw)
	}
	var out boardImportResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if out.Copied.Offers != 1 || out.Map.Offers["9"] == "" {
		t.Fatalf("copied: %+v", out)
	}
}

// TestOfferPayoutModelHiddenWithProfit checks that a role which cannot see
// profit gets no payout model or payout parameter on the list or the card,
// and that a save by that role keeps the stored values. A new offer stores
// them empty.
func TestOfferPayoutModelHiddenWithProfit(t *testing.T) {
	rig := newRolesRig(t, "")
	seed := config.Offer{
		ID: "pm1", Name: "p", URL: "https://x.example/", Status: true,
		PayoutModel: "cpl", Payout: 5, PayoutCurrency: "USD", PayoutParam: true, CplAutoSale: true,
	}
	if code, raw := rig.adminAPI(t, http.MethodPost, "/api/offers", seed); code != http.StatusCreated {
		t.Fatalf("seed %d %s", code, raw)
	}
	rig.setRole(t, editorAccess("profit"))
	for _, path := range []string{"/api/offers", "/api/offers/pm1"} {
		_, body := rig.get(t, rig.user, path)
		if strings.Contains(body, "payout_model") || strings.Contains(body, "payout_param") || strings.Contains(body, "cpl_auto_sale") || strings.Contains(body, "payout_currency") || strings.Contains(body, `"payout"`) {
			t.Errorf("%s leaks the payout fields: %s", path, body)
		}
	}
	changed := seed
	changed.Name, changed.PayoutModel, changed.PayoutParam = "renamed", "cpc", false
	changed.Payout, changed.PayoutCurrency = 99, "EUR"
	code, raw := rig.api(t, rig.user, rig.ucsrf, http.MethodPut, "/api/offers/pm1", changed)
	if code != http.StatusOK || strings.Contains(string(raw), "payout_model") || strings.Contains(string(raw), "payout_param") || strings.Contains(string(raw), "cpl_auto_sale") {
		t.Fatalf("replace %d %s", code, raw)
	}
	var stored config.Offer
	_, adminBody := rig.get(t, rig.admin, "/api/offers/pm1")
	if err := json.Unmarshal([]byte(adminBody), &stored); err != nil {
		t.Fatal(err)
	}
	if stored.Name != "renamed" || stored.PayoutModel != "cpl" || !stored.PayoutParam || !stored.CplAutoSale || stored.Payout != 5 || stored.PayoutCurrency != "USD" {
		t.Fatalf("stored payout fields: %+v", stored)
	}

	created := config.Offer{
		ID: "pm2", Name: "n", URL: "https://y.example/", Status: true,
		PayoutModel: "cpc", Payout: 10, PayoutCurrency: "USD", PayoutParam: true, CplAutoSale: true,
	}
	if code, raw := rig.api(t, rig.user, rig.ucsrf, http.MethodPost, "/api/offers", created); code != http.StatusCreated {
		t.Fatalf("create %d %s", code, raw)
	}
	_, adminBody = rig.get(t, rig.admin, "/api/offers/pm2")
	var fresh config.Offer
	if err := json.Unmarshal([]byte(adminBody), &fresh); err != nil {
		t.Fatal(err)
	}
	if fresh.PayoutModel != "" || fresh.PayoutParam || fresh.CplAutoSale || fresh.Payout != 0 || fresh.PayoutCurrency != "" {
		t.Fatalf("new offer kept a payout the role cannot see: %+v", fresh)
	}
}

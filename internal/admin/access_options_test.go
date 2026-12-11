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

func TestReadOnlyAndNoStatsAndExpiry(t *testing.T) {
	s := accessTestServer(t)
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	secs := sectionStrings(append(append([]section{}, userSections...), integrationSections...))
	guest, err := s.createUser(userDraft{
		Login: "guest", Password: "secret1", Type: security.UserRegular, Enabled: true,
		Access: security.Access{Sections: secs, Grants: map[string]security.Grant{}, ReadOnly: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	dev, err := s.createUser(userDraft{
		Login: "dev", Password: "secret1", Type: security.UserRegular, Enabled: true,
		Access: security.Access{Sections: append([]string{}, secs...), Grants: map[string]security.Grant{}, NoStats: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.createUser(userDraft{
		Login: "flagged", Password: "secret1", Type: security.UserAdmin, Enabled: true,
		Access: security.Access{ReadOnly: true},
	}); err == nil {
		t.Fatal("admin flags accepted")
	}
	boss, err := s.createUser(userDraft{
		Login: "boss", Password: "secret1", Type: security.UserAdmin, Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	reloaded, err := security.LoadUserSet(s.cfg.UsersFile)
	if err != nil {
		t.Fatal(err)
	}
	if again, ok := reloaded.ByLogin("guest"); !ok || !again.Access.ReadOnly {
		t.Fatalf("guest flag did not survive reload: %+v", again.Access)
	}
	gc := newClient(t)
	_, csrf := login(t, gc, srv.URL, "guest", "secret1")
	if code := doStatus(t, gc, http.MethodGet, srv.URL+"/api/groups", "", "", ""); code == http.StatusForbidden {
		t.Fatal("read_only GET was forbidden")
	}
	if code := doStatus(t, gc, http.MethodPost, srv.URL+"/api/offers", csrf, "", `{}`); code != http.StatusForbidden {
		t.Fatalf("read_only create: %d", code)
	}
	if code := doStatus(t, gc, http.MethodPost, srv.URL+"/api/password", csrf, "", `{"password":"secret1"}`); code != http.StatusForbidden {
		t.Fatalf("read_only password: %d", code)
	}
	if code := doStatus(t, gc, http.MethodPost, srv.URL+"/api/boards/import", csrf, "", `{}`); code != http.StatusForbidden {
		t.Fatalf("read_only import: %d", code)
	}
	if code := doStatus(t, gc, http.MethodPut, srv.URL+"/api/me/lang", csrf, "", `{"lang":"en"}`); code == http.StatusForbidden {
		t.Fatalf("read_only lang was forbidden")
	}
	me := getJSON(t, gc, srv.URL+"/api/me")
	acc, _ := me["access"].(map[string]any)
	if acc["read_only"] != true {
		t.Fatalf("me access: %#v", acc)
	}

	dc := newClient(t)
	login(t, dc, srv.URL, "dev", "secret1")
	me = getJSON(t, dc, srv.URL+"/api/me")
	pages, _ := me["pages"].([]any)
	for _, p := range pages {
		if p == "dashboard" || p == "report" || p == "conversions" || p == "keywords" {
			t.Fatalf("no_stats page %v", p)
		}
	}
	hidden, _ := me["hidden"].([]any)
	if !jsonListHas(hidden, "profit") || !jsonListHas(hidden, "cost") {
		t.Fatalf("hidden %#v", hidden)
	}
	stored, ok := s.userByID(dev.ID)
	if !ok || !stringListHas(stored.Access.Sections, "dashboard") {
		t.Fatalf("stored sections changed: %+v", stored.Access.Sections)
	}
	for _, path := range []string{"/api/stats/performance", "/api/spend", "/api/log-values"} {
		if code := doStatus(t, dc, http.MethodGet, srv.URL+path, "", "", ""); code != http.StatusForbidden {
			t.Fatalf("no_stats %s: %d", path, code)
		}
	}

	root := newClient(t)
	_, rootCSRF := login(t, root, srv.URL, "admin", "p@ss")
	past := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
	if code := doStatus(t, root, http.MethodPut, srv.URL+"/api/users/"+guest.ID, rootCSRF, "", `{"expires_at":"`+past+`"}`); code != http.StatusBadRequest {
		t.Fatalf("past expiry: %d", code)
	}
	bossClient := newClient(t)
	_, bossCSRF := login(t, bossClient, srv.URL, "boss", "secret1")
	if code := doStatus(t, bossClient, http.MethodPut, srv.URL+"/api/users/"+boss.ID, bossCSRF, "", `{"expires_at":"`+time.Now().Add(time.Hour).UTC().Format(time.RFC3339)+`"}`); code != http.StatusConflict {
		t.Fatalf("self expiry: %d", code)
	}
	future := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	if code := doStatus(t, root, http.MethodPut, srv.URL+"/api/users/"+guest.ID, rootCSRF, "", `{"expires_at":"`+future+`"}`); code != http.StatusOK {
		t.Fatalf("set expiry: %d", code)
	}
	if code := doStatus(t, root, http.MethodPut, srv.URL+"/api/users/"+guest.ID, rootCSRF, "", `{"expires_at":null}`); code != http.StatusOK {
		t.Fatalf("clear expiry: %d", code)
	}
	if code := doStatus(t, root, http.MethodPut, srv.URL+"/api/users/"+guest.ID, rootCSRF, "", `{"expires_at":"`+future+`"}`); code != http.StatusOK {
		t.Fatalf("set expiry again: %d", code)
	}
	if got := getJSON(t, root, srv.URL+"/api/users/"+guest.ID); got["expires_at"] == nil {
		t.Fatal("expires_at missing from the user")
	}
	if code := doStatus(t, root, http.MethodPut, srv.URL+"/api/users/"+guest.ID, rootCSRF, "", `{"login":"guest"}`); code != http.StatusOK {
		t.Fatalf("omit expiry: %d", code)
	}
	if got := getJSON(t, root, srv.URL+"/api/users/"+guest.ID); got["expires_at"] == nil {
		t.Fatal("omitted expires_at cleared the deadline")
	}
	if code := doStatus(t, root, http.MethodPut, srv.URL+"/api/users/"+guest.ID, rootCSRF, "", `{"expires_at":""}`); code != http.StatusOK {
		t.Fatalf("empty expiry: %d", code)
	}
	if got := getJSON(t, root, srv.URL+"/api/users/"+guest.ID); got["expires_at"] != nil {
		t.Fatalf("empty expires_at left %v", got["expires_at"])
	}
	if code := doStatus(t, root, http.MethodPost, srv.URL+"/api/users", rootCSRF, "", `{"login":"badadm","password":"secret1","type":"ADMIN","enabled":true,"access":{"sections":[],"grants":{},"read_only":true}}`); code != http.StatusBadRequest {
		t.Fatalf("admin flags: %d", code)
	}
	soon := time.Now().Add(-time.Minute).UTC()
	if _, err := s.updateUser(guest.ID, func(u *security.User) error {
		u.ExpiresAt = &soon
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if code, _ := login(t, newClient(t), srv.URL, "guest", "secret1"); code != http.StatusUnauthorized {
		t.Fatalf("expired login: %d", code)
	}
	if code := doStatus(t, gc, http.MethodGet, srv.URL+"/api/me", "", "", ""); code != http.StatusUnauthorized {
		t.Fatalf("expired session: %d", code)
	}
}

func TestAccessFlagsSurviveRoleAndKey(t *testing.T) {
	s := accessTestServer(t)
	s.cfg.RolesFile = filepath.Join(t.TempDir(), "roles.json")
	s.roles = security.NewRoleSet()
	role, err := s.roles.Add(security.Role{
		Name: "quiet",
		Access: security.Access{
			Sections: []string{"flows", "dashboard"},
			Grants:   map[string]security.Grant{},
			NoStats:  true, ReadOnly: true,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.persistRoles(); err != nil {
		t.Fatal(err)
	}
	if err := s.reloadRoles(); err != nil {
		t.Fatal(err)
	}
	got, ok := s.roles.Get(role.ID)
	if !ok || !got.Access.ReadOnly || !got.Access.NoStats || !stringListHas(got.Access.Sections, "dashboard") {
		t.Fatalf("role after reload: %+v", got.Access)
	}
	u, err := s.createUser(userDraft{
		Login: "roled", Password: "secret1", Type: security.UserRegular, Enabled: true, RoleID: role.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	acc := s.accessOf(security.User{ID: u.ID, Type: security.UserRegular, RoleID: role.ID})
	if stringListHas(acc.Sections, "dashboard") || !acc.ReadOnly || !acc.NoStats {
		t.Fatalf("applied role access: %+v", acc)
	}
	stored, _ := s.roles.Get(role.ID)
	if !stringListHas(stored.Access.Sections, "dashboard") {
		t.Fatal("role sections were rewritten")
	}

	s.keyMu.Lock()
	_, key, err := s.keys.GenerateWith("limited", []string{security.ScopeAdmin}, security.KeyAccess{
		Type:   security.KeyTypeUser,
		Access: &security.Access{Sections: []string{"flows"}, ReadOnly: true, NoStats: true},
	})
	s.keyMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if err := s.keys.Save(s.cfg.APIKeysFile); err != nil {
		t.Fatal(err)
	}
	loaded, err := security.LoadKeySet(s.cfg.APIKeysFile)
	if err != nil {
		t.Fatal(err)
	}
	again, ok := loaded.Get(key.ID)
	if !ok {
		t.Fatal("key missing after reload")
	}
	s.keys = loaded
	sess, ok := s.keySession(again)
	if !ok || sess.KeyAccess == nil || !sess.KeyAccess.ReadOnly || !sess.KeyAccess.NoStats {
		t.Fatalf("key session: %+v", sess.KeyAccess)
	}
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	admin := newClient(t)
	_, csrf := login(t, admin, srv.URL, "admin", "p@ss")
	req, err := http.NewRequest(http.MethodGet, srv.URL+"/api/roles/"+role.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-CSRF-Token", csrf)
	resp, err := admin.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET role: %d", resp.StatusCode)
	}
	var view struct {
		Access security.Access `json:"access"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&view); err != nil {
		t.Fatal(err)
	}
	if !view.Access.NoStats || !view.Access.ReadOnly || !stringListHas(view.Access.Sections, "dashboard") {
		t.Fatalf("stored role: %+v", view.Access)
	}
}

func TestGroupsNoticesSimulateAndBoardAccess(t *testing.T) {
	s := accessTestServer(t)
	_, err := s.createUser(userDraft{
		Login: "noflows", Password: "secret1", Type: security.UserRegular, Enabled: true,
		Access: security.Access{Sections: []string{"tools"}, Grants: map[string]security.Grant{}},
	})
	if err != nil {
		t.Fatal(err)
	}
	out := config.Output{Redirect: "offer", Out: "https://example.test/offer"}
	rows := groupRefRows([]config.Group{{
		ID: "g", Name: "Promo", Status: true, Redirect: "offer", Out: "https://example.test/go", DomainID: "d", SourceID: "s",
		CostParam: "cost", Postbacks: []config.OutboundPostback{{URL: "https://example.test/pb"}},
		Streams:   []config.Stream{{Name: "a", Status: true, Rules: config.Rules{Country: config.ListFilter{Values: []string{"us"}}}, Out: out}},
	}}, false)
	if len(rows) != 1 || rows[0].ID != "g" || rows[0].Name != "Promo" || !rows[0].Status || rows[0].Streams[0].Name != "a" || !rows[0].Streams[0].Status {
		t.Fatalf("reference row: %+v", rows)
	}
	if rows[0].Redirect != "" || rows[0].Out != "" || rows[0].DomainID != "" || rows[0].SourceID != "" || rows[0].Streams[0].Out != nil {
		t.Fatalf("destination left: %+v", rows[0])
	}

	eng := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]string{"disk low"})
	}))
	t.Cleanup(eng.Close)
	s.cfg.EngineURL = eng.URL
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	userClient := newClient(t)
	login(t, userClient, srv.URL, "noflows", "secret1")
	if body := httpBody(t, userClient, srv.URL+"/api/notices"); strings.Contains(body, "disk low") {
		t.Fatalf("notices leaked: %s", body)
	}
	root := newClient(t)
	login(t, root, srv.URL, "admin", "p@ss")
	if body := httpBody(t, root, srv.URL+"/api/notices"); !strings.Contains(body, "disk low") {
		t.Fatalf("admin notices: %s", body)
	}

	closed := viewer{sections: map[string]bool{string(secTools): true}}
	cat := s.simCatalogs(context.Background(), simRequest{Offers: []config.Offer{{ID: "o1"}}, Landings: []config.Landing{{ID: "l1"}}}, closed)
	if len(cat.Offers) != 0 || len(cat.Landings) != 0 {
		t.Fatalf("catalogs without sections: %d %d", len(cat.Offers), len(cat.Landings))
	}
	if msg := boardTransferCreateAccess(viewer{
		sections: map[string]bool{},
		grants:   map[string]security.Grant{resOffers: {Mode: security.ModeFull}},
	}, boardPickBody{Offers: []string{"1"}}); msg == "" {
		t.Fatal("import without the offers section was allowed")
	}

	op := map[string]any{}
	applyRuleExtensions(op, routeAccess["GET /api/partners/totals"])
	also, _ := op["x-emtds-also"].([]string)
	if len(also) != 1 || also[0] != string(secIntegrationsBalance) || op["x-emtds-stats"] != true {
		t.Fatalf("totals extensions: %#v", op)
	}
	if !routeAccess["POST /api/simulate"].readSafe || !routeAccess["POST /api/password"].write || routeAccess["POST /api/password"].readSafe {
		t.Fatal("read-safe flags")
	}
	if routeAccess["POST /api/affiliate-network-templates"].cap != capNetworkTemplates || routeAccess["PUT /api/partners/{id}"].cap != capPartnerAccounts {
		t.Fatal("privilege flags")
	}
	if routeAccess["POST /api/affiliate-network-templates"].admin || routeAccess["PUT /api/partners/{id}"].admin {
		t.Fatal("privilege routes are not every administrator")
	}
}

func TestPartnerMoneyExtra(t *testing.T) {
	row := stripPartnerMoney(partnerRow{
		Balance: map[string]float64{"USD": 3},
		WeekStats: []StatRow{{
			Profit: "9", Extra: map[string]string{"clicks": "4", "pending_payout": "1", "confirmed_revenue": "2"},
		}},
		WeekConversions: []ConversionRow{{Payouts: "8", Status: "confirmed"}},
	})
	if row.Balance != nil || row.WeekStats[0].Profit != "" || row.WeekStats[0].Extra["pending_payout"] != "" || row.WeekStats[0].Extra["confirmed_revenue"] != "" {
		t.Fatalf("money left: %+v", row)
	}
	if row.WeekStats[0].Extra["clicks"] != "4" || row.WeekConversions[0].Payouts != "" || row.WeekConversions[0].Status != "confirmed" {
		t.Fatalf("counts dropped: %+v", row)
	}
}

// TestCabinetAndTemplatePrivileges checks that partner-cabinet and network-template
// writes belong to the environment owner or to an access that stores the matching
// flag and is not read-only. A network outside the caller's networks grant is 404.
func TestCabinetAndTemplatePrivileges(t *testing.T) {
	s := accessTestServer(t)
	dir := filepath.Dir(s.cfg.UsersFile)
	s.cfg.PartnersFile = filepath.Join(dir, "partners.json")
	s.cfg.PartnerBalanceFile = filepath.Join(dir, "partner-balance.json")
	s.cfg.NetTemplatesFile = filepath.Join(dir, "net-templates.json")
	if err := s.cfg.Networks.Save(context.Background(), []config.AffiliateNetwork{
		{ID: "1", Name: "One"}, {ID: "2", Name: "Two"},
	}); err != nil {
		t.Fatal(err)
	}
	secs := []string{string(secIntegrations), string(secNetworks)}
	plain, err := s.createUser(userDraft{
		Login: "plain", Password: "secret1", Type: security.UserRegular, Enabled: true,
		Access: security.Access{
			Sections: secs,
			Grants:   map[string]security.Grant{resNetworks: {Mode: security.ModeSelected, IDs: []string{"1"}}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	held, err := s.createUser(userDraft{
		Login: "held", Password: "secret1", Type: security.UserRegular, Enabled: true,
		Access: security.Access{
			Sections: secs,
			Grants:   map[string]security.Grant{resNetworks: {Mode: security.ModeSelected, IDs: []string{"1"}}},
			ManagePartnerAccounts: true, ManageNetworkTemplates: true, EditStreams: true,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	guest, err := s.createUser(userDraft{
		Login: "roflag", Password: "secret1", Type: security.UserRegular, Enabled: true,
		Access: security.Access{
			Sections: secs, ReadOnly: true,
			ManagePartnerAccounts: true, ManageNetworkTemplates: true, EditStreams: true,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if guest.Access.ManagePartnerAccounts || guest.Access.ManageNetworkTemplates || guest.Access.EditStreams || !guest.Access.ReadOnly {
		t.Fatalf("read_only kept privileges: %+v", guest.Access)
	}
	fileAdm, err := s.createUser(userDraft{
		Login: "fileadm", Password: "secret1", Type: security.UserAdmin, Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)

	root := newClient(t)
	_, rootCSRF := login(t, root, srv.URL, "admin", "p@ss")
	me := getJSON(t, root, srv.URL+"/api/me")
	if me["manage_partner_accounts"] != true || me["manage_network_templates"] != true {
		t.Fatalf("owner privileges: %#v", me)
	}
	if code := doStatus(t, root, http.MethodPut, srv.URL+"/api/partners/1", rootCSRF, "", `{}`); code != http.StatusOK {
		t.Fatalf("owner cabinet: %d", code)
	}
	if code := doStatus(t, root, http.MethodPost, srv.URL+"/api/affiliate-network-templates", rootCSRF, "", `{"name":"Owner tpl"}`); code != http.StatusCreated {
		t.Fatalf("owner template: %d", code)
	}

	plainC := newClient(t)
	_, plainCSRF := login(t, plainC, srv.URL, "plain", "secret1")
	me = getJSON(t, plainC, srv.URL+"/api/me")
	if me["manage_partner_accounts"] == true || me["manage_network_templates"] == true || me["edit_streams"] == true {
		t.Fatalf("plain privileges: %#v", me)
	}
	if code := doStatus(t, plainC, http.MethodPut, srv.URL+"/api/partners/1", plainCSRF, "", `{}`); code != http.StatusForbidden {
		t.Fatalf("plain cabinet: %d", code)
	}
	if code := doStatus(t, plainC, http.MethodPost, srv.URL+"/api/affiliate-network-templates", plainCSRF, "", `{"name":"Nope"}`); code != http.StatusForbidden {
		t.Fatalf("plain template: %d", code)
	}

	heldC := newClient(t)
	_, heldCSRF := login(t, heldC, srv.URL, "held", "secret1")
	me = getJSON(t, heldC, srv.URL+"/api/me")
	if me["manage_partner_accounts"] != true || me["manage_network_templates"] != true || me["edit_streams"] != true {
		t.Fatalf("held privileges: %#v", me)
	}
	if code := doStatus(t, heldC, http.MethodPut, srv.URL+"/api/partners/1", heldCSRF, "", `{}`); code != http.StatusOK {
		t.Fatalf("granted cabinet: %d", code)
	}
	if code := doStatus(t, heldC, http.MethodPut, srv.URL+"/api/partners/2", heldCSRF, "", `{}`); code != http.StatusNotFound {
		t.Fatalf("hidden network: %d", code)
	}
	if code := doStatus(t, heldC, http.MethodPost, srv.URL+"/api/affiliate-network-templates", heldCSRF, "", `{"name":"Held tpl"}`); code != http.StatusCreated {
		t.Fatalf("granted template: %d", code)
	}

	roC := newClient(t)
	_, roCSRF := login(t, roC, srv.URL, "roflag", "secret1")
	if code := doStatus(t, roC, http.MethodPut, srv.URL+"/api/partners/1", roCSRF, "", `{}`); code != http.StatusForbidden {
		t.Fatalf("read_only cabinet: %d", code)
	}

	admC := newClient(t)
	_, admCSRF := login(t, admC, srv.URL, "fileadm", "secret1")
	if code := doStatus(t, admC, http.MethodPut, srv.URL+"/api/partners/1", admCSRF, "", `{}`); code != http.StatusForbidden {
		t.Fatalf("file admin without the flag: %d", code)
	}
	if code := doStatus(t, root, http.MethodPut, srv.URL+"/api/users/"+fileAdm.ID+"/access", rootCSRF, "", `{"sections":[],"grants":{},"manage_partner_accounts":true,"manage_network_templates":true}`); code != http.StatusOK {
		t.Fatalf("grant file admin: %d", code)
	}
	if code := doStatus(t, admC, http.MethodPut, srv.URL+"/api/partners/2", admCSRF, "", `{}`); code != http.StatusOK {
		t.Fatalf("file admin with the flag: %d", code)
	}
	if code := doStatus(t, root, http.MethodPut, srv.URL+"/api/users/"+plain.ID+"/access", rootCSRF, "", `{"sections":["integrations","networks"],"grants":{"networks":{"mode":"selected","ids":["1"]}},"read_only":true,"manage_partner_accounts":true}`); code != http.StatusOK {
		t.Fatalf("strip on save: %d", code)
	}
	saved := getJSON(t, root, srv.URL+"/api/users/"+plain.ID)
	acc, _ := saved["access"].(map[string]any)
	if acc["manage_partner_accounts"] == true || acc["read_only"] != true {
		t.Fatalf("stored access: %#v", acc)
	}
	_ = held
}

// TestFileAdminMayExpireWhenNotLast checks that a future deadline is allowed on
// an administrator who is not the last one who can still sign in, including when
// the environment owner is that other administrator, and refused when they are the last.
func TestFileAdminMayExpireWhenNotLast(t *testing.T) {
	s := accessTestServer(t)
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	one, err := s.createUser(userDraft{
		Login: "one", Password: "secret1", Type: security.UserAdmin, Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	root := newClient(t)
	_, csrf := login(t, root, srv.URL, "admin", "p@ss")
	future := time.Now().Add(48 * time.Hour).UTC().Format(time.RFC3339)
	if code := doStatus(t, root, http.MethodPut, srv.URL+"/api/users/"+one.ID, csrf, "", `{"expires_at":"`+future+`"}`); code != http.StatusOK {
		t.Fatalf("deadline beside the environment owner: %d", code)
	}
	s.users.SetOutsideAdmins(0)
	later := time.Now().Add(72 * time.Hour).UTC().Format(time.RFC3339)
	if code := doStatus(t, root, http.MethodPut, srv.URL+"/api/users/"+one.ID, csrf, "", `{"expires_at":"`+later+`"}`); code != http.StatusConflict {
		t.Fatalf("deadline on the last administrator: %d", code)
	}
	two, err := s.createUser(userDraft{
		Login: "two", Password: "secret1", Type: security.UserAdmin, Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if code := doStatus(t, root, http.MethodPut, srv.URL+"/api/users/"+one.ID, csrf, "", `{"expires_at":"`+later+`"}`); code != http.StatusOK {
		t.Fatalf("deadline while another administrator remains: %d", code)
	}
	if err := s.users.Remove(two.ID); err != nil {
		t.Fatal(err)
	}
	again := time.Now().Add(96 * time.Hour).UTC().Format(time.RFC3339)
	if code := doStatus(t, root, http.MethodPut, srv.URL+"/api/users/"+one.ID, csrf, "", `{"expires_at":"`+again+`"}`); code != http.StatusConflict {
		t.Fatalf("deadline after the other administrator is gone: %d", code)
	}
}

func getJSON(t *testing.T, c *http.Client, url string) map[string]any {
	t.Helper()
	resp, err := c.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s: %d", url, resp.StatusCode)
	}
	var out map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	return out
}

func httpBody(t *testing.T, c *http.Client, url string) string {
	t.Helper()
	resp, err := c.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func jsonListHas(list []any, want string) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}

func stringListHas(list []string, want string) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}

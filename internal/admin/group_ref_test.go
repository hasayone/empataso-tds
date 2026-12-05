package admin

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hasayone/empataso-tds/internal/config"
	"github.com/hasayone/empataso-tds/internal/security"
)

// refSecretKeys are campaign JSON keys a caller without the flows section must not receive.
var refSecretKeys = []string{
	"postbacks", "postback_ids", "cost_param", "cost_token", "currency_param", "currency_token",
	"notes", "parameters", "param_tokens", "custom_url", "redirect", "out", "domain_id", "source_id", "rules",
}

// richRefGroup is one campaign that carries rules, postbacks, cost and destinations.
func richRefGroup() config.Group {
	return config.Group{
		ID: "camp", Name: "Promo", Status: true,
		Redirect: "http_redirect", Out: "https://land.example/a",
		DomainID: "dom1", SourceID: "src1",
		CostParam: "cost", CostToken: "{cost}",
		CurrencyParam: "cur", CurrencyToken: "{cur}",
		Notes:      "secret note",
		Parameters: map[string]string{"keyword": "kw"},
		Postbacks:  []config.OutboundPostback{{URL: "https://pb.example/hook", Method: "GET"}},
		CustomURL:  config.NamedURL{Name: "site", URL: "https://custom.example"},
		Streams: []config.Stream{{
			Name: "main", Status: true, Comment: "hidden note",
			Rules: config.Rules{Country: config.ListFilter{Raw: "us", Values: []string{"us"}}},
			Out:   config.Output{Redirect: "offer", Out: "https://offer.example/x"},
		}},
	}
}

// groupRefServer is an admin server whose campaign list is richRefGroup and whose engine
// answers one notice line. It returns the server and the HTTP base.
func groupRefServer(t *testing.T) (*Server, *httptest.Server) {
	t.Helper()
	s := accessTestServer(t)
	s.cfg.Groups = &memGroups{list: []config.Group{richRefGroup()}}
	eng := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]string{"disk low"})
	}))
	t.Cleanup(eng.Close)
	s.cfg.EngineURL = eng.URL
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	return s, srv
}

// addRefUser stores a regular user named user and returns a client signed in as that user.
func addRefUser(t *testing.T, s *Server, base, user string, acc security.Access) *http.Client {
	t.Helper()
	if _, err := s.createUser(userDraft{
		Login: user, Password: "secret1", Type: security.UserRegular, Enabled: true, Access: acc,
	}); err != nil {
		t.Fatal(err)
	}
	c := newClient(t)
	if code, _ := login(t, c, base, user, "secret1"); code != http.StatusOK {
		t.Fatalf("login %s: %d", user, code)
	}
	return c
}

// refGet reads url and returns the status and the body.
func refGet(t *testing.T, c *http.Client, url string) (int, []byte) {
	t.Helper()
	resp, err := c.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, raw
}

// mustList GETs url and decodes a JSON array of objects.
func mustList(t *testing.T, c *http.Client, url string) []map[string]any {
	t.Helper()
	code, raw := refGet(t, c, url)
	return decodeList(t, code, raw)
}

// mustObject GETs url and decodes one JSON object.
func mustObject(t *testing.T, c *http.Client, url string) map[string]any {
	t.Helper()
	code, raw := refGet(t, c, url)
	return decodeObject(t, code, raw)
}

// decodeObject decodes one JSON object. It fails the test on a bad status or a bad body.
func decodeObject(t *testing.T, code int, raw []byte) map[string]any {
	t.Helper()
	if code != http.StatusOK {
		t.Fatalf("status %d body %s", code, raw)
	}
	var row map[string]any
	if err := json.Unmarshal(raw, &row); err != nil {
		t.Fatalf("object %s: %v", raw, err)
	}
	return row
}

// decodeList decodes a JSON array of objects. It fails the test on a bad status or a bad body.
func decodeList(t *testing.T, code int, raw []byte) []map[string]any {
	t.Helper()
	if code != http.StatusOK {
		t.Fatalf("status %d body %s", code, raw)
	}
	var rows []map[string]any
	if err := json.Unmarshal(raw, &rows); err != nil {
		t.Fatalf("list %s: %v", raw, err)
	}
	return rows
}

// assertRefRow checks that row is a reference row: identity and the stream name, no rules or destinations.
// wantName is the campaign name; an empty wantName requires an empty name.
func assertRefRow(t *testing.T, row map[string]any, wantName string) {
	t.Helper()
	if row["id"] != "camp" {
		t.Fatalf("id %#v", row["id"])
	}
	name, ok := row["name"].(string)
	if !ok || name != wantName {
		t.Fatalf("name %#v want %q", row["name"], wantName)
	}
	for _, key := range refSecretKeys {
		if _, present := row[key]; present {
			t.Fatalf("reference row has %s: %#v", key, row[key])
		}
	}
	streams, _ := row["streams"].([]any)
	if len(streams) != 1 {
		t.Fatalf("streams %#v", row["streams"])
	}
	st, _ := streams[0].(map[string]any)
	if st["name"] != "main" {
		t.Fatalf("stream %#v", st)
	}
	for _, key := range []string{"rules", "out", "comment"} {
		if _, present := st[key]; present {
			t.Fatalf("stream has %s: %#v", key, st[key])
		}
	}
}

// assertFullGroup checks that row is the stored campaign, rules and destinations included.
func assertFullGroup(t *testing.T, row map[string]any) {
	t.Helper()
	if row["id"] != "camp" || row["name"] != "Promo" || row["notes"] != "secret note" ||
		row["cost_param"] != "cost" || row["redirect"] != "http_redirect" || row["out"] != "https://land.example/a" ||
		row["domain_id"] != "dom1" || row["source_id"] != "src1" {
		t.Fatalf("full campaign %#v", row)
	}
	pbs, _ := row["postbacks"].([]any)
	if len(pbs) != 1 {
		t.Fatalf("postbacks %#v", row["postbacks"])
	}
	streams, _ := row["streams"].([]any)
	if len(streams) != 1 {
		t.Fatalf("streams %#v", row["streams"])
	}
	st, _ := streams[0].(map[string]any)
	if st["name"] != "main" || st["rules"] == nil || st["out"] == nil {
		t.Fatalf("stream %#v", st)
	}
}

// TestGroupRefRows checks that reference rows drop destinations and can hide the campaign name.
func TestGroupRefRows(t *testing.T) {
	if rows := groupRefRows(nil, true); rows == nil || len(rows) != 0 {
		t.Fatalf("empty %#v", rows)
	}
	g := richRefGroup()
	rows := groupRefRows([]config.Group{g}, false)
	if len(rows) != 1 || rows[0].ID != "camp" || rows[0].Name != "Promo" || rows[0].Streams[0].Name != "main" || !rows[0].Streams[0].Status {
		t.Fatalf("kept identity %#v", rows)
	}
	if rows[0].Redirect != "" || rows[0].Out != "" || rows[0].DomainID != "" || rows[0].SourceID != "" || rows[0].Streams[0].Out != nil {
		t.Fatalf("destination left %#v", rows[0])
	}
	if g.Name != "Promo" || g.Redirect != "http_redirect" || g.Notes != "secret note" {
		t.Fatalf("source mutated %#v", g)
	}
	hidden := groupRefRows([]config.Group{g}, true)
	if hidden[0].Name != "" || hidden[0].Streams[0].Name != "main" {
		t.Fatalf("hidden name %#v", hidden[0])
	}
}

// TestGroupsRefWithoutFlows checks GET /api/groups for a logs user, a flows user and a hidden campaign name.
func TestGroupsRefWithoutFlows(t *testing.T) {
	s, srv := groupRefServer(t)
	logs := addRefUser(t, s, srv.URL, "logs", security.Access{
		Sections: []string{"logs"}, Grants: map[string]security.Grant{},
	})
	hidden := addRefUser(t, s, srv.URL, "noname", security.Access{
		Sections: []string{"logs"}, Grants: map[string]security.Grant{}, Hidden: []string{"campaign"},
	})
	flows := addRefUser(t, s, srv.URL, "flows", security.Access{
		Sections: []string{"flows"}, Grants: map[string]security.Grant{},
	})
	blind := addRefUser(t, s, srv.URL, "blind", security.Access{
		Sections: []string{"logs"},
		Grants:   map[string]security.Grant{resCampaigns: {Mode: security.ModeSelected, IDs: []string{"other"}}},
	})

	for _, path := range []string{"/api/groups", "/api/groups?summary=1", "/api/groups?shared=1"} {
		rows := mustList(t, logs, srv.URL+path)
		if len(rows) != 1 {
			t.Fatalf("%s rows %d", path, len(rows))
		}
		assertRefRow(t, rows[0], "Promo")
		named := mustList(t, hidden, srv.URL+path)
		if len(named) != 1 {
			t.Fatalf("%s hidden rows %d", path, len(named))
		}
		assertRefRow(t, named[0], "")
	}
	assertRefRow(t, mustObject(t, logs, srv.URL+"/api/groups/camp"), "Promo")
	assertRefRow(t, mustObject(t, hidden, srv.URL+"/api/groups/camp"), "")
	if code, raw := refGet(t, logs, srv.URL+"/api/groups/missing"); code != http.StatusNotFound {
		t.Fatalf("missing %d %s", code, raw)
	}
	if rows := mustList(t, blind, srv.URL+"/api/groups"); len(rows) != 0 {
		t.Fatalf("selected list %#v", rows)
	}
	if code, raw := refGet(t, blind, srv.URL+"/api/groups/camp"); code != http.StatusNotFound {
		t.Fatalf("hidden campaign %d %s", code, raw)
	}

	assertFullGroup(t, mustList(t, flows, srv.URL+"/api/groups")[0])
	assertFullGroup(t, mustObject(t, flows, srv.URL+"/api/groups/camp"))
	summary := mustList(t, flows, srv.URL+"/api/groups?summary=1")
	if len(summary) != 1 || summary[0]["redirect"] != "http_redirect" || summary[0]["domain_id"] != "dom1" || summary[0]["source_id"] != "src1" {
		t.Fatalf("flows summary %#v", summary)
	}
	if _, present := summary[0]["notes"]; present {
		t.Fatalf("summary kept notes %#v", summary[0]["notes"])
	}
	streams, _ := summary[0]["streams"].([]any)
	st, _ := streams[0].(map[string]any)
	out, _ := st["out"].(map[string]any)
	if st["name"] != "main" || out["redirect"] != "offer" {
		t.Fatalf("flows summary stream %#v", st)
	}
	code, raw := refGet(t, flows, srv.URL+"/api/groups?shared=1")
	if code != http.StatusOK {
		t.Fatalf("shared %d %s", code, raw)
	}
	var shared struct {
		Groups []map[string]any `json:"groups"`
	}
	if err := json.Unmarshal(raw, &shared); err != nil || len(shared.Groups) != 1 || shared.Groups[0]["notes"] != "secret note" {
		t.Fatalf("flows shared %v %s", err, raw)
	}
}

// TestGroupAssistantViewStaysSummary checks that an assistant list still gets summary rows, not reference rows.
func TestGroupAssistantViewStaysSummary(t *testing.T) {
	s, _ := groupRefServer(t)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/groups", nil)
	req = req.WithContext(context.WithValue(req.Context(), aiCampaignViewKey{}, aiCampaignView{}))
	s.handleGroupsGet(rec, req)
	rows := decodeList(t, rec.Code, rec.Body.Bytes())
	if len(rows) != 1 || rows[0]["id"] != "camp" || rows[0]["streams_total"] == nil {
		t.Fatalf("assistant rows %#v", rows)
	}
	if _, present := rows[0]["streams"]; present || rows[0]["notes"] != nil {
		t.Fatalf("assistant shape %#v", rows[0])
	}
}

// TestNoticesEmptyUnlessAdmin checks that a regular user gets [] and an administrator still gets engine lines.
func TestNoticesEmptyUnlessAdmin(t *testing.T) {
	s, srv := groupRefServer(t)
	logs := addRefUser(t, s, srv.URL, "logs", security.Access{
		Sections: []string{"logs"}, Grants: map[string]security.Grant{},
	})
	code, raw := refGet(t, logs, srv.URL+"/api/notices")
	if code != http.StatusOK || strings.TrimSpace(string(raw)) != "[]" || strings.Contains(string(raw), "disk low") {
		t.Fatalf("user notices %d %s", code, raw)
	}
	admin := newClient(t)
	if code, _ := login(t, admin, srv.URL, "admin", "p@ss"); code != http.StatusOK {
		t.Fatalf("admin login %d", code)
	}
	code, raw = refGet(t, admin, srv.URL+"/api/notices")
	if code != http.StatusOK || !strings.Contains(string(raw), "disk low") {
		t.Fatalf("admin notices %d %s", code, raw)
	}
}

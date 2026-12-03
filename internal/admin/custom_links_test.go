package admin

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/hasayone/empataso-tds/internal/config"
)

// TestGroupCustomLinks saves one labeled link and ten under custom_url and custom_url_2 … custom_url_10,
// refuses an address without a name, the key custom_url2 without the underscore and an eleventh key.
// The stored campaign is left as it was when a write is refused.
func TestGroupCustomLinks(t *testing.T) {
	srv := groupAPIServer(t)
	c := newClient(t)
	_, csrf := login(t, c, srv.URL, "admin", "p@ss")

	one := config.Group{
		ID: "links", Name: "Links", Status: true,
		CustomURL: config.NamedURL{Name: "Notion URL", URL: "https://example.com/notion"},
	}
	resp := csrfDo(t, c, http.MethodPut, srv.URL+"/api/groups/links", csrf, one)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("save one %d", resp.StatusCode)
	}
	raw := getGroupRaw(t, c, srv.URL, "links")
	if strings.Contains(raw, "custom_url_2") || strings.Contains(raw, `"custom_url_10"`) {
		t.Fatalf("an empty pair was stored: %s", raw)
	}
	got := decodeGroupJSON(t, raw)
	if got.CustomURL.Name != "Notion URL" || got.CustomURL.URL != "https://example.com/notion" {
		t.Fatalf("one link: %+v", got.CustomURL)
	}

	ten := config.Group{ID: "links", Name: "Links", Status: true}
	slots := ten.CustomLinkSlots()
	for i := range slots {
		slots[i].Name = fmt.Sprintf("Link %d", i+1)
		slots[i].URL = fmt.Sprintf("https://example.com/%d", i+1)
	}
	resp = csrfDo(t, c, http.MethodPut, srv.URL+"/api/groups/links", csrf, ten)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("save ten %d", resp.StatusCode)
	}
	tenRaw := getGroupRaw(t, c, srv.URL, "links")
	if !strings.Contains(tenRaw, `"custom_url_2":`) || !strings.Contains(tenRaw, `"custom_url_10":`) || strings.Contains(tenRaw, `"custom_url2"`) {
		t.Fatalf("ten links are not under custom_url_2 … custom_url_10: %s", tenRaw)
	}
	got = decodeGroupJSON(t, tenRaw)
	gotSlots := got.CustomLinkSlots()
	for i := range gotSlots {
		if gotSlots[i].Name != fmt.Sprintf("Link %d", i+1) || gotSlots[i].URL != fmt.Sprintf("https://example.com/%d", i+1) {
			t.Fatalf("slot %d: %+v", i+1, gotSlots[i])
		}
	}

	noname := `{"id":"links","name":"Links","status":true,"custom_url":{"url":"https://example.com/x"}}`
	resp = putRaw(t, c, srv.URL+"/api/groups/links", csrf, noname)
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), "needs a name") {
		t.Fatalf("url without a name: %d %s", resp.StatusCode, body)
	}
	got = decodeGroupJSON(t, getGroupRaw(t, c, srv.URL, "links"))
	if got.CustomURL.Name != "Link 1" {
		t.Fatalf("refused write changed the stored link: %+v", got.CustomURL)
	}

	legacy := `{"id":"links","name":"Links","status":true,"custom_url2":{"name":"Old","url":"https://example.com/old"}}`
	resp = putRaw(t, c, srv.URL+"/api/groups/links", csrf, legacy)
	body, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), "custom_url2") {
		t.Fatalf("key without the underscore: %d %s", resp.StatusCode, body)
	}

	eleventh := `{"id":"links","name":"Links","status":true,"custom_url_11":{"name":"Extra","url":"https://example.com/11"}}`
	resp = putRaw(t, c, srv.URL+"/api/groups/links", csrf, eleventh)
	body, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), "custom_url_11") {
		t.Fatalf("eleventh link: %d %s", resp.StatusCode, body)
	}
	stored := getGroupRaw(t, c, srv.URL, "links")
	if strings.Contains(stored, "custom_url_11") || strings.Contains(stored, "example.com/11") {
		t.Fatalf("eleventh link was stored: %s", stored)
	}

	list := `[{"id":"links","name":"Links","status":true,"custom_url_11":{"name":"Extra","url":"https://example.com/11"}}]`
	resp = putRaw(t, c, srv.URL+"/api/groups", csrf, list)
	body, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), "custom_url_11") {
		t.Fatalf("eleventh link on the list: %d %s", resp.StatusCode, body)
	}
}

// getGroupRaw returns the raw JSON of GET /api/groups/{id}.
func getGroupRaw(t *testing.T, c *http.Client, base, id string) string {
	t.Helper()
	resp, err := c.Get(base + "/api/groups/" + id)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s %d %s", id, resp.StatusCode, raw)
	}
	return string(raw)
}

// decodeGroupJSON parses one campaign the way a GET answer is read.
func decodeGroupJSON(t *testing.T, raw string) config.Group {
	t.Helper()
	var g config.Group
	if err := json.Unmarshal([]byte(raw), &g); err != nil {
		t.Fatal(err)
	}
	return g
}

// putRaw sends a PUT with the given JSON text and the session cookie of c.
func putRaw(t *testing.T, c *http.Client, url, csrf, body string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodPut, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-CSRF-Token", csrf)
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

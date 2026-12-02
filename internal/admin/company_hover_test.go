package admin

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCompanyLogoHoverPutAndGet(t *testing.T) {
	dir := t.TempDir()
	uiPath := filepath.Join(dir, "ui.json")
	srv := uiServer(t, uiPath)
	c, csrf := authedClient(t, srv.URL)

	logo := testIconPNG
	body := uiPrefs{
		Cols: map[string][]uiCol{},
		Company: uiCompany{
			Name:     "Co",
			Logo:     logo,
			LogoHover: strPtr(testIconGIF),
		},
	}
	resp := csrfDo(t, c, http.MethodPut, srv.URL+"/api/ui", csrf, body)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /api/ui: %d", resp.StatusCode)
	}
	var put uiPrefs
	if err := json.NewDecoder(resp.Body).Decode(&put); err != nil {
		t.Fatal(err)
	}
	if !put.Company.HasLogoHover {
		t.Fatal("has_logo_hover expected")
	}
	raw, err := os.ReadFile(uiPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "logo_hover") || strings.Contains(string(raw), "has_logo_hover") {
		t.Fatalf("hover must not be stored in ui.json: %s", raw)
	}

	resp, err = c.Get(srv.URL + "/api/brand/hover")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/brand/hover: %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "image/gif" {
		t.Fatalf("content-type %q", ct)
	}

	body2 := uiPrefs{
		Cols:    map[string][]uiCol{},
		Company: uiCompany{Name: "Co", Logo: logo, ClearLogoHover: boolPtr(true)},
	}
	resp = csrfDo(t, c, http.MethodPut, srv.URL+"/api/ui", csrf, body2)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT clear hover: %d", resp.StatusCode)
	}
	if companyHoverStored(uiPath) {
		t.Fatal("hover file should be removed")
	}
}

func TestBrandHoverWithoutLogo404(t *testing.T) {
	srv := uiServer(t, filepath.Join(t.TempDir(), "ui.json"))
	c := newClient(t)
	resp, err := c.Get(srv.URL + "/api/brand/hover")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", resp.StatusCode)
	}
}

func strPtr(s string) *string { return &s }

func boolPtr(b bool) *bool { return &b }
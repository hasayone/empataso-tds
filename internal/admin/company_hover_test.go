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

func TestCompanyHoverPNG(t *testing.T) {
	dir := t.TempDir()
	uiPath := filepath.Join(dir, "ui.json")
	srv := uiServer(t, uiPath)
	c, csrf := authedClient(t, srv.URL)
	body := uiPrefs{
		Cols: map[string][]uiCol{},
		Company: uiCompany{
			Name:      "Co",
			Logo:      testIconPNG,
			LogoHover: strPtr(testIconPNG),
		},
	}
	resp := csrfDo(t, c, http.MethodPut, srv.URL+"/api/ui", csrf, body)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT png hover: %d", resp.StatusCode)
	}
	resp, err := c.Get(srv.URL + "/api/brand/hover")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET png hover: %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "image/png" {
		t.Fatalf("content-type %q", ct)
	}
}

func TestCompanyHoverFramePersistedInUI(t *testing.T) {
	dir := t.TempDir()
	uiPath := filepath.Join(dir, "ui.json")
	srv := uiServer(t, uiPath)
	c, csrf := authedClient(t, srv.URL)

	logo := testIconPNG
	fx, fy, fs := 12.5, -4.0, 1.35
	body := uiPrefs{
		Cols: map[string][]uiCol{},
		Company: uiCompany{
			Name:            "Co",
			Logo:            logo,
			LogoHover:       strPtr(testIconGIF),
			HoverFrameX:     &fx,
			HoverFrameY:     &fy,
			HoverFrameScale: &fs,
		},
	}
	resp := csrfDo(t, c, http.MethodPut, srv.URL+"/api/ui", csrf, body)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /api/ui: %d", resp.StatusCode)
	}
	raw, err := os.ReadFile(uiPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"hover_frame_x"`) || !strings.Contains(string(raw), `"hover_frame_scale"`) {
		t.Fatalf("hover frame must be in ui.json: %s", raw)
	}
	resp2, err := c.Get(srv.URL + "/api/brand")
	if err != nil {
		t.Fatal(err)
	}
	defer resp2.Body.Close()
	var brand uiCompany
	if err := json.NewDecoder(resp2.Body).Decode(&brand); err != nil {
		t.Fatal(err)
	}
	if brand.HoverFrameX == nil || *brand.HoverFrameX != fx {
		t.Fatalf("hover_frame_x want %v got %v", fx, brand.HoverFrameX)
	}
}

func TestHoverFrameScaleKeepsSavedRange(t *testing.T) {
	for _, s := range []float64{0.05, 0.1, 1, 1.35, 8, 16} {
		p := uiPrefs{Cols: map[string][]uiCol{}, Company: uiCompany{Name: "Co", HoverFrameScale: &s}}
		if err := normalizeUI(&p); err != nil {
			t.Fatalf("scale %v: %v", s, err)
		}
	}
	for _, s := range []float64{0.04, 0, 16.01} {
		p := uiPrefs{Cols: map[string][]uiCol{}, Company: uiCompany{Name: "Co", HoverFrameScale: &s}}
		if err := normalizeUI(&p); err == nil {
			t.Fatalf("scale %v want error", s)
		}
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
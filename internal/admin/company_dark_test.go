package admin

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCompanyDarkLogoHoverPutAndGet(t *testing.T) {
	dir := t.TempDir()
	uiPath := filepath.Join(dir, "ui.json")
	srv := uiServer(t, uiPath)
	c, csrf := authedClient(t, srv.URL)

	lightX, darkX := 12.5, -3.0
	lightS, darkS := 1.35, 2.0
	body := uiPrefs{
		Cols: map[string][]uiCol{},
		Company: uiCompany{
			Name:                "Co",
			Logo:                testIconPNG,
			LogoHover:           strPtr(testIconGIF),
			HoverFrameX:         &lightX,
			HoverFrameScale:     &lightS,
			LogoDark:            testIconGIF,
			LogoDarkHover:       strPtr(testIconPNG),
			HoverDarkFrameX:     &darkX,
			HoverDarkFrameScale: &darkS,
		},
	}
	resp := csrfDo(t, c, http.MethodPut, srv.URL+"/api/ui", csrf, body)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("PUT /api/ui: %d %s", resp.StatusCode, b)
	}
	var put uiPrefs
	if err := json.NewDecoder(resp.Body).Decode(&put); err != nil {
		t.Fatal(err)
	}
	if !put.Company.HasLogoHover || !put.Company.HasLogoDarkHover {
		t.Fatal("both hover flags expected")
	}
	if put.Company.LogoDark != testIconGIF || put.Company.Logo != testIconPNG {
		t.Fatal("logos must come back as data URLs")
	}
	if put.Company.LogoDarkHover != nil || put.Company.LogoHover != nil {
		t.Fatal("hover bytes must not be returned")
	}
	raw, err := os.ReadFile(uiPath)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	if strings.Contains(text, "logo_hover") || strings.Contains(text, "logo_dark_hover") || strings.Contains(text, "has_logo") {
		t.Fatalf("hover files must not be stored in ui.json: %s", text)
	}
	if !strings.Contains(text, `"logo_dark"`) || !strings.Contains(text, `"hover_frame_x"`) || !strings.Contains(text, `"hover_dark_frame_x"`) {
		t.Fatalf("dark logo and both frames must be in ui.json: %s", text)
	}
	if !companyHoverStored(uiPath) || !companyDarkHoverStored(uiPath) {
		t.Fatal("both hover files expected")
	}

	resp, err = c.Get(srv.URL + "/api/brand")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var brand uiCompany
	if err := json.NewDecoder(resp.Body).Decode(&brand); err != nil {
		t.Fatal(err)
	}
	if !brand.HasLogoDarkHover || brand.LogoDark != testIconGIF {
		t.Fatal("brand must expose the dark logo and its hover flag")
	}
	if brand.HoverFrameX == nil || *brand.HoverFrameX != lightX || brand.HoverDarkFrameX == nil || *brand.HoverDarkFrameX != darkX {
		t.Fatal("frames must stay independent")
	}

	resp, err = c.Get(srv.URL + "/api/brand/hover")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "image/gif" {
		t.Fatalf("light hover: %d %s", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	resp, err = c.Get(srv.URL + "/api/brand/dark-hover")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "image/png" {
		t.Fatalf("dark hover: %d %s", resp.StatusCode, resp.Header.Get("Content-Type"))
	}

	clear := uiPrefs{
		Cols: map[string][]uiCol{},
		Company: uiCompany{
			Name:               "Co",
			Logo:               testIconPNG,
			HoverFrameX:        &lightX,
			HoverFrameScale:    &lightS,
			LogoDark:           testIconGIF,
			ClearLogoDarkHover: boolPtr(true),
			HoverDarkFrameX:    floatPtr(0),
			HoverDarkFrameY:    floatPtr(0),
			HoverDarkFrameScale: floatPtr(1),
		},
	}
	resp = csrfDo(t, c, http.MethodPut, srv.URL+"/api/ui", csrf, clear)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("clear dark hover: %d %s", resp.StatusCode, b)
	}
	if companyDarkHoverStored(uiPath) || !companyHoverStored(uiPath) {
		t.Fatal("clearing the dark hover must leave the light file")
	}

	drop := uiPrefs{
		Cols: map[string][]uiCol{},
		Company: uiCompany{
			Name:            "Co",
			Logo:            testIconPNG,
			HoverFrameX:     &lightX,
			HoverFrameScale: &lightS,
		},
	}
	resp = csrfDo(t, c, http.MethodPut, srv.URL+"/api/ui", csrf, drop)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("drop dark logo: %d", resp.StatusCode)
	}
	if companyDarkHoverStored(uiPath) {
		t.Fatal("empty dark logo must drop its hover file")
	}
	if !companyHoverStored(uiPath) {
		t.Fatal("light hover must stay when the dark logo is cleared")
	}
	resp, err = c.Get(srv.URL + "/api/brand/dark-hover")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("dark hover without logo: %d", resp.StatusCode)
	}
}

func TestCompanyDarkHoverRejectsUnsafeSVG(t *testing.T) {
	dir := t.TempDir()
	uiPath := filepath.Join(dir, "ui.json")
	srv := uiServer(t, uiPath)
	c, csrf := authedClient(t, srv.URL)
	body := uiPrefs{
		Cols: map[string][]uiCol{},
		Company: uiCompany{
			Name:          "Co",
			Logo:          testIconPNG,
			LogoDark:      testIconPNG,
			LogoDarkHover: strPtr(testIconSVGScript),
		},
	}
	resp := csrfDo(t, c, http.MethodPut, srv.URL+"/api/ui", csrf, body)
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("script svg want 400 got %d %s", resp.StatusCode, b)
	}
	if companyDarkHoverStored(uiPath) {
		t.Fatal("unsafe svg must not be stored")
	}
}

func floatPtr(v float64) *float64 { return &v }

package admin

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCompanyFaviconModes(t *testing.T) {
	dir := t.TempDir()
	uiPath := filepath.Join(dir, "ui.json")
	srv := uiServer(t, uiPath)
	c, csrf := authedClient(t, srv.URL)

	logo := testIconPNG
	body := uiPrefs{
		Cols:    map[string][]uiCol{},
		Company: uiCompany{Name: "Co", Logo: logo, FaviconMode: faviconModeLogo},
	}
	resp := csrfDo(t, c, http.MethodPut, srv.URL+"/api/ui", csrf, body)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT logo mode: %d", resp.StatusCode)
	}
	raw, err := os.ReadFile(uiPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"favicon_mode": "logo"`) {
		t.Fatalf("mode must be stored in ui.json: %s", raw)
	}
	if strings.Contains(string(raw), `"favicon"`) {
		t.Fatalf("favicon bytes must not be stored in ui.json: %s", raw)
	}

	fileMode := faviconModeFile
	body.Company.FaviconMode = fileMode
	jpeg := "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString([]byte{0xff, 0xd8, 0xff, 0xd9})
	body.Company.Favicon = strPtr(jpeg)
	resp = csrfDo(t, c, http.MethodPut, srv.URL+"/api/ui", csrf, body)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("PUT jpeg favicon: %d %s", resp.StatusCode, b)
	}
	var put uiPrefs
	if err := json.NewDecoder(resp.Body).Decode(&put); err != nil {
		t.Fatal(err)
	}
	if put.Company.FaviconMode != faviconModeFile || !put.Company.HasFavicon {
		t.Fatalf("saved favicon: %+v", put.Company)
	}
	if put.Company.Favicon != nil {
		t.Fatal("response must not echo the favicon data url")
	}
	raw, err = os.ReadFile(uiPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), base64.StdEncoding.EncodeToString([]byte{0xff, 0xd8, 0xff, 0xd9})) {
		t.Fatal("jpeg payload leaked into ui.json")
	}
	if _, err := os.Stat(filepath.Join(dir, "company-favicon")); err != nil {
		t.Fatal(err)
	}

	anon := newClient(t)
	resp, err = anon.Get(srv.URL + "/api/brand/favicon")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET favicon: %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "image/jpeg" {
		t.Fatalf("content-type %q", ct)
	}
	brandResp, err := anon.Get(srv.URL + "/api/brand")
	if err != nil {
		t.Fatal(err)
	}
	defer brandResp.Body.Close()
	var brand uiCompany
	if err := json.NewDecoder(brandResp.Body).Decode(&brand); err != nil {
		t.Fatal(err)
	}
	if brand.FaviconMode != faviconModeFile || !brand.HasFavicon {
		t.Fatalf("brand favicon: %+v", brand)
	}

	body.Company.Favicon = nil
	body.Company.FaviconMode = faviconModeOriginal
	resp = csrfDo(t, c, http.MethodPut, srv.URL+"/api/ui", csrf, body)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT original: %d", resp.StatusCode)
	}
	raw, _ = os.ReadFile(uiPath)
	if !strings.Contains(string(raw), `"favicon_mode": "original"`) {
		t.Fatalf("original mode: %s", raw)
	}
	if _, err := os.Stat(filepath.Join(dir, "company-favicon")); err != nil {
		t.Fatal("switching to original must keep the file until it is cleared")
	}

	body.Company.FaviconMode = faviconModeLogo
	body.Company.ClearFavicon = boolPtr(true)
	resp = csrfDo(t, c, http.MethodPut, srv.URL+"/api/ui", csrf, body)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT clear: %d", resp.StatusCode)
	}
	var cleared uiPrefs
	if err := json.NewDecoder(resp.Body).Decode(&cleared); err != nil {
		t.Fatal(err)
	}
	if cleared.Company.FaviconMode != faviconModeLogo || cleared.Company.HasFavicon {
		t.Fatalf("clear with logo: %+v", cleared.Company)
	}
	if companyFaviconStored(uiPath) {
		t.Fatal("favicon file should be removed")
	}
}

func TestCompanyFaviconRejectsUnsafeSVGAndOversize(t *testing.T) {
	dir := t.TempDir()
	uiPath := filepath.Join(dir, "ui.json")
	srv := uiServer(t, uiPath)
	c, csrf := authedClient(t, srv.URL)
	put := func(raw string) (int, string) {
		t.Helper()
		body := uiPrefs{
			Cols: map[string][]uiCol{},
			Company: uiCompany{
				Name:        "Co",
				Logo:        testIconPNG,
				FaviconMode: faviconModeFile,
				Favicon:     strPtr(raw),
			},
		}
		resp := csrfDo(t, c, http.MethodPut, srv.URL+"/api/ui", csrf, body)
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	if code, msg := put(testIconSVG); code != http.StatusOK {
		t.Fatalf("safe svg: %d %s", code, msg)
	}
	if code, msg := put(testIconSVGScript); code != http.StatusBadRequest {
		t.Fatalf("script svg want 400 got %d %s", code, msg)
	}
	big := make([]byte, profileIconMaxHoverBytes+1)
	big[0], big[1] = 'G', 'I'
	over := "data:image/gif;base64," + base64.StdEncoding.EncodeToString(big)
	if code, msg := put(over); code != http.StatusBadRequest || !strings.Contains(msg, "too large") {
		t.Fatalf("oversize want 400 too large, got %d %s", code, msg)
	}
}

func TestCompanyFaviconUnsetStaysUnsetUntilSave(t *testing.T) {
	dir := t.TempDir()
	uiPath := filepath.Join(dir, "ui.json")
	if err := os.WriteFile(uiPath, []byte("{\"company\":{\"name\":\"Co\",\"logo\":\""+testIconPNG+"\"}}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	p, err := readUI(uiPath)
	if err != nil {
		t.Fatal(err)
	}
	if p.Company.FaviconMode != faviconModeOriginal {
		t.Fatalf("unset mode with a logo reads as original, got %q", p.Company.FaviconMode)
	}
	rawAfter, err := os.ReadFile(uiPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawAfter), `"favicon_mode"`) {
		t.Fatalf("reading must not write a mode into the legacy file: %s", rawAfter)
	}
	if got := effectiveFaviconMode("", testIconPNG, false); got != faviconModeOriginal {
		t.Fatalf("empty mode with a logo stays original, got %q", got)
	}
	if got := effectiveFaviconMode("", "", false); got != faviconModeOriginal {
		t.Fatalf("empty mode without a logo is original, got %q", got)
	}
	if got := effectiveFaviconMode(faviconModeLogo, testIconPNG, false); got != faviconModeLogo {
		t.Fatalf("explicit logo mode stays, got %q", got)
	}
	if got := effectiveFaviconMode(faviconModeFile, "", true); got != faviconModeFile {
		t.Fatalf("explicit file mode with a file stays, got %q", got)
	}
	if got := storedFaviconMode(faviconModeFile, testIconPNG, false); got != faviconModeOriginal {
		t.Fatalf("file mode without a file is original, got %q", got)
	}
}

package admin

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/hasayone/empataso-tds/internal/security"
)

// brandOwnerServer is an admin with ui.json, views.json and users.json.
func brandOwnerServer(t *testing.T) (*Server, *httptest.Server) {
	t.Helper()
	hash, err := security.HashPassword("p@ss")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	s, err := New(Config{
		AdminUser:    "admin",
		PasswordHash: hash,
		Sessions:     security.NewMemoryStore(),
		Limiter:      allowAll{},
		SessionTTL:   time.Hour,
		CookieSecure: false,
		UIPath:       filepath.Join(dir, "ui.json"),
		ViewsPath:    filepath.Join(dir, "views.json"),
		UsersFile:    filepath.Join(dir, "users.json"),
		APIKeysFile:  filepath.Join(dir, "api-keys.json"),
	})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	return s, srv
}

// TestFileAdminCannotChangeBrandOrRating — a users.json administrator is not the environment owner.
// Brand and platform rating writes answer 403 and leave the files. Columns, own password and the owner session stay.
func TestFileAdminCannotChangeBrandOrRating(t *testing.T) {
	s, srv := brandOwnerServer(t)
	root := newClient(t)
	code, csrf := login(t, root, srv.URL, "admin", "p@ss")
	if code != http.StatusOK {
		t.Fatalf("owner login: %d", code)
	}
	resp := csrfDo(t, root, http.MethodPut, srv.URL+"/api/ui", csrf, map[string]any{
		"company": map[string]any{"name": "Kept"},
	})
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("owner brand: %d %s", resp.StatusCode, body)
	}

	if _, err := s.createUser(userDraft{
		Login: "fileadmin", Password: "secret1", Type: security.UserAdmin, Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	file := newClient(t)
	code, fileCSRF := login(t, file, srv.URL, "fileadmin", "secret1")
	if code != http.StatusOK {
		t.Fatalf("file admin login: %d", code)
	}

	resp = csrfDo(t, file, http.MethodPut, srv.URL+"/api/ui", fileCSRF, map[string]any{
		"company": map[string]any{"name": "Other"},
	})
	body, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("file brand: %d %s", resp.StatusCode, body)
	}
	raw, err := os.ReadFile(s.cfg.UIPath)
	if err != nil {
		t.Fatal(err)
	}
	if !json.Valid(raw) {
		t.Fatalf("ui.json: %s", raw)
	}
	var stored uiPrefs
	if err := json.Unmarshal(raw, &stored); err != nil {
		t.Fatal(err)
	}
	if stored.Company.Name != "Kept" {
		t.Fatalf("brand changed: %+v", stored.Company)
	}

	resp = csrfDo(t, file, http.MethodPut, srv.URL+"/api/ui", fileCSRF, map[string]any{
		"company": map[string]any{"name": "Kept"},
		"cols":    map[string]any{"flows": []map[string]any{{"id": "url", "on": false}}},
	})
	body, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("file cols: %d %s", resp.StatusCode, body)
	}

	resp = csrfDo(t, file, http.MethodPut, srv.URL+"/api/me/views", fileCSRF, map[string]any{
		"rating": map[string]any{"score": 1},
	})
	body, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("file rating: %d %s", resp.StatusCode, body)
	}

	resp = csrfDo(t, root, http.MethodPut, srv.URL+"/api/me/views", csrf, map[string]any{
		"rating": map[string]any{"score": 5},
	})
	body, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("owner rating: %d %s", resp.StatusCode, body)
	}

	resp = csrfDo(t, file, http.MethodPost, srv.URL+"/api/password", fileCSRF, map[string]any{
		"old": "secret1", "new": "secret2",
	})
	body, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode == http.StatusForbidden {
		t.Fatalf("own password must stay open: %s", body)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("own password: %d %s", resp.StatusCode, body)
	}
}

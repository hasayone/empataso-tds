package admin

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hasayone/empataso-tds/internal/security"
)

const (
	testIconPNG = "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAAD0lEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg=="
	testIconGIF = "data:image/gif;base64,R0lGODlhAQABAIAAAAAAAP///yH5BAEAAAAALAAAAAABAAEAAAIBRAA7"
)

func profileIconServer(t *testing.T) (*Server, *http.Client, string, string) {
	t.Helper()
	dir := t.TempDir()
	hash, err := security.HashPassword("p@ss")
	if err != nil {
		t.Fatal(err)
	}
	iconsDir := filepath.Join(dir, "profile-icons")
	s, err := New(Config{
		AdminUser:       "admin",
		PasswordHash:    hash,
		ProfileIconsDir: iconsDir,
		ViewsPath:       filepath.Join(dir, "views.json"),
		Sessions:        security.NewMemoryStore(),
		Stats:           fakeStats{},
		Groups:          &fakeGroups{},
		Limiter:         allowAll{},
		SessionTTL:      time.Hour,
		CookieSecure:    false,
	})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	c, csrf := authedClient(t, srv.URL)
	return s, c, csrf, srv.URL
}

func TestProfileIconLetterAndGif(t *testing.T) {
	_, c, csrf, base := profileIconServer(t)
	code, raw := userJSON(t, c, http.MethodPut, base+"/api/me/icon", csrf, `{"kind":"letter","text":"Z"}`)
	if code != http.StatusOK {
		t.Fatalf("put icon %d %s", code, raw)
	}
	var icon profileIconJSON
	if err := json.Unmarshal(raw, &icon); err != nil || icon.Kind != "letter" || icon.Text != "Z" {
		t.Fatalf("icon %+v", icon)
	}
	code, raw = userJSON(t, c, http.MethodGet, base+"/api/me", csrf, "")
	if code != http.StatusOK {
		t.Fatalf("me %d", code)
	}
	var me meResponse
	if err := json.Unmarshal(raw, &me); err != nil {
		t.Fatal(err)
	}
	if me.IconKind != "letter" || me.IconText != "Z" {
		t.Fatalf("me icon %+v", me)
	}
	code, raw = userJSON(t, c, http.MethodPut, base+"/api/me/icon", csrf, `{"gif":"`+testIconGIF+`"}`)
	if code != http.StatusOK {
		t.Fatalf("put gif %d %s", code, raw)
	}
	if err := json.Unmarshal(raw, &icon); err != nil || !icon.HasGif {
		t.Fatalf("gif flag %+v", icon)
	}
	code, raw = userJSON(t, c, http.MethodPut, base+"/api/me/icon", csrf, `{}`)
	if code != http.StatusOK {
		t.Fatalf("noop %d %s", code, raw)
	}
	if err := json.Unmarshal(raw, &icon); err != nil || !icon.HasGif {
		t.Fatalf("gif kept %+v", icon)
	}
	code, _ = userJSON(t, c, http.MethodPut, base+"/api/me/icon", csrf, `{"clear_gif":true}`)
	if code != http.StatusOK {
		t.Fatalf("clear gif %d", code)
	}
	code, _ = userJSON(t, c, http.MethodGet, base+"/api/me/icon/gif", csrf, "")
	if code != http.StatusNotFound {
		t.Fatalf("gif after clear want 404 got %d", code)
	}
}

func TestProfileIconImageFaviconRoute(t *testing.T) {
	_, c, csrf, base := profileIconServer(t)
	body := `{"kind":"image","image":"` + testIconPNG + `"}`
	code, _ := userJSON(t, c, http.MethodPut, base+"/api/me/icon", csrf, body)
	if code != http.StatusOK {
		t.Fatalf("put image %d", code)
	}
	code, _ = userJSON(t, c, http.MethodGet, base+"/api/me/icon/image", csrf, "")
	if code != http.StatusOK {
		t.Fatalf("image %d", code)
	}
}

func TestProfileIconGifWithoutIconRejected(t *testing.T) {
	_, c, csrf, base := profileIconServer(t)
	code, raw := userJSON(t, c, http.MethodPut, base+"/api/me/icon", csrf, `{"gif":"`+testIconGIF+`"}`)
	if code != http.StatusBadRequest {
		t.Fatalf("gif alone want 400 got %d %s", code, raw)
	}
}

func TestMeIncludesIconFields(t *testing.T) {
	_, c, csrf, base := profileIconServer(t)
	code, _ := userJSON(t, c, http.MethodPut, base+"/api/me/icon", csrf, `{"kind":"emoji","text":"🎉"}`)
	if code != http.StatusOK {
		t.Fatalf("put %d", code)
	}
	code, raw := userJSON(t, c, http.MethodGet, base+"/api/me", csrf, "")
	if code != http.StatusOK {
		t.Fatal(code)
	}
	if !strings.Contains(string(raw), `"icon_kind":"emoji"`) {
		t.Fatalf("me %s", raw)
	}
}
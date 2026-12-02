package admin

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hasayone/empataso-tds/internal/security"
)

const (
	testIconPNG = "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAAD0lEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg=="
	testIconGIF = "data:image/gif;base64,R0lGODlhAQABAIAAAAAAAP///yH5BAEAAAAALAAAAAABAAEAAAIBRAA7"
	testIconWebP = "data:image/webp;base64,UklGRiQAAABXRUJQVlA4IBgAAAAwAQCdASoBAAEAAQAcJaQAA3AA/vuUAAA="
)

var (
	testIconSVG       = "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 2 2"><rect width="2" height="2" fill="#f00"/></svg>`))
	testIconSVGScript = "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString([]byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`))
)

func userJSONHdr(t *testing.T, c *http.Client, method, url, csrf, body string) (int, http.Header) {
	t.Helper()
	req, err := http.NewRequest(method, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if csrf != "" {
		req.Header.Set("X-CSRF-Token", csrf)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	_, _ = io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header
}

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

func TestProfileIconHoverWebpAndSvg(t *testing.T) {
	_, c, csrf, base := profileIconServer(t)
	code, _ := userJSON(t, c, http.MethodPut, base+"/api/me/icon", csrf, `{"kind":"letter","text":"H"}`)
	if code != http.StatusOK {
		t.Fatalf("icon %d", code)
	}
	code, raw := userJSON(t, c, http.MethodPut, base+"/api/me/icon", csrf, `{"gif":"`+testIconWebP+`"}`)
	if code != http.StatusOK {
		t.Fatalf("webp hover %d %s", code, raw)
	}
	code, hdr := userJSONHdr(t, c, http.MethodGet, base+"/api/me/icon/gif", csrf, "")
	if code != http.StatusOK {
		t.Fatalf("get webp hover %d", code)
	}
	if ct := hdr.Get("Content-Type"); ct != "image/webp" {
		t.Fatalf("content-type %q want image/webp", ct)
	}
	code, raw = userJSON(t, c, http.MethodPut, base+"/api/me/icon", csrf, `{"gif":"`+testIconSVG+`"}`)
	if code != http.StatusOK {
		t.Fatalf("svg hover %d %s", code, raw)
	}
	code, hdr = userJSONHdr(t, c, http.MethodGet, base+"/api/me/icon/gif", csrf, "")
	if code != http.StatusOK {
		t.Fatalf("get svg hover %d", code)
	}
	if ct := hdr.Get("Content-Type"); ct != "image/svg+xml" {
		t.Fatalf("content-type %q want image/svg+xml", ct)
	}
}

func TestProfileIconHoverSvgScriptRejected(t *testing.T) {
	_, c, csrf, base := profileIconServer(t)
	code, _ := userJSON(t, c, http.MethodPut, base+"/api/me/icon", csrf, `{"kind":"letter","text":"H"}`)
	if code != http.StatusOK {
		t.Fatalf("icon %d", code)
	}
	code, raw := userJSON(t, c, http.MethodPut, base+"/api/me/icon", csrf, `{"gif":"`+testIconSVGScript+`"}`)
	if code != http.StatusBadRequest {
		t.Fatalf("svg script want 400 got %d %s", code, raw)
	}
}

func TestProfileIconHoverTooLargeRejected(t *testing.T) {
	_, c, csrf, base := profileIconServer(t)
	code, _ := userJSON(t, c, http.MethodPut, base+"/api/me/icon", csrf, `{"kind":"letter","text":"H"}`)
	if code != http.StatusOK {
		t.Fatalf("icon %d", code)
	}
	big := make([]byte, profileIconMaxHoverBytes+1)
	big[0] = 'G'
	big[1] = 'I'
	payload := "data:image/gif;base64," + base64.StdEncoding.EncodeToString(big)
	code, raw := userJSON(t, c, http.MethodPut, base+"/api/me/icon", csrf, `{"gif":"`+payload+`"}`)
	if code != http.StatusBadRequest {
		t.Fatalf("oversize want 400 got %d %s", code, raw)
	}
	if !strings.Contains(string(raw), "too large") {
		t.Fatalf("body %s", raw)
	}
}

func TestProfileIconLetterLatin(t *testing.T) {
	_, c, csrf, base := profileIconServer(t)
	put := func(text string) (int, []byte) {
		t.Helper()
		body, err := json.Marshal(map[string]string{"kind": "letter", "text": text})
		if err != nil {
			t.Fatal(err)
		}
		return userJSON(t, c, http.MethodPut, base+"/api/me/icon", csrf, string(body))
	}
	code, raw := put("e")
	if code != http.StatusOK || !strings.Contains(string(raw), `"text":"E"`) {
		t.Fatalf("lower want E, got %d %s", code, raw)
	}
	code, raw = put("ab")
	if code != http.StatusOK || !strings.Contains(string(raw), `"text":"A"`) {
		t.Fatalf("cut want A, got %d %s", code, raw)
	}
	code, raw = put("1b")
	if code != http.StatusOK || !strings.Contains(string(raw), `"text":"B"`) {
		t.Fatalf("skip digit want B, got %d %s", code, raw)
	}
	code, raw = put("я")
	if code != http.StatusBadRequest {
		t.Fatalf("cyrillic want 400 got %d %s", code, raw)
	}
	code, raw = put("7")
	if code != http.StatusBadRequest {
		t.Fatalf("digit want 400 got %d %s", code, raw)
	}
}

func TestProfileIconClearImageAndFrame(t *testing.T) {
	s, c, csrf, base := profileIconServer(t)
	bin := filepath.Join(s.cfg.ProfileIconsDir, "env:admin", "icon.bin")
	code, raw := userJSON(t, c, http.MethodPut, base+"/api/me/icon", csrf, `{"kind":"image","image":"`+testIconPNG+`"}`)
	if code != http.StatusOK {
		t.Fatalf("put image %d %s", code, raw)
	}
	if _, err := os.Stat(bin); err != nil {
		t.Fatalf("icon file: %v", err)
	}
	code, raw = userJSON(t, c, http.MethodPut, base+"/api/me/icon", csrf, `{"kind":"image","frame_x":4,"frame_y":-2,"frame_scale":1.5}`)
	if code != http.StatusOK || !strings.Contains(string(raw), `"frame_x":4`) || !strings.Contains(string(raw), `"frame_scale":1.5`) {
		t.Fatalf("frame %d %s", code, raw)
	}
	code, _ = userJSON(t, c, http.MethodGet, base+"/api/me/icon/image", csrf, "")
	if code != http.StatusOK {
		t.Fatalf("image kept %d", code)
	}
	code, raw = userJSON(t, c, http.MethodGet, base+"/api/me", csrf, "")
	if code != http.StatusOK || !strings.Contains(string(raw), `"icon_frame_scale":1.5`) {
		t.Fatalf("me frame %d %s", code, raw)
	}
	code, raw = userJSON(t, c, http.MethodPut, base+"/api/me/icon", csrf, `{"kind":"image","frame_scale":99}`)
	if code != http.StatusBadRequest {
		t.Fatalf("bad scale %d %s", code, raw)
	}
	code, raw = userJSON(t, c, http.MethodGet, base+"/api/me/icon", csrf, "")
	if code != http.StatusOK || !strings.Contains(string(raw), `"frame_scale":1.5`) {
		t.Fatalf("scale kept %d %s", code, raw)
	}
	code, raw = userJSON(t, c, http.MethodPut, base+"/api/me/icon", csrf, `{"clear_image":true}`)
	if code != http.StatusOK || strings.Contains(string(raw), `"kind":"image"`) {
		t.Fatalf("clear %d %s", code, raw)
	}
	if _, err := os.Stat(bin); !os.IsNotExist(err) {
		t.Fatalf("icon file still present: %v", err)
	}
	code, _ = userJSON(t, c, http.MethodGet, base+"/api/me/icon/image", csrf, "")
	if code != http.StatusNotFound {
		t.Fatalf("image after clear %d", code)
	}
	code, raw = userJSON(t, c, http.MethodPut, base+"/api/me/icon", csrf, `{"kind":"image"}`)
	if code != http.StatusBadRequest {
		t.Fatalf("empty image save %d %s", code, raw)
	}
	if _, err := os.Stat(bin); !os.IsNotExist(err) {
		t.Fatalf("empty save restored the file: %v", err)
	}
	code, raw = userJSON(t, c, http.MethodPut, base+"/api/me/icon", csrf, `{"kind":"letter","text":"Q"}`)
	if code != http.StatusOK {
		t.Fatalf("letter %d %s", code, raw)
	}
	code, raw = userJSON(t, c, http.MethodPut, base+"/api/me/icon", csrf, `{"clear_image":true}`)
	if code != http.StatusOK || !strings.Contains(string(raw), `"text":"Q"`) {
		t.Fatalf("letter kept %d %s", code, raw)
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
package admin

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"github.com/hasayone/empataso-tds/internal/security"
)

const (
	profileIconMaxBody       = 1 << 20
	profileIconMaxImageURL   = 280_000
	profileIconMaxImageBytes = 200 << 10
	profileIconMaxHoverURL   = 1_100_000
	profileIconMaxHoverBytes = 500 << 10
	profileIconMaxTextRunes  = 4
)

var (
	profileIconImageRe = regexp.MustCompile(`^data:image/(png|jpeg|gif|webp);base64,[A-Za-z0-9+/=]+$`)
	profileIconHoverRe = regexp.MustCompile(`^data:image/(gif|webp|svg\+xml);base64,[A-Za-z0-9+/=]+$`)
	profileHoverHrefRe = regexp.MustCompile(`(?i)(?:\s|^)(?:xlink:href|href)\s*=\s*["']([^"']+)["']`)
)

var profileIconMu sync.Mutex

type profileIconMeta struct {
	Kind      string `json:"kind"`
	Text      string `json:"text,omitempty"`
	Mime      string `json:"mime,omitempty"`
	HasGif    bool   `json:"has_gif"`
	HoverMime string `json:"hover_mime,omitempty"`
}

type profileIconJSON struct {
	Kind   string `json:"kind"`
	Text   string `json:"text,omitempty"`
	HasGif bool   `json:"has_gif"`
}

// profileIconsDir returns the directory for per-user profile icons.
// An empty cfg.ProfileIconsDir falls back to a profile-icons folder next to views.json.
func profileIconsDir(cfg Config) string {
	if cfg.ProfileIconsDir != "" {
		return cfg.ProfileIconsDir
	}
	if cfg.ViewsPath == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(cfg.ViewsPath), "profile-icons")
}

func iconOwnerKey(sess security.Session) string { return viewsUserKey(sess) }

func iconUserDir(dir, owner string) (string, error) {
	if dir == "" {
		return "", errors.New("profile icons dir not configured")
	}
	if owner == "" || strings.Contains(owner, "..") || strings.ContainsAny(owner, `/\`) {
		return "", errors.New("invalid owner")
	}
	return filepath.Join(dir, owner), nil
}

func readProfileIconMeta(dir, owner string) (profileIconMeta, error) {
	ud, err := iconUserDir(dir, owner)
	if err != nil {
		return profileIconMeta{}, err
	}
	b, err := os.ReadFile(filepath.Join(ud, "meta.json"))
	if errors.Is(err, os.ErrNotExist) {
		return profileIconMeta{}, nil
	}
	if err != nil {
		return profileIconMeta{}, err
	}
	var m profileIconMeta
	if err := json.Unmarshal(b, &m); err != nil {
		return profileIconMeta{}, err
	}
	return m, nil
}

func profileIconSummary(dir, owner string) (profileIconJSON, error) {
	m, err := readProfileIconMeta(dir, owner)
	if err != nil {
		return profileIconJSON{}, err
	}
	if m.Kind == "" {
		return profileIconJSON{}, nil
	}
	return profileIconJSON{Kind: m.Kind, Text: m.Text, HasGif: m.HasGif}, nil
}

func decodeProfileDataURL(re *regexp.Regexp, raw string, maxURL, maxBytes int) (mime string, data []byte, err error) {
	if len(raw) > maxURL {
		return "", nil, errors.New("image too large")
	}
	if !re.MatchString(raw) {
		return "", nil, errors.New("invalid image")
	}
	comma := strings.IndexByte(raw, ',')
	if comma < 0 {
		return "", nil, errors.New("invalid image")
	}
	meta := raw[:comma]
	payload := raw[comma+1:]
	mime = strings.TrimPrefix(meta, "data:")
	if i := strings.IndexByte(mime, ';'); i >= 0 {
		mime = mime[:i]
	}
	if !strings.HasPrefix(mime, "image/") {
		return "", nil, errors.New("invalid image")
	}
	data, err = base64.StdEncoding.DecodeString(payload)
	if err != nil {
		return "", nil, errors.New("invalid image")
	}
	if len(data) > maxBytes {
		return "", nil, errors.New("image too large")
	}
	if len(data) == 0 {
		return "", nil, errors.New("invalid image")
	}
	return mime, data, nil
}

// validateProfileHoverSVG rejects SVG payloads that may run script or load external resources.
func validateProfileHoverSVG(data []byte) error {
	low := strings.ToLower(string(data))
	if !strings.Contains(low, "<svg") {
		return errors.New("invalid image")
	}
	for _, bad := range []string{
		"<script", "<foreignobject", "javascript:", "<iframe", "<embed", "<object",
		"onload=", "onerror=", "onclick=", "onmouseover=", "<use href=\"http", "<use href='http",
		"xi:include", "xmlns:xi",
	} {
		if strings.Contains(low, bad) {
			return errors.New("invalid image")
		}
	}
	for _, m := range profileHoverHrefRe.FindAllStringSubmatch(string(data), -1) {
		if len(m) < 2 {
			continue
		}
		ref := strings.TrimSpace(strings.ToLower(m[1]))
		if ref == "" || strings.HasPrefix(ref, "#") {
			continue
		}
		return errors.New("invalid image")
	}
	return nil
}

func decodeProfileHoverDataURL(raw string) (mime string, data []byte, err error) {
	mime, data, err = decodeProfileDataURL(profileIconHoverRe, raw, profileIconMaxHoverURL, profileIconMaxHoverBytes)
	if err != nil {
		return "", nil, err
	}
	if strings.EqualFold(mime, "image/svg+xml") {
		if err := validateProfileHoverSVG(data); err != nil {
			return "", nil, err
		}
	}
	return mime, data, nil
}

// profileLatinLetter returns the first Latin letter A–Z in text, in upper case.
// text is the raw icon string. The letter is one rune. ok is false when text has no such letter.
func profileLatinLetter(text string) (letter string, ok bool) {
	for _, r := range text {
		switch {
		case r >= 'a' && r <= 'z':
			return string(r - 'a' + 'A'), true
		case r >= 'A' && r <= 'Z':
			return string(r), true
		}
	}
	return "", false
}

// validateProfileIconText checks icon text for kind.
// kind is "letter" or "emoji". text is the raw value.
// A letter becomes the first Latin A–Z in upper case. Emoji text is returned unchanged when it fits.
// It returns an error when a letter has no Latin character, or when emoji text is empty or too long.
func validateProfileIconText(kind, text string) (string, error) {
	text = strings.TrimSpace(text)
	if kind == "letter" {
		if text == "" {
			return "", errors.New("text required")
		}
		letter, ok := profileLatinLetter(text)
		if !ok {
			return "", errors.New("invalid letter")
		}
		return letter, nil
	}
	if kind == "emoji" {
		if text == "" {
			return "", errors.New("text required")
		}
		r := []rune(text)
		if len(r) < 1 || len(r) > profileIconMaxTextRunes {
			return "", errors.New("invalid emoji")
		}
		return text, nil
	}
	return "", errors.New("invalid kind")
}

func writeProfileIconMeta(ud string, m profileIconMeta) error {
	if err := os.MkdirAll(ud, 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(ud, "meta.json"), append(b, '\n'), 0o600)
}

// dropProfileIcon removes the stored icon and hover gif for owner.
func dropProfileIcon(dir, owner string) error {
	ud, err := iconUserDir(dir, owner)
	if err != nil {
		return nil
	}
	return os.RemoveAll(ud)
}

func (s *Server) profileIconConfigured() bool {
	return profileIconsDir(s.cfg) != ""
}

type iconPutBody struct {
	Kind     *string `json:"kind"`
	Text     *string `json:"text"`
	Image    *string `json:"image"`
	Gif      *string `json:"gif"`
	ClearGif *bool   `json:"clear_gif"`
}

func (s *Server) handleMeIconGet(w http.ResponseWriter, r *http.Request) {
	if !s.profileIconConfigured() {
		writeJSON(w, http.StatusOK, profileIconJSON{})
		return
	}
	sess := sessionFrom(r.Context())
	out, err := s.profileIconFor(sess)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "read error")
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) profileIconFor(sess security.Session) (profileIconJSON, error) {
	return profileIconSummary(profileIconsDir(s.cfg), iconOwnerKey(sess))
}

func (s *Server) handleMeIconPut(w http.ResponseWriter, r *http.Request) {
	if !s.profileIconConfigured() {
		writeErr(w, http.StatusServiceUnavailable, "profile icons not configured")
		return
	}
	var body iconPutBody
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, profileIconMaxBody)).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "bad json")
		return
	}
	sess := sessionFrom(r.Context())
	owner := iconOwnerKey(sess)
	dir := profileIconsDir(s.cfg)
	profileIconMu.Lock()
	defer profileIconMu.Unlock()
	cur, err := readProfileIconMeta(dir, owner)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "read error")
		return
	}
	ud, err := iconUserDir(dir, owner)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "bad request")
		return
	}
	next := cur
	if body.Kind != nil {
		kind := strings.TrimSpace(*body.Kind)
		switch kind {
		case "", "none", "clear", "empty":
			if err := os.RemoveAll(ud); err != nil && !errors.Is(err, os.ErrNotExist) {
				writeErr(w, http.StatusInternalServerError, "save error")
				return
			}
			writeJSON(w, http.StatusOK, profileIconJSON{})
			return
		case "letter", "emoji":
			text := ""
			if body.Text != nil {
				text = *body.Text
			} else if next.Kind == kind {
				text = next.Text
			}
			text, err = validateProfileIconText(kind, text)
			if err != nil {
				writeErr(w, http.StatusBadRequest, err.Error())
				return
			}
			_ = os.Remove(filepath.Join(ud, "icon.bin"))
			next = profileIconMeta{Kind: kind, Text: text, HasGif: cur.HasGif}
		case "image":
			img := ""
			if body.Image != nil {
				img = *body.Image
			} else if cur.Kind == "image" {
				next = cur
				break
			} else {
				writeErr(w, http.StatusBadRequest, "image required")
				return
			}
			mime, data, err := decodeProfileDataURL(profileIconImageRe, img, profileIconMaxImageURL, profileIconMaxImageBytes)
			if err != nil {
				writeErr(w, http.StatusBadRequest, err.Error())
				return
			}
			if err := os.MkdirAll(ud, 0o700); err != nil {
				writeErr(w, http.StatusInternalServerError, "save error")
				return
			}
			if err := writeFileAtomic(filepath.Join(ud, "icon.bin"), data, 0o600); err != nil {
				writeErr(w, http.StatusInternalServerError, "save error")
				return
			}
			next = profileIconMeta{Kind: "image", Mime: mime, HasGif: cur.HasGif}
		default:
			writeErr(w, http.StatusBadRequest, "invalid kind")
			return
		}
	} else if body.Text != nil && (cur.Kind == "letter" || cur.Kind == "emoji") {
		text, err := validateProfileIconText(cur.Kind, *body.Text)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		next.Text = text
	}
	gifOnly := body.Kind == nil && body.Text == nil && body.Image == nil && (body.Gif != nil || (body.ClearGif != nil && *body.ClearGif))
	if next.Kind == "" {
		if !gifOnly || cur.Kind == "" {
			writeErr(w, http.StatusBadRequest, "icon not set")
			return
		}
		next = cur
	}
	if body.ClearGif != nil && *body.ClearGif {
		_ = os.Remove(filepath.Join(ud, "hover.gif"))
		next.HasGif = false
		next.HoverMime = ""
	} else if body.Gif != nil {
		gif := strings.TrimSpace(*body.Gif)
		if gif == "" {
			_ = os.Remove(filepath.Join(ud, "hover.gif"))
			next.HasGif = false
			next.HoverMime = ""
		} else {
			mime, data, err := decodeProfileHoverDataURL(gif)
			if err != nil {
				writeErr(w, http.StatusBadRequest, err.Error())
				return
			}
			if err := os.MkdirAll(ud, 0o700); err != nil {
				writeErr(w, http.StatusInternalServerError, "save error")
				return
			}
			if err := writeFileAtomic(filepath.Join(ud, "hover.gif"), data, 0o600); err != nil {
				writeErr(w, http.StatusInternalServerError, "save error")
				return
			}
			next.HasGif = true
			next.HoverMime = mime
		}
	}
	if err := writeProfileIconMeta(ud, next); err != nil {
		writeErr(w, http.StatusInternalServerError, "save error")
		return
	}
	writeJSON(w, http.StatusOK, profileIconJSON{Kind: next.Kind, Text: next.Text, HasGif: next.HasGif})
}

func (s *Server) handleMeIconImage(w http.ResponseWriter, r *http.Request) {
	if !s.profileIconConfigured() {
		http.NotFound(w, r)
		return
	}
	sess := sessionFrom(r.Context())
	owner := iconOwnerKey(sess)
	dir := profileIconsDir(s.cfg)
	m, err := readProfileIconMeta(dir, owner)
	if err != nil || m.Kind != "image" {
		http.NotFound(w, r)
		return
	}
	ud, err := iconUserDir(dir, owner)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	f, err := os.Open(filepath.Join(ud, "icon.bin"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	w.Header().Set("Cache-Control", "private, no-store")
	if m.Mime != "" {
		w.Header().Set("Content-Type", m.Mime)
	} else {
		w.Header().Set("Content-Type", "application/octet-stream")
	}
	_, _ = io.Copy(w, f)
}

func (s *Server) handleMeIconGif(w http.ResponseWriter, r *http.Request) {
	if !s.profileIconConfigured() {
		http.NotFound(w, r)
		return
	}
	sess := sessionFrom(r.Context())
	owner := iconOwnerKey(sess)
	dir := profileIconsDir(s.cfg)
	m, err := readProfileIconMeta(dir, owner)
	if err != nil || !m.HasGif || m.Kind == "" {
		http.NotFound(w, r)
		return
	}
	ud, err := iconUserDir(dir, owner)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	f, err := os.Open(filepath.Join(ud, "hover.gif"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	w.Header().Set("Cache-Control", "private, no-store")
	ct := m.HoverMime
	if ct == "" {
		ct = "image/gif"
	}
	w.Header().Set("Content-Type", ct)
	_, _ = io.Copy(w, f)
}

func (s *Server) dropProfileIconForUser(id string) error {
	return dropProfileIcon(profileIconsDir(s.cfg), id)
}
package admin

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// Режимы фавикона вкладки. Пустое значение в старом ui.json читается как logo, если логотип задан.
const (
	faviconModeLogo     = "logo"
	faviconModeFile     = "file"
	faviconModeOriginal = "original"
)

func companyFaviconBin(uiPath string) string {
	d := companyHoverDir(uiPath)
	if d == "" {
		return ""
	}
	return filepath.Join(d, "company-favicon")
}

func companyFaviconMetaPath(uiPath string) string {
	d := companyHoverDir(uiPath)
	if d == "" {
		return ""
	}
	return filepath.Join(d, "company-favicon.meta.json")
}

func readCompanyFaviconMeta(uiPath string) (companyHoverMeta, error) {
	p := companyFaviconMetaPath(uiPath)
	if p == "" {
		return companyHoverMeta{}, errors.New("ui not configured")
	}
	b, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		return companyHoverMeta{}, nil
	}
	if err != nil {
		return companyHoverMeta{}, err
	}
	var m companyHoverMeta
	if err := json.Unmarshal(b, &m); err != nil {
		return companyHoverMeta{}, err
	}
	return m, nil
}

func companyFaviconStored(uiPath string) bool {
	p := companyFaviconBin(uiPath)
	if p == "" {
		return false
	}
	st, err := os.Stat(p)
	return err == nil && st.Size() > 0
}

func dropCompanyFavicon(uiPath string) error {
	_ = os.Remove(companyFaviconBin(uiPath))
	_ = os.Remove(companyFaviconMetaPath(uiPath))
	return nil
}

func writeCompanyFavicon(uiPath string, mime string, data []byte) error {
	d := companyHoverDir(uiPath)
	if d == "" {
		return errors.New("ui not configured")
	}
	if err := os.MkdirAll(d, 0o755); err != nil {
		return err
	}
	if err := writeFileAtomic(companyFaviconBin(uiPath), data, 0o644); err != nil {
		return err
	}
	b, err := json.MarshalIndent(companyHoverMeta{Mime: mime}, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(companyFaviconMetaPath(uiPath), append(b, '\n'), 0o644)
}

// validateCompanyFaviconPut checks a favicon data URL before any company file is replaced.
// raw is the optional data URL from PUT /api/ui. nil and an empty string are valid.
// It returns an error when the URL is not a PNG, JPEG, GIF, WebP or SVG, when it is over 500 KiB,
// or when the SVG can run script or load a remote file.
func validateCompanyFaviconPut(raw *string) error {
	if raw == nil {
		return nil
	}
	s := strings.TrimSpace(*raw)
	if s == "" {
		return nil
	}
	_, _, err := decodeCompanyHoverDataURL(s)
	return err
}

// applyCompanyFaviconPut stores or removes the company favicon beside ui.json.
// uiPath is the settings file. raw is the optional data URL; clear drops the file when true.
// The bytes are not written into ui.json. A new URL replaces the previous file.
// It returns an error when the URL is rejected by validateCompanyFaviconPut or the disk write fails.
func applyCompanyFaviconPut(uiPath string, raw *string, clear *bool) error {
	if clear != nil && *clear {
		if err := dropCompanyFavicon(uiPath); err != nil {
			return err
		}
	}
	if raw == nil {
		return nil
	}
	s := strings.TrimSpace(*raw)
	if s == "" {
		return dropCompanyFavicon(uiPath)
	}
	mime, data, err := decodeCompanyHoverDataURL(s)
	if err != nil {
		return err
	}
	return writeCompanyFavicon(uiPath, mime, data)
}

// storedFaviconMode returns the favicon mode to send from disk.
// mode is the stored value, logo is the company logo data URL, hasFile reports a stored favicon file.
// An empty mode stays empty. file without a file and logo without a logo fall back to a mode that can be drawn.
func storedFaviconMode(mode, logo string, hasFile bool) string {
	switch mode {
	case faviconModeOriginal:
		return faviconModeOriginal
	case faviconModeLogo:
		if logo != "" {
			return faviconModeLogo
		}
		return faviconModeOriginal
	case faviconModeFile:
		if hasFile {
			return faviconModeFile
		}
		if logo != "" {
			return faviconModeLogo
		}
		return faviconModeOriginal
	default:
		return ""
	}
}

// effectiveFaviconMode chooses the mode PUT /api/ui stores.
// mode is the requested value, logo is the company logo data URL, hasFile reports a stored favicon file.
// An empty mode becomes logo when a logo exists, otherwise original. file without a file uses the same fallback.
func effectiveFaviconMode(mode, logo string, hasFile bool) string {
	if mode == faviconModeOriginal {
		return faviconModeOriginal
	}
	got := storedFaviconMode(mode, logo, hasFile)
	if got != "" {
		return got
	}
	if logo != "" {
		return faviconModeLogo
	}
	return faviconModeOriginal
}

func (s *Server) handleBrandFavicon(w http.ResponseWriter, r *http.Request) {
	if s.cfg.UIPath == "" || !companyFaviconStored(s.cfg.UIPath) {
		http.NotFound(w, r)
		return
	}
	f, err := os.Open(companyFaviconBin(s.cfg.UIPath))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	meta, _ := readCompanyFaviconMeta(s.cfg.UIPath)
	w.Header().Set("Cache-Control", "public, max-age=300")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	ct := meta.Mime
	if ct == "" {
		ct = "image/png"
	}
	w.Header().Set("Content-Type", ct)
	_, _ = io.Copy(w, f)
}

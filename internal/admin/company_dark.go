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

func companyDarkHoverBin(uiPath string) string {
	d := companyHoverDir(uiPath)
	if d == "" {
		return ""
	}
	return filepath.Join(d, "company-logo-dark-hover")
}

func companyDarkHoverMetaPath(uiPath string) string {
	d := companyHoverDir(uiPath)
	if d == "" {
		return ""
	}
	return filepath.Join(d, "company-logo-dark-hover.meta.json")
}

func readCompanyDarkHoverMeta(uiPath string) (companyHoverMeta, error) {
	p := companyDarkHoverMetaPath(uiPath)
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

func companyDarkHoverStored(uiPath string) bool {
	p := companyDarkHoverBin(uiPath)
	if p == "" {
		return false
	}
	st, err := os.Stat(p)
	return err == nil && st.Size() > 0
}

func dropCompanyDarkHover(uiPath string) error {
	_ = os.Remove(companyDarkHoverBin(uiPath))
	_ = os.Remove(companyDarkHoverMetaPath(uiPath))
	return nil
}

func writeCompanyDarkHover(uiPath string, mime string, data []byte) error {
	d := companyHoverDir(uiPath)
	if d == "" {
		return errors.New("ui not configured")
	}
	if err := os.MkdirAll(d, 0o755); err != nil {
		return err
	}
	if err := writeFileAtomic(companyDarkHoverBin(uiPath), data, 0o644); err != nil {
		return err
	}
	b, err := json.MarshalIndent(companyHoverMeta{Mime: mime}, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(companyDarkHoverMetaPath(uiPath), append(b, '\n'), 0o644)
}

// applyCompanyDarkHoverPut stores or removes the dark-theme hover file.
// uiPath is the settings file. logoDark is the dark logo data URL. hover is the new file, clear drops the stored one.
// An empty dark logo removes the hover file. The light hover file is not touched.
// It returns an error when the data URL is not a GIF, PNG, JPEG, WebP or SVG, or when it is too large or unsafe.
func applyCompanyDarkHoverPut(uiPath, logoDark string, hover *string, clear *bool) error {
	if logoDark == "" {
		return dropCompanyDarkHover(uiPath)
	}
	if clear != nil && *clear {
		return dropCompanyDarkHover(uiPath)
	}
	if hover == nil {
		return nil
	}
	raw := strings.TrimSpace(*hover)
	if raw == "" {
		return dropCompanyDarkHover(uiPath)
	}
	mime, data, err := decodeCompanyHoverDataURL(raw)
	if err != nil {
		return err
	}
	return writeCompanyDarkHover(uiPath, mime, data)
}

// handleBrandDarkHover serves the dark-theme hover image.
// The response is 404 when the dark logo or the file is missing. The light hover route is separate.
func (s *Server) handleBrandDarkHover(w http.ResponseWriter, r *http.Request) {
	if s.cfg.UIPath == "" {
		http.NotFound(w, r)
		return
	}
	p, err := readUI(s.cfg.UIPath)
	if err != nil || p.Company.LogoDark == "" || !companyDarkHoverStored(s.cfg.UIPath) {
		http.NotFound(w, r)
		return
	}
	f, err := os.Open(companyDarkHoverBin(s.cfg.UIPath))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	meta, _ := readCompanyDarkHoverMeta(s.cfg.UIPath)
	w.Header().Set("Cache-Control", "public, max-age=300")
	ct := meta.Mime
	if ct == "" {
		ct = "image/gif"
	}
	w.Header().Set("Content-Type", ct)
	_, _ = io.Copy(w, f)
}

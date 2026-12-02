package admin

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// companyHoverRe matches a company hover data URL: GIF, PNG, JPEG, WebP or SVG.
var companyHoverRe = regexp.MustCompile(`^data:image/(gif|png|jpeg|webp|svg\+xml);base64,[A-Za-z0-9+/=]+$`)

type companyHoverMeta struct {
	Mime string `json:"mime,omitempty"`
}

func companyHoverDir(uiPath string) string {
	if uiPath == "" {
		return ""
	}
	return filepath.Dir(uiPath)
}

func companyHoverBin(uiPath string) string {
	d := companyHoverDir(uiPath)
	if d == "" {
		return ""
	}
	return filepath.Join(d, "company-logo-hover")
}

func companyHoverMetaPath(uiPath string) string {
	d := companyHoverDir(uiPath)
	if d == "" {
		return ""
	}
	return filepath.Join(d, "company-logo-hover.meta.json")
}

func readCompanyHoverMeta(uiPath string) (companyHoverMeta, error) {
	p := companyHoverMetaPath(uiPath)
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

func companyHoverStored(uiPath string) bool {
	p := companyHoverBin(uiPath)
	if p == "" {
		return false
	}
	st, err := os.Stat(p)
	return err == nil && st.Size() > 0
}

func dropCompanyHover(uiPath string) error {
	_ = os.Remove(companyHoverBin(uiPath))
	_ = os.Remove(companyHoverMetaPath(uiPath))
	return nil
}

func writeCompanyHover(uiPath string, mime string, data []byte) error {
	d := companyHoverDir(uiPath)
	if d == "" {
		return errors.New("ui not configured")
	}
	if err := os.MkdirAll(d, 0o755); err != nil {
		return err
	}
	if err := writeFileAtomic(companyHoverBin(uiPath), data, 0o644); err != nil {
		return err
	}
	b, err := json.MarshalIndent(companyHoverMeta{Mime: mime}, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(companyHoverMetaPath(uiPath), append(b, '\n'), 0o644)
}

func applyCompanyHoverPut(uiPath string, logo string, hover *string, clear *bool) error {
	if logo == "" {
		return dropCompanyHover(uiPath)
	}
	if clear != nil && *clear {
		if err := dropCompanyHover(uiPath); err != nil {
			return err
		}
		return nil
	}
	if hover == nil {
		return nil
	}
	raw := strings.TrimSpace(*hover)
	if raw == "" {
		return dropCompanyHover(uiPath)
	}
	mime, data, err := decodeCompanyHoverDataURL(raw)
	if err != nil {
		return err
	}
	return writeCompanyHover(uiPath, mime, data)
}

// decodeCompanyHoverDataURL checks a company hover data URL and returns its MIME type and bytes.
// raw is the data URL from PUT /api/ui. SVG is rejected when it can run script or load a remote file.
// It returns an error when the URL is not a GIF, PNG, JPEG, WebP or SVG, or when it is too large.
func decodeCompanyHoverDataURL(raw string) (mime string, data []byte, err error) {
	mime, data, err = decodeProfileDataURL(companyHoverRe, raw, profileIconMaxHoverURL, profileIconMaxHoverBytes)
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

func (s *Server) handleBrandHover(w http.ResponseWriter, r *http.Request) {
	if s.cfg.UIPath == "" {
		http.NotFound(w, r)
		return
	}
	p, err := readUI(s.cfg.UIPath)
	if err != nil || p.Company.Logo == "" || !companyHoverStored(s.cfg.UIPath) {
		http.NotFound(w, r)
		return
	}
	f, err := os.Open(companyHoverBin(s.cfg.UIPath))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	meta, _ := readCompanyHoverMeta(s.cfg.UIPath)
	w.Header().Set("Cache-Control", "public, max-age=300")
	ct := meta.Mime
	if ct == "" {
		ct = "image/gif"
	}
	w.Header().Set("Content-Type", ct)
	_, _ = io.Copy(w, f)
}
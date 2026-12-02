package admin

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"regexp"
	"strings"
	"sync"
	"unicode/utf8"
)

// defaultCompanyName — пустое название компании по умолчанию, шапка без бренда.
const defaultCompanyName = ""

// hoverFrameScaleMin и hoverFrameScaleMax — допустимый равномерный масштаб кадра hover.
// Число внутри границ сохраняется как есть.
const (
	hoverFrameScaleMin = 0.05
	hoverFrameScaleMax = 16
)

var uiMu sync.Mutex

var (
	uiColKeyRe = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)
	uiLogoRe   = regexp.MustCompile(`^data:image/(png|jpeg|gif|webp|svg\+xml);base64,[A-Za-z0-9+/=]+$`)
)

type uiCol struct {
	ID string `json:"id"`
	On bool   `json:"on"`
}

type uiDash struct {
	Panels []string `json:"panels"`
	Dim    string   `json:"dim"`
}

type uiCompany struct {
	Name              string   `json:"name"`
	Logo              string   `json:"logo"`
	HasLogoHover      bool     `json:"has_logo_hover,omitempty"`
	LogoHover         *string  `json:"logo_hover,omitempty"`
	ClearLogoHover    *bool    `json:"clear_logo_hover,omitempty"`
	HoverFrameX       *float64 `json:"hover_frame_x,omitempty"`
	HoverFrameY       *float64 `json:"hover_frame_y,omitempty"`
	HoverFrameScale   *float64 `json:"hover_frame_scale,omitempty"`
}

type uiPrefs struct {
	Cols    map[string][]uiCol `json:"cols"`
	Dash    uiDash             `json:"dash"`
	Company uiCompany          `json:"company"`
}

func defaultUIPrefs() uiPrefs {
	return uiPrefs{
		Cols: make(map[string][]uiCol),
		Dash: uiDash{Panels: nil, Dim: ""},
		Company: uiCompany{
			Name: defaultCompanyName,
			Logo: "",
		},
	}
}

// readUI loads UI preferences from path.
// A missing or empty file yields defaults. Invalid JSON returns an error.
func readUI(path string) (uiPrefs, error) {
	if path == "" {
		return defaultUIPrefs(), nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return defaultUIPrefs(), nil
		}
		return uiPrefs{}, err
	}
	if len(strings.TrimSpace(string(b))) == 0 {
		return defaultUIPrefs(), nil
	}
	var p uiPrefs
	if err := json.Unmarshal(b, &p); err != nil {
		return uiPrefs{}, err
	}
	if p.Cols == nil {
		p.Cols = make(map[string][]uiCol)
	}
	p.Company.Name = strings.TrimSpace(p.Company.Name)
	if p.Company.Name == "" {
		p.Company.Name = defaultCompanyName
	}
	if path != "" {
		p.Company.HasLogoHover = companyHoverStored(path)
	}
	return p, nil
}

func companyForDisk(c uiCompany) uiCompany {
	out := uiCompany{Name: c.Name, Logo: c.Logo}
	if c.HoverFrameX != nil || c.HoverFrameY != nil || c.HoverFrameScale != nil {
		x, y, s := float64(0), float64(0), float64(1)
		if c.HoverFrameX != nil {
			x = *c.HoverFrameX
		}
		if c.HoverFrameY != nil {
			y = *c.HoverFrameY
		}
		if c.HoverFrameScale != nil {
			s = *c.HoverFrameScale
		}
		out.HoverFrameX = &x
		out.HoverFrameY = &y
		out.HoverFrameScale = &s
	}
	return out
}

// normalizeUI validates and normalizes p in place.
// It returns a client-facing error message on violation.
func normalizeUI(p *uiPrefs) error {
	if p.Cols == nil {
		p.Cols = make(map[string][]uiCol)
	}
	if len(p.Cols) > 32 {
		return errors.New("too many column groups")
	}
	for key, cols := range p.Cols {
		if !uiColKeyRe.MatchString(key) {
			return errors.New("invalid cols key")
		}
		if len(cols) > 200 {
			return errors.New("too many columns")
		}
		seen := map[string]bool{}
		for i := range cols {
			id := strings.TrimSpace(cols[i].ID)
			if id == "" {
				return errors.New("column id required")
			}
			if utf8.RuneCountInString(id) > 64 {
				return errors.New("column id too long")
			}
			if seen[id] {
				return errors.New("duplicate column id")
			}
			seen[id] = true
			cols[i].ID = id
		}
		p.Cols[key] = cols
	}
	if len(p.Dash.Panels) > 64 {
		return errors.New("too many dashboard panels")
	}
	for i, panel := range p.Dash.Panels {
		if utf8.RuneCountInString(panel) > 64 {
			return errors.New("dashboard panel too long")
		}
		p.Dash.Panels[i] = panel
	}
	if utf8.RuneCountInString(p.Dash.Dim) > 64 {
		return errors.New("dashboard dimension too long")
	}
	p.Company.Name = strings.TrimSpace(p.Company.Name)
	if p.Company.Name == "" {
		p.Company.Name = defaultCompanyName
	}
	if utf8.RuneCountInString(p.Company.Name) > 64 {
		return errors.New("company name too long")
	}
	logo := p.Company.Logo
	if logo != "" {
		if len(logo) > 280_000 {
			return errors.New("company logo too large")
		}
		if !uiLogoRe.MatchString(logo) {
			return errors.New("invalid company logo")
		}
	}
	if p.Company.HoverFrameScale != nil {
		s := *p.Company.HoverFrameScale
		if s < hoverFrameScaleMin || s > hoverFrameScaleMax {
			return errors.New("invalid hover frame scale")
		}
	}
	if p.Company.HoverFrameX != nil {
		if *p.Company.HoverFrameX < -500 || *p.Company.HoverFrameX > 500 {
			return errors.New("invalid hover frame x")
		}
	}
	if p.Company.HoverFrameY != nil {
		if *p.Company.HoverFrameY < -500 || *p.Company.HoverFrameY > 500 {
			return errors.New("invalid hover frame y")
		}
	}
	return nil
}

func writeUI(path string, p uiPrefs) error {
	if p.Cols == nil {
		p.Cols = make(map[string][]uiCol)
	}
	disk := p
	disk.Company = companyForDisk(p.Company)
	b, err := json.MarshalIndent(disk, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(path, append(b, '\n'), 0o644)
}

func (s *Server) handleUIGet(w http.ResponseWriter, r *http.Request) {
	if s.cfg.UIPath == "" {
		writeJSON(w, http.StatusOK, defaultUIPrefs())
		return
	}
	p, err := readUI(s.cfg.UIPath)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "read error")
		return
	}
	writeJSON(w, http.StatusOK, p)
}

func (s *Server) handleUIPut(w http.ResponseWriter, r *http.Request) {
	if s.cfg.UIPath == "" {
		writeErr(w, http.StatusServiceUnavailable, "ui file not configured")
		return
	}
	var p uiPrefs
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&p); err != nil {
		writeErr(w, http.StatusBadRequest, "bad json")
		return
	}
	hoverIn := p.Company.LogoHover
	clearHover := p.Company.ClearLogoHover
	p.Company.LogoHover = nil
	p.Company.ClearLogoHover = nil
	if err := normalizeUI(&p); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	uiMu.Lock()
	defer uiMu.Unlock()
	if err := applyCompanyHoverPut(s.cfg.UIPath, p.Company.Logo, hoverIn, clearHover); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := writeUI(s.cfg.UIPath, p); err != nil {
		writeErr(w, http.StatusInternalServerError, "save error")
		return
	}
	p.Company.HasLogoHover = companyHoverStored(s.cfg.UIPath)
	writeJSON(w, http.StatusOK, p)
}

func (s *Server) handleBrandGet(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var company uiCompany
	if s.cfg.UIPath == "" {
		company = defaultUIPrefs().Company
		writeJSON(w, http.StatusOK, company)
		return
	}
	p, err := readUI(s.cfg.UIPath)
	if err != nil {
		company = defaultUIPrefs().Company
	} else {
		company = p.Company
	}
	company.HasLogoHover = companyHoverStored(s.cfg.UIPath)
	company.LogoHover = nil
	company.ClearLogoHover = nil
	writeJSON(w, http.StatusOK, company)
}

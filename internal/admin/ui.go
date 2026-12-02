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

// uiPutMaxBody — потолок тела PUT /api/ui.
// Влезают data-URL светлого и тёмного логотипов, оба файла hover и файл фавикона.
const uiPutMaxBody = 6 << 20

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
	HoverFrameX         *float64 `json:"hover_frame_x,omitempty"`
	HoverFrameY         *float64 `json:"hover_frame_y,omitempty"`
	HoverFrameScale     *float64 `json:"hover_frame_scale,omitempty"`
	LogoDark            string   `json:"logo_dark,omitempty"`
	HasLogoDarkHover    bool     `json:"has_logo_dark_hover,omitempty"`
	LogoDarkHover       *string  `json:"logo_dark_hover,omitempty"`
	ClearLogoDarkHover  *bool    `json:"clear_logo_dark_hover,omitempty"`
	HoverDarkFrameX     *float64 `json:"hover_dark_frame_x,omitempty"`
	HoverDarkFrameY     *float64 `json:"hover_dark_frame_y,omitempty"`
	HoverDarkFrameScale *float64 `json:"hover_dark_frame_scale,omitempty"`
	FaviconMode         string   `json:"favicon_mode,omitempty"`
	HasFavicon        bool     `json:"has_favicon,omitempty"`
	Favicon           *string  `json:"favicon,omitempty"`
	ClearFavicon      *bool    `json:"clear_favicon,omitempty"`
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
		return presentedUI(defaultUIPrefs(), ""), nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return presentedUI(defaultUIPrefs(), path), nil
		}
		return uiPrefs{}, err
	}
	if len(strings.TrimSpace(string(b))) == 0 {
		return presentedUI(defaultUIPrefs(), path), nil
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
	p.Company = presentCompany(p.Company, path)
	return p, nil
}

func companyForDisk(c uiCompany) uiCompany {
	out := uiCompany{Name: c.Name, Logo: c.Logo, LogoDark: c.LogoDark, FaviconMode: c.FaviconMode}
	if x, y, s, ok := hoverFrameTriple(c.HoverFrameX, c.HoverFrameY, c.HoverFrameScale); ok {
		out.HoverFrameX, out.HoverFrameY, out.HoverFrameScale = x, y, s
	}
	if x, y, s, ok := hoverFrameTriple(c.HoverDarkFrameX, c.HoverDarkFrameY, c.HoverDarkFrameScale); ok {
		out.HoverDarkFrameX, out.HoverDarkFrameY, out.HoverDarkFrameScale = x, y, s
	}
	return out
}

// hoverFrameTriple copies a hover frame for ui.json.
// x, y and scale are the request pointers. A missing axis becomes 0 and a missing scale becomes 1.
// ok is false when the client sent no frame fields, so the stored frame is left out of the file.
func hoverFrameTriple(x, y, scale *float64) (ox, oy, os *float64, ok bool) {
	if x == nil && y == nil && scale == nil {
		return nil, nil, nil, false
	}
	xv, yv, sv := float64(0), float64(0), float64(1)
	if x != nil {
		xv = *x
	}
	if y != nil {
		yv = *y
	}
	if scale != nil {
		sv = *scale
	}
	return &xv, &yv, &sv, true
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
	if err := rejectCompanyLogo(p.Company.Logo, "company logo too large", "invalid company logo"); err != nil {
		return err
	}
	if err := rejectCompanyLogo(p.Company.LogoDark, "company dark logo too large", "invalid company dark logo"); err != nil {
		return err
	}
	if err := rejectHoverFrame(p.Company.HoverFrameX, p.Company.HoverFrameY, p.Company.HoverFrameScale); err != nil {
		return err
	}
	if err := rejectHoverFrame(p.Company.HoverDarkFrameX, p.Company.HoverDarkFrameY, p.Company.HoverDarkFrameScale); err != nil {
		return err
	}
	switch p.Company.FaviconMode {
	case "", faviconModeLogo, faviconModeFile, faviconModeOriginal:
	default:
		return errors.New("invalid favicon mode")
	}
	return nil
}

// presentCompany fills derived brand fields and drops write-only favicon inputs.
// c is the company read from disk or from a request. uiPath is the settings file; empty skips the file stat.
// The returned value is safe to send to the client. The favicon bytes stay beside ui.json.
func presentCompany(c uiCompany, uiPath string) uiCompany {
	if uiPath != "" {
		c.HasLogoHover = companyHoverStored(uiPath)
		c.HasLogoDarkHover = companyDarkHoverStored(uiPath)
		c.HasFavicon = companyFaviconStored(uiPath)
	}
	c.FaviconMode = storedFaviconMode(c.FaviconMode, c.Logo, c.HasFavicon)
	c.LogoHover = nil
	c.ClearLogoHover = nil
	c.LogoDarkHover = nil
	c.ClearLogoDarkHover = nil
	c.Favicon = nil
	c.ClearFavicon = nil
	return c
}

// rejectCompanyLogo checks a company logo data URL.
// raw is the logo or the dark-theme logo. tooLarge and invalid are the client-facing errors.
// An empty raw is valid. A non-empty value must be a data:image URL no longer than 280000 bytes.
func rejectCompanyLogo(raw, tooLarge, invalid string) error {
	if raw == "" {
		return nil
	}
	if len(raw) > 280_000 {
		return errors.New(tooLarge)
	}
	if !uiLogoRe.MatchString(raw) {
		return errors.New(invalid)
	}
	return nil
}

// rejectHoverFrame checks hover frame offsets and scale.
// x and y are pixels in the header slot, scale is the uniform multiplier.
// A nil pointer is left unset. Out-of-range values return a client-facing error.
func rejectHoverFrame(x, y, scale *float64) error {
	if scale != nil {
		s := *scale
		if s < hoverFrameScaleMin || s > hoverFrameScaleMax {
			return errors.New("invalid hover frame scale")
		}
	}
	if x != nil && (*x < -500 || *x > 500) {
		return errors.New("invalid hover frame x")
	}
	if y != nil && (*y < -500 || *y > 500) {
		return errors.New("invalid hover frame y")
	}
	return nil
}

func presentedUI(p uiPrefs, path string) uiPrefs {
	p.Company = presentCompany(p.Company, path)
	return p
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
		writeJSON(w, http.StatusOK, presentedUI(defaultUIPrefs(), ""))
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
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, uiPutMaxBody)).Decode(&p); err != nil {
		writeErr(w, http.StatusBadRequest, "bad json")
		return
	}
	hoverIn := p.Company.LogoHover
	clearHover := p.Company.ClearLogoHover
	darkHoverIn := p.Company.LogoDarkHover
	clearDarkHover := p.Company.ClearLogoDarkHover
	faviconIn := p.Company.Favicon
	clearFavicon := p.Company.ClearFavicon
	modeIn := p.Company.FaviconMode
	p.Company.LogoHover = nil
	p.Company.ClearLogoHover = nil
	p.Company.LogoDarkHover = nil
	p.Company.ClearLogoDarkHover = nil
	p.Company.Favicon = nil
	p.Company.ClearFavicon = nil
	if err := normalizeUI(&p); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := validateCompanyFaviconPut(faviconIn); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	uiMu.Lock()
	defer uiMu.Unlock()
	if !envOwnerSession(r) {
		stored, err := readUI(s.cfg.UIPath)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "read error")
			return
		}
		if companyBrandTouched(stored.Company, p.Company, hoverIn, clearHover, darkHoverIn, clearDarkHover, faviconIn, clearFavicon) {
			writeErr(w, http.StatusForbidden, "owner only")
			return
		}
		p.Company = stored.Company
		if err := writeUI(s.cfg.UIPath, p); err != nil {
			writeErr(w, http.StatusInternalServerError, "save error")
			return
		}
		p.Company = presentCompany(p.Company, s.cfg.UIPath)
		writeJSON(w, http.StatusOK, p)
		return
	}
	if err := applyCompanyHoverPut(s.cfg.UIPath, p.Company.Logo, hoverIn, clearHover); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := applyCompanyDarkHoverPut(s.cfg.UIPath, p.Company.LogoDark, darkHoverIn, clearDarkHover); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := applyCompanyFaviconPut(s.cfg.UIPath, faviconIn, clearFavicon); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	p.Company.FaviconMode = effectiveFaviconMode(modeIn, p.Company.Logo, companyFaviconStored(s.cfg.UIPath))
	if err := writeUI(s.cfg.UIPath, p); err != nil {
		writeErr(w, http.StatusInternalServerError, "save error")
		return
	}
	p.Company = presentCompany(p.Company, s.cfg.UIPath)
	writeJSON(w, http.StatusOK, p)
}

// envOwnerSession reports whether r is the environment administrator.
// That browser session has no users.json id. An API key and a file account are not the owner.
func envOwnerSession(r *http.Request) bool {
	if r == nil {
		return false
	}
	sess := sessionFrom(r.Context())
	return !sess.API && sess.UID == ""
}

// companyBrandTouched reports whether a PUT /api/ui tries to change the shared brand.
// stored is the company on disk. next is the normalized request without file payloads.
// Hover, dark hover and favicon pointers are the write-only inputs taken out of next.
// A nil pointer was not sent. An empty favicon mode and omitted hover frames are not a change.
func companyBrandTouched(stored, next uiCompany, hover *string, clearHover *bool, darkHover *string, clearDark *bool, favicon *string, clearFavicon *bool) bool {
	if hover != nil || darkHover != nil || favicon != nil {
		return true
	}
	if (clearHover != nil && *clearHover) || (clearDark != nil && *clearDark) || (clearFavicon != nil && *clearFavicon) {
		return true
	}
	if strings.TrimSpace(next.Name) != strings.TrimSpace(stored.Name) || next.Logo != stored.Logo || next.LogoDark != stored.LogoDark {
		return true
	}
	if next.FaviconMode != "" && next.FaviconMode != stored.FaviconMode {
		return true
	}
	if hoverFrameTouched(stored.HoverFrameX, stored.HoverFrameY, stored.HoverFrameScale, next.HoverFrameX, next.HoverFrameY, next.HoverFrameScale) {
		return true
	}
	return hoverFrameTouched(stored.HoverDarkFrameX, stored.HoverDarkFrameY, stored.HoverDarkFrameScale, next.HoverDarkFrameX, next.HoverDarkFrameY, next.HoverDarkFrameScale)
}

// hoverFrameTouched reports whether the request sent a frame that is not the stored one.
// A request that omits all three axes is not a change. A sent axis is compared with the stored value.
func hoverFrameTouched(sx, sy, ss, nx, ny, ns *float64) bool {
	if nx == nil && ny == nil && ns == nil {
		return false
	}
	return !hoverFrameSame(sx, nx) || !hoverFrameSame(sy, ny) || !hoverFrameSame(ss, ns)
}

// hoverFrameSame reports whether a stored frame axis and a sent one are the same number.
// A nil sent axis matches only a nil stored axis.
func hoverFrameSame(stored, next *float64) bool {
	if next == nil {
		return stored == nil
	}
	if stored == nil {
		return false
	}
	return *stored == *next
}

func (s *Server) handleBrandGet(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var company uiCompany
	if s.cfg.UIPath == "" {
		company = defaultUIPrefs().Company
	} else {
		p, err := readUI(s.cfg.UIPath)
		if err != nil {
			company = defaultUIPrefs().Company
		} else {
			company = p.Company
		}
	}
	writeJSON(w, http.StatusOK, presentCompany(company, s.cfg.UIPath))
}

package admin

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/hasayone/empataso-tds/internal/config"
	"github.com/hasayone/empataso-tds/internal/security"
)

// AuthMode is how a partner driver sends the key to the partner API.
type AuthMode string

// Auth modes of a partner API key.
const (
	// AuthHeader sends the key in the API-Key header.
	AuthHeader AuthMode = "header"
	// AuthQuery sends the key as a query parameter.
	AuthQuery AuthMode = "query"
)

// How an engine takes the cabinet origin from the integration field base_url.
const (
	// baseURLOptional means a saved origin replaces the site host. An empty origin keeps the site.
	baseURLOptional = "optional"
	// baseURLRequired means the engine has no site list and every call needs an origin.
	baseURLRequired = "required"
)

// DriverSite is one site (cabinet) of an engine that serves several: the stable id saved in
// partners.json, the short caption shown next to the engine name, and the fixed API host when
// the driver has one. Host is empty when this site has no fixed host.
type DriverSite struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Host  string `json:"host,omitempty"`
}

// DriverSpec describes one partner driver (an engine) to the panel.
// ID is the stable name saved in partners.json. Title is the name shown in the engine list.
// Auth is how the key is sent. NeedsLogin means the driver also needs a login or user id.
// Balance, Stats, Conversions and Offers tell which cabinet methods the driver offers.
// StatsSlices lists the statistics slice ids the engine can load when Stats is true; empty for a single-slice engine.
// Sites lists the sites of an engine that has more than one cabinet; nil for an engine without any.
// Each site has a fixed host inside the driver. BaseURLMode is optional or required when the
// engine also reads the cabinet origin from the integration field base_url, and empty when it does not.
type DriverSpec struct {
	ID          string       `json:"id"`
	Title       string       `json:"title"`
	Auth        AuthMode     `json:"auth"`
	NeedsLogin  bool         `json:"needs_login"`
	Balance     bool         `json:"balance"`
	Stats       bool         `json:"stats"`
	Conversions bool         `json:"conversions"`
	Offers      bool         `json:"offers"`
	StatsSlices []string     `json:"stats_slices,omitempty"`
	Sites       []DriverSite `json:"sites,omitempty"`
	BaseURLMode string       `json:"base_url_mode,omitempty"`
}

// hasSite reports whether id is one of the sites of the engine.
func (s DriverSpec) hasSite(id string) bool {
	return slices.ContainsFunc(s.Sites, func(x DriverSite) bool { return x.ID == id })
}

// siteTitle returns the caption of the site id, or an empty string when the engine has no such site.
func (s DriverSpec) siteTitle(id string) string {
	for _, x := range s.Sites {
		if x.ID == id {
			return x.Title
		}
	}
	return ""
}

// Creds are the secrets, the site and the cabinet origin of one network handed to a driver call.
// The driver never stores them. Site is the chosen site id of an engine with sites and empty for
// any other. BaseURL is the saved cabinet origin; empty when the call uses a fixed host.
type Creds struct {
	Token, Login, Site, BaseURL string
}

// creds is the driver call credentials of the saved network. The token and the login stay in memory
// only for the call.
func (p partnerSettings) creds() Creds {
	return Creds{Token: p.Token, Login: p.Login, Site: p.Site, BaseURL: p.BaseURL}
}

// legacyDrivers maps the driver ids saved before the sites became a setting of one engine to the
// engine and the site they mean. A saved file or a request that still names the old id is read as
// the engine with that site.
var legacyDrivers = map[string]struct{ driver, site string }{
	"affise-q3":         {"affise", "q3"},
	"affise-gulfstream": {"affise", "gulfstream"},
	"affise-kultra":     {"affise", "kultra"},
	"affilka-windice":   {"affilka", "windice"},
	"affilka-bigbetty":  {"affilka", "bigbetty"},
}

// canonicalDriver returns the engine id and the site for a saved driver id and site.
// A legacy id gives its engine, and its site when site is empty; any other id is returned as it is.
func canonicalDriver(id, site string) (string, string) {
	if l, ok := legacyDrivers[id]; ok {
		if site == "" {
			site = l.site
		}
		return l.driver, site
	}
	return id, site
}

// BalanceSnap is the balance of a partner account by currency code.
// Balance is the whole sum, Hold the part not yet released and Available the part that can be
// paid out. The three maps are kept apart and never summed.
type BalanceSnap struct {
	Balance, Hold, Available map[string]float64
}

// StatRow is one line of a partner statistics report.
// Date is the day, Currency the currency code and Profit the amount as the partner wrote it.
// Extra holds further columns of the report by name.
type StatRow struct {
	Date     string            `json:"date"`
	Currency string            `json:"currency"`
	Profit   string            `json:"profit"`
	Extra    map[string]string `json:"extra,omitempty"`
}

// ConversionRow is one conversion line from a partner cabinet report.
type ConversionRow struct {
	ID         string `json:"id"`
	Status     string `json:"status"`
	CreatedAt  string `json:"created_at"`
	Currency   string `json:"currency"`
	Payouts    string `json:"payouts"`
	Goal       string `json:"goal,omitempty"`
	OfferID    string `json:"offer_id,omitempty"`
	OfferTitle string `json:"offer_title,omitempty"`
	Country    string `json:"country,omitempty"`
	ClickID    string `json:"clickid,omitempty"`
	// Extra holds further columns of the cabinet row by name. Money keys are stripped with the payout.
	Extra map[string]string `json:"extra,omitempty"`
}

// OfferRow is one offer line from a partner cabinet list: numeric id, title and status text.
type OfferRow struct {
	ID     int    `json:"id"`
	Title  string `json:"title"`
	Status string `json:"status"`
}

// ErrNoMethod is returned by a driver for a call the partner API does not offer.
var ErrNoMethod = errors.New("partner: method not available")

// ErrFormat is returned by a driver when the partner answered in a shape it does not know.
var ErrFormat = errors.New("partner: format changed")

// ErrPartnerAuth is returned by a driver when the partner refused the key (HTTP 401 or 403).
// The poller then pauses the network until the key changes or the pause ends.
var ErrPartnerAuth = errors.New("partner: authorization failed")

// Driver is a partner API client. Spec names it and tells what it can do.
// FetchBalance returns the balance of the account behind creds. Its errors carry no URL and no key.
type Driver interface {
	Spec() DriverSpec
	FetchBalance(ctx context.Context, creds Creds) (BalanceSnap, error)
}

// StatsDriver is a Driver that also reads a statistics report.
// FetchStats returns the rows of the days from through to, both inclusive.
type StatsDriver interface {
	FetchStats(ctx context.Context, creds Creds, from, to time.Time) ([]StatRow, error)
}

// StatsSliceDriver is a StatsDriver that can load several statistics endpoints of one partner API.
// StatSlices returns the slice ids the panel may offer. FetchStatsSlice loads one slice.
type StatsSliceDriver interface {
	StatsDriver
	StatSlices() []string
	FetchStatsSlice(ctx context.Context, creds Creds, slice string, from, to time.Time) ([]StatRow, error)
}

// ConversionsDriver is a Driver that reads a conversions report for a period.
type ConversionsDriver interface {
	Driver
	FetchConversions(ctx context.Context, creds Creds, from, to time.Time) ([]ConversionRow, error)
}

// OffersDriver is a Driver that reads the partner offer list of the cabinet.
type OffersDriver interface {
	Driver
	FetchOffers(ctx context.Context, creds Creds) ([]OfferRow, error)
}

// driverRegistry holds the registered drivers by ID.
var driverRegistry = struct {
	sync.RWMutex
	byID map[string]Driver
}{byID: map[string]Driver{}}

// RegisterDriver adds d to the driver list. A second driver with the same ID replaces the first.
// A driver with an empty ID is ignored. It is safe for concurrent use.
func RegisterDriver(d Driver) {
	if d == nil {
		return
	}
	id := d.Spec().ID
	if id == "" {
		return
	}
	driverRegistry.Lock()
	driverRegistry.byID[id] = d
	driverRegistry.Unlock()
}

// Drivers returns a copy of the spec of every registered driver, sorted by Title and then by ID.
func Drivers() []DriverSpec {
	driverRegistry.RLock()
	out := make([]DriverSpec, 0, len(driverRegistry.byID))
	for _, d := range driverRegistry.byID {
		out = append(out, d.Spec())
	}
	driverRegistry.RUnlock()
	sort.Slice(out, func(i, j int) bool {
		if out[i].Title != out[j].Title {
			return out[i].Title < out[j].Title
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// driverByID returns the registered driver with the ID, and false when there is none.
func driverByID(id string) (Driver, bool) {
	driverRegistry.RLock()
	defer driverRegistry.RUnlock()
	d, ok := driverRegistry.byID[id]
	return d, ok
}

// Statuses of a network in the partners list.
const (
	partnerNoDriver     = "no_driver"
	partnerNoToken      = "no_token"
	partnerNoMethod     = "no_method"
	partnerDisabled     = "disabled"
	partnerNoSite       = "no_site"
	partnerNoLogin      = "no_login"
	partnerOK           = "ok"
	partnerAuthError    = "auth_error"
	partnerFormatChange  = "format_changed"
	partnerStale         = "stale"
	partnerPlatformError = "platform_error"
)

// Timing of the balance poll.
const (
	// partnersDefaultInterval is the poll interval when Config.PartnersInterval is zero.
	partnersDefaultInterval = 5 * time.Minute
	// partnersMinInterval is the shortest poll interval; a smaller configured value is raised to it.
	partnersMinInterval = 5 * time.Minute
	// partnersKickGap is the least time between two polls of one network when a save asks for one.
	partnersKickGap = 30 * time.Second
	// partnersAuthPause is how long a network refused by its partner is left alone.
	partnersAuthPause = 6 * time.Hour
	// partnersFetchTimeout bounds one FetchBalance call.
	partnersFetchTimeout = 30 * time.Second
	// partnersStaleFactor is how many intervals an ok snapshot may age before it shows as stale.
	partnersStaleFactor = 3
	// partnersBody is the largest body of PUT /api/partners/{id}.
	partnersBody = 1 << 16
	// partnerCabinetsMax is the most extra cabinets stored beside the first one.
	partnerCabinetsMax = 8
	// partnersStatsMaxDays is the widest period GET /api/partners/{id}/stats accepts.
	partnersStatsMaxDays = 93
	// partnerErrMax is the longest error text kept in the snapshot, in bytes.
	partnerErrMax = 200
)

// partnerSettings is the record of one network in partners.json, keyed by network id.
// DriverID is the engine and Site the site of an engine that has sites.
// BaseURL is the cabinet origin for an engine that reads one. Token and Login are secrets and
// never leave the server. ShowBalance nil means on.
// Enabled is the integration flag of the network; nil is a record saved before the flag existed.
// KeyCheckedAt is the last successful LGaming key probe; the zero time means it has not run.
// KeyExpired is set when that probe got HTTP 401 or 403. The token is left in Token.
type partnerSettings struct {
	DriverID     string `json:"driver_id"`
	Site         string `json:"site,omitempty"`
	BaseURL      string `json:"base_url,omitempty"`
	TemplateSlug string `json:"template_slug,omitempty"`
	Token        string `json:"token,omitempty"`
	Login        string `json:"login,omitempty"`
	KeyCheckedAt time.Time `json:"key_checked_at,omitempty"`
	KeyExpired   bool      `json:"key_expired,omitempty"`
	ShowBalance  *bool            `json:"show_balance,omitempty"`
	Enabled      *bool            `json:"enabled,omitempty"`
	Cabinets     []partnerCabinet `json:"cabinets,omitempty"`
}

// partnerCabinet is one more cabinet of the same engine.
// The first cabinet stays in the fields of partnerSettings, so a file saved before
// extra cabinets existed still reads as one cabinet. ID is stable. BaseURL empty means
// the network origin. Token and Login never leave the server.
// KeyCheckedAt and KeyExpired are the LGaming key probe of this cabinet. A refusal keeps Token.
type partnerCabinet struct {
	ID           string    `json:"id"`
	BaseURL      string    `json:"base_url,omitempty"`
	Token        string    `json:"token,omitempty"`
	Login        string    `json:"login,omitempty"`
	KeyCheckedAt time.Time `json:"key_checked_at,omitempty"`
	KeyExpired   bool      `json:"key_expired,omitempty"`
}

// empty reports whether the record stores nothing.
// A nil cabinets list counts as empty, so a legacy file matches a cleared one.
func (p partnerSettings) empty() bool {
	return p.DriverID == "" && p.Site == "" && p.BaseURL == "" && p.TemplateSlug == "" &&
		p.Token == "" && p.Login == "" && p.ShowBalance == nil && p.Enabled == nil && len(p.Cabinets) == 0
}

// partnerCabinetsSame reports whether a and b are the same extra cabinets in the same order.
// A nil list and an empty list are the same. It does not allocate.
func partnerCabinetsSame(a, b []partnerCabinet) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].ID != b[i].ID || a[i].Token != b[i].Token || a[i].Login != b[i].Login || a[i].BaseURL != b[i].BaseURL {
			return false
		}
	}
	return true
}

// showBalance reports whether the balance of the network is polled and shown.
func (p partnerSettings) showBalance() bool { return p.ShowBalance == nil || *p.ShowBalance }

// enabled reports whether the integration of the network is on. A record without the flag that
// already names an engine counts as on, so a setup saved earlier keeps working.
func (p partnerSettings) enabled() bool {
	if p.Enabled != nil {
		return *p.Enabled
	}
	return p.DriverID != ""
}

// canonical returns the record with a legacy driver id replaced by its engine and site.
// A site already saved is kept.
func (p partnerSettings) canonical() partnerSettings {
	p.DriverID, p.Site = canonicalDriver(p.DriverID, p.Site)
	return p
}

// partnerSnap is the last balance of one network, keyed by network id in the balance file.
// FetchedAt is the last attempt and OKAt the last success. Status is the outcome of the last
// attempt. Error is its text, without a URL or a key. A failed attempt leaves the three maps.
type partnerSnap struct {
	Balance          map[string]float64 `json:"balance,omitempty"`
	Hold             map[string]float64 `json:"hold,omitempty"`
	Available        map[string]float64 `json:"available,omitempty"`
	FetchedAt        time.Time          `json:"fetched_at"`
	OKAt             time.Time          `json:"ok_at"`
	Status           string             `json:"status"`
	Error            string             `json:"error,omitempty"`
	TodayDate        string             `json:"today_date,omitempty"`
	TodayStats       []StatRow          `json:"today_stats,omitempty"`
	TodayConversions []ConversionRow    `json:"today_conversions,omitempty"`
	TodayOffers      []OfferRow         `json:"today_offers,omitempty"`
	WeekFrom         string             `json:"week_from,omitempty"`
	WeekTo           string             `json:"week_to,omitempty"`
	WeekSynced       string             `json:"week_synced,omitempty"`
	WeekStats        []StatRow            `json:"week_stats,omitempty"`
	WeekConversions  []ConversionRow      `json:"week_conversions,omitempty"`
	Cabinets         []partnerCabinetSnap `json:"cabinets,omitempty"`
}

// hasData reports whether the snapshot holds a balance from an earlier success.
func (p partnerSnap) hasData() bool { return !p.OKAt.IsZero() }

// partnerSnapHasCabinetMoney reports whether any extra cabinet has a successful balance.
// An empty success is not money. It does not allocate.
func partnerSnapHasCabinetMoney(snap partnerSnap) bool {
	for _, c := range snap.Cabinets {
		if !c.OKAt.IsZero() && (len(c.Balance) > 0 || len(c.Hold) > 0 || len(c.Available) > 0) {
			return true
		}
	}
	return false
}

// partnerSumMoney adds the primary balance and every successful extra cabinet by currency code.
// snap is the stored snapshot. Rates and percentages are not in these maps and are not added.
// A kind with no amounts is nil, not a map of zeros. It does not fail.
func partnerSumMoney(snap partnerSnap) (balance, hold, available map[string]float64) {
	balance, hold, available = map[string]float64{}, map[string]float64{}, map[string]float64{}
	add := func(b, h, a map[string]float64) {
		fxAddMap(balance, b)
		fxAddMap(hold, h)
		fxAddMap(available, a)
	}
	if snap.hasData() {
		add(snap.Balance, snap.Hold, snap.Available)
	}
	for _, c := range snap.Cabinets {
		if c.OKAt.IsZero() {
			continue
		}
		add(c.Balance, c.Hold, c.Available)
	}
	if len(balance) == 0 {
		balance = nil
	}
	if len(hold) == 0 {
		hold = nil
	}
	if len(available) == 0 {
		available = nil
	}
	return balance, hold, available
}

// partnerState is the partners integration state of a Server.
// mu guards settings and snaps. kick wakes the poller after a save. now is the clock; tests set it.
type partnerState struct {
	mu       sync.RWMutex
	settings map[string]partnerSettings
	snaps    map[string]partnerSnap
	kick     chan struct{}
	now      func() time.Time
}

// partnerCaps is what the chosen driver can do, for the interface.
type partnerCaps struct {
	Balance     bool     `json:"balance"`
	Stats       bool     `json:"stats"`
	Conversions bool     `json:"conversions"`
	Offers      bool     `json:"offers"`
	StatsSlices []string `json:"stats_slices,omitempty"`
	NeedsLogin  bool     `json:"needs_login"`
	Auth        AuthMode `json:"auth"`
}

// partnerRow is one network of GET /api/partners and the answer of PUT /api/partners/{id}.
// TemplateSlug is the saved one, otherwise the catalog template named like the network, or empty.
// Age is the seconds since the last successful poll, null before the first one. The balance
// maps are null while there is no data, and when several cabinets have data the maps are the
// sum by currency. Rates are not part of the maps. No secret is a field.
// KeyExpired is true when the LGaming key of the first cabinet was refused. The key itself is not a field.
type partnerRow struct {
	NetworkID    string             `json:"network_id"`
	Name         string             `json:"name"`
	TemplateSlug string             `json:"template_slug"`
	DriverID     string             `json:"driver_id"`
	DriverTitle  string             `json:"driver_title"`
	Site         string             `json:"site"`
	SiteTitle    string             `json:"site_title"`
	BaseURL      string             `json:"base_url"`
	Enabled      bool               `json:"enabled"`
	Caps         partnerCaps        `json:"caps"`
	ShowBalance  bool               `json:"show_balance"`
	HasToken     bool               `json:"has_token"`
	HasLogin     bool               `json:"has_login"`
	// LoginNumeric is set only for Cellxpert when a login is saved.
	// False means the saved login is not a numeric affiliate id. The login itself is not a field.
	LoginNumeric *bool `json:"login_numeric,omitempty"`
	KeyExpired   bool               `json:"key_expired,omitempty"`
	Status       string             `json:"status"`
	Age          *int64             `json:"age"`
	Error        string             `json:"error,omitempty"`
	Balance      map[string]float64 `json:"balance"`
	Hold         map[string]float64 `json:"hold"`
	Available    map[string]float64 `json:"available"`
	TodayOffers      []OfferRow      `json:"today_offers,omitempty"`
	WeekFrom         string          `json:"week_from,omitempty"`
	WeekTo           string          `json:"week_to,omitempty"`
	WeekStats        []StatRow            `json:"week_stats,omitempty"`
	WeekConversions  []ConversionRow      `json:"week_conversions,omitempty"`
	Cabinets         []partnerCabinetView `json:"cabinets,omitempty"`
}

// partnerCabinetView is one extra cabinet of a partners row.
// It holds no secret and no amounts. The summed amounts stay on the row maps.
// KeyExpired is true when the LGaming key of this cabinet was refused.
type partnerCabinetView struct {
	ID         string `json:"id"`
	BaseURL    string `json:"base_url,omitempty"`
	HasToken   bool   `json:"has_token"`
	HasLogin   bool   `json:"has_login"`
	KeyExpired bool   `json:"key_expired,omitempty"`
}

// partnerCabinetSnap is the last balance of one extra cabinet.
// ID matches partnerCabinet.ID. OKAt is the last success. A failed attempt keeps the three maps
// and does not turn them into zeros. The maps are amounts by currency, never a rate.
type partnerCabinetSnap struct {
	ID        string             `json:"id"`
	Balance   map[string]float64 `json:"balance,omitempty"`
	Hold      map[string]float64 `json:"hold,omitempty"`
	Available map[string]float64 `json:"available,omitempty"`
	OKAt      time.Time          `json:"ok_at,omitempty"`
	Status    string             `json:"status,omitempty"`
	Error     string             `json:"error,omitempty"`
}

// partnerPut is the body of PUT /api/partners/{id}.
// DriverID nil keeps the engine and an empty string clears it. Site nil keeps the site and an empty
// string clears it. BaseURL nil keeps the origin and an empty string clears it. An empty or masked
// Token keeps the stored token. An empty Login clears the login
// only together with LoginSet true. ShowBalance, Enabled and TemplateSlug nil keep the stored value.
// Cabinets nil keeps the stored extra cabinets. An empty slice clears them. The first cabinet
// stays in the fields above.
type partnerPut struct {
	DriverID     *string              `json:"driver_id"`
	Site         *string              `json:"site"`
	BaseURL      *string              `json:"base_url"`
	Token        string               `json:"token"`
	Login        string               `json:"login"`
	LoginSet     bool                 `json:"login_set"`
	ShowBalance  *bool                `json:"show_balance"`
	Enabled      *bool                `json:"enabled"`
	TemplateSlug *string              `json:"template_slug"`
	Cabinets     *[]partnerCabinetPut `json:"cabinets"`
}

// partnerCabinetPut is one extra cabinet in the body of PUT /api/partners/{id}.
// ID empty asks for a new id. BaseURL nil keeps the stored origin and an empty string clears it,
// so the cabinet uses the network origin. An empty or masked Token keeps the stored token.
// An empty Login clears the login only together with LoginSet true.
type partnerCabinetPut struct {
	ID       string  `json:"id"`
	BaseURL  *string `json:"base_url"`
	Token    string  `json:"token"`
	Login    string  `json:"login"`
	LoginSet bool    `json:"login_set"`
}

// partnerNow returns the current time of the partners integration.
func (s *Server) partnerNow() time.Time {
	if f := s.partners.now; f != nil {
		return f().UTC()
	}
	return time.Now().UTC()
}

// partnersInterval returns the poll interval: Config.PartnersInterval, fifteen minutes when it is
// zero, and never less than partnersMinInterval.
func (s *Server) partnersInterval() time.Duration {
	d := s.cfg.PartnersInterval
	if d <= 0 {
		return partnersDefaultInterval
	}
	return max(d, partnersMinInterval)
}

// loadPartners reads partners.json and the balance file at start and makes the poller wake-up
// channel. A missing file is an empty state. A file that cannot be read or parsed is logged
// and treated as empty; the next save writes it again. A record that names a legacy driver id
// (affise-q3 and its kin) is read as the engine with that site. Secrets are never part of the log.
func (s *Server) loadPartners() {
	p := &s.partners
	p.settings = map[string]partnerSettings{}
	p.snaps = map[string]partnerSnap{}
	p.kick = make(chan struct{}, 1)
	if !readPartnerFile(s, s.cfg.PartnersFile, "partners.json", &p.settings) {
		p.settings = map[string]partnerSettings{}
	}
	if !readPartnerFile(s, s.cfg.PartnerBalanceFile, "partner balance file", &p.snaps) {
		p.snaps = map[string]partnerSnap{}
	}
	if p.settings == nil {
		p.settings = map[string]partnerSettings{}
	}
	for id, set := range p.settings {
		p.settings[id] = set.canonical()
	}
	if p.snaps == nil {
		p.snaps = map[string]partnerSnap{}
	}
	for id, snap := range p.snaps {
		p.snaps[id] = partnerSnapMigrated(snap)
	}
}

// partnerWeekPeriod is the rolling seven-day window stored in the snapshot: from through to inclusive, by UTC date.
func partnerWeekPeriod(today time.Time) (from, to time.Time) {
	to = today.UTC().Truncate(24 * time.Hour)
	from = to.AddDate(0, 0, -6)
	return from, to
}

// partnerSnapMigrated copies legacy today_* report fields into week_* when week data is missing.
func partnerSnapMigrated(s partnerSnap) partnerSnap {
	if len(s.WeekStats) == 0 && len(s.TodayStats) > 0 {
		s.WeekStats = s.TodayStats
		s.TodayStats = nil
	}
	if len(s.WeekConversions) == 0 && len(s.TodayConversions) > 0 {
		s.WeekConversions = s.TodayConversions
		s.TodayConversions = nil
	}
	if s.WeekSynced == "" && (len(s.WeekStats) > 0 || len(s.WeekConversions) > 0) {
		s.WeekSynced = s.TodayDate
	}
	return s
}

// readPartnerFile decodes the JSON file at path into out. An empty path or a missing file is
// success. what names the file in the log. It returns false when the file exists but cannot be
// read or parsed, after logging a reason that holds no content of the file.
func readPartnerFile(s *Server, path, what string, out any) bool {
	if path == "" {
		return true
	}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return true
	}
	if err != nil {
		s.logWarn("partners: file cannot be read", "file", what)
		return false
	}
	if json.Unmarshal(raw, out) != nil {
		s.logWarn("partners: file is not valid JSON", "file", what)
		return false
	}
	return true
}

// writePartnerFile writes v as JSON to path with mode 0600. An empty path is a no-op.
// It returns the encoding or write error.
func writePartnerFile(path string, v any) error {
	if path == "" {
		return nil
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return writeFileAtomic(path, append(raw, '\n'), 0o600)
}

// partnerTemplateIDs returns the ids of the catalog network templates.
var partnerTemplateIDs = sync.OnceValue(func() map[string]bool {
	out := map[string]bool{}
	for _, t := range netTemplateCatalog() {
		out[t.ID] = true
	}
	return out
})

// partnerStatus returns the status shown for a network.
// set is its settings (zero when it has none), snap its snapshot and hasSnap whether one exists,
// now the current time. Configuration stops first: no engine, integration off, no site, no token or
// a driver without any cabinet method. Otherwise the outcome of the last sync is shown; a fresh ok
// is not turned stale by age alone, only by a later failed sync.
func (s *Server) partnerStatus(set partnerSettings, snap partnerSnap, hasSnap bool, now time.Time) string {
	d, ok := driverByID(set.DriverID)
	if set.DriverID == "" || !ok {
		return partnerNoDriver
	}
	spec := d.Spec()
	switch {
	case !set.enabled():
		return partnerDisabled
	case !partnerAddressReady(spec, set.Site, set.BaseURL):
		return partnerNoSite
	case set.Token == "":
		return partnerNoToken
	case spec.NeedsLogin && strings.TrimSpace(set.Login) == "":
		return partnerNoLogin
	case !spec.Balance && !spec.Stats && !spec.Conversions && !spec.Offers:
		return partnerNoMethod
	case !hasSnap || snap.Status == "":
		return partnerStale
	}
	return snap.Status
}

// siteChosen reports whether the site settings fit the engine: an engine without sites needs none,
// an engine with sites needs one of them.
func siteChosen(spec DriverSpec, site string) bool {
	if len(spec.Sites) == 0 {
		return site == ""
	}
	return spec.hasSite(site)
}

// partnerAddressReady reports whether the engine can be called with site and baseURL.
// spec is the engine. A required cabinet origin is ready only when baseURL is a valid https
// origin and site is empty. An optional origin is ready with that origin (site empty or one of
// the engine's sites) and, when the origin is empty, by siteChosen. Any other engine uses siteChosen.
// It returns false when baseURL is set but not a valid origin.
func partnerAddressReady(spec DriverSpec, site, baseURL string) bool {
	baseURL = strings.TrimSpace(baseURL)
	if spec.BaseURLMode != "" && baseURL != "" {
		if _, err := partnerBaseOrigin(baseURL); err != nil {
			return false
		}
		if len(spec.Sites) == 0 {
			return site == ""
		}
		return site == "" || spec.hasSite(site)
	}
	if spec.BaseURLMode == baseURLRequired {
		return false
	}
	return siteChosen(spec, site)
}

// partnerBaseOrigin checks a cabinet origin typed into the integration.
// raw is the field. The scheme must be https, the host must be present, and the URL must not
// carry a path, a query, a fragment or userinfo (a key must not ride in the address).
// It returns the origin without a trailing slash, or an error that does not repeat raw.
func partnerBaseOrigin(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.ContainsAny(raw, "?#") || strings.Contains(raw, "@") || strings.Contains(raw, "\\") {
		return "", errors.New("base_url is not a valid address")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Opaque != "" || u.Hostname() == "" || u.User != nil {
		return "", errors.New("base_url is not a valid address")
	}
	if u.Scheme != "https" {
		return "", errors.New("base_url must use https")
	}
	if u.Path != "" && u.Path != "/" {
		return "", errors.New("base_url must not have a path")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("base_url must not have a query")
	}
	u.Host = strings.ToLower(u.Host)
	u.Path, u.RawPath, u.RawQuery, u.Fragment = "", "", "", ""
	return u.String(), nil
}

// partnerRowFor builds the list row of network n. The caller holds partners.mu for reading.
// The balance maps are copied in only for a state that can show data.
func (s *Server) partnerRowFor(n config.AffiliateNetwork, now time.Time) partnerRow {
	set := s.partners.settings[n.ID]
	snap, hasSnap := s.partners.snaps[n.ID]
	row := partnerRow{
		NetworkID: n.ID, Name: n.Name, DriverID: set.DriverID, Site: set.Site, BaseURL: set.BaseURL, Enabled: set.enabled(), ShowBalance: set.showBalance(),
		HasToken: set.Token != "", HasLogin: set.Login != "", KeyExpired: set.KeyExpired, TemplateSlug: set.TemplateSlug,
		LoginNumeric: cellxpertLoginNumeric(set.DriverID, set.Login),
		Status: s.partnerStatus(set, snap, hasSnap, now),
	}
	if row.TemplateSlug == "" {
		if slug := netTemplateSlug(n.Name); partnerTemplateIDs()[slug] {
			row.TemplateSlug = slug
		}
	}
	if d, ok := driverByID(set.DriverID); ok {
		spec := d.Spec()
		row.DriverTitle = spec.Title
		row.SiteTitle = spec.siteTitle(set.Site)
		row.Caps = partnerCaps{
			Balance: spec.Balance, Stats: spec.Stats, Conversions: spec.Conversions, Offers: spec.Offers,
			StatsSlices: slices.Clone(spec.StatsSlices), NeedsLogin: spec.NeedsLogin, Auth: spec.Auth,
		}
	}
	if len(set.Cabinets) > 0 {
		row.Cabinets = make([]partnerCabinetView, len(set.Cabinets))
		for i, c := range set.Cabinets {
			row.Cabinets[i] = partnerCabinetView{ID: c.ID, BaseURL: c.BaseURL, HasToken: c.Token != "", HasLogin: c.Login != "", KeyExpired: c.KeyExpired}
		}
	}
	today := now.UTC().Format("2006-01-02")
	switch row.Status {
	case partnerOK, partnerStale, partnerAuthError, partnerFormatChange, partnerPlatformError:
		if hasSnap && (snap.hasData() || partnerSnapHasCabinetMoney(snap)) {
			row.Balance, row.Hold, row.Available = partnerSumMoney(snap)
			okAt := snap.OKAt
			for _, c := range snap.Cabinets {
				if c.OKAt.After(okAt) {
					okAt = c.OKAt
				}
			}
			if !okAt.IsZero() {
				age := int64(now.Sub(okAt) / time.Second)
				row.Age = &age
			}
		}
		if hasSnap {
			row.Error = snap.Error
		}
		if hasSnap && snap.TodayDate == today && len(snap.TodayOffers) > 0 {
			row.TodayOffers = slices.Clone(snap.TodayOffers)
		}
		if hasSnap && snap.WeekSynced == today {
			row.WeekFrom, row.WeekTo = snap.WeekFrom, snap.WeekTo
			if len(snap.WeekStats) > 0 {
				row.WeekStats = slices.Clone(snap.WeekStats)
			}
			if len(snap.WeekConversions) > 0 {
				row.WeekConversions = slices.Clone(snap.WeekConversions)
			}
		}
	}
	return row
}

// partnerNetworks returns the networks of the catalog; none when the store is not configured.
func (s *Server) partnerNetworks(ctx context.Context) ([]config.AffiliateNetwork, error) {
	if s.cfg.Networks == nil {
		return nil, nil
	}
	return s.cfg.Networks.List(ctx)
}

// partnerErrText turns a driver error into text safe for the snapshot and the log: the token is
// masked and the text is cut to partnerErrMax bytes.
func partnerErrText(err error, token string) string {
	msg := err.Error()
	if token != "" {
		msg = strings.ReplaceAll(msg, token, "***")
	}
	if len(msg) > partnerErrMax {
		msg = strings.ToValidUTF8(msg[:partnerErrMax], "")
	}
	return msg
}

// partnerFailStatus maps an error of FetchBalance to the status the snapshot gets:
// ErrNoMethod, ErrFormat and ErrPartnerAuth have their own, anything else is stale.
func partnerFailStatus(err error) string {
	switch {
	case errors.Is(err, ErrNoMethod):
		return partnerNoMethod
	case errors.Is(err, ErrFormat):
		return partnerFormatChange
	case errors.Is(err, ErrPartnerAuth):
		return partnerAuthError
	}
	if msg := err.Error(); strings.Contains(msg, "http status 5") {
		return partnerPlatformError
	}
	return partnerStale
}

// WatchPartners polls the balances of the networks until ctx ends. It is the only poller of
// the partners integration and runs once in the admin process, never in the cron service.
// It does nothing when no settings file is configured. Every interval it asks the networks whose
// last attempt is older than the interval, and after a save it asks the changed network at once
// within partnersKickGap. It sends no notifications.
func (s *Server) WatchPartners(ctx context.Context) {
	if s.cfg.PartnersFile == "" {
		return
	}
	every := s.partnersInterval()
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	s.partnersTick(ctx, every)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.partnersTick(ctx, every)
		case <-s.partners.kick:
			s.partnersTick(ctx, partnersKickGap)
		}
	}
}

// partnersKick asks WatchPartners for a run; a pending request absorbs further ones.
func (s *Server) partnersKick() {
	select {
	case s.partners.kick <- struct{}{}:
	default:
	}
}

// partnersTick runs one poll pass.
// gap is the least age of the last attempt of a network for it to be asked again.
// It first removes the networks that left networks.json from both files; when the catalog cannot
// be read it removes nothing and polls nothing. A network is asked only when it has a registered
// engine with a balance, the integration and show_balance are on, a site is chosen when the engine
// has sites and a token is set (see partnerPollable); every other state makes no HTTP request. A network refused with ErrPartnerAuth is left alone for partnersAuthPause.
func (s *Server) partnersTick(ctx context.Context, gap time.Duration) {
	if s.cfg.Networks == nil {
		return
	}
	nets, err := s.partnerNetworks(ctx)
	if err != nil {
		s.logWarn("partners: networks cannot be read")
		return
	}
	live := make(map[string]bool, len(nets))
	for _, n := range nets {
		live[n.ID] = true
	}
	s.partnersPrune(live)
	for _, id := range s.partnersDue(live, gap) {
		if ctx.Err() != nil {
			return
		}
		s.partnerSyncOne(ctx, id)
	}
}

// partnersPrune removes the settings and snapshots of the networks not in live and rewrites the
// files that changed. A failed write is logged; the memory state is already clean.
func (s *Server) partnersPrune(live map[string]bool) {
	p := &s.partners
	p.mu.Lock()
	defer p.mu.Unlock()
	setChanged, snapChanged := false, false
	for id := range p.settings {
		if !live[id] {
			delete(p.settings, id)
			setChanged = true
		}
	}
	for id := range p.snaps {
		if !live[id] {
			delete(p.snaps, id)
			snapChanged = true
		}
	}
	if setChanged {
		if err := writePartnerFile(s.cfg.PartnersFile, p.settings); err != nil {
			s.logWarn("partners: settings were not saved")
		}
	}
	if snapChanged {
		if err := writePartnerFile(s.cfg.PartnerBalanceFile, p.snaps); err != nil {
			s.logWarn("partners: balance file was not saved")
		}
	}
}

// partnersDue returns the ids of the networks in live to ask now, in id order.
// A network is due when it can be polled (see partnersTick) and its last attempt is at least gap
// old; one in auth_error waits partnersAuthPause instead.
func (s *Server) partnersDue(live map[string]bool, gap time.Duration) []string {
	p := &s.partners
	p.mu.RLock()
	defer p.mu.RUnlock()
	now := s.partnerNow()
	var out []string
	for id, set := range p.settings {
		if !live[id] || !s.partnerPollable(set) {
			continue
		}
		snap := p.snaps[id]
		wait := gap
		if snap.Status == partnerAuthError {
			wait = partnersAuthPause
		}
		if !snap.FetchedAt.IsZero() && now.Sub(snap.FetchedAt) < wait {
			continue
		}
		out = append(out, id)
	}
	slices.Sort(out)
	return out
}

// partnerPollable reports whether set names a configured network that can be synced:
// integration on, token set, site valid and at least one driver capability (balance when
// show_balance is on, or statistics, conversions or offers).
func (s *Server) partnerPollable(set partnerSettings) bool {
	d, ok := driverByID(set.DriverID)
	if !ok || !set.enabled() || set.Token == "" {
		return false
	}
	spec := d.Spec()
	if !partnerAddressReady(spec, set.Site, set.BaseURL) {
		return false
	}
	if spec.NeedsLogin && strings.TrimSpace(set.Login) == "" {
		return false
	}
	if spec.Balance && set.showBalance() {
		return true
	}
	return spec.Stats || spec.Conversions || spec.Offers
}

// partnerRowForViewer returns row cleared of partner data the session may not see.
// Administrators see the full row. Caps are trimmed so the interface does not offer tabs
// the session cannot call. A hidden profit then drops balance and report money.
// A hidden cost is left as it is: it is not a partner figure.
func (s *Server) partnerRowForViewer(sess security.Session, row partnerRow) partnerRow {
	if s.isAdmin(sess) {
		return row
	}
	u, ok := s.sessionUser(sess)
	if !ok {
		return row
	}
	acc := s.accessOf(u)
	if !accessHasSection(acc, secIntegrationsBalance) {
		row.Balance, row.Hold, row.Available = nil, nil, nil
		row.Caps.Balance = false
	}
	if !accessHasSection(acc, secIntegrationsStats) {
		row.WeekFrom, row.WeekTo = "", ""
		row.WeekStats = nil
		row.Caps.Stats = false
	}
	if !accessHasSection(acc, secIntegrationsConversions) {
		row.WeekConversions = nil
		row.Caps.Conversions = false
	}
	if !accessHasSection(acc, secIntegrationsOffers) {
		row.TodayOffers = nil
		row.Caps.Offers = false
	}
	if s.hidesProfit(sess) {
		row = stripPartnerMoney(row)
	}
	return row
}

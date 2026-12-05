package admin

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hasayone/empataso-tds/internal/config"
)

// checkerSyncTimeout bounds the search, the refresh and the console lookup of one binding sync, the wait for the request gate included.
const checkerSyncTimeout = 30 * time.Second

// checkerSyncBodyMax is the largest body of a sync request.
const checkerSyncBodyMax = 1 << 10

// msgReservedLink is the 400 text of a manual change of a reserved link while the binding is on;
// the key of the link follows it.
const msgReservedLink = "campaign link is managed by the checker: "

// trimPair returns p without the spaces around its name and address.
func trimPair(p config.NamedURL) config.NamedURL {
	return config.NamedURL{Name: strings.TrimSpace(p.Name), URL: strings.TrimSpace(p.URL)}
}

// guardReservedLinks keeps the reserved links checker_1…checker_4 as stored while the checker
// binding is on.
// stored is the campaign list before the write and groups the candidate list, updated in place.
// A candidate that leaves a reserved link empty gets the stored pair back, so a client that does
// not know the keys loses nothing. A candidate that writes another pair, or any pair on a campaign
// that has no stored row, is refused.
// It returns the client message naming the first refused key, or "" when the write may go on
// or the binding is off.
func (s *Server) guardReservedLinks(stored, groups []config.Group) string {
	if !s.checkerSettings().linkActive() {
		return ""
	}
	byID := make(map[string]config.Group, len(stored))
	for _, g := range stored {
		byID[g.ID] = g
	}
	for i := range groups {
		old := byID[groups[i].ID]
		oldSlots := old.ReservedLinkSlots()
		for j, slot := range groups[i].ReservedLinkSlots() {
			have, keep := trimPair(*slot), trimPair(*oldSlots[j])
			switch {
			case have == keep:
			case have == (config.NamedURL{}):
				*slot = *oldSlots[j]
			default:
				return msgReservedLink + config.ReservedLinkKey(j)
			}
		}
	}
	return ""
}

// checkerStoreName names a store page by its host: "App Store" for an Apple address, the host
// for any other address that is not Google Play, and "Google Play" for a Google Play page or an
// address that cannot be read.
func checkerStoreName(addr string) string {
	u, err := url.Parse(addr)
	if err != nil {
		return config.ReservedLinkNames[1]
	}
	switch host := strings.ToLower(u.Hostname()); host {
	case "", "play.google.com":
		return config.ReservedLinkNames[1]
	case "apps.apple.com", "itunes.apple.com":
		return "App Store"
	default:
		return host
	}
}

// checkerAppPageURL is the address of the application card in the checker, the campaign of the
// application there. It is the template app_url with {id} replaced when the settings hold one, or
// the application page of the connected checker (base_url and /apps/{id}) otherwise.
// set is the connection and appID the id of the application. It returns "" when appID is empty or
// the connection has no address.
func checkerAppPageURL(set checkerSettings, appID string) string {
	appID = strings.TrimSpace(appID)
	if appID == "" {
		return ""
	}
	if set.AppURL != "" {
		return strings.ReplaceAll(set.AppURL, "{id}", url.PathEscape(appID))
	}
	base := strings.TrimRight(strings.TrimSpace(set.BaseURL), "/")
	if base == "" {
		return ""
	}
	return base + "/apps/" + url.PathEscape(appID)
}

// checkerReservedValues builds the four reserved links of the application tied to a campaign.
// rec is the record of the campaign and console the console found for it in the console list of
// the checker, used only while the record holds no console address of its own. appURL is the
// application card in the checker (see checkerAppPageURL); an empty one leaves the fourth link empty.
// The first link is Notion: the notion_url of the application. The second is the store page of the
// application (the play_store_url of the checker, or the Google Play page of the bundle id when the
// checker sent none), named after the store. The third is the developer page, named after the
// developer. The fourth is the application card in the checker, named after the campaign there
// (the name the checker holds) or "Чекер" while it has none. A value that is empty or not an
// http(s) address leaves its pair empty, so nothing is invented for it and the bundle never fills
// another slot.
func checkerReservedValues(rec checkerApp, console checkerConsole, appURL string) [4]config.NamedURL {
	play := strings.TrimSpace(rec.PlayStoreURL)
	if play == "" {
		play = checkerPlayURL(rec.BundleID)
	}
	consoleURL, consoleName := strings.TrimSpace(rec.ConsoleURL), strings.TrimSpace(rec.ConsoleName)
	if consoleURL == "" {
		consoleURL = strings.TrimSpace(console.URL)
		if consoleName == "" {
			consoleName = strings.TrimSpace(console.Name)
		}
	}
	if consoleName == "" {
		consoleName = config.ReservedLinkNames[2]
	}
	appName := strings.TrimSpace(rec.CheckerName)
	if appName == "" {
		appName = config.ReservedLinkNames[3]
	}
	pairs := [4]config.NamedURL{
		{Name: config.ReservedLinkNames[0], URL: strings.TrimSpace(rec.NotionURL)},
		{Name: checkerStoreName(play), URL: play},
		{Name: consoleName, URL: consoleURL},
		{Name: appName, URL: strings.TrimSpace(appURL)},
	}
	var out [4]config.NamedURL
	for i, p := range pairs {
		if customLinkURL(p.URL) {
			out[i] = p
		}
	}
	return out
}

// applyReservedLinks writes the non-empty pairs of vals onto the reserved links of g.
// A pair that is empty in vals is left as g has it, and so is a pair that already equals vals.
// g is updated in place. It returns the keys of the links that changed, in slot order.
func applyReservedLinks(g *config.Group, vals [4]config.NamedURL) []string {
	var changed []string
	for i, slot := range g.ReservedLinkSlots() {
		if vals[i].URL == "" || *slot == vals[i] {
			continue
		}
		*slot = vals[i]
		changed = append(changed, config.ReservedLinkKey(i))
	}
	return changed
}

// checkerConsoleOf finds the console a record points at when the record holds no console address.
// A console id that already is an http(s) address is the address; any other id is looked up in the
// console list of the checker, which is cached for ten minutes. It returns the zero console when
// the record has an address already, has no console, the list cannot be read or the console has
// no address.
func (s *Server) checkerConsoleOf(ctx context.Context, set checkerSettings, rec checkerApp) checkerConsole {
	id := strings.TrimSpace(rec.ConsoleID)
	if id == "" || strings.TrimSpace(rec.ConsoleURL) != "" {
		return checkerConsole{}
	}
	if customLinkURL(id) {
		return checkerConsole{URL: id}
	}
	list, err := s.checkerConsoleList(ctx, set)
	if err != nil {
		return checkerConsole{}
	}
	for _, c := range list {
		if c.ID == id && customLinkURL(c.URL) {
			return c
		}
	}
	return checkerConsole{}
}

const (
	// syncReasonOff is the reason of a sync that did not run because link_campaigns is off.
	syncReasonOff = "binding_off"
	// syncReasonNotConnected is the reason of a sync that did not run because the checker is off or incomplete.
	syncReasonNotConnected = "not_connected"
	// syncReasonNoApp is the reason of a sync that found no checker application for the campaign.
	syncReasonNoApp = "no_app"
)

// checkerSyncView is the body of POST /api/checker/apps/{group}/sync.
// Active tells whether the binding is in force. Reason names why nothing was synced: binding_off,
// not_connected or no_app; it is empty when the campaign was synced. Changed lists the reserved keys
// the sync wrote and Links holds every filled reserved link of the campaign after it.
type checkerSyncView struct {
	Active  bool                       `json:"active"`
	Reason  string                     `json:"reason,omitempty"`
	Changed []string                   `json:"changed"`
	Links   map[string]config.NamedURL `json:"links"`
}

// checkerSyncBody is the optional body of POST /api/checker/apps/{group}/sync.
// Refresh asks the checker for the application once, so a deleted application is noticed.
type checkerSyncBody struct {
	Refresh bool `json:"refresh"`
}

// reservedLinkMap returns the filled reserved links of g by key; the map is never nil.
func reservedLinkMap(g config.Group) map[string]config.NamedURL {
	out := map[string]config.NamedURL{}
	for i, slot := range g.ReservedLinkSlots() {
		if slot.URL != "" {
			out[config.ReservedLinkKey(i)] = *slot
		}
	}
	return out
}

// checkerUUIDRe matches the id of a checker application, a UUID, inside a name, a note or an address.
var checkerUUIDRe = regexp.MustCompile(`(?i)\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b`)

// checkerBundleSearch is the shape of a bundle id the checker is searched for: dotted lower-case
// package names, underscores allowed, which are wider than the ids POST /api/apps accepts.
var checkerBundleSearch = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z0-9_]+)+$`)

// checkerMaxAppIDs is the most application ids of one campaign that are tried.
const checkerMaxAppIDs = 3

// checkerLinkSlots returns the labeled links of g: the ten custom_url… slots and the three reserved links.
func checkerLinkSlots(g config.Group) []config.NamedURL {
	out := make([]config.NamedURL, 0, 13)
	for _, slot := range g.CustomLinkSlots() {
		out = append(out, *slot)
	}
	for _, slot := range g.ReservedLinkSlots() {
		out = append(out, *slot)
	}
	return out
}

// checkerPlayBundle returns the bundle id of a Google Play details address such as
// https://play.google.com/store/apps/details?id=com.example.app, or an empty string for any other text.
func checkerPlayBundle(addr string) string {
	u, err := url.Parse(strings.TrimSpace(addr))
	if err != nil || !strings.EqualFold(u.Hostname(), "play.google.com") || !strings.HasPrefix(u.Path, "/store/apps/details") {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(u.Query().Get("id")))
}

// checkerBundleCandidates lists the bundle ids the checker is searched for, best first.
// The first is the bundle of the record, or the bundle in the campaign name when the record has none.
// The rest are the bundle in the name and the ids of the Google Play details links in the labeled
// links of the campaign. A candidate that does not look like a bundle id is left out and none repeats.
func checkerBundleCandidates(g config.Group, rec checkerApp) []string {
	raw := []string{rec.BundleID, checkerBundleFromName(g.Name)}
	for _, p := range checkerLinkSlots(g) {
		raw = append(raw, checkerPlayBundle(p.URL))
	}
	var out []string
	seen := map[string]bool{}
	for _, b := range raw {
		if b = strings.ToLower(strings.TrimSpace(b)); b != "" && !seen[b] && len(b) <= checkerBundleMax && checkerBundleSearch.MatchString(b) {
			seen[b] = true
			out = append(out, b)
		}
	}
	return out
}

// checkerAppIDCandidates lists the ids of checker applications that the name, the notes and the
// labeled links of g mention, at most checkerMaxAppIDs and each once, in lower case.
func checkerAppIDCandidates(g config.Group) []string {
	texts := []string{g.Name, g.Notes}
	for _, p := range checkerLinkSlots(g) {
		texts = append(texts, p.Name, p.URL)
	}
	var out []string
	seen := map[string]bool{}
	for _, t := range texts {
		for _, id := range checkerUUIDRe.FindAllString(t, -1) {
			if id = strings.ToLower(id); !seen[id] && len(out) < checkerMaxAppIDs {
				seen[id] = true
				out = append(out, id)
			}
		}
	}
	return out
}

// checkerKeitaroMatch reports whether the Keitaro link of an application points at campaign g:
// the address of this admin ending in /flows/{id}, or a Keitaro address ending in /campaigns/{num}.
func checkerKeitaroMatch(keitaroURL string, g config.Group) bool {
	u := strings.TrimRight(strings.TrimSpace(keitaroURL), "/")
	if u == "" {
		return false
	}
	if strings.HasSuffix(u, "/flows/"+g.ID) {
		return true
	}
	return g.Num > 0 && strings.HasSuffix(u, "/campaigns/"+strconv.Itoa(g.Num))
}

// checkerBundleAgrees reports whether an application can belong to a campaign that names the bundles
// in want: it does when the campaign names none or the application has no bundle or one of them.
func checkerBundleAgrees(info *checkerAppInfo, want []string) bool {
	b := strings.ToLower(strings.TrimSpace(info.BundleID))
	if len(want) == 0 || b == "" {
		return true
	}
	return slices.Contains(want, b)
}

// checkerFindApp looks for the checker application of campaign g with what the campaign already has.
// rec is the record of the campaign, possibly zero. The order is: the application ids named in the
// campaign (a bundle that disagrees with the campaign rejects the application), then every bundle of
// checkerBundleCandidates searched with findByBundle and, when deep is true, the applications whose
// Keitaro link points at the campaign, found by searching the id and the number of the campaign.
// prio is the priority at the request gate. A 404 for an id is not an error; the next way is tried.
// It returns the first application found, nil when there is none, and the *checkerError of the first
// call that fails for another reason.
func (s *Server) checkerFindApp(ctx context.Context, cl *checkerClient, prio checkerPrio, g config.Group, rec checkerApp, deep bool) (*checkerAppInfo, error) {
	bundles := checkerBundleCandidates(g, rec)
	for _, id := range checkerAppIDCandidates(g) {
		info, err := cl.appByID(ctx, prio, id)
		var ce *checkerError
		switch {
		case errors.As(err, &ce) && ce.Status == http.StatusNotFound:
			continue
		case err != nil:
			return nil, err
		case checkerBundleAgrees(info, bundles):
			return info, nil
		}
	}
	for _, b := range bundles {
		info, err := cl.findByBundle(ctx, prio, b)
		if err != nil || info != nil {
			return info, err
		}
	}
	if !deep {
		return nil, nil
	}
	terms := []string{g.ID}
	if g.Num > 0 {
		terms = append(terms, strconv.Itoa(g.Num))
	}
	for _, term := range terms {
		list, err := cl.searchApps(ctx, prio, term)
		if err != nil {
			return nil, err
		}
		for i := range list {
			if list[i].ID != "" && checkerKeitaroMatch(list[i].KeitaroURL, g) && checkerBundleAgrees(&list[i], bundles) {
				return &list[i], nil
			}
		}
	}
	return nil, nil
}

// checkerWithAppInfo returns rec with the data of the application info that the sync copies: the
// bundle when the record has none, the status, the store page, the campaign name, the Notion page, the console name and
// the console address. A value the checker did not send keeps the one of the record. now is the
// RFC 3339 time stamped as the time the data was read.
func checkerWithAppInfo(rec checkerApp, info *checkerAppInfo, now string) checkerApp {
	keep := func(cur *string, v string) {
		if v = strings.TrimSpace(v); v != "" {
			*cur = v
		}
	}
	if rec.BundleID == "" {
		rec.BundleID = strings.ToLower(strings.TrimSpace(info.BundleID))
	}
	if info.Status != "" {
		rec.Status, rec.StatusAt = info.Status, now
	}
	keep(&rec.PlayStoreURL, info.PlayStoreURL)
	keep(&rec.CheckerName, info.Name)
	keep(&rec.NotionURL, info.NotionURL)
	if info.Console != nil {
		keep(&rec.ConsoleName, info.Console.Name)
		keep(&rec.ConsoleURL, info.Console.URL)
	}
	rec.LinksReadAt, rec.UpdatedAt = now, now
	return rec
}

// checkerStoreLinks saves the data of the application info into the linked record of campaign id.
// A record that is no longer linked to that application is left as it is.
// It returns the record, the HTTP status and its message: 500 "save error" when the file cannot be
// written, 200 and an empty message otherwise.
func (s *Server) checkerStoreLinks(id string, info *checkerAppInfo) (checkerApp, int, string) {
	now := checkerStamp(s.checkerNow())
	s.checker.mu.Lock()
	defer s.checker.mu.Unlock()
	cur, ok := s.checker.apps[id]
	if !ok || cur.State != checkerStLinked || cur.AppID != info.ID {
		return cur, http.StatusOK, ""
	}
	next := checkerWithAppInfo(cur, info, now)
	if err := s.checkerCommitLocked(id, next); err != nil {
		return cur, http.StatusInternalServerError, "save error"
	}
	return next, http.StatusOK, ""
}

// checkerSyncApp returns the record of campaign g tied to a checker application of the current
// connection, finding the application first when the campaign has no linked record.
// A record of another connection, or one that is queued or being sent, is not an application of the
// campaign. A campaign with no linked record is searched with checkerFindApp, at most once per
// checkerLookupGap unless refresh is set, and bound to the application found. A linked record whose
// application data was never read, or any record when refresh is set, is read from the checker with
// one request and the data is saved into the record.
// It returns the record, the reason nothing can be synced (syncReasonNoApp) or "", and the HTTP
// status with its message: 502 with the text of the checker when the search fails or the refresh
// fails, 500 when the groups or the record cannot be written, 200 otherwise. A read that fails
// without refresh keeps the data the record already has.
func (s *Server) checkerSyncApp(ctx context.Context, v viewer, set checkerSettings, g config.Group, refresh bool) (checkerApp, string, int, string) {
	s.checker.mu.Lock()
	rec, has := s.checker.apps[g.ID]
	s.checker.mu.Unlock()
	if has && (checkerForeign(rec, set.tenantKey()) || rec.State == checkerStQueued || rec.State == checkerStSending) {
		return rec, syncReasonNoApp, http.StatusOK, ""
	}
	cl := s.newCheckerClient(set)
	if !has || rec.State != checkerStLinked || rec.AppID == "" {
		return s.checkerSyncFind(ctx, v, set, cl, g, rec, refresh)
	}
	if !refresh && rec.LinksReadAt != "" {
		return rec, "", http.StatusOK, ""
	}
	info, err := cl.appByID(ctx, prioUser, rec.AppID)
	var ce *checkerError
	switch {
	case errors.As(err, &ce) && ce.Status == http.StatusNotFound:
		return rec, syncReasonNoApp, http.StatusOK, ""
	case err != nil && refresh:
		return rec, "", http.StatusBadGateway, err.Error()
	case err != nil:
		return rec, "", http.StatusOK, ""
	}
	rec, code, msg := s.checkerStoreLinks(g.ID, info)
	return rec, "", code, msg
}

// checkerSyncFind finds the checker application of a campaign that has no linked record and binds
// the record of the campaign to it.
// rec is the record, possibly zero. Without refresh the search runs at most once per checkerLookupGap.
// It returns what checkerSyncApp returns: the bound record, syncReasonNoApp when the checker has no
// application for the campaign or another campaign holds it, and the status with its message.
func (s *Server) checkerSyncFind(ctx context.Context, v viewer, set checkerSettings, cl *checkerClient, g config.Group, rec checkerApp, refresh bool) (checkerApp, string, int, string) {
	now := s.checkerNow()
	s.checker.mu.Lock()
	recent := now.Sub(s.checker.lookup[g.ID]) < checkerLookupGap
	if refresh || !recent {
		s.checker.lookup[g.ID] = now
	}
	s.checker.mu.Unlock()
	if !refresh && recent {
		return rec, syncReasonNoApp, http.StatusOK, ""
	}
	groups, err := s.cfg.Groups.List(ctx)
	if err != nil {
		return rec, "", http.StatusInternalServerError, "groups error"
	}
	info, err := s.checkerFindApp(ctx, cl, prioUser, g, rec, true)
	if err != nil {
		return rec, "", http.StatusBadGateway, err.Error()
	}
	if info == nil {
		return rec, syncReasonNoApp, http.StatusOK, ""
	}
	bundle := strings.ToLower(strings.TrimSpace(info.BundleID))
	if bundle == "" {
		bundle = strings.ToLower(strings.TrimSpace(rec.BundleID))
	}
	if !s.checkerPassBind(v, set, g, bundle, info, groups) {
		return rec, syncReasonNoApp, http.StatusOK, ""
	}
	s.checker.mu.Lock()
	rec = s.checker.apps[g.ID]
	s.checker.mu.Unlock()
	return rec, "", http.StatusOK, ""
}

// syncCampaignLinks copies the addresses of the application tied to campaign g into its reserved links.
// It is the one path of the campaign page and of the pass over all campaigns. v is the caller, set the
// saved settings, and refresh asks the checker for the application before the copy.
// It does nothing, and says why in Reason, while the checker is not connected, the binding is off or
// no checker application belongs to the campaign. The application comes from the linked record, or is
// searched in the checker by what the campaign has: the bundle in the record or the name, a Google Play
// link, an application id or the Keitaro link (see checkerFindApp). Otherwise it overwrites the reserved
// links with the values of the application that are not empty and saves the campaign through the checks
// of every campaign save: checker_1 is Notion, checker_2 the store page named after the store,
// checker_3 the developer page named after the developer and checker_4 the application card in the
// checker named after its campaign. A value that is empty is not written, the
// bundle never fills another slot, and nothing the user typed in custom_url… is touched. Clicks and
// conversions are not read or written. The console of a record without an address may cost one request,
// served from a ten-minute cache.
// It returns the view and the HTTP status with its message: 502 with the text of the checker when the
// refresh or the search fails, 404 when the campaign is gone, 500 when the list cannot be read, and the
// answer of the save when it is refused; 200 and an empty message otherwise.
func (s *Server) syncCampaignLinks(ctx context.Context, v viewer, set checkerSettings, g config.Group, refresh bool) (checkerSyncView, int, string) {
	out := checkerSyncView{Changed: []string{}, Links: reservedLinkMap(g)}
	switch {
	case !set.Enabled || !set.ready():
		out.Reason = syncReasonNotConnected
		return out, http.StatusOK, ""
	case !set.LinkCampaigns:
		out.Reason = syncReasonOff
		return out, http.StatusOK, ""
	}
	out.Active = true
	cctx, cancel := context.WithTimeout(ctx, checkerSyncTimeout)
	defer cancel()
	rec, reason, code, msg := s.checkerSyncApp(cctx, v, set, g, refresh)
	if reason != "" || code != http.StatusOK {
		out.Reason = reason
		return out, code, msg
	}
	vals := checkerReservedValues(rec, s.checkerConsoleOf(cctx, set, rec), checkerAppPageURL(set, rec.AppID))
	s.groupsMu.Lock()
	defer s.groupsMu.Unlock()
	stored, err := s.cfg.Groups.List(ctx)
	if err != nil {
		return out, http.StatusInternalServerError, "groups error"
	}
	cur, found := findGroup(stored, g.ID)
	if !found {
		return out, http.StatusNotFound, "not found"
	}
	changed := applyReservedLinks(&cur, vals)
	if len(changed) == 0 {
		out.Links = reservedLinkMap(cur)
		return out, http.StatusOK, ""
	}
	groups, code, msg := mergeGroups(v, stored, replaceGroup(stored, cur))
	if code == 0 {
		code, msg = s.saveGroups(ctx, v, stored, groups, groupWrite{id: g.ID, checkerSync: true})
	}
	if code != 0 {
		return out, code, msg
	}
	out.Changed, out.Links = changed, reservedLinkMap(cur)
	return out, http.StatusOK, ""
}

// handleCheckerAppSync is POST /api/checker/apps/{group}/sync: the sync of one campaign.
// The caller needs the right to change the campaign. The page of the campaign calls it on entry and
// from its sync button; the optional body {"refresh": true} of the button asks the checker once.
// Answers: 404 for a campaign that is missing or hidden, 403 without the right to change it, 400 for a
// bad body, the answer of syncCampaignLinks when it fails, and 200 with {active, reason, changed, links}.
func (s *Server) handleCheckerAppSync(w http.ResponseWriter, r *http.Request) {
	g, _, v, ok := s.checkerCampaign(w, r, true)
	if !ok {
		return
	}
	var body checkerSyncBody
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, checkerSyncBodyMax)).Decode(&body); err != nil && !errors.Is(err, io.EOF) {
		writeErr(w, http.StatusBadRequest, "bad json")
		return
	}
	out, code, msg := s.syncCampaignLinks(r.Context(), v, s.checkerSettings(), g, body.Refresh)
	if code != http.StatusOK {
		writeErr(w, code, msg)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

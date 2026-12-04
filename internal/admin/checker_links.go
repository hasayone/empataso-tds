package admin

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/hasayone/empataso-tds/internal/config"
)

// checkerSyncTimeout bounds the refresh and the console lookup of one binding sync, the wait for the request gate included.
const checkerSyncTimeout = 10 * time.Second

// checkerSyncBodyMax is the largest body of a sync request.
const checkerSyncBodyMax = 1 << 10

// msgReservedLink is the 400 text of a manual change of a reserved link while the binding is on;
// the key of the link follows it.
const msgReservedLink = "campaign link is managed by the checker: "

// trimPair returns p without the spaces around its name and address.
func trimPair(p config.NamedURL) config.NamedURL {
	return config.NamedURL{Name: strings.TrimSpace(p.Name), URL: strings.TrimSpace(p.URL)}
}

// guardReservedLinks keeps the reserved links change_me_1…change_me_3 as stored while the checker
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

// checkerReservedValues builds the three reserved links of the application tied to a campaign.
// rec is the record of the campaign and consoleURL the address of its console, empty when unknown.
// The Notion URL is the notion_url of the record, the App URL is the Google Play page of the bundle
// id (the play_store_url of the checker application) and the Console URL is consoleURL. A value that
// is empty or not an http(s) address leaves its pair empty, so nothing is invented for it.
func checkerReservedValues(rec checkerApp, consoleURL string) [3]config.NamedURL {
	addrs := [3]string{rec.NotionURL, checkerPlayURL(rec.BundleID), consoleURL}
	var out [3]config.NamedURL
	for i, addr := range addrs {
		if addr = strings.TrimSpace(addr); customLinkURL(addr) {
			out[i] = config.NamedURL{Name: config.ReservedLinkNames[i], URL: addr}
		}
	}
	return out
}

// applyReservedLinks writes the non-empty pairs of vals onto the reserved links of g.
// A pair that is empty in vals is left as g has it, and so is a pair that already equals vals.
// g is updated in place. It returns the keys of the links that changed, in slot order.
func applyReservedLinks(g *config.Group, vals [3]config.NamedURL) []string {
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

// checkerConsoleURL finds the address of the console a record points at.
// A console id that already is an http(s) address is the answer; any other id is looked up in the
// console list of the checker, which is cached for ten minutes. It returns an empty string when the
// record has no console, the list cannot be read or the console has no address.
func (s *Server) checkerConsoleURL(ctx context.Context, set checkerSettings, rec checkerApp) string {
	id := strings.TrimSpace(rec.ConsoleID)
	if id == "" {
		return ""
	}
	if customLinkURL(id) {
		return id
	}
	list, err := s.checkerConsoleList(ctx, set)
	if err != nil {
		return ""
	}
	for _, c := range list {
		if c.ID == id && customLinkURL(c.URL) {
			return c.URL
		}
	}
	return ""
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

// syncCampaignLinks copies the addresses of the application tied to campaign g into its reserved links.
// It is the one path of the campaign page and of the pass over all campaigns. v is the caller, set the
// saved settings, and refresh asks the checker for the application with one request before the copy.
// It does nothing, and says why in Reason, while the checker is not connected, the binding is off or
// the campaign has no record linked to the current connection (or, with refresh, the checker no longer
// has the application). Otherwise it fills the Notion URL, the App URL and the Console URL that have a
// value and saves the campaign through the checks of every campaign save; a value that is empty is not
// written and nothing the user typed in custom_url… is touched. Clicks and conversions are not read or
// written. The console address may cost one request, served from a ten-minute cache.
// It returns the view and the HTTP status with its message: 502 with the text of the checker when the
// refresh fails, 404 when the campaign is gone, 500 when the list cannot be read, and the answer of the
// save when it is refused; 200 and an empty message otherwise.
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
	s.checker.mu.Lock()
	rec, has := s.checker.apps[g.ID]
	s.checker.mu.Unlock()
	if !has || rec.State != checkerStLinked || rec.AppID == "" || checkerForeign(rec, set.tenantKey()) {
		out.Reason = syncReasonNoApp
		return out, http.StatusOK, ""
	}
	cctx, cancel := context.WithTimeout(ctx, checkerSyncTimeout)
	defer cancel()
	if refresh {
		info, err := s.newCheckerClient(set).appByID(cctx, prioUser, rec.AppID)
		var ce *checkerError
		switch {
		case errors.As(err, &ce) && ce.Status == http.StatusNotFound:
			out.Reason = syncReasonNoApp
			return out, http.StatusOK, ""
		case err != nil:
			return out, http.StatusBadGateway, err.Error()
		case rec.BundleID == "":
			rec.BundleID = info.BundleID
		}
	}
	vals := checkerReservedValues(rec, s.checkerConsoleURL(cctx, set, rec))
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

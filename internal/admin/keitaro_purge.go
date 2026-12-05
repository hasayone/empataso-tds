package admin

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/emtds/bridge/ktimport"
	"github.com/hasayone/empataso-tds/internal/config"
	"github.com/hasayone/empataso-tds/internal/security"
)

// errKeitaroSelective is returned when a warehouse can delete both tables together
// but not one of them. The purge answers 502 and removes no warehouse rows in that case.
var errKeitaroSelective = errors.New("selective purge unavailable")

// keitaroPurgeKindOrder is the stable order of kinds a purge may remove.
// groups are imported campaigns. clicks and conversions are warehouse rows of the tracker host.
var keitaroPurgeKindOrder = []string{
	"groups", "networks", "offers", "landings", "sources", "domains",
	"lists", "pages", "users", "conversions", "clicks",
}

// keitaroRemoved is the body of POST /api/keitaro/purge.
// Each field is how many imported records were removed. Events and conversions
// are the warehouse counts taken before the delete.
type keitaroRemoved struct {
	Groups      int   `json:"groups"`
	Offers      int   `json:"offers"`
	Landings    int   `json:"landings"`
	Networks    int   `json:"networks"`
	Sources     int   `json:"sources"`
	Domains     int   `json:"domains"`
	Lists       int   `json:"lists"`
	Pages       int   `json:"pages"`
	Users       int   `json:"users"`
	Events      int64 `json:"events"`
	Conversions int64 `json:"conversions"`
}

// handleKeitaroPurge removes catalogs, files and warehouse rows listed in the manifest.
// The body field kinds names the kinds to remove. A missing kinds field removes every kind.
// An empty kinds list is 400 and removes nothing. An unknown kind is 400 and removes nothing.
// An empty manifest with no kinds field returns zeros and does not read or write anything else.
// The global sync cursor is removed only after the global manifest is saved empty.
// Per-board sync files and manifests are left as they are.
// The warehouse host is the manifest host exactly as recorded, because that is the text the
// import wrote into the domain column, or the lower-case tracker hostname when that is empty.
// clicks removes events of that host. conversions removes conversions of that host.
// Landing directories named in the manifest are removed after the warehouse, and only when
// landings is selected. The manifest then drops only the selected catalog kinds.
// An import in progress, or a purge that already holds the lock, is 409 and removes nothing.
// A warehouse error is 502.
func (s *Server) handleKeitaroPurge(w http.ResponseWriter, r *http.Request) {
	if !s.viewerFrom(r.Context()).boardsAll {
		writeErr(w, http.StatusForbidden, "forbidden")
		return
	}
	kinds, msg, err := keitaroPurgeDecode(w, r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "bad json")
		return
	}
	if msg != "" {
		writeErr(w, http.StatusBadRequest, msg)
		return
	}
	if msg := s.ktJob.beginPurge(); msg != "" {
		writeErr(w, http.StatusConflict, msg)
		return
	}
	defer s.ktJob.endPurge()
	creds := s.keitaroCreds()
	manifest, err := s.loadManifest()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "save error")
		return
	}
	if kinds == nil && manifest.Empty() {
		writeJSON(w, http.StatusOK, map[string]any{"removed": keitaroRemoved{}})
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), keitaroSyncMaxTimeout)
	defer cancel()
	removed, err := s.purgeStores(ctx, manifest, kinds)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "save error")
		return
	}
	host := manifest.Host
	if host == "" {
		host = creds.host()
	}
	if keitaroPurgeWants(kinds, "clicks") || keitaroPurgeWants(kinds, "conversions") {
		events, conv, err := s.purgeWarehouse(ctx, host, keitaroPurgeWants(kinds, "clicks"), keitaroPurgeWants(kinds, "conversions"))
		if err != nil {
			s.logPurge(removed)
			writeErr(w, http.StatusBadGateway, sanitize(err, creds.Key))
			return
		}
		removed.Events = events
		removed.Conversions = conv
	}
	if keitaroPurgeWants(kinds, "landings") {
		if err := s.purgeLandingDirs(manifest.Landings); err != nil {
			s.logPurge(removed)
			writeErr(w, http.StatusInternalServerError, "save error")
			return
		}
	}
	if keitaroPurgeCatalog(kinds) && s.cfg.Manifest != nil {
		next := manifest
		if kinds == nil {
			next = ktimport.Manifest{}
		} else {
			dropManifestKinds(&next, kinds)
			if next.Empty() {
				next = ktimport.Manifest{}
			}
		}
		if err := s.cfg.Manifest.Save(next); err != nil {
			s.logPurge(removed)
			writeErr(w, http.StatusInternalServerError, "save error")
			return
		}
		if next.Empty() {
			removeKeitaroSyncFile(s.cfg.KeitaroSyncFile)
		}
	}
	s.logPurge(removed)
	s.ktJob.dropResume()
	writeJSON(w, http.StatusOK, map[string]any{"removed": removed})
}

// keitaroPurgeDecode reads the kinds of a purge.
// w limits the body. r is the request. A missing body and a body without kinds mean every kind.
// It returns the selected set (nil means every kind), a client message for an empty or unknown
// list, and a non-nil error when the JSON cannot be read. It does not delete anything.
func keitaroPurgeDecode(w http.ResponseWriter, r *http.Request) (map[string]bool, string, error) {
	var req struct {
		Kinds []string `json:"kinds"`
	}
	err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req)
	if err == io.EOF {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", err
	}
	if req.Kinds == nil {
		return nil, "", nil
	}
	if len(req.Kinds) == 0 {
		return nil, "kinds required", nil
	}
	set := map[string]bool{}
	for _, k := range req.Kinds {
		k = strings.TrimSpace(k)
		if !keitaroPurgeKindOK(k) {
			return nil, "unknown kind", nil
		}
		set[k] = true
	}
	if len(set) == 0 {
		return nil, "kinds required", nil
	}
	return set, "", nil
}

// keitaroPurgeKindOK reports whether kind is one this purge can remove.
// kind is a trimmed body value. It returns false for an empty or unknown name.
// It does not return an error.
func keitaroPurgeKindOK(kind string) bool {
	for _, k := range keitaroPurgeKindOrder {
		if k == kind {
			return true
		}
	}
	return false
}

// keitaroPurgeWants reports whether kinds includes kind.
// kinds nil means every kind. kind is one name from keitaroPurgeKindOrder.
// It returns true when that kind should be removed. It does not return an error.
func keitaroPurgeWants(kinds map[string]bool, kind string) bool {
	return kinds == nil || kinds[kind]
}

// keitaroPurgeCatalog reports whether the purge drops catalog rows from the manifest.
// kinds nil means every kind. Clicks and conversions are warehouse rows and do not
// change the manifest. It returns true when a catalog kind is selected.
// It does not return an error.
func keitaroPurgeCatalog(kinds map[string]bool) bool {
	if kinds == nil {
		return true
	}
	for _, k := range keitaroPurgeKindOrder {
		if k == "clicks" || k == "conversions" {
			continue
		}
		if kinds[k] {
			return true
		}
	}
	return false
}

// dropManifestKinds clears the selected catalog lists on m.
// m is the manifest being saved. kinds nil clears every catalog list and the host.
// Clicks and conversions are not manifest lists. It does not return an error.
func dropManifestKinds(m *ktimport.Manifest, kinds map[string]bool) {
	if m == nil {
		return
	}
	if kinds == nil || kinds["groups"] {
		m.Groups = nil
		m.Campaigns = nil
	}
	if kinds == nil || kinds["offers"] {
		m.Offers = nil
	}
	if kinds == nil || kinds["landings"] {
		m.Landings = nil
	}
	if kinds == nil || kinds["networks"] {
		m.Networks = nil
	}
	if kinds == nil || kinds["sources"] {
		m.Sources = nil
	}
	if kinds == nil || kinds["domains"] {
		m.Domains = nil
	}
	if kinds == nil || kinds["lists"] {
		m.Lists = nil
	}
	if kinds == nil || kinds["pages"] {
		m.Pages = nil
	}
	if kinds == nil || kinds["users"] {
		m.Users = nil
	}
}

// purgeWarehouse deletes events and conversions of one tracker host when asked.
// ctx bounds the count and the delete. host is the domain column value.
// clicks deletes events. conversions deletes conversions. Both together call PurgeImported.
// One of the two calls PurgeDomainTables. Both false deletes nothing.
// A nil warehouse or a blank host deletes nothing and returns zero counts.
// It returns the counts taken before the delete, and only for the tables it deletes.
// An error means the count or the delete failed. The key is not part of the error text here.
func (s *Server) purgeWarehouse(ctx context.Context, host string, clicks, conversions bool) (int64, int64, error) {
	if s.cfg.Warehouse == nil || host == "" || (!clicks && !conversions) {
		return 0, 0, nil
	}
	events, conv, err := s.cfg.Warehouse.CountByDomain(ctx, host)
	if err != nil {
		return 0, 0, err
	}
	if !clicks {
		events = 0
	}
	if !conversions {
		conv = 0
	}
	if clicks && conversions {
		if err := s.cfg.Warehouse.PurgeImported(ctx, host); err != nil {
			return 0, 0, err
		}
		return events, conv, nil
	}
	if p, ok := s.cfg.Warehouse.(interface {
		PurgeDomainTables(context.Context, string, bool, bool) error
	}); ok {
		if err := p.PurgeDomainTables(ctx, host, clicks, conversions); err != nil {
			return 0, 0, err
		}
		return events, conv, nil
	}
	return 0, 0, errKeitaroSelective
}

// purgeStores removes catalog rows and list, page, and user records named in manifest.
// ctx bounds store I/O. manifest supplies imported id sets per kind.
// kinds nil removes every catalog kind. A set removes only the kinds it names.
// It returns per-kind removal counts. An error means a store could not be read or saved.
func (s *Server) purgeStores(ctx context.Context, manifest ktimport.Manifest, kinds map[string]bool) (keitaroRemoved, error) {
	var removed keitaroRemoved
	var err error
	if keitaroPurgeWants(kinds, "groups") {
		if removed.Groups, err = s.purgeGroups(ctx, manifest.Imported(ktimport.KindGroups)); err != nil {
			return removed, err
		}
	}
	if keitaroPurgeWants(kinds, "networks") {
		if removed.Networks, err = purgeCatalog(ctx, s.cfg.Networks, func(v config.AffiliateNetwork) string { return v.ID }, manifest.Imported(ktimport.KindNetworks)); err != nil {
			return removed, err
		}
	}
	if keitaroPurgeWants(kinds, "sources") {
		if removed.Sources, err = purgeCatalog(ctx, s.cfg.Sources, func(v config.TrafficSource) string { return v.ID }, manifest.Imported(ktimport.KindSources)); err != nil {
			return removed, err
		}
	}
	if keitaroPurgeWants(kinds, "domains") {
		if removed.Domains, err = purgeCatalog(ctx, s.cfg.Domains, func(v config.Domain) string { return v.ID }, manifest.Imported(ktimport.KindDomains)); err != nil {
			return removed, err
		}
	}
	if keitaroPurgeWants(kinds, "landings") {
		if removed.Landings, err = purgeCatalog(ctx, s.cfg.Landings, func(v config.Landing) string { return v.ID }, manifest.Imported(ktimport.KindLandings)); err != nil {
			return removed, err
		}
	}
	if keitaroPurgeWants(kinds, "offers") {
		if removed.Offers, err = purgeCatalog(ctx, s.cfg.Offers, func(v config.Offer) string { return v.ID }, manifest.Imported(ktimport.KindOffers)); err != nil {
			return removed, err
		}
	}
	if keitaroPurgeWants(kinds, "lists") {
		if removed.Lists, err = s.purgeImportedLists(manifest.Imported(ktimport.KindLists)); err != nil {
			return removed, err
		}
	}
	if keitaroPurgeWants(kinds, "pages") {
		if removed.Pages, err = s.purgeImportedPages(manifest.Imported(ktimport.KindPages)); err != nil {
			return removed, err
		}
	}
	if keitaroPurgeWants(kinds, "users") {
		if removed.Users, err = s.purgeUsers(manifest.Imported(ktimport.KindUsers)); err != nil {
			return removed, err
		}
	}
	return removed, nil
}

// purgeUsers removes or detaches Keitaro-imported panel users listed in the manifest.
//
// imported is true for keitaro_id strings from the manifest. Users that cannot sign in,
// and that have no hash and no role, are removed; other accounts keep login but lose keitaro_id.
// It returns how many users were removed. An error means users.json or that user's
// views could not be saved. A damaged views file is left unchanged.
func (s *Server) purgeUsers(imported func(string) bool) (int, error) {
	if !s.usersEnabled() || imported == nil {
		return 0, nil
	}
	s.userMu.Lock()
	defer s.userMu.Unlock()
	removed := 0
	changed := false
	for _, pub := range s.users.List() {
		if pub.KeitaroID <= 0 || !imported(strconv.Itoa(pub.KeitaroID)) {
			continue
		}
		u, ok := s.users.Get(pub.ID)
		if !ok {
			continue
		}
		if !u.Active(time.Now()) && u.Hash == "" && u.RoleID == "" {
			if err := s.dropUserViews(pub.ID); err != nil {
				return removed, err
			}
			if err := s.users.Remove(pub.ID); err != nil {
				return removed, err
			}
			removed++
			changed = true
			continue
		}
		if err := s.users.Update(pub.ID, func(rec *security.User) error {
			rec.KeitaroID = 0
			return nil
		}); err != nil {
			return removed, err
		}
		changed = true
	}
	if !changed {
		return removed, nil
	}
	return removed, s.persistUsers()
}

// purgeGroups drops groups whose id is in the manifest.
// imported is true for those ids. A nil func removes nothing.
// It saves only when the list changed. Other groups are copied unchanged.
// It returns how many groups were removed. An error means the file could not be read or saved.
func (s *Server) purgeGroups(ctx context.Context, imported func(string) bool) (int, error) {
	if s.cfg.Groups == nil {
		return 0, nil
	}
	existing, err := s.cfg.Groups.List(ctx)
	if err != nil {
		return 0, err
	}
	bridge, err := convert[[]ktimport.Group](existing)
	if err != nil {
		return 0, err
	}
	kept := ktimport.PurgeImported(bridge, imported)
	left := map[string]int{}
	for _, g := range kept {
		left[g.ID]++
	}
	out := make([]config.Group, 0, len(existing))
	for _, g := range existing {
		if left[g.ID] == 0 {
			continue
		}
		out = append(out, g)
		left[g.ID]--
	}
	if len(out) == len(existing) {
		return 0, nil
	}
	if err := s.cfg.Groups.Save(ctx, out); err != nil {
		return 0, err
	}
	return len(existing) - len(out), nil
}

// purgeCatalog drops records whose id is in the manifest.
// store may be nil, which removes nothing. idOf reads the id.
// imported is true for ids to remove. A nil func removes nothing.
// It saves only when something was removed.
// It returns how many records were removed. An error means the file could not be read or saved.
func purgeCatalog[T any](ctx context.Context, store *JSONStore[T], idOf func(T) string, imported func(string) bool) (int, error) {
	if store == nil {
		return 0, nil
	}
	defer store.lock()()
	list, err := store.List(ctx)
	if err != nil {
		return 0, err
	}
	next := ktimport.PurgeByID(list, idOf, imported)
	removed := len(list) - len(next)
	if removed == 0 {
		return 0, nil
	}
	if err := store.Save(ctx, next); err != nil {
		return 0, err
	}
	return removed, nil
}

// purgeImportedLists removes .dat files named in the manifest.
// imported is true for those file names. A nil func removes nothing.
// It returns how many files were removed. A nil lists store removes nothing.
// A Names or Delete error is returned so the manifest is not cleared.
func (s *Server) purgeImportedLists(imported func(string) bool) (int, error) {
	if s.cfg.Lists == nil {
		return 0, nil
	}
	if imported == nil {
		imported = func(string) bool { return false }
	}
	names, err := s.cfg.Lists.Names()
	if err != nil {
		return 0, err
	}
	n := 0
	for _, name := range names {
		if !imported(name) {
			continue
		}
		if err := s.cfg.Lists.Delete(name); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// purgeImportedPages removes HTML files named in the manifest.
// imported is true for those file names. A nil func removes nothing.
// It returns how many files were removed. A nil pages store removes nothing.
// A Names or Delete error is returned so the manifest is not cleared.
func (s *Server) purgeImportedPages(imported func(string) bool) (int, error) {
	if s.cfg.Pages == nil {
		return 0, nil
	}
	if imported == nil {
		imported = func(string) bool { return false }
	}
	names, err := s.cfg.Pages.Names()
	if err != nil {
		return 0, err
	}
	n := 0
	for _, info := range names {
		if !imported(info.Name) {
			continue
		}
		if err := s.cfg.Pages.Delete(info.Name); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// purgeLandingDirs removes landing directories named in the manifest.
// ids are the landing catalog ids. A nil store removes nothing.
// It returns an error when a directory cannot be removed.
func (s *Server) purgeLandingDirs(ids []string) error {
	if s.cfg.LandingFiles == nil {
		return nil
	}
	for _, id := range ids {
		if err := s.cfg.LandingFiles.Remove(id); err != nil {
			return err
		}
	}
	return nil
}

// logPurge writes one purge line with removal counts.
// removed is the response payload. The host and the key are not logged.
func (s *Server) logPurge(removed keitaroRemoved) {
	s.logInfo("keitaro purge",
		"groups", removed.Groups,
		"offers", removed.Offers,
		"landings", removed.Landings,
		"networks", removed.Networks,
		"sources", removed.Sources,
		"domains", removed.Domains,
		"lists", removed.Lists,
		"pages", removed.Pages,
		"users", removed.Users,
		"events", removed.Events,
		"conversions", removed.Conversions,
	)
}

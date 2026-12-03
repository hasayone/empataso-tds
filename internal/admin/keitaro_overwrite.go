package admin

import (
	"context"
	"reflect"
	"strconv"
	"strings"

	"github.com/emtds/bridge/ktimport"
	"github.com/hasayone/empataso-tds/internal/config"
)

// maxOverwriteIDLen bounds the id of an overwrite request.
const maxOverwriteIDLen = 200

// Overwrite refusals answered with 409.
const (
	keitaroOverwriteResumableMsg = "finish or resume the last import before overwriting"
	keitaroOverwriteMissingMsg   = "the last import has no such id conflict"
)

// keitaroOverwriteKinds are the manifest kinds whose id conflict can be overwritten.
var keitaroOverwriteKinds = map[string]bool{
	ktimport.KindGroups:   true,
	ktimport.KindOffers:   true,
	ktimport.KindLandings: true,
	ktimport.KindNetworks: true,
	ktimport.KindSources:  true,
	ktimport.KindDomains:  true,
}

// keitaroOverwrite asks the import job to replace one local record whose id the import also uses.
// Kind is the manifest kind, ID the local and imported record id. KeitaroID is the record id in
// Keitaro; the server copies it from the conflict row of the last job, a client value is ignored.
type keitaroOverwrite struct {
	Kind      string `json:"kind"`
	ID        string `json:"id"`
	KeitaroID int    `json:"keitaro_id,omitempty"`
}

// forOverwrite checks an overwrite request. It trims kind and id.
// It returns an empty string when there is no overwrite or the request is valid,
// otherwise the 400 message. An overwrite takes no other field.
func (req *keitaroImportReq) forOverwrite() string {
	o := req.Overwrite
	if o == nil {
		return ""
	}
	if !reflect.DeepEqual(*req, keitaroImportReq{Overwrite: o}) {
		return "overwrite does not combine with other fields"
	}
	o.Kind = strings.TrimSpace(o.Kind)
	o.ID = strings.TrimSpace(o.ID)
	if !keitaroOverwriteKinds[o.Kind] {
		return "overwrite kind must be groups, offers, landings, networks, sources or domains"
	}
	if o.ID == "" || len(o.ID) > maxOverwriteIDLen {
		return "overwrite id required"
	}
	return ""
}

// applyOverwrite selects the one catalog or campaign of a checked overwrite whose KeitaroID is set.
// A campaign is imported as a one-campaign run, so no clicks or conversions are read.
// It does not return a value or an error.
func (req *keitaroImportReq) applyOverwrite() {
	o := req.Overwrite
	switch o.Kind {
	case ktimport.KindGroups:
		req.Campaigns = true
		req.CampaignID = o.KeitaroID
	case ktimport.KindOffers:
		req.Offers = true
	case ktimport.KindLandings:
		req.Landings = true
	case ktimport.KindNetworks:
		req.Networks = true
	case ktimport.KindSources:
		req.Sources = true
	case ktimport.KindDomains:
		req.Domains = true
	}
}

// overwriteBase finds the conflict of o in the last job and prepares the overwrite run.
// o.KeitaroID is set from the conflict row. It returns the losses of the last job, the board of
// that job and an empty string, or the 409 message: a busy job, a resumable last run, or no
// conflict row with this kind and id.
func (j *keitaroJob) overwriteBase(o *keitaroOverwrite) ([]ktimport.Loss, string, string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if msg := j.refuseLocked(); msg != "" {
		return nil, "", msg
	}
	if j.rec.Resumable {
		return nil, "", keitaroOverwriteResumableMsg
	}
	for _, l := range j.rec.Losses {
		if isIDConflict(l) && l.Entity == o.Kind && l.Ref == o.ID && l.KeitaroID > 0 {
			o.KeitaroID = l.KeitaroID
			return append([]ktimport.Loss{}, j.rec.Losses...), j.rec.Request.Board, ""
		}
	}
	return nil, "", keitaroOverwriteMissingMsg
}

// isIDConflict reports whether l is a conflict whose id is taken by a local record and that
// carries the entity to overwrite.
func isIDConflict(l ktimport.Loss) bool {
	return l.Kind == "conflict" && l.Detail == ktimport.LossIDTaken && l.Entity != ""
}

// markIDConflicts returns losses with the entity and the Keitaro id set on each id conflict.
// kind is the manifest kind of the merge; an empty kind returns losses unchanged.
// keitaroID maps a record id to its Keitaro id; a conflict whose id maps to zero stays unmarked.
// The input slice is not changed.
func markIDConflicts(losses []ktimport.Loss, kind string, keitaroID func(string) int) []ktimport.Loss {
	if kind == "" || len(losses) == 0 {
		return losses
	}
	out := make([]ktimport.Loss, len(losses))
	for i, l := range losses {
		if l.Kind == "conflict" && l.Detail == ktimport.LossIDTaken {
			if n := keitaroID(l.Ref); n > 0 {
				l.Entity = kind
				l.KeitaroID = n
			}
		}
		out[i] = l
	}
	return out
}

// catalogKeitaroID returns the Keitaro id of a catalog record: its id is the Keitaro number.
// A non-numeric id gives zero.
func catalogKeitaroID(id string) int {
	n, err := strconv.Atoi(id)
	if err != nil || n <= 0 {
		return 0
	}
	return n
}

// manifest returns prev with the overwritten id marked as imported, so the merge replaces
// the local record. prev is not changed.
func (o keitaroOverwrite) manifest(prev ktimport.Manifest) ktimport.Manifest {
	next := prev.Merge(ktimport.Manifest{})
	next.Add(o.Kind, o.ID)
	return next
}

// only keeps in res the one record of the overwrite. Lists and pages stay, since a campaign
// needs them. It returns the trimmed result and whether the record is there.
func (o keitaroOverwrite) only(res ktimport.Result) (ktimport.Result, bool) {
	out := ktimport.Result{Lists: res.Lists, Pages: res.Pages, Manifest: res.Manifest, Losses: res.Losses}
	var found bool
	switch o.Kind {
	case ktimport.KindGroups:
		out.Groups, found = keepOneID(res.Groups, func(g ktimport.Group) string { return g.ID }, o.ID)
	case ktimport.KindOffers:
		out.Offers, found = keepOneID(res.Offers, func(v ktimport.CatOffer) string { return v.ID }, o.ID)
	case ktimport.KindLandings:
		out.Landings, found = keepOneID(res.Landings, func(v ktimport.CatLanding) string { return v.ID }, o.ID)
	case ktimport.KindNetworks:
		out.Networks, found = keepOneID(res.Networks, func(v ktimport.CatNetwork) string { return v.ID }, o.ID)
	case ktimport.KindSources:
		out.Sources, found = keepOneID(res.Sources, func(v ktimport.CatSource) string { return v.ID }, o.ID)
	case ktimport.KindDomains:
		out.Domains, found = keepOneID(res.Domains, func(v ktimport.CatDomain) string { return v.ID }, o.ID)
	}
	return out, found
}

// keepOneID returns the first item of list whose idOf is id, and whether there was one.
func keepOneID[T any](list []T, idOf func(T) string, id string) ([]T, bool) {
	for _, v := range list {
		if idOf(v) == id {
			return []T{v}, true
		}
	}
	return nil, false
}

// catalogIDs is the targeted tracker request of a catalog overwrite.
func (o keitaroOverwrite) catalogIDs() ktimport.CatalogIDs {
	ids := []int{o.KeitaroID}
	var c ktimport.CatalogIDs
	switch o.Kind {
	case ktimport.KindOffers:
		c.Offers = ids
	case ktimport.KindLandings:
		c.Landings = ids
	case ktimport.KindNetworks:
		c.Networks = ids
	case ktimport.KindSources:
		c.Sources = ids
	case ktimport.KindDomains:
		c.Domains = ids
	}
	return c
}

// settle drops the conflict row of the overwrite from losses once counts show the record written.
// It returns losses unchanged when nothing of this kind was written.
func (o keitaroOverwrite) settle(losses []ktimport.Loss, counts map[string]int) []ktimport.Loss {
	if counts[o.Kind] <= 0 {
		return losses
	}
	out := make([]ktimport.Loss, 0, len(losses))
	for _, l := range losses {
		if isIDConflict(l) && l.Entity == o.Kind && l.Ref == o.ID {
			continue
		}
		out = append(out, l)
	}
	return out
}

// fetchRunSnapshot reads the tracker data of one import run. A catalog overwrite reads only its
// one record, a campaign run reads one campaign, any other run reads the full snapshot.
// It returns the tracker error unchanged.
func (s *Server) fetchRunSnapshot(ctx context.Context, creds ktCreds, req keitaroImportReq) (ktimport.Snapshot, error) {
	if o := req.Overwrite; o != nil && o.Kind != ktimport.KindGroups {
		snap, _, err := s.keitaroClient(creds).FetchCatalogByID(ctx, o.catalogIDs())
		return snap, err
	}
	return s.fetchImportSnapshot(ctx, creds, req.CampaignID)
}

// prepareOverwrite narrows a mapped run to the overwritten record and marks it imported in st.prev.
// A campaign is checked before anything is written, so an invalid one keeps the local record.
// It returns false with a skipped loss on st when Keitaro has no such record or the campaign
// fails the check, and the error of reading the offer catalog.
func (s *Server) prepareOverwrite(ctx context.Context, o keitaroOverwrite, st *importState) (bool, error) {
	res, found := o.only(st.res)
	if !found {
		st.losses = append(st.losses, ktimport.Loss{Kind: "skipped", Ref: o.ID, Detail: "нет в Keitaro"})
		return false, nil
	}
	if o.Kind == ktimport.KindGroups {
		cg, err := convert[config.Group](res.Groups[0])
		if err != nil {
			return false, err
		}
		offers, err := s.offerList(ctx)
		if err != nil {
			return false, err
		}
		if msg := importedGroupIssue(&cg, offers); msg != "" {
			st.losses = append(st.losses, ktimport.Loss{Kind: "skipped", Ref: o.ID, Detail: msg})
			return false, nil
		}
	}
	st.res = res
	st.prev = o.manifest(st.prev)
	return true, nil
}

package admin

import (
	"context"
	"errors"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/hasayone/empataso-tds/internal/config"
)

const (
	// checkerPassTimeout bounds the whole pass over the campaigns.
	checkerPassTimeout = 30 * time.Minute
	// msgPassRunning is the 409 text of a start while a pass is going.
	msgPassRunning = "a pass is already running"
	// msgPassOff is the 409 text of a start while the campaign binding is off.
	msgPassOff = "campaign binding is off"
	// msgPassSettings is the error of a pass that stopped because the connection or the binding changed.
	msgPassSettings = "the checker settings changed during the pass"
	// msgPassCanceled is the error of a pass that stopped before the end.
	msgPassCanceled = "the pass was interrupted"
)

// checkerPassView is the progress of the pass over the campaigns, the body of GET and POST
// /api/checker/sync. Running is true while the pass goes. Total is the number of campaigns it
// walks, Checked those already handled, Matched those that have a checker application, Written
// the reserved links written, Skipped those with no application and Failed those that could not be
// handled. Error is the reason a pass stopped early, free of secrets. StartedAt and FinishedAt are
// RFC 3339 times, FinishedAt empty while the pass goes.
type checkerPassView struct {
	Running    bool   `json:"running"`
	Total      int    `json:"total"`
	Checked    int    `json:"checked"`
	Matched    int    `json:"matched"`
	Written    int    `json:"written"`
	Skipped    int    `json:"skipped"`
	Failed     int    `json:"failed"`
	StartedAt  string `json:"started_at"`
	FinishedAt string `json:"finished_at"`
	Error      string `json:"error"`
}

// checkerPass keeps the progress of the pass; mu guards view. At most one pass runs at a time.
type checkerPass struct {
	mu   sync.Mutex
	view checkerPassView
}

// snapshot returns a copy of the progress.
func (p *checkerPass) snapshot() checkerPassView {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.view
}

// begin starts a pass stamped at, with every counter reset.
// It returns false and changes nothing while another pass is running.
func (p *checkerPass) begin(at string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.view.Running {
		return false
	}
	p.view = checkerPassView{Running: true, StartedAt: at}
	return true
}

// update changes the progress under the lock.
func (p *checkerPass) update(change func(v *checkerPassView)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	change(&p.view)
}

// handleCheckerPassGet is GET /api/checker/sync: the progress of the pass over the campaigns.
// Nothing leaves the server. Before the first pass every counter is zero.
func (s *Server) handleCheckerPassGet(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.checker.pass.snapshot())
}

// handleCheckerPassStart is POST /api/checker/sync: it starts one pass over the existing campaigns
// that fills the reserved links from the checker applications. The pass goes on in the background
// of this request; the progress is read with GET. It is a manual run, not a timer, and it uses the
// request gate of the queue, so it adds no second queue.
// Answers: 202 with the progress when the pass started; 409 while the integration is off, the binding is
// off or a pass is running; 503 when the records or the campaigns cannot be used.
func (s *Server) handleCheckerPassStart(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Groups == nil {
		writeErr(w, http.StatusServiceUnavailable, "groups store unavailable")
		return
	}
	if !s.checkerWritable(w) {
		return
	}
	set := s.checkerSettings()
	switch {
	case !set.Enabled || !set.ready():
		writeErr(w, http.StatusConflict, msgCheckerDisabled)
		return
	case !set.LinkCampaigns:
		writeErr(w, http.StatusConflict, msgPassOff)
		return
	case !s.checker.pass.begin(checkerStamp(s.checkerNow())):
		writeErr(w, http.StatusConflict, msgPassRunning)
		return
	}
	go s.runCheckerPass(s.viewerFrom(r.Context()), set)
	writeJSON(w, http.StatusAccepted, s.checker.pass.snapshot())
}

// runCheckerPass walks the campaigns and settles the progress when it ends.
// v is the caller that started it and set the settings it started with. A failure or a panic ends the
// pass with its reason in Error and never leaves Running set.
func (s *Server) runCheckerPass(v viewer, set checkerSettings) {
	ctx, cancel := context.WithTimeout(context.Background(), checkerPassTimeout)
	defer cancel()
	failure := ""
	defer func() {
		if rec := recover(); rec != nil {
			failure = "internal error"
		}
		stamp := checkerStamp(s.checkerNow())
		s.checker.pass.update(func(p *checkerPassView) {
			p.Running, p.FinishedAt, p.Error = false, stamp, failure
		})
		done := s.checker.pass.snapshot()
		log.Printf("checker: link pass checked=%d matched=%d written=%d skipped=%d failed=%d error=%q",
			done.Checked, done.Matched, done.Written, done.Skipped, done.Failed, failure)
	}()
	failure = s.checkerPassLoop(ctx, v, set)
}

// checkerPassLoop handles every campaign the caller may change, one after the other.
// It stops at once when the checker refuses the token, the settings change or ctx ends.
// It returns the reason it stopped early, or "" after the last campaign.
func (s *Server) checkerPassLoop(ctx context.Context, v viewer, set checkerSettings) string {
	groups, err := s.cfg.Groups.List(ctx)
	if err != nil {
		return "groups error"
	}
	todo := make([]config.Group, 0, len(groups))
	for _, g := range groups {
		if v.admin || v.canWrite(resCampaigns, campaignRef(g)) {
			todo = append(todo, g)
		}
	}
	s.checker.pass.update(func(p *checkerPassView) { p.Total = len(todo) })
	cl := s.newCheckerClient(set)
	for _, g := range todo {
		if ctx.Err() != nil {
			return msgPassCanceled
		}
		if cur := s.checkerSettings(); !cur.linkActive() || cur.tenantKey() != set.tenantKey() {
			return msgPassSettings
		}
		matched, written, err := s.checkerPassCampaign(ctx, v, cl, set, g, groups)
		var ce *checkerError
		if errors.As(err, &ce) && ce.refused() {
			return ce.Error()
		}
		s.checker.pass.update(func(p *checkerPassView) {
			p.Checked++
			switch {
			case err != nil:
				p.Failed++
			case !matched:
				p.Skipped++
			default:
				p.Matched++
				p.Written += written
			}
		})
	}
	return ""
}

// checkerPassCampaign finds the checker application of campaign g and fills its reserved links.
// A campaign whose record is linked to the current connection already has it; any other campaign
// that has a bundle, or a bundle in its name, is looked up in the checker by that bundle. Clicks and
// conversions are not read. groups is the campaign list the pass started with.
// It returns whether an application was found, how many reserved links were written, and the error
// of a failed call or save.
func (s *Server) checkerPassCampaign(ctx context.Context, v viewer, cl *checkerClient, set checkerSettings, g config.Group, groups []config.Group) (bool, int, error) {
	linked, err := s.checkerPassLink(ctx, v, cl, set, g, groups)
	if err != nil || !linked {
		return false, 0, err
	}
	out, code, msg := s.syncCampaignLinks(ctx, v, set, g, false)
	if code != http.StatusOK {
		return true, 0, errors.New(msg)
	}
	return out.Reason == "", len(out.Changed), nil
}

// checkerPassLink makes sure campaign g has a record linked to a checker application.
// A record linked to another connection, one that is queued or being sent, and a campaign that names no
// application are left alone. A draft, an error or a missing record is looked up with checkerFindApp
// by id and bundle (no search by Keitaro link in the pass) and, when the checker has the application
// and no other campaign holds it, becomes a linked record.
// It returns whether the campaign is linked to the current connection after the call.
func (s *Server) checkerPassLink(ctx context.Context, v viewer, cl *checkerClient, set checkerSettings, g config.Group, groups []config.Group) (bool, error) {
	s.checker.mu.Lock()
	rec, has := s.checker.apps[g.ID]
	s.checker.mu.Unlock()
	if has {
		if rec.State == checkerStLinked && rec.AppID != "" {
			return !checkerForeign(rec, set.tenantKey()), nil
		}
		if rec.State != checkerStDraft && rec.State != checkerStError {
			return false, nil
		}
	}
	if len(checkerBundleCandidates(g, rec)) == 0 && len(checkerAppIDCandidates(g)) == 0 {
		return false, nil
	}
	cctx, cancel := context.WithTimeout(ctx, checkerTestTimeout)
	defer cancel()
	info, err := s.checkerFindApp(cctx, cl, prioQueue, g, rec, false)
	if err != nil || info == nil {
		return false, err
	}
	bundle := strings.ToLower(strings.TrimSpace(info.BundleID))
	if bundle == "" {
		bundle = strings.ToLower(strings.TrimSpace(rec.BundleID))
	}
	return s.checkerPassBind(v, set, g, bundle, info, groups), nil
}

// checkerPassBind stores the record of campaign g as linked to the application info.
// bundle is the bundle that was searched. The record is read again under the lock: one that changed
// meanwhile, or an application another campaign already holds, is left alone.
// It returns whether the record is linked after the call.
func (s *Server) checkerPassBind(v viewer, set checkerSettings, g config.Group, bundle string, info *checkerAppInfo, groups []config.Group) bool {
	now := checkerStamp(s.checkerNow())
	s.checker.mu.Lock()
	defer s.checker.mu.Unlock()
	rec, has := s.checker.apps[g.ID]
	if has && rec.State != checkerStDraft && rec.State != checkerStError {
		return false
	}
	if _, taken := s.checkerAppTaken(g.ID, info.ID, groups); taken {
		return false
	}
	if _, taken := s.checkerBundleTaken(g.ID, bundle, groups); taken {
		return false
	}
	if !has {
		rec = checkerApp{CreatedBy: v.uid, CreatedAt: now}
	}
	if rec.Keyword == "" {
		rec.Keyword = checkerKeywordFromName(g.Name)
	}
	if rec.Name == "" {
		rec.Name = checkerAppName(g.Num, rec.Keyword)
	}
	rec.BundleID, rec.State, rec.AppID, rec.Status, rec.StatusAt = bundle, checkerStLinked, info.ID, info.Status, now
	rec.Tenant, rec.Existed, rec.Attempts, rec.NextAttemptAt, rec.LastError, rec.UpdatedAt = set.tenantKey(), true, 0, "", "", now
	rec = checkerWithAppInfo(rec, info, now)
	return s.checkerCommitLocked(g.ID, rec) == nil
}

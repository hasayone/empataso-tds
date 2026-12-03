package admin

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/emtds/bridge/ktimport"
	"github.com/hasayone/empataso-tds/internal/config"
)

// overwriteTracker answers GET /offers/{id} with one offer and records every request it sees.
type overwriteTracker struct {
	mu   sync.Mutex
	seen []string
}

func (f *overwriteTracker) server(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.seen = append(f.seen, r.Method+" "+r.URL.Path)
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		id, err := strconv.Atoi(strings.TrimPrefix(r.URL.Path, "/admin_api/v1/offers/"))
		if r.Method != http.MethodGet || err != nil {
			http.NotFound(w, r)
			return
		}
		fmt.Fprintf(w, `{"id":%d,"name":"Remote %d","state":"active","action_type":"http","action_payload":"https://remote.example/%d"}`, id, id, id)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func (f *overwriteTracker) requests() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.seen...)
}

// TestKeitaroOverwriteRequestCheck covers the 400 rules of an overwrite body.
func TestKeitaroOverwriteRequestCheck(t *testing.T) {
	for _, tc := range []struct {
		name string
		req  keitaroImportReq
		want string
	}{
		{"offer", keitaroImportReq{Overwrite: &keitaroOverwrite{Kind: " offers ", ID: " 5 "}}, ""},
		{"campaign", keitaroImportReq{Overwrite: &keitaroOverwrite{Kind: "groups", ID: "camp-a"}}, ""},
		{"with flag", keitaroImportReq{Offers: true, Overwrite: &keitaroOverwrite{Kind: "offers", ID: "5"}}, "overwrite does not combine with other fields"},
		{"with board", keitaroImportReq{Board: "b2", Overwrite: &keitaroOverwrite{Kind: "offers", ID: "5"}}, "overwrite does not combine with other fields"},
		{"lists", keitaroImportReq{Overwrite: &keitaroOverwrite{Kind: "lists", ID: "5"}}, "overwrite kind must be groups, offers, landings, networks, sources or domains"},
		{"no id", keitaroImportReq{Overwrite: &keitaroOverwrite{Kind: "offers", ID: "  "}}, "overwrite id required"},
		{"long id", keitaroImportReq{Overwrite: &keitaroOverwrite{Kind: "offers", ID: strings.Repeat("9", maxOverwriteIDLen+1)}}, "overwrite id required"},
	} {
		if got := tc.req.forOverwrite(); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
	req := keitaroImportReq{Overwrite: &keitaroOverwrite{Kind: " offers ", ID: " 5 "}}
	if req.forOverwrite() != "" || req.Overwrite.Kind != "offers" || req.Overwrite.ID != "5" {
		t.Fatalf("trimmed %+v", req.Overwrite)
	}
	camp := keitaroImportReq{Overwrite: &keitaroOverwrite{Kind: "groups", ID: "camp-a", KeitaroID: 42}}
	camp.applyOverwrite()
	if !camp.Campaigns || camp.CampaignID != 42 || camp.Clicks || camp.Conversions || camp.Offers {
		t.Fatalf("campaign overwrite selects %+v", camp)
	}
	run := keitaroJournal{Request: camp, Stage: "failed"}
	if run.workLeft() || run.canResume() {
		t.Fatal("an overwrite run must not be resumable")
	}
}

// TestCatalogIDConflictOverwrite checks a catalog id taken by a local record: without the
// overwrite the local record stays and the conflict carries the entity and Keitaro id; with it
// the imported record replaces the local one.
func TestCatalogIDConflictOverwrite(t *testing.T) {
	ctx := context.Background()
	store := NewJSONStore[config.Offer](filepath.Join(t.TempDir(), "offers.json"))
	local := config.Offer{ID: "796", Name: "Mine", URL: "https://mine.example/a", Status: true}
	if err := store.Save(ctx, []config.Offer{local}); err != nil {
		t.Fatal(err)
	}
	incoming := []ktimport.CatOffer{{ID: "796", Name: "Remote", URL: "https://offer.example/a", Status: true}}
	idOf := func(v config.Offer) string { return v.ID }
	prev := ktimport.Manifest{}
	_, losses, err := mergeCatalog(ctx, incoming, catalogMerge[config.Offer]{
		store: store, idOf: idOf, valid: validOffer, imported: prev.Imported(ktimport.KindOffers), kind: ktimport.KindOffers,
	})
	if err != nil {
		t.Fatal(err)
	}
	want := ktimport.Loss{Kind: "conflict", Ref: "796", Detail: ktimport.LossIDTaken, Entity: ktimport.KindOffers, KeitaroID: 796}
	if !lossHas(losses, want) {
		t.Fatalf("losses %+v", losses)
	}
	got, _ := store.List(ctx)
	if len(got) != 1 || got[0].Name != "Mine" {
		t.Fatalf("without overwrite %+v", got)
	}
	o := keitaroOverwrite{Kind: ktimport.KindOffers, ID: "796", KeitaroID: 796}
	next := o.manifest(prev)
	if prev.Has(ktimport.KindOffers, "796") {
		t.Fatal("manifest changed the previous manifest")
	}
	_, losses, err = mergeCatalog(ctx, incoming, catalogMerge[config.Offer]{
		store: store, idOf: idOf, valid: validOffer, imported: next.Imported(ktimport.KindOffers), kind: ktimport.KindOffers,
	})
	if err != nil || len(losses) != 0 {
		t.Fatalf("overwrite losses %+v %v", losses, err)
	}
	got, _ = store.List(ctx)
	if len(got) != 1 || got[0].Name != "Remote" || got[0].URL != "https://offer.example/a" {
		t.Fatalf("with overwrite %+v", got)
	}
}

// TestGroupIDConflictOverwrite checks the same rule for a campaign: the conflict names the
// Keitaro campaign id, and the overwrite replaces only that campaign.
func TestGroupIDConflictOverwrite(t *testing.T) {
	groups := &memGroups{list: []config.Group{
		{ID: "camp-a", Name: "Local A", Status: true},
		{ID: "camp-b", Name: "Local B", Status: true},
	}}
	s, _ := newKeitaroServers(t, "", "", groups, nil, nil)
	incoming := []ktimport.Group{{ID: "camp-a", Num: 42, Name: "kt: Remote A", Streams: []ktimport.Stream{{Name: "kt-1", Status: true}}}}
	prev := ktimport.Manifest{}
	_, losses, err := s.importGroups(context.Background(), incoming, prev, "", nil, "", config.MainBoardID, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := ktimport.Loss{Kind: "conflict", Ref: "camp-a", Detail: ktimport.LossIDTaken, Entity: ktimport.KindGroups, KeitaroID: 42}
	if !lossHas(losses, want) {
		t.Fatalf("losses %+v", losses)
	}
	if g, _ := savedGroup(groups.list, "camp-a"); g.Name != "Local A" {
		t.Fatalf("without overwrite %+v", g)
	}
	o := keitaroOverwrite{Kind: ktimport.KindGroups, ID: "camp-a", KeitaroID: 42}
	_, losses, err = s.importGroups(context.Background(), incoming, o.manifest(prev), "", nil, "", config.MainBoardID, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range losses {
		if l.Kind == "conflict" {
			t.Fatalf("overwrite conflict %+v", losses)
		}
	}
	if g, _ := savedGroup(groups.list, "camp-a"); g.Name != "kt: Remote A" {
		t.Fatalf("with overwrite %+v", g)
	}
	if g, _ := savedGroup(groups.list, "camp-b"); g.Name != "Local B" {
		t.Fatalf("other campaign changed %+v", g)
	}
}

// TestKeitaroOverwriteJob runs an offer overwrite through POST /api/keitaro/import: it needs the
// conflict row of the last job, reads only that offer, writes no clicks or conversions, replaces
// only that local offer and keeps the other rows of the report.
func TestKeitaroOverwriteJob(t *testing.T) {
	ctx := context.Background()
	fake := &overwriteTracker{}
	tracker := fake.server(t)
	sink := &fakeSink{}
	dir := t.TempDir()
	s, admin := newKeitaroServers(t, tracker.URL, "fixture-key", nil, sink, &keitaroFiles{dir: dir})
	s.cfg.SeqOffers = NewIDSeq(filepath.Join(dir, "offer_seq.json"))
	if err := s.cfg.Offers.Save(ctx, []config.Offer{
		{ID: "5", Name: "Mine", URL: "https://mine.example/5", Status: true},
		{ID: "6", Name: "Mine too", URL: "https://mine.example/6", Status: true},
	}); err != nil {
		t.Fatal(err)
	}
	other := ktimport.Loss{Kind: "approximated", Ref: "s1", Detail: "rounded"}
	conflict := ktimport.Loss{Kind: "conflict", Ref: "5", Detail: ktimport.LossIDTaken, Entity: ktimport.KindOffers, KeitaroID: 5}
	s.ktJob.mu.Lock()
	s.ktJob.rec.Stage = "done"
	s.ktJob.rec.Losses = []ktimport.Loss{other, conflict}
	s.ktJob.mu.Unlock()

	raw, code := keitaroPOST(t, admin, "/api/keitaro/import", map[string]any{"overwrite": map[string]any{"kind": "offers", "id": "6"}})
	if code != http.StatusConflict || !strings.Contains(string(raw), keitaroOverwriteMissingMsg) {
		t.Fatalf("overwrite without a conflict row %d %s", code, raw)
	}
	raw, code = keitaroPOST(t, admin, "/api/keitaro/import", map[string]any{"offers": true, "overwrite": map[string]any{"kind": "offers", "id": "5"}})
	if code != http.StatusBadRequest {
		t.Fatalf("overwrite with flags %d %s", code, raw)
	}
	if len(fake.requests()) != 0 {
		t.Fatalf("refused overwrite reached the tracker %v", fake.requests())
	}

	postKeitaroImport(t, admin, map[string]any{"overwrite": map[string]any{"kind": "offers", "id": "5", "keitaro_id": 99}})
	job := waitKeitaroJob(t, admin)
	if job.Stage != "done" || job.Error != "" {
		t.Fatalf("overwrite job %+v", job)
	}
	asked := false
	for _, r := range fake.requests() {
		if !strings.HasPrefix(r, "GET ") || strings.Contains(r, "click") || strings.Contains(r, "conversion") || strings.Contains(r, "report") || strings.Contains(r, "campaign") {
			t.Fatalf("overwrite asked the tracker for %q (all %v)", r, fake.requests())
		}
		asked = asked || r == "GET /admin_api/v1/offers/5"
	}
	if !asked {
		t.Fatalf("overwrite did not read offer 5: %v", fake.requests())
	}
	if len(sink.events) != 0 || len(sink.convs) != 0 || len(sink.purged) != 0 || len(sink.purgedEvents) != 0 || len(sink.purgedConvs) != 0 {
		t.Fatalf("overwrite touched clicks or conversions: events=%d convs=%d purged=%v %v %v",
			len(sink.events), len(sink.convs), sink.purged, sink.purgedEvents, sink.purgedConvs)
	}
	offers, _ := s.cfg.Offers.List(ctx)
	byID := map[string]config.Offer{}
	for _, o := range offers {
		byID[o.ID] = o
	}
	if len(offers) != 2 || byID["5"].Name != "Remote 5" || byID["6"].Name != "Mine too" {
		t.Fatalf("offers %+v", offers)
	}
	m, _ := s.cfg.Manifest.Load()
	if !m.Has(ktimport.KindOffers, "5") || m.Has(ktimport.KindOffers, "6") {
		t.Fatalf("manifest %+v", m)
	}
	view := s.ktJob.snapshot()
	if !lossHas(view.Losses, other) || lossHas(view.Losses, conflict) {
		t.Fatalf("report after overwrite %+v", view.Losses)
	}
	raw, code = keitaroPOST(t, admin, "/api/keitaro/import", map[string]any{"overwrite": map[string]any{"kind": "offers", "id": "5"}})
	if code != http.StatusConflict {
		t.Fatalf("second overwrite of a settled conflict %d %s", code, raw)
	}
}

// TestKeitaroOverwriteBusy checks that an overwrite does not start while the job runs.
func TestKeitaroOverwriteBusy(t *testing.T) {
	s, admin := newKeitaroServers(t, "http://127.0.0.1:1", "fixture-key", nil, &fakeSink{}, nil)
	s.ktJob.mu.Lock()
	s.ktJob.running = true
	s.ktJob.rec.Losses = []ktimport.Loss{{Kind: "conflict", Ref: "5", Detail: ktimport.LossIDTaken, Entity: ktimport.KindOffers, KeitaroID: 5}}
	s.ktJob.mu.Unlock()
	raw, code := keitaroPOST(t, admin, "/api/keitaro/import", map[string]any{"overwrite": map[string]any{"kind": "offers", "id": "5"}})
	if code != http.StatusConflict || !strings.Contains(string(raw), "import already running") {
		t.Fatalf("overwrite while running %d %s", code, raw)
	}
}

// TestSPAKeitaroOverwriteButton checks the overwrite button of the loss list: only a conflict
// whose id is taken by a local record and that carries its entity gets one, it is disabled
// while a job runs, and a click on it does not toggle the list.
func TestSPAKeitaroOverwriteButton(t *testing.T) {
	html := spaSource()
	over := spaFunctionLine(html, "ktOverwrite")
	must(t, over, "if(!await ask(tr('kt.over.title'), trFill('kt.over.text',{id}), tr('kt.over'), true)){", "the overwrite asks first")
	must(t, over, "call('POST','/api/keitaro/import',{overwrite:{kind, id}})", "the overwrite posts one entity to the same job")
	for _, key := range []string{"kt.over", "kt.over.title", "kt.over.text"} {
		if n := strings.Count(html, "'"+key+"':"); n != 3 {
			t.Errorf("%s is in %d dictionaries, want en, ru and uk", key, n)
		}
	}
	runKtLossScript(t, html, ktOverwriteChecks, "Keitaro overwrite button")
}

const ktOverwriteChecks = `
let failed = 0;
const ok = (cond, what) => { if (!cond) { failed++; console.log('FAIL ' + what); } };
const losses = [
  {kind:'conflict', ref:'796', detail:KT_ID_TAKEN, entity:'offers', keitaro_id:796},
  {kind:'conflict', ref:'camp-x', detail:'other reason', entity:'groups', keitaro_id:3},
  {kind:'conflict', ref:'camp-y', detail:KT_ID_TAKEN},
  {kind:'approximated', ref:'s1', detail:KT_ID_TAKEN, entity:'offers'},
  {kind:'skipped', ref:'o2', detail:KT_ID_TAKEN, entity:'offers'},
  {kind:'disabled', ref:'d1', detail:'stream off'}
];
const html = ktLossListHTML(losses, false, false);
ok((html.match(/data-ktover/g)||[]).length === 1, 'one button, only on the id-taken conflict with an entity: ' + html);
ok(html.includes('data-kind="offers" data-id="796"'), 'the button carries the entity and id');
ok(html.includes('>kt.over</button>'), 'the button label comes from tr');
const busy = ktLossListHTML(losses, false, true);
ok(/data-ktover[^>]* disabled/.test(busy), 'the button is disabled while a job runs');
ok(!/data-ktover[^>]* disabled/.test(html), 'the button is enabled when no job runs');
let called = 0;
globalThis.ktOverwrite = () => { called++; };
const btn = {attrs:{'data-ktover':''}, closest(sel){ return sel.split(',').some(p => p.trim() === '[data-ktover]') ? this : null; }};
KT_LOSS_OPEN = true;
ktLossClick({type:'click', target: btn});
ok(called === 1 && KT_LOSS_OPEN === true, 'a click on the button overwrites and does not toggle the list');
ktLossClick({type:'keydown', target: btn});
ok(called === 1, 'a key on the button is left to the button itself');
if (failed) { console.log(failed + ' check(s) failed'); process.exit(1); }
`

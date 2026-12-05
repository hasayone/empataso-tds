package admin

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hasayone/empataso-tds/internal/config"
)

// noStats is a statistics provider that fails the test by panicking on any call: the binding sync
// must read neither clicks nor conversions.
type noStats struct{ StatsProvider }

const (
	// linkTenant is the tenant key of the connection the rig saves.
	linkTenant = chkBase + "|" + chkTenant
	// linkNotion and linkConsole are the addresses the seeded records carry.
	linkNotion  = "https://notion.so/spindog"
	linkConsole = "https://play.google.com/console/u/0/developers/777"
)

// bind switches the integration and the campaign binding on, and replaces the statistics provider
// with noStats. It also lets the rig write groups.json.
func (r *checkerRig) bind() {
	r.t.Helper()
	r.enable()
	r.settings(map[string]any{"link_campaigns": true})
	r.s.cfg.Stats = noStats{}
	r.groupsEdited = true
}

// linked stores rec as the record of campaign id, linked to application app-1 of the saved connection.
// The record counts as read from the checker already (LinksReadAt), so a sync without refresh uses
// what the record holds and asks the checker nothing; a test of the first read seeds the record itself.
func (r *checkerRig) linked(id string, rec checkerApp) {
	r.t.Helper()
	rec.State, rec.AppID, rec.Tenant = checkerStLinked, "app-1", linkTenant
	if rec.LinksReadAt == "" {
		rec.LinksReadAt = "2026-12-01T00:00:00Z"
	}
	r.seedRecord(id, rec)
}

// group returns the stored campaign id.
func (r *checkerRig) group(id string) config.Group {
	r.t.Helper()
	list, err := r.groups.List(context.Background())
	if err != nil {
		r.t.Fatal(err)
	}
	g, ok := findGroup(list, id)
	if !ok {
		r.t.Fatalf("campaign %s is missing", id)
	}
	return g
}

// sync calls the binding sync of campaign id and returns the status and the decoded answer.
func (r *checkerRig) sync(id string) (int, checkerSyncView) {
	r.t.Helper()
	return r.syncWith(id, map[string]any{})
}

// syncRefresh is the sync button of a campaign: the sync that asks the checker for the application once.
func (r *checkerRig) syncRefresh(id string) (int, checkerSyncView) {
	r.t.Helper()
	return r.syncWith(id, map[string]any{"refresh": true})
}

// syncWith calls the sync of campaign id with body and returns the status and the decoded answer.
func (r *checkerRig) syncWith(id string, body map[string]any) (int, checkerSyncView) {
	r.t.Helper()
	code, raw := r.do(http.MethodPost, "/api/checker/apps/"+id+"/sync", body)
	var v checkerSyncView
	if code == http.StatusOK {
		if err := json.Unmarshal(raw, &v); err != nil {
			r.t.Fatalf("sync answer %s: %v", raw, err)
		}
	}
	return code, v
}

// putGroup saves g with PUT /api/groups/{id} and returns the status and the body.
func (r *checkerRig) putGroup(g config.Group) (int, string) {
	r.t.Helper()
	code, raw := r.do(http.MethodPut, "/api/groups/"+g.ID, g)
	return code, string(raw)
}

// TestCheckerLinkOffChangesNothing: with the binding off the sync writes nothing, asks the checker
// nothing, and groups.json stays byte for byte as it was (the rig fails the test otherwise).
func TestCheckerLinkOffChangesNothing(t *testing.T) {
	r := newCheckerRig(t, rigSpec{})
	r.enable()
	r.linked("promo", checkerApp{NotionURL: linkNotion, BundleID: "com.playcobra.fasterthink", ConsoleID: linkConsole})
	code, v := r.sync("promo")
	if code != http.StatusOK || v.Active || v.Reason != syncReasonOff || len(v.Changed) != 0 {
		t.Fatalf("sync with the binding off: %d %+v", code, v)
	}
	if r.fc.total() != 0 {
		t.Fatalf("the checker was called %d times", r.fc.total())
	}
}

// TestCheckerLinkWritesOnlyTheNotionURL: a linked application that has only a Notion address fills
// checker_1 and leaves checker_2 and checker_3 empty, keeps the user's custom_url, and neither
// the checker nor the statistics are called.
func TestCheckerLinkWritesOnlyTheNotionURL(t *testing.T) {
	r := newCheckerRig(t, rigSpec{})
	r.bind()
	mine := config.NamedURL{Name: "Mine", URL: "https://user.example/a"}
	r.setGroups([]config.Group{{ID: "promo", Num: 11381, Name: "Promo", CustomURL: mine}})
	r.linked("promo", checkerApp{NotionURL: linkNotion})
	code, v := r.sync("promo")
	if code != http.StatusOK || !v.Active || strings.Join(v.Changed, ",") != "checker_1,checker_4" {
		t.Fatalf("sync: %d %+v", code, v)
	}
	g := r.group("promo")
	if g.Checker1 != (config.NamedURL{Name: "Notion", URL: linkNotion}) || g.Checker2 != (config.NamedURL{}) || g.Checker3 != (config.NamedURL{}) {
		t.Fatalf("reserved links: %+v %+v %+v", g.Checker1, g.Checker2, g.Checker3)
	}
	if g.CustomURL != mine {
		t.Fatalf("custom_url was touched: %+v", g.CustomURL)
	}
	if r.fc.total() != 0 {
		t.Fatalf("the checker was called %d times", r.fc.total())
	}
	if code, v = r.sync("promo"); code != http.StatusOK || len(v.Changed) != 0 {
		t.Fatalf("a repeated sync wrote again: %d %+v", code, v)
	}
}

// TestCheckerLinkFillsAllThree: Notion, the Play page of the bundle and the console address fill the
// three reserved links, each under its own name (Notion, Google Play, the developer); a console id that
// is no address is looked up once in the console list. A console without a developer name keeps the
// default label and never takes the bundle.
func TestCheckerLinkFillsAllThree(t *testing.T) {
	r := newCheckerRig(t, rigSpec{})
	r.bind()
	r.linked("promo", checkerApp{NotionURL: linkNotion, BundleID: "com.playcobra.fasterthink", ConsoleID: linkConsole, ConsoleName: "Tara Studio"})
	if code, v := r.sync("promo"); code != http.StatusOK || strings.Join(v.Changed, ",") != "checker_1,checker_2,checker_3,checker_4" {
		t.Fatalf("sync: %d %+v", code, v)
	}
	g := r.group("promo")
	want := [3]config.NamedURL{
		{Name: "Notion", URL: linkNotion},
		{Name: "Google Play", URL: "https://play.google.com/store/apps/details?id=com.playcobra.fasterthink"},
		{Name: "Tara Studio", URL: linkConsole},
	}
	if got := [3]config.NamedURL{g.Checker1, g.Checker2, g.Checker3}; got != want {
		t.Fatalf("reserved links %+v, want %+v", got, want)
	}
	if r.fc.total() != 0 {
		t.Fatalf("a console that already is an address needs no request, got %d", r.fc.total())
	}
	r.linked("betclic", checkerApp{ConsoleID: "dev-1"})
	if code, v := r.sync("betclic"); code != http.StatusOK || strings.Join(v.Changed, ",") != "checker_4" {
		t.Fatalf("console without an address: %d %+v", code, v)
	}
	if r.fc.count("GET", "/api/consoles") != 1 {
		t.Fatalf("the console list was read %d times", r.fc.count("GET", "/api/consoles"))
	}
}

// TestCheckerLinkIgnoresUnlinkedRecords: a record that is queued, or bound to another connection,
// is not an application of the campaign and nothing is written.
func TestCheckerLinkIgnoresUnlinkedRecords(t *testing.T) {
	r := newCheckerRig(t, rigSpec{})
	r.bind()
	r.seedRecord("promo", checkerApp{State: checkerStQueued, NotionURL: linkNotion, Tenant: linkTenant})
	r.seedRecord("betclic", checkerApp{State: checkerStLinked, AppID: "app-9", Tenant: "https://other.checkmy.store|t2", NotionURL: linkNotion})
	for _, id := range []string{"promo", "betclic", "plain"} {
		if code, v := r.sync(id); code != http.StatusOK || len(v.Changed) != 0 {
			t.Fatalf("sync %s: %d %+v", id, code, v)
		}
	}
	if code, _ := r.sync("nowhere"); code != http.StatusNotFound {
		t.Fatalf("unknown campaign: %d", code)
	}
}

// TestCheckerLinkRefusesManualWrites: while the binding is on a different pair in checker_* is 400,
// an empty one keeps the stored pair, an unchanged one passes together with an edit of custom_url, and
// no new campaign may bring a pair of its own.
func TestCheckerLinkRefusesManualWrites(t *testing.T) {
	r := newCheckerRig(t, rigSpec{})
	r.bind()
	r.linked("promo", checkerApp{NotionURL: linkNotion})
	if code, _ := r.sync("promo"); code != http.StatusOK {
		t.Fatalf("sync %d", code)
	}
	base := r.group("promo")
	forged := base
	forged.Checker1 = config.NamedURL{Name: "Notion", URL: "https://evil.example/n"}
	if code, body := r.putGroup(forged); code != http.StatusBadRequest || !strings.Contains(body, "checker_1") {
		t.Fatalf("forged address: %d %s", code, body)
	}
	renamed := base
	renamed.Checker1.Name = "Mine"
	if code, _ := r.putGroup(renamed); code != http.StatusBadRequest {
		t.Fatalf("renamed link: %d", code)
	}
	extra := base
	extra.Checker2 = config.NamedURL{Name: "Google Play", URL: "https://evil.example/a"}
	if code, body := r.putGroup(extra); code != http.StatusBadRequest || !strings.Contains(body, "checker_2") {
		t.Fatalf("manual checker_2: %d %s", code, body)
	}
	if code, _ := r.putGroup(config.Group{ID: "fresh1", Name: "New", Checker3: config.NamedURL{Name: "Google Play Console", URL: "https://evil.example/c"}}); code != http.StatusBadRequest {
		t.Fatalf("new campaign with a reserved link: %d", code)
	}
	if got := r.group("promo"); got.Checker1 != base.Checker1 || got.Checker2 != (config.NamedURL{}) {
		t.Fatalf("a refused write changed the campaign: %+v", got)
	}
	wiped := base
	wiped.Checker1 = config.NamedURL{}
	if code, body := r.putGroup(wiped); code != http.StatusOK {
		t.Fatalf("a body without the pair: %d %s", code, body)
	}
	if got := r.group("promo"); got.Checker1 != base.Checker1 {
		t.Fatalf("the stored pair was erased: %+v", got.Checker1)
	}
	edit := base
	edit.CustomURL = config.NamedURL{Name: "Mine", URL: "https://user.example/a"}
	if code, body := r.putGroup(edit); code != http.StatusOK {
		t.Fatalf("custom_url edit: %d %s", code, body)
	}
	if got := r.group("promo"); got.CustomURL != edit.CustomURL || got.Checker1 != base.Checker1 {
		t.Fatalf("after the edit: %+v", got)
	}
}

// TestCheckerLinkOffUnlocksAndKeepsValues: when the binding is switched off the pairs stay, can be
// edited by hand, and the sync no longer overwrites them.
func TestCheckerLinkOffUnlocksAndKeepsValues(t *testing.T) {
	r := newCheckerRig(t, rigSpec{})
	r.bind()
	r.linked("promo", checkerApp{NotionURL: linkNotion})
	if code, _ := r.sync("promo"); code != http.StatusOK {
		t.Fatalf("sync %d", code)
	}
	r.settings(map[string]any{"link_campaigns": false})
	g := r.group("promo")
	if g.Checker1.URL != linkNotion {
		t.Fatalf("switching off erased the value: %+v", g.Checker1)
	}
	g.Checker1 = config.NamedURL{Name: "My notion", URL: "https://my.example/n"}
	if code, body := r.putGroup(g); code != http.StatusOK {
		t.Fatalf("manual edit with the binding off: %d %s", code, body)
	}
	code, v := r.sync("promo")
	if code != http.StatusOK || v.Active || v.Reason != syncReasonOff || len(v.Changed) != 0 {
		t.Fatalf("sync with the binding off: %d %+v", code, v)
	}
	if got := r.group("promo").Checker1; got.Name != "My notion" || got.URL != "https://my.example/n" {
		t.Fatalf("the sync overwrote the manual pair: %+v", got)
	}
}

// TestReservedLinksAreMacroGuarded: the name and the address of every reserved link go through the
// hidden-macro guard like custom_url.
func TestReservedLinksAreMacroGuarded(t *testing.T) {
	v := viewer{hidden: expandHidden([]string{"ip"})}
	for i := range len(config.ReservedLinkNames) {
		for _, bad := range []config.NamedURL{{Name: "n", URL: "https://x.example/?q=[IP]"}, {Name: "[IP]", URL: "https://x.example/"}} {
			var g config.Group
			*g.ReservedLinkSlots()[i] = bad
			if hiddenMacroUse(v, g, nil) == "" {
				t.Errorf("%s %+v passes the guard", config.ReservedLinkKey(i), bad)
			}
		}
	}
}

// TestReservedLinkKeys: the keys and the labels of the four reserved links are fixed.
func TestReservedLinkKeys(t *testing.T) {
	var keys, names []string
	for i := range len(config.ReservedLinkNames) {
		keys = append(keys, config.ReservedLinkKey(i))
		names = append(names, config.ReservedLinkNames[i])
	}
	if strings.Join(keys, ",") != "checker_1,checker_2,checker_3,checker_4" || strings.Join(names, ",") != "Notion,Google Play,Google Play Console,Чекер" {
		t.Fatalf("keys %v names %v", keys, names)
	}
	for _, key := range keys {
		if slot, custom := customLinkSlot(key); slot != 0 || custom {
			t.Errorf("%s is read as a custom_url slot", key)
		}
	}
}

// waitPass waits until the pass over the campaigns ends and returns its progress.
func (r *checkerRig) waitPass() checkerPassView {
	r.t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		if v := r.s.checker.pass.snapshot(); !v.Running {
			return v
		}
		if time.Now().After(deadline) {
			r.t.Fatal("the pass did not end")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// TestCheckerLinkButtonWritesOnlyFilled: the sync button asks the checker once, writes the Notion and
// Google Play links that the record has and leaves the empty console link empty; custom_url stays.
func TestCheckerLinkButtonWritesOnlyFilled(t *testing.T) {
	r := newCheckerRig(t, rigSpec{})
	r.bind()
	mine := config.NamedURL{Name: "Mine", URL: "https://user.example/a"}
	list := defaultCheckerGroups()
	list[0].CustomURL = mine
	r.setGroups(list)
	r.fc.apps = []fcApp{{ID: "app-1", Bundle: "com.playcobra.fasterthink", Status: "store_watch"}}
	r.linked("promo", checkerApp{NotionURL: linkNotion, BundleID: "com.playcobra.fasterthink"})
	code, v := r.syncRefresh("promo")
	if code != http.StatusOK || !v.Active || v.Reason != "" || strings.Join(v.Changed, ",") != "checker_1,checker_2,checker_4" {
		t.Fatalf("button: %d %+v", code, v)
	}
	g := r.group("promo")
	if g.Checker1.URL != linkNotion || g.Checker2.URL != "https://play.google.com/store/apps/details?id=com.playcobra.fasterthink" || g.Checker3 != (config.NamedURL{}) {
		t.Fatalf("reserved links: %+v %+v %+v", g.Checker1, g.Checker2, g.Checker3)
	}
	if g.CustomURL != mine {
		t.Fatalf("custom_url was touched: %+v", g.CustomURL)
	}
	if r.fc.total() != 1 || r.fc.count("GET", "/api/apps/app-1") != 1 {
		t.Fatalf("one request for the campaign expected, got %d", r.fc.total())
	}
}

// TestCheckerLinkButtonExplainsWhyNot: the button writes nothing and names the reason when the
// application is gone from the checker, the binding is off or the checker is not connected.
func TestCheckerLinkButtonExplainsWhyNot(t *testing.T) {
	r := newCheckerRig(t, rigSpec{})
	r.bind()
	r.linked("promo", checkerApp{NotionURL: linkNotion})
	if code, v := r.syncRefresh("promo"); code != http.StatusOK || v.Reason != syncReasonNoApp || len(v.Changed) != 0 {
		t.Fatalf("application gone: %d %+v", code, v)
	}
	if code, v := r.syncRefresh("plain"); code != http.StatusOK || v.Reason != syncReasonNoApp {
		t.Fatalf("campaign without a record: %d %+v", code, v)
	}
	r.settings(map[string]any{"link_campaigns": false})
	if code, v := r.syncRefresh("promo"); code != http.StatusOK || v.Reason != syncReasonOff || v.Active {
		t.Fatalf("binding off: %d %+v", code, v)
	}
	r.settings(map[string]any{"link_campaigns": true, "enabled": false})
	if code, v := r.syncRefresh("promo"); code != http.StatusOK || v.Reason != syncReasonNotConnected || v.Active {
		t.Fatalf("not connected: %d %+v", code, v)
	}
	if got := r.group("promo"); got.Checker1 != (config.NamedURL{}) {
		t.Fatalf("something was written: %+v", got.Checker1)
	}
	if r.fc.count("GET", "/api/apps/app-1") != 1 {
		t.Fatalf("only the first call may ask the checker, got %d", r.fc.count("GET", "/api/apps/app-1"))
	}
}

// TestCheckerPassFillsOnlyFilled: the pass over the campaigns finds applications by the record or by the
// bundle, writes only the links that have a value, keeps custom_url, and neither reads clicks or
// conversions nor searches a campaign that has no bundle.
func TestCheckerPassFillsOnlyFilled(t *testing.T) {
	r := newCheckerRig(t, rigSpec{})
	r.bind()
	mine := config.NamedURL{Name: "Mine", URL: "https://user.example/a"}
	list := defaultCheckerGroups()
	list[0].CustomURL = mine
	r.setGroups(list)
	r.fc.apps = []fcApp{{ID: "app-7", Bundle: "com.playcobra.fasterthink", Status: "store_watch"}}
	r.linked("betclic", checkerApp{NotionURL: linkNotion, BundleID: "com.findgamestore.findpairapp"})
	code, raw := r.do(http.MethodPost, "/api/checker/sync", map[string]any{})
	if code != http.StatusAccepted {
		t.Fatalf("start: %d %s", code, raw)
	}
	v := r.waitPass()
	if v.Total != 4 || v.Checked != 4 || v.Matched != 2 || v.Written != 5 || v.Skipped != 2 || v.Failed != 0 || v.Error != "" || v.FinishedAt == "" {
		t.Fatalf("progress %+v", v)
	}
	promo, betclic := r.group("promo"), r.group("betclic")
	if promo.Checker1 != (config.NamedURL{}) || promo.Checker3 != (config.NamedURL{}) || promo.Checker2.URL != "https://play.google.com/store/apps/details?id=com.playcobra.fasterthink" {
		t.Fatalf("promo links: %+v %+v %+v", promo.Checker1, promo.Checker2, promo.Checker3)
	}
	if promo.CustomURL != mine {
		t.Fatalf("custom_url was touched: %+v", promo.CustomURL)
	}
	if betclic.Checker1.URL != linkNotion || betclic.Checker2.URL == "" || betclic.Checker3 != (config.NamedURL{}) {
		t.Fatalf("betclic links: %+v %+v %+v", betclic.Checker1, betclic.Checker2, betclic.Checker3)
	}
	if rec, ok := r.rec("promo"); !ok || rec.State != checkerStLinked || rec.AppID != "app-7" || rec.Tenant != linkTenant {
		t.Fatalf("promo record: %+v %v", rec, ok)
	}
	if n := r.fc.count("GET", "/api/apps"); n != 2 {
		t.Fatalf("the checker was searched %d times, want 2 (promo and under)", n)
	}
	if r.fc.count("GET", "/api/consoles") != 0 {
		t.Fatal("no record has a console")
	}
}

// TestCheckerPassSingleFlight: a second start while a pass is going is 409 and starts nothing; a start
// with the binding off is 409 and starts nothing either.
func TestCheckerPassSingleFlight(t *testing.T) {
	r := newCheckerRig(t, rigSpec{})
	r.bind()
	entered, release := make(chan struct{}), make(chan struct{})
	var once, free sync.Once
	r.fc.onList = func() {
		once.Do(func() { close(entered) })
		<-release
	}
	t.Cleanup(func() { free.Do(func() { close(release) }) })
	if code, raw := r.do(http.MethodPost, "/api/checker/sync", map[string]any{}); code != http.StatusAccepted {
		t.Fatalf("first start: %d %s", code, raw)
	}
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the pass never reached the checker")
	}
	if code, raw := r.do(http.MethodPost, "/api/checker/sync", map[string]any{}); code != http.StatusConflict || !strings.Contains(string(raw), msgPassRunning) {
		t.Fatalf("second start: %d %s", code, raw)
	}
	if code, raw := r.do(http.MethodGet, "/api/checker/sync", nil); code != http.StatusOK || !strings.Contains(string(raw), `"running":true`) {
		t.Fatalf("progress: %d %s", code, raw)
	}
	free.Do(func() { close(release) })
	if v := r.waitPass(); v.Checked != 4 || v.Failed != 0 {
		t.Fatalf("progress %+v", v)
	}
	if n := r.fc.count("GET", "/api/apps"); n != 3 {
		t.Fatalf("one pass searches 3 bundles, the checker saw %d searches", n)
	}
	r.settings(map[string]any{"link_campaigns": false})
	before := r.fc.total()
	if code, raw := r.do(http.MethodPost, "/api/checker/sync", map[string]any{}); code != http.StatusConflict || !strings.Contains(string(raw), msgPassOff) {
		t.Fatalf("start with the binding off: %d %s", code, raw)
	}
	if r.s.checker.pass.snapshot().Running || r.fc.total() != before {
		t.Fatal("a refused start did work")
	}
}
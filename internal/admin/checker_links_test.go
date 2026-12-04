package admin

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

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
func (r *checkerRig) linked(id string, rec checkerApp) {
	r.t.Helper()
	rec.State, rec.AppID, rec.Tenant = checkerStLinked, "app-1", linkTenant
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
	code, raw := r.do(http.MethodPost, "/api/checker/apps/"+id+"/sync", map[string]any{})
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
	if code != http.StatusOK || v.Active || len(v.Changed) != 0 {
		t.Fatalf("sync with the binding off: %d %+v", code, v)
	}
	if r.fc.total() != 0 {
		t.Fatalf("the checker was called %d times", r.fc.total())
	}
}

// TestCheckerLinkWritesOnlyTheNotionURL: a linked application that has only a Notion address fills
// change_me_1 and leaves change_me_2 and change_me_3 empty, keeps the user's custom_url, and neither
// the checker nor the statistics are called.
func TestCheckerLinkWritesOnlyTheNotionURL(t *testing.T) {
	r := newCheckerRig(t, rigSpec{})
	r.bind()
	mine := config.NamedURL{Name: "Mine", URL: "https://user.example/a"}
	r.setGroups([]config.Group{{ID: "promo", Num: 11381, Name: "Promo", CustomURL: mine}})
	r.linked("promo", checkerApp{NotionURL: linkNotion})
	code, v := r.sync("promo")
	if code != http.StatusOK || !v.Active || strings.Join(v.Changed, ",") != "change_me_1" {
		t.Fatalf("sync: %d %+v", code, v)
	}
	g := r.group("promo")
	if g.ChangeMe1 != (config.NamedURL{Name: "Notion URL", URL: linkNotion}) || g.ChangeMe2 != (config.NamedURL{}) || g.ChangeMe3 != (config.NamedURL{}) {
		t.Fatalf("reserved links: %+v %+v %+v", g.ChangeMe1, g.ChangeMe2, g.ChangeMe3)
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
// three reserved links; a console id that is no address is looked up once in the console list.
func TestCheckerLinkFillsAllThree(t *testing.T) {
	r := newCheckerRig(t, rigSpec{})
	r.bind()
	r.linked("promo", checkerApp{NotionURL: linkNotion, BundleID: "com.playcobra.fasterthink", ConsoleID: linkConsole})
	if code, v := r.sync("promo"); code != http.StatusOK || strings.Join(v.Changed, ",") != "change_me_1,change_me_2,change_me_3" {
		t.Fatalf("sync: %d %+v", code, v)
	}
	g := r.group("promo")
	want := [3]config.NamedURL{
		{Name: "Notion URL", URL: linkNotion},
		{Name: "App URL", URL: "https://play.google.com/store/apps/details?id=com.playcobra.fasterthink"},
		{Name: "Console URL", URL: linkConsole},
	}
	if got := [3]config.NamedURL{g.ChangeMe1, g.ChangeMe2, g.ChangeMe3}; got != want {
		t.Fatalf("reserved links %+v, want %+v", got, want)
	}
	if r.fc.total() != 0 {
		t.Fatalf("a console that already is an address needs no request, got %d", r.fc.total())
	}
	r.linked("betclic", checkerApp{ConsoleID: "dev-1"})
	if code, v := r.sync("betclic"); code != http.StatusOK || len(v.Changed) != 0 {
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

// TestCheckerLinkRefusesManualWrites: while the binding is on a different pair in change_me_* is 400,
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
	forged.ChangeMe1 = config.NamedURL{Name: "Notion URL", URL: "https://evil.example/n"}
	if code, body := r.putGroup(forged); code != http.StatusBadRequest || !strings.Contains(body, "change_me_1") {
		t.Fatalf("forged address: %d %s", code, body)
	}
	renamed := base
	renamed.ChangeMe1.Name = "Mine"
	if code, _ := r.putGroup(renamed); code != http.StatusBadRequest {
		t.Fatalf("renamed link: %d", code)
	}
	extra := base
	extra.ChangeMe2 = config.NamedURL{Name: "App URL", URL: "https://evil.example/a"}
	if code, body := r.putGroup(extra); code != http.StatusBadRequest || !strings.Contains(body, "change_me_2") {
		t.Fatalf("manual change_me_2: %d %s", code, body)
	}
	if code, _ := r.putGroup(config.Group{ID: "fresh1", Name: "New", ChangeMe3: config.NamedURL{Name: "Console URL", URL: "https://evil.example/c"}}); code != http.StatusBadRequest {
		t.Fatalf("new campaign with a reserved link: %d", code)
	}
	if got := r.group("promo"); got.ChangeMe1 != base.ChangeMe1 || got.ChangeMe2 != (config.NamedURL{}) {
		t.Fatalf("a refused write changed the campaign: %+v", got)
	}
	wiped := base
	wiped.ChangeMe1 = config.NamedURL{}
	if code, body := r.putGroup(wiped); code != http.StatusOK {
		t.Fatalf("a body without the pair: %d %s", code, body)
	}
	if got := r.group("promo"); got.ChangeMe1 != base.ChangeMe1 {
		t.Fatalf("the stored pair was erased: %+v", got.ChangeMe1)
	}
	edit := base
	edit.CustomURL = config.NamedURL{Name: "Mine", URL: "https://user.example/a"}
	if code, body := r.putGroup(edit); code != http.StatusOK {
		t.Fatalf("custom_url edit: %d %s", code, body)
	}
	if got := r.group("promo"); got.CustomURL != edit.CustomURL || got.ChangeMe1 != base.ChangeMe1 {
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
	if g.ChangeMe1.URL != linkNotion {
		t.Fatalf("switching off erased the value: %+v", g.ChangeMe1)
	}
	g.ChangeMe1 = config.NamedURL{Name: "My notion", URL: "https://my.example/n"}
	if code, body := r.putGroup(g); code != http.StatusOK {
		t.Fatalf("manual edit with the binding off: %d %s", code, body)
	}
	code, v := r.sync("promo")
	if code != http.StatusOK || v.Active || len(v.Changed) != 0 {
		t.Fatalf("sync with the binding off: %d %+v", code, v)
	}
	if got := r.group("promo").ChangeMe1; got.Name != "My notion" || got.URL != "https://my.example/n" {
		t.Fatalf("the sync overwrote the manual pair: %+v", got)
	}
}

// TestReservedLinksAreMacroGuarded: the name and the address of every reserved link go through the
// hidden-macro guard like custom_url.
func TestReservedLinksAreMacroGuarded(t *testing.T) {
	v := viewer{hidden: expandHidden([]string{"ip"})}
	for i := range 3 {
		for _, bad := range []config.NamedURL{{Name: "n", URL: "https://x.example/?q=[IP]"}, {Name: "[IP]", URL: "https://x.example/"}} {
			var g config.Group
			*g.ReservedLinkSlots()[i] = bad
			if hiddenMacroUse(v, g, nil) == "" {
				t.Errorf("%s %+v passes the guard", config.ReservedLinkKey(i), bad)
			}
		}
	}
}

// TestReservedLinkKeys: the keys and the labels of the three reserved links are fixed.
func TestReservedLinkKeys(t *testing.T) {
	var keys, names []string
	for i := range 3 {
		keys = append(keys, config.ReservedLinkKey(i))
		names = append(names, config.ReservedLinkNames[i])
	}
	if strings.Join(keys, ",") != "change_me_1,change_me_2,change_me_3" || strings.Join(names, ",") != "Notion URL,App URL,Console URL" {
		t.Fatalf("keys %v names %v", keys, names)
	}
	for _, key := range keys {
		if slot, custom := customLinkSlot(key); slot != 0 || custom {
			t.Errorf("%s is read as a custom_url slot", key)
		}
	}
}

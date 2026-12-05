package admin

import (
	"net/http"
	"strings"
	"testing"

	"github.com/hasayone/empataso-tds/internal/config"
)

const (
	// taraBundle, taraPlay, taraNotion and taraDevURL are the fictional store, Notion and developer
	// addresses of the application the find tests give to the fake checker.
	taraBundle = "com.example.taragame"
	taraPlay   = "https://play.google.com/store/apps/details?id=" + taraBundle
	taraNotion = "https://www.notion.so/tara-page-1"
	taraDevURL = "https://play.google.com/store/apps/developer?id=TARADEV"
	// taraDevName is the developer name the fake checker answers for the application.
	taraDevName = "La boutique de Tara"
)

// taraApp is an application of the fake checker with every field the sync reads.
func taraApp() fcApp {
	return fcApp{
		ID: "app-7", Bundle: taraBundle, Status: "store_watch",
		Play: taraPlay, Notion: taraNotion, Keitaro: "https://keitaro.example/admin/#!/campaigns/12604",
		DevName: taraDevName, DevURL: taraDevURL,
	}
}

// taraGroup is the campaign of taraApp: the bundle is in its name and in its own custom_url links,
// the way a Keitaro import writes it, and no reserved link is filled.
func taraGroup() config.Group {
	return config.Group{
		ID: "tara1", Num: 12604, Name: "⚡️ Win - Win - " + taraBundle,
		CustomURL:  config.NamedURL{Name: "Bundle ID", URL: taraPlay},
		CustomURL2: config.NamedURL{Name: "Bundle ID2", URL: taraPlay + "&hl=en"},
	}
}

// wantTara is the three reserved links the sync writes for taraApp.
func wantTara() [3]config.NamedURL {
	return [3]config.NamedURL{
		{Name: "Notion", URL: taraNotion},
		{Name: "Google Play", URL: taraPlay},
		{Name: taraDevName, URL: taraDevURL},
	}
}

// reserved returns the Notion, store and developer links of g in slot order.
func reserved(g config.Group) [3]config.NamedURL {
	return [3]config.NamedURL{g.Checker1, g.Checker2, g.Checker3}
}

// first3 returns the Notion, store and developer pairs of the four values the sync builds.
func first3(v [4]config.NamedURL) [3]config.NamedURL {
	return [3]config.NamedURL{v[0], v[1], v[2]}
}

// TestCheckerSyncFindsAppByCampaignBundle: a campaign whose record is only a draft with no bundle is
// tied to the checker application found by the bundle in its name; the store, Notion and console pairs
// each take their own name and address from the application, the bundle is in none of Notion and the
// console, the record becomes linked and custom_url… stays as the user had it.
func TestCheckerSyncFindsAppByCampaignBundle(t *testing.T) {
	r := newCheckerRig(t, rigSpec{})
	r.bind()
	r.setGroups([]config.Group{taraGroup()})
	r.fc.apps = []fcApp{taraApp()}
	r.seedRecord("tara1", checkerApp{State: checkerStDraft, Keyword: "Win"})
	code, v := r.syncRefresh("tara1")
	if code != http.StatusOK || !v.Active || v.Reason != "" || strings.Join(v.Changed, ",") != "checker_1,checker_2,checker_3,checker_4" {
		t.Fatalf("sync: %d %+v", code, v)
	}
	g := r.group("tara1")
	if got := reserved(g); got != wantTara() {
		t.Fatalf("reserved links %+v, want %+v", got, wantTara())
	}
	if g.CustomURL != taraGroup().CustomURL || g.CustomURL2 != taraGroup().CustomURL2 {
		t.Fatalf("custom_url was touched: %+v %+v", g.CustomURL, g.CustomURL2)
	}
	rec, ok := r.rec("tara1")
	if !ok || rec.State != checkerStLinked || rec.AppID != "app-7" || rec.BundleID != taraBundle || rec.Tenant != linkTenant || rec.LinksReadAt == "" {
		t.Fatalf("record: %+v %v", rec, ok)
	}
	list := r.fc.requests("GET", "/api/apps")
	if len(list) != 1 || list[0].Query.Get("bundle_id") != taraBundle {
		t.Fatalf("the checker must be searched once by the bundle, got %+v", list)
	}
	if r.fc.count("GET", "/api/consoles") != 0 {
		t.Fatal("the console comes with the application, no console list is read")
	}
}

// TestCheckerSyncOverwritesBundleInNotionAndConsole: a bundle that an earlier sync left in the
// Notion and console slots (and the old labels) is replaced by the real Notion and developer pages,
// again after a second wrong write, with no further request to the checker; custom_url… is not touched.
func TestCheckerSyncOverwritesBundleInNotionAndConsole(t *testing.T) {
	r := newCheckerRig(t, rigSpec{})
	r.bind()
	g := taraGroup()
	g.Checker1 = config.NamedURL{Name: "Notion URL", URL: taraPlay}
	g.Checker2 = config.NamedURL{Name: "Bundle ID", URL: taraPlay}
	g.Checker3 = config.NamedURL{Name: "Console URL", URL: taraPlay}
	r.setGroups([]config.Group{g})
	r.fc.apps = []fcApp{taraApp()}
	r.seedRecord("tara1", checkerApp{State: checkerStLinked, AppID: "app-7", Tenant: linkTenant, BundleID: taraBundle})
	code, v := r.sync("tara1")
	if code != http.StatusOK || strings.Join(v.Changed, ",") != "checker_1,checker_2,checker_3,checker_4" {
		t.Fatalf("first sync: %d %+v", code, v)
	}
	if got := reserved(r.group("tara1")); got != wantTara() {
		t.Fatalf("reserved links %+v, want %+v", got, wantTara())
	}
	if r.fc.count("GET", "/api/apps/app-7") != 1 {
		t.Fatalf("the first read asks the checker once, got %d", r.fc.count("GET", "/api/apps/app-7"))
	}
	again := r.group("tara1")
	again.Checker1 = config.NamedURL{Name: "Notion URL", URL: taraPlay}
	again.Checker3 = config.NamedURL{Name: "Console URL", URL: taraPlay}
	r.setGroups([]config.Group{again})
	before := r.fc.total()
	code, v = r.sync("tara1")
	if code != http.StatusOK || strings.Join(v.Changed, ",") != "checker_1,checker_3" {
		t.Fatalf("second sync: %d %+v", code, v)
	}
	got := r.group("tara1")
	if reserved(got) != wantTara() {
		t.Fatalf("reserved links %+v, want %+v", reserved(got), wantTara())
	}
	if got.CustomURL != taraGroup().CustomURL || got.CustomURL2 != taraGroup().CustomURL2 {
		t.Fatalf("custom_url was touched: %+v %+v", got.CustomURL, got.CustomURL2)
	}
	if r.fc.total() != before {
		t.Fatalf("the second sync asked the checker %d more times", r.fc.total()-before)
	}
}

// TestCheckerSyncKeepsSlotWithoutValue: an application that has no Notion page and no developer
// gives nothing to those slots; what they hold stays, and the bundle fills neither. The store link
// is the Google Play page of the bundle when the checker sends no store address. The application card is\r\n// the only other link written.
func TestCheckerSyncKeepsSlotWithoutValue(t *testing.T) {
	r := newCheckerRig(t, rigSpec{})
	r.bind()
	g := taraGroup()
	g.Checker1 = config.NamedURL{Name: "Mine", URL: "https://other.example/n"}
	g.Checker3 = config.NamedURL{Name: "Dev", URL: "https://other.example/d"}
	r.setGroups([]config.Group{g})
	bare := taraApp()
	bare.Play, bare.Notion, bare.DevName, bare.DevURL = "", "", "", ""
	r.fc.apps = []fcApp{bare}
	r.seedRecord("tara1", checkerApp{State: checkerStLinked, AppID: "app-7", Tenant: linkTenant})
	code, v := r.syncRefresh("tara1")
	if code != http.StatusOK || strings.Join(v.Changed, ",") != "checker_2,checker_4" {
		t.Fatalf("sync: %d %+v", code, v)
	}
	got := r.group("tara1")
	if got.Checker1 != g.Checker1 || got.Checker3 != g.Checker3 {
		t.Fatalf("a slot without a value was changed: %+v %+v", got.Checker1, got.Checker3)
	}
	if got.Checker2 != (config.NamedURL{Name: "Google Play", URL: taraPlay}) {
		t.Fatalf("store link %+v", got.Checker2)
	}
}

// TestCheckerSyncFindsAppByLinkIDAndKeitaro: with no bundle in the name, the application is found by
// the Google Play link in custom_url, by an application id in the notes, and by the Keitaro link of
// the application that ends in the number of the campaign.
func TestCheckerSyncFindsAppByLinkIDAndKeitaro(t *testing.T) {
	const appID = "11111111-2222-4333-8444-555555555555"
	r := newCheckerRig(t, rigSpec{})
	r.bind()
	r.setGroups([]config.Group{
		{ID: "byplay", Num: 1, Name: "Plain one", CustomURL: config.NamedURL{Name: "Store", URL: "https://play.google.com/store/apps/details?id=com.example.byplay&hl=en"}},
		{ID: "byid", Num: 2, Name: "Plain two", Notes: "app page https://checker.example/apps/" + appID},
		{ID: "bykeitaro", Num: 555, Name: "Plain three"},
	})
	r.fc.apps = []fcApp{
		{ID: "app-1", Bundle: "com.example.byplay", Status: "store_watch"},
		{ID: appID, Bundle: "com.example.byid", Status: "store_watch"},
		{ID: "app-3", Bundle: "com.example.bykeitaro", Status: "store_watch", Keitaro: "https://keitaro.example/admin/#!/campaigns/555"},
	}
	for id, app := range map[string]string{"byplay": "app-1", "byid": appID, "bykeitaro": "app-3"} {
		code, v := r.syncRefresh(id)
		if code != http.StatusOK || v.Reason != "" || len(v.Changed) == 0 {
			t.Fatalf("%s: %d %+v", id, code, v)
		}
		if rec, ok := r.rec(id); !ok || rec.State != checkerStLinked || rec.AppID != app {
			t.Fatalf("%s record: %+v %v", id, rec, ok)
		}
	}
}

// TestCheckerSyncAutomaticSearchIsThrottled: the sync on entry searches a campaign that has no
// application once per ten minutes; the button searches again at once and a campaign with a
// linked application is not searched at all.
func TestCheckerSyncAutomaticSearchIsThrottled(t *testing.T) {
	r := newCheckerRig(t, rigSpec{})
	r.bind()
	r.setGroups([]config.Group{{ID: "lost", Num: 9, Name: "Nothing here"}})
	for range 2 {
		if code, v := r.sync("lost"); code != http.StatusOK || v.Reason != syncReasonNoApp {
			t.Fatalf("entry sync: %d %+v", code, v)
		}
	}
	first := r.fc.count("GET", "/api/apps")
	if first != 2 {
		t.Fatalf("the first entry searches the id and the number once, got %d requests", first)
	}
	if code, v := r.syncRefresh("lost"); code != http.StatusOK || v.Reason != syncReasonNoApp {
		t.Fatalf("button: %d %+v", code, v)
	}
	if got := r.fc.count("GET", "/api/apps"); got != 2*first {
		t.Fatalf("the button must search again, got %d requests", got)
	}
	r.clock.Sleep(nil, checkerLookupGap)
	r.sync("lost")
	if got := r.fc.count("GET", "/api/apps"); got != 3*first {
		t.Fatalf("after the pause the entry searches again, got %d requests", got)
	}
}

// TestCheckerReservedValues: every slot gets its own name and address; an address that is empty or not
// http(s) leaves the pair empty; the console takes its address and name from the console list entry
// only while the record has none; an Apple store page is named after the store.
func TestCheckerReservedValues(t *testing.T) {
	full := checkerReservedValues(checkerApp{BundleID: taraBundle, NotionURL: taraNotion, PlayStoreURL: taraPlay, ConsoleName: taraDevName, ConsoleURL: taraDevURL}, checkerConsole{}, "")
	if first3(full) != wantTara() || full[3] != (config.NamedURL{}) {
		t.Fatalf("full record: %+v", full)
	}
	bundleOnly := checkerReservedValues(checkerApp{BundleID: taraBundle}, checkerConsole{}, "")
	if bundleOnly[0] != (config.NamedURL{}) || bundleOnly[2] != (config.NamedURL{}) || bundleOnly[1].URL != taraPlay {
		t.Fatalf("the bundle fills only the store link: %+v", bundleOnly)
	}
	list := checkerReservedValues(checkerApp{}, checkerConsole{Name: "From list", URL: taraDevURL}, "")
	if list[2] != (config.NamedURL{Name: "From list", URL: taraDevURL}) {
		t.Fatalf("console list entry: %+v", list[2])
	}
	unnamed := checkerReservedValues(checkerApp{ConsoleURL: taraDevURL}, checkerConsole{}, "")
	if unnamed[2] != (config.NamedURL{Name: "Google Play Console", URL: taraDevURL}) {
		t.Fatalf("console without a developer name: %+v", unnamed[2])
	}
	bad := checkerReservedValues(checkerApp{NotionURL: "javascript:alert(1)", PlayStoreURL: "ftp://x", ConsoleURL: "not an address"}, checkerConsole{}, "javascript:alert(1)")
	if bad != [4]config.NamedURL{} {
		t.Fatalf("non-http addresses were written: %+v", bad)
	}
	if got := checkerStoreName("https://apps.apple.com/app/id1"); got != "App Store" {
		t.Fatalf("apple store name %q", got)
	}
}

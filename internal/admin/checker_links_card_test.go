package admin

import (
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/hasayone/empataso-tds/internal/config"
)

// TestCheckerAppPageURL: the card of the application is the app_url template with {id} replaced,
// or the application page of the connected checker when there is no template; it is empty without
// an id and without an address to build it from.
func TestCheckerAppPageURL(t *testing.T) {
	cases := []struct {
		name string
		set  checkerSettings
		id   string
		want string
	}{
		{"template", checkerSettings{BaseURL: chkBase, AppURL: "https://tpl.example/campaign/{id}/view"}, "a b", "https://tpl.example/campaign/a%20b/view"},
		{"base", checkerSettings{BaseURL: chkBase + "/"}, "app-1", chkBase + "/apps/app-1"},
		{"no id", checkerSettings{BaseURL: chkBase}, " ", ""},
		{"no address", checkerSettings{}, "app-1", ""},
	}
	for _, c := range cases {
		if got := checkerAppPageURL(c.set, c.id); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// TestCheckerReservedAppCard: the fourth link is written only for a non-empty http(s) address; it
// takes the campaign name of the checker or the label "Чекер"; an empty address leaves the pair
// empty and does not copy the store or any other address into it.
func TestCheckerReservedAppCard(t *testing.T) {
	const card = chkBase + "/apps/app-1"
	named := checkerReservedValues(checkerApp{CheckerName: "12604 - Spindog"}, checkerConsole{}, card)
	if named[3] != (config.NamedURL{Name: "12604 - Spindog", URL: card}) {
		t.Fatalf("named campaign: %+v", named[3])
	}
	plain := checkerReservedValues(checkerApp{}, checkerConsole{}, card)
	if plain[3] != (config.NamedURL{Name: config.ReservedLinkNames[3], URL: card}) {
		t.Fatalf("unnamed campaign: %+v", plain[3])
	}
	empty := checkerReservedValues(checkerApp{BundleID: taraBundle, NotionURL: taraNotion, PlayStoreURL: taraPlay, CheckerName: "Named"}, checkerConsole{}, "")
	if empty[3] != (config.NamedURL{}) {
		t.Fatalf("an empty address made a row: %+v", empty[3])
	}
	if empty[0].URL != taraNotion || empty[1].URL != taraPlay {
		t.Fatalf("the other links changed: %+v", empty)
	}
	if bad := checkerReservedValues(checkerApp{}, checkerConsole{}, "javascript:alert(1)"); bad[3] != (config.NamedURL{}) {
		t.Fatalf("a non-http address was written: %+v", bad[3])
	}
}

// TestCheckerSyncWritesAppCard: the sync writes checker_4 with the card of the application in the
// checker and the name the checker holds, overwrites it when it changes, and never touches
// custom_url… .
func TestCheckerSyncWritesAppCard(t *testing.T) {
	r := newCheckerRig(t, rigSpec{})
	r.bind()
	mine := config.NamedURL{Name: "Mine", URL: "https://user.example/a"}
	r.setGroups([]config.Group{{ID: "promo", Num: 11381, Name: "Promo", CustomURL: mine, CustomURL2: mine}})
	r.linked("promo", checkerApp{CheckerName: "12604 - Spindog"})
	if code, v := r.sync("promo"); code != http.StatusOK || strings.Join(v.Changed, ",") != "checker_4" {
		t.Fatalf("sync: %d %+v", code, v)
	}
	g := r.group("promo")
	if want := (config.NamedURL{Name: "12604 - Spindog", URL: chkBase + "/apps/app-1"}); g.Checker4 != want {
		t.Fatalf("checker_4 %+v, want %+v", g.Checker4, want)
	}
	if g.CustomURL != mine || g.CustomURL2 != mine || g.Checker1 != (config.NamedURL{}) {
		t.Fatalf("other links changed: %+v", g)
	}
	r.setGroups([]config.Group{{ID: "promo", Num: 11381, Name: "Promo", CustomURL: mine, Checker4: config.NamedURL{Name: "Old", URL: "https://old.example/c"}}})
	r.linked("promo", checkerApp{CheckerName: "12604 - Spindog"})
	if code, v := r.sync("promo"); code != http.StatusOK || strings.Join(v.Changed, ",") != "checker_4" {
		t.Fatalf("overwrite: %d %+v", code, v)
	}
	if got := r.group("promo"); got.Checker4.URL != chkBase+"/apps/app-1" || got.CustomURL != mine {
		t.Fatalf("after the overwrite: %+v", got)
	}
}

// TestCheckerAppCardIsReadOnly: while the binding is on a manual checker_4 is refused like any other
// reserved link, and no delete form of custom_url… reaches it.
func TestCheckerAppCardIsReadOnly(t *testing.T) {
	r := newCheckerRig(t, rigSpec{})
	r.bind()
	r.linked("promo", checkerApp{})
	if code, _ := r.sync("promo"); code != http.StatusOK {
		t.Fatalf("sync %d", code)
	}
	forged := r.group("promo")
	forged.Checker4 = config.NamedURL{Name: "Чекер", URL: "https://evil.example/c"}
	if code, body := r.putGroup(forged); code != http.StatusBadRequest || !strings.Contains(body, "checker_4") {
		t.Fatalf("forged checker_4: %d %s", code, body)
	}
}

// TestLegacyChangeMeKeysAreFolded: a record stored with the old keys change_me_* is read as checker_*
// and shows no old key; after a save the file holds only checker_*; a manual write of an old key is
// refused while the binding is on.
func TestLegacyChangeMeKeysAreFolded(t *testing.T) {
	r := newCheckerRig(t, rigSpec{})
	r.bind()
	old := `[{"id":"old1","num":5,"name":"Old","status":true,"change_me_1":{"name":"Notion","url":"https://notion.so/old"},"checker_2":{"name":"Google Play","url":"https://play.google.com/store/apps/details?id=a.b"},"change_me_2":{"name":"Stale","url":"https://stale.example/"}}]`
	if err := os.WriteFile(r.gfile, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	g := r.group("old1")
	if g.Checker1 != (config.NamedURL{Name: "Notion", URL: "https://notion.so/old"}) {
		t.Fatalf("checker_1 from the old key: %+v", g.Checker1)
	}
	if g.Checker2.URL != "https://play.google.com/store/apps/details?id=a.b" {
		t.Fatalf("a filled checker_2 lost to the old key: %+v", g.Checker2)
	}
	code, raw := r.do(http.MethodGet, "/api/groups", nil)
	if code != http.StatusOK || strings.Contains(string(raw), "change_me") || !strings.Contains(string(raw), `"checker_1"`) {
		t.Fatalf("GET /api/groups: %d %s", code, raw)
	}
	g.Name = "Renamed"
	if code, body := r.putGroup(g); code != http.StatusOK {
		t.Fatalf("save: %d %s", code, body)
	}
	saved, err := os.ReadFile(r.gfile)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(saved), "change_me") || !strings.Contains(string(saved), `"checker_1"`) {
		t.Fatalf("the saved file keeps an old key: %s", saved)
	}
	manual := config.Group{ID: "fresh2", Name: "New", LegacyChecker1: config.NamedURL{Name: "Notion", URL: "https://evil.example/n"}}
	if code, _ := r.putGroup(manual); code != http.StatusBadRequest {
		t.Fatalf("manual change_me_1 with the binding on: %d", code)
	}
}

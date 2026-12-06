package admin

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/hasayone/empataso-tds/internal/config"
)

// TestHideOffIndex checks the page indexes: without hide_off the disabled offer and
// campaign are in the list, and hide_off=1 leaves them out before the answer is written.
func TestHideOffIndex(t *testing.T) {
	srv, groups, _ := catalogServer(t)
	groups.list = append(groups.list, config.Group{
		ID: "stopped", Name: "Stopped", Status: false, Redirect: "stop",
		Streams: []config.Stream{{Name: "s", Status: false}},
	})
	c := newClient(t)
	code, csrf := login(t, c, srv.URL, "admin", "p@ss")
	if code != http.StatusOK {
		t.Fatalf("login %d", code)
	}
	for _, offer := range []config.Offer{
		{ID: "live", Name: "Live", URL: "https://live.example/a", Status: true},
		{ID: "stopped", Name: "Stopped", URL: "https://stopped.example/a", Status: false},
	} {
		resp := csrfDo(t, c, http.MethodPost, srv.URL+"/api/offers", csrf, offer)
		if resp.StatusCode != http.StatusCreated {
			b, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			t.Fatalf("create %s: %d %s", offer.ID, resp.StatusCode, b)
		}
		resp.Body.Close()
	}

	offersAll := indexIDs(t, mustGet(t, c, srv.URL+"/api/offers"))
	if !offersAll["live"] || !offersAll["stopped"] {
		t.Fatalf("offers without the flag = %v", offersAll)
	}
	offersHidden := indexIDs(t, mustGet(t, c, srv.URL+"/api/offers?hide_off=1"))
	if !offersHidden["live"] || offersHidden["stopped"] {
		t.Fatalf("offers with the flag = %v", offersHidden)
	}
	offersOther := indexIDs(t, mustGet(t, c, srv.URL+"/api/offers?hide_off=0"))
	if !offersOther["stopped"] {
		t.Fatalf("offers with another flag value = %v", offersOther)
	}

	campsAll := indexIDs(t, mustGet(t, c, srv.URL+"/api/groups?summary=1"))
	if !campsAll["promo"] || !campsAll["stopped"] {
		t.Fatalf("campaigns without the flag = %v", campsAll)
	}
	campsHidden := indexIDs(t, mustGet(t, c, srv.URL+"/api/groups?summary=1&hide_off=1"))
	if !campsHidden["promo"] || campsHidden["stopped"] {
		t.Fatalf("campaigns with the flag = %v", campsHidden)
	}

	html := spaSource()
	for _, pair := range []string{
		`'list.hide.off':'Hide disabled'`, `'list.hide.off':'Скрыть выключенные'`, `'list.hide.off':'Сховати вимкнені'`,
		`'list.show.off':'Show disabled'`, `'list.show.off':'Показать выключенные'`, `'list.show.off':'Показати вимкнені'`,
	} {
		must(t, html, pair, pair)
	}
	eye := spaFunctionLine(html, "hideOffBtn")
	must(t, eye, "icon('eye')", "the button uses the existing eye")
	off := spaFunctionLine(html, "offers")
	flows := spaFunctionLine(html, "flows")
	net := spaFunctionLine(html, "networks")
	if strings.Contains(net, "hideOffBtn('off-hide'") || strings.Contains(net, `id="off-hide"`) {
		t.Fatal("the networks toolbar still has the hide-disabled eye")
	}
	if strings.Index(net, "netLinkedBtn(") < 0 || strings.Index(html, `id="net-linked"`) < 0 {
		t.Fatal("the integration filter is gone")
	}
	if strings.Index(flows, "hideOffBtn('flow-hide'") < 0 || strings.Index(flows, "hideOffBtn('flow-hide'") > strings.Index(flows, "groupHeadBtn('flow-groups')") {
		t.Fatal("the campaigns eye is not immediately left of groups")
	}
	mustNot(t, off, "hide_off=1", "the offers page does not hide disabled rows without a button")
	must(t, spaFunctionLine(html, "ensureFlowList"), "hide_off=1", "the campaigns page asks the index to leave disabled rows out")
	rows := spaFunctionLine(html, "campaignRows")
	must(t, rows, "if(FLOW_HIDE && !g.status) return false;", "disabled campaigns drop out of the one filter pass")
	mustNot(t, rows, "paintFlowCards()", "the filter does not repaint each row")
	mustNot(t, rows, "render()", "the filter does not rebuild the page")
	eyeApply := spaFunctionLine(html, "applyFlowHide")
	if eyeApply == "" {
		t.Fatal("applyFlowHide not found")
	}
	must(t, eyeApply, "paintFlowCards()", "the eye repaints the list once")
	mustNot(t, eyeApply, "render()", "the eye does not rebuild the page")
	mustNot(t, eyeApply, "forEach", "the eye does not walk rows")
	mustNot(t, eyeApply, "for(", "the eye does not walk rows")
	click := spaBetween(html, "const flowHide=q('#flow-hide');", "const flowGrp")
	must(t, click, "applyFlowHide()", "the eye click applies the filter")
	mustNot(t, click, "render()", "the eye click does not call render")
	collect := spaFunctionLine(html, "collectPageViews")
	must(t, collect, "out.flows.hide=true", "the campaigns eye is stored with the campaigns page")
	must(t, collect, "out.offers.hide=true", "the offers eye is stored with the offers page")
}

func mustGet(t *testing.T, c *http.Client, url string) *http.Response {
	t.Helper()
	resp, err := c.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func indexIDs(t *testing.T, resp *http.Response) map[string]bool {
	t.Helper()
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("%s: %d %s", resp.Request.URL.Path, resp.StatusCode, b)
	}
	var rows []struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&rows); err != nil {
		t.Fatal(err)
	}
	out := map[string]bool{}
	for _, row := range rows {
		out[row.ID] = true
	}
	return out
}

package admin

import (
	"strings"
	"testing"
)

// TestOfferDialogTabs checks the structure of the offer dialog: five tabs in the order Main, Action, Settings, Values,
// Notes; the group and the network on the first one, with the status switch last; the action list above the redirect URL and the braces button on the
// second; the payout row and the daily limit on Settings; the values and the notes on their own tabs; the macro picker behind a button instead of a wall of chips;
// no stub of a local HTML offer; and the notes, values, action and limit sent with the offer.
func TestOfferDialogTabs(t *testing.T) {
	html := spaSource()
	must(t, html, "const OFFER_TABS=[['main','off.tab.main'],['action','off.tab.action'],['settings','off.tab.settings'],['values','off.tab.values'],['notes','off.tab.notes']];", "tabs in the order of the task")
	form := spaBetween(html, "const openOffer=(id)=>{", "const mkOff=canCreate")
	if form == "" {
		t.Fatal("openOffer not found")
	}
	pane := func(id string) string {
		start := strings.Index(form, "offerPaneOpen('"+id+"','main')")
		if start < 0 {
			t.Fatalf("the dialog has no %s pane", id)
		}
		rest := form[start+1:]
		if next := strings.Index(rest, "offerPaneOpen('"); next >= 0 {
			rest = rest[:next]
		}
		return rest
	}
	main, action, settings, values, notes := pane("main"), pane("action"), pane("settings"), pane("values"), pane("notes")
	for _, want := range []string{`id="oname"`, "groupFieldBlock('ogroup'", "offerStatusHTML(", `id="onet"`} {
		must(t, main, want, "the Main tab has "+want)
	}
	mainOrder := []string{`id="oname"`, "groupFieldBlock('ogroup'", `id="onet"`, "guardHint(true)", "offerStatusHTML("}
	for i := 1; i < len(mainOrder); i++ {
		if strings.Index(main, mainOrder[i-1]) > strings.Index(main, mainOrder[i]) {
			t.Errorf("the Main tab puts the status switch last: %s must come before %s", mainOrder[i-1], mainOrder[i])
		}
	}
	if n := strings.Count(main, "offerStatusHTML("); n != 1 {
		t.Errorf("the Main tab draws the status switch once, got %d", n)
	}
	for _, want := range []string{"offerPayoutControls(", "offerAutoControls(", `id="oauto-fld"`, "offerPayChoice('opay'", "'oupson'", "'ocapyes'", `id="ocaptz"`, "offerLimitFields('cap'", "offerLimitFields('total'", "tagField('ocountries'", `id="ofallback"`, "off.fallback.none"} {
		must(t, settings, want, "the Settings tab has "+want)
	}
	order := []string{"tagField('ocountries'", "offerPayChoice('opay'", "offerAutoControls(", "offerPayoutControls(", "'oupson'", "'ocapyes'", "offerLimitFields('cap'", "offerLimitFields('total'", `id="ocaptz"`, `id="ofallback"`}
	for i := 1; i < len(order); i++ {
		if strings.Index(settings, order[i-1]) > strings.Index(settings, order[i]) {
			t.Errorf("the Settings tab goes countries, payout, limit, spare: %s must come before %s", order[i-1], order[i])
		}
	}
	limsAt := strings.Index(settings, `<div class="off-lims">`)
	if limsAt < 0 {
		t.Fatal("the daily and total limits are not in one row")
	}
	limsEnd := strings.Index(settings[limsAt:], "</div>")
	if limsEnd < 0 {
		t.Fatal("the limit row is not closed")
	}
	lims := settings[limsAt : limsAt+limsEnd]
	must(t, lims, "offerLimitFields('cap'", "the daily limit is in its half")
	must(t, lims, "offerLimitFields('total'", "the total limit is in its half")
	mustNot(t, lims, `id="ocaptz"`, "the time zone stays under the limit row")
	must(t, html, `.off-lims{display:grid;grid-template-columns:50% 50%`, "each limit takes half the row")
	mustNot(t, main, `id="opayout"`, "the payout is not on the Main tab")
	mustNot(t, main, `id="ourl"`, "the offer URL is not on the Main tab")
	mustNot(t, main, `id="omacro-btn"`, "the braces button is not on the Main tab")
	must(t, action, "offerActionHTML(cur)", "the Action tab draws the answer and the URL")
	mustNot(t, action, `id="ourl"`, "the URL is not drawn a second time beside the action list")
	if n := strings.Count(html, `id="ourl"`); n != 1 {
		t.Errorf("the offer URL is drawn once, got %d", n)
	}
	act := spaFunctionLine(html, "offerActionHTML")
	must(t, act, `id="oaction"`, "the Action tab has the list")
	actionOrder := []string{`id="oaction"`, `id="ourl"`, `id="omacro-btn"`, `id="oabody"`}
	for i := 1; i < len(actionOrder); i++ {
		if strings.Index(act, actionOrder[i-1]) < 0 || strings.Index(act, actionOrder[i-1]) > strings.Index(act, actionOrder[i]) {
			t.Errorf("the Action tab puts the list above the URL: %s must come before %s", actionOrder[i-1], actionOrder[i])
		}
	}
	for _, kind := range []string{"'404'", "'text'", "'html'", "'none'"} {
		must(t, act, kind, "the list has "+kind)
	}
	must(t, act, `id="oabody"`, "text and HTML share one plain field")
	must(t, act, "<textarea", "the action body is a textarea")
	mustNot(t, act, "ace.edit", "the action field is not the lander editor")
	mustNot(t, html, "off.action.campaign", "send to campaign is not an offer action")
	must(t, values, "offerValuesHTML(values)", "the Values tab draws the pairs")
	must(t, notes, `id="onotes"`, "the Notes tab has the large field")
	must(t, notes, "<textarea", "the notes field is a textarea")
	for _, gone := range []string{"off.local.soon", "HTML в разработке", `data-otab="local"`, "off.tab.local", "data-macro=\"${esc(token)}\"", "OFFER_MACROS.map(token", `id="omacro"`, "ocountry", "opaymodel"} {
		mustNot(t, html, gone, "the old dialog is gone: "+gone)
	}
	for _, want := range []string{
		"values:readOfferValues(box)", "notes:q('#onotes',box).value", "conv_cap:capYesNow&&cap.on", "conv_cap_limit:kept(cap.num, cur&&cur.conv_cap_limit)", "conv_cap_offer_id:(cur&&cur.conv_cap_offer_id)||''",
		"conv_total:capYesNow&&total.on", "conv_total_limit:kept(total.num, cur&&cur.conv_total_limit)", "conv_total_offer_id:(cur&&cur.conv_total_offer_id)||''",
		"fallback_id:q('#ofallback',box).value", "countries:readOfferCountries(box)", "payout_model:readOfferPayModel(box)", "upsell:!!(q('#oupson',box)&&q('#oupson',box).checked)", "cap_tz:(q('#ocaptz',box)&&q('#ocaptz',box).value)||''", "local:!!(cur&&cur.local)",
		"action:actionNow", "action_body:q('#oabody',box).value", "throw new Error(tr('off.action.empty'))",
	} {
		must(t, form, want, "the body of the save carries "+want)
	}
	must(t, form, "menu(macroBtn,[{node}],'macro-menu')", "the picker opens as a menu under the button")
	must(t, form, "token=>{urlIn.value=appendOfferMacro(urlIn.value,token)}", "a click writes key={macro} at the end of the address")
	must(t, form, "offerMacroNode(readOfferValues(m), ()=>urlIn.value,", "the picker reads the address to mark what is in it")
	must(t, form, "bindMacroOverlay(urlIn, true);", "square keys in the offer URL use the same overlay")
	must(t, html, ".hl-v{color:var(--accent)}", "a key in the offer URL takes the theme accent")
	mustNot(t, act, `id="ourl" class="mono" style=`, "the address field is not stretched by its own style")
	must(t, form, `class="icon" id="onet-add"`, "the plus is as tall as the network field")
	mustNot(t, form, `class="icon sm" id="onet-add"`, "the plus is not the small button")
	must(t, form, "${offerStatusHTML(!cur||!!cur.status)}", "the status is the switch with the word on its left")
	mustNot(t, form, `<label class="tog"><input type="checkbox" id="ostatus"`, "the old pill is gone")
	mustNot(t, form, "syncOfferStatus", "a click only changes the status flag")
	must(t, spaFunctionLine(html, "offerStatusHTML"), `class="stat-sw"><span data-ostatus-lab>`, "the full word sits on the left of the switch")
	must(t, spaFunctionLine(html, "offerStatusHTML"), `id="ostatus"`, "saving still reads this checkbox")
	must(t, form, "status:!!(q('#ostatus',box)&&q('#ostatus',box).checked)", "saving still reads the switch")
	must(t, spaFunctionLine(html, "offerMacroGroups"), "OFFER_MACROS.filter(t=>!t.startsWith('{sub_id_'))", "the picker lists the macros the engine expands")
	must(t, spaFunctionLine(html, "offerMacroGroups"), "'{offer_value:'+n+'}'", "and one macro for each named value")
	lim := spaFunctionLine(html, "offerLimitFields")
	must(t, lim, "${on?'':' hidden'}", "a limit that is off hides the number")
	must(t, lim, `id="${id}n"`, "the number is there for a limit that is on")
	mustNot(t, lim, `id="${id}offer"`, "a limit has no offer list of its own")
	must(t, form, "bindLimit('ocap')", "the daily switch shows its number")
	must(t, form, "bindLimit('ototal')", "the total switch shows its number")
	must(t, form, "capSet.hidden=!q('#ocapyes',m).checked", "cap no hides the limits, the zone and the alternative")
	must(t, html, ".opane{min-height:260px;padding-bottom:14px}", "the short Main tab keeps a little empty band, and the last control stays 14px clear of the buttons")
	must(t, html, ".opane>.fld:not(:has(~:not([hidden]))){margin-bottom:0}", "a tab that already ends on a field does not gain a second gap")
	must(t, html, ".modal:has(.opane)>.tog{margin-bottom:14px}", "the create-another tick stays clear of the buttons")
	for _, key := range []string{
		"off.tabs", "off.tab.main", "off.tab.action", "off.tab.settings", "off.tab.values", "off.tab.notes",
		"off.action", "off.action.url", "off.action.404", "off.action.text", "off.action.html", "off.action.none", "off.action.body", "off.action.empty",
		"off.macro.open", "off.macro.search", "off.macro.none", "off.macro.main", "off.macro.sub", "off.macro.values",
		"off.values.hint", "off.values.name", "off.values.value", "off.values.add", "off.values.del", "off.notes.ph",
		"off.countries", "off.countries.ph", "off.countries.help", "off.cap", "off.cap.on", "off.cap.n", "off.cap.help", "off.cap.bad", "off.cap.offer", "off.cap.skip",
		"off.total", "off.total.on", "off.total.n", "off.total.help", "off.del.one",
		"off.paytype", "off.paytype.cpa", "off.paytype.cpc", "off.paytype.cpl", "off.paytype.help", "fld.payout_kind",
		"off.upsell", "off.upsell.on", "off.upsell.off", "off.upsell.help",
		"off.status.on", "off.status.off",
		"off.capmode", "off.capmode.yes", "off.capmode.no", "off.capmode.help", "off.tz", "off.tz.help",
	} {
		if n := strings.Count(html, "'"+key+"':"); n != 3 {
			t.Errorf("%s is translated %d times, want 3", key, n)
		}
	}
	for _, key := range []string{"off.local", "off.tab.redirect", "off.tab.local", "off.local.soon", "off.model"} {
		if strings.Contains(html, "'"+key+"':") {
			t.Errorf("%s is still in a dictionary", key)
		}
	}
}

// TestOfferActionRedirectURL checks that Redirect to URL is the real default: an empty action stays an empty
// string, the list sits above the address, and the address is shown only for that choice.
func TestOfferActionRedirectURL(t *testing.T) {
	html := spaSource()
	val := spaFunctionLine(html, "offerActionValue")
	if val == "" {
		t.Fatal("offerActionValue not found")
	}
	must(t, val, "return a==='404'||a==='text'||a==='html'||a==='none'?a:''", "an empty action stays the URL redirect")
	red := spaFunctionLine(html, "offerActionRedirect")
	must(t, red, "return offerActionValue(action)===''", "the redirect is the empty token")
	act := spaFunctionLine(html, "offerActionHTML")
	must(t, act, "const action=offerActionValue(cur&&cur.action)", "a new offer and an empty action use that token")
	must(t, act, `['','off.action.url']`, "redirect to URL is a real choice and the default")
	if strings.Index(act, `id="oaction"`) < 0 || strings.Index(act, `id="oaction"`) > strings.Index(act, `id="ourl"`) {
		t.Error("the action list sits above the URL")
	}
	must(t, act, `id="ourl-box"${urlHidden?' hidden':''}`, "the URL block can be hidden")
	must(t, act, "const urlHidden=!redirect||!!(cur&&cur.local)", "the URL is hidden unless the choice is the redirect")
	must(t, act, "const redirect=offerActionRedirect(action)", "visibility follows the redirect choice")
	must(t, act, `id="omacro-btn"`, "the braces button stays with the URL")
	mustNot(t, act, "off.action.help", "the empty-means-redirect hint is gone")
	form := spaBetween(html, "const openOffer=(id)=>{", "const mkOff=canCreate")
	must(t, form, "const redirect=offerActionRedirect(actSel.value)", "changing the choice updates visibility at once")
	must(t, form, "urlBox.hidden=!redirect||!!(cur&&cur.local)", "the URL shows only for the redirect")
	must(t, form, "box.hidden=actSel.value!=='text'&&actSel.value!=='html'", "text and HTML keep their field")
	must(t, form, "const actionNow=q('#oaction',box).value", "save reads the same list")
	must(t, form, "action:actionNow", "save writes that value, empty for the redirect")
	mustNot(t, form, "action:'redirect'", "the engine does not have a redirect token")
	mustNot(t, html, "'off.action.help':", "the empty-means-redirect hint is not translated")
}

// TestOfferRowActions checks that the offers list has the same «More» button as campaigns and networks right
// after the name, with Edit, Turn on or off and a danger Delete that asks first; the head has the cell for it; there
// is no column of trash buttons; the cell is narrow; and DepSum stays in the picker of the offers page.
func TestOfferRowActions(t *testing.T) {
	html := spaSource()
	table := spaBetween(html, "const offActsTh=", "bindSort(grid, OFF_SORT")
	must(t, table, `'<th class="acts"></th>'`, "the head has the actions cell")
	must(t, table, `data-omore="${esc(o.id)}" title="${tr('More')}"`, "the row has the More button")
	must(t, table, "canEdit(ME,'offers',o)", "the button is for those who may edit")
	must(t, table, "offerRowHTML(o, netName, offActs(o), true, true)", "the cell is handed to the row, with the country button")
	mustNot(t, table, "icon('trash')", "no trash button in a cell")
	click := spaBetween(html, "qa('[data-omore]',grid)", "const openOffer=(id)=>{")
	must(t, click, "menu(e.currentTarget,[", "the same menu control as campaigns")
	must(t, click, "{label:tr('Edit'),icon:'edit',on:()=>openOffer(o.id)}", "the menu edits")
	must(t, click, "tr(o.status?'Turn off':'Turn on')", "the menu switches the offer")
	must(t, click, "{label:tr('Delete'),icon:'trash',danger:true,on:()=>deleteOffer(o)}", "delete lives in the menu")
	del := spaBetween(html, "const deleteOffer=async(o)=>{", "const paintTable=")
	must(t, del, "ask(trFill('off.del.one',{n:o.id}),'',tr('Delete'),true)", "the confirmation stays")
	must(t, del, "'DELETE','/api/offers/'+encodeURIComponent(o.id)", "the delete request")
	must(t, spaBetween(html, "const toggleOffer=async(o)=>{", "const deleteOffer"), "Object.assign({}, o, {status:!o.status})", "the switch sends the whole offer")
	must(t, spaFunctionLine(html, "offerRowHTML"), "${esc(o.name||'')}</span>${geoBtn}</span></td>${acts||''}", "the cell follows the name")
	must(t, spaFunctionLine(html, "offerRowHTML"), `<span class="dot ${offerDotClass(!!o.status)}"`, "the name has the status dot")
	for _, want := range []string{"kind+'-bulk-on'", "kind+'-bulk-off'"} {
		must(t, spaFunctionLine(html, "catalogBulkBar"), want, "the group bar of offers has "+want)
	}
	must(t, spaFunctionLine(html, "bindCatalogPick"), "catalogBulkStatus(kind, list, status, ctx)", "the buttons write the status of the ticked rows")
	must(t, spaFunctionLine(html, "catalogBulkStatus"), "Object.assign({}, r, {status})", "the whole record is sent with the new status")
	must(t, spaFunctionLine(html, "catalogBulkStatus"), "if(!!r.status!==status){", "a row that already has it is not written")
	must(t, html, "#offers-grid td.acts,#offers-grid th.acts{padding-left:4px;padding-right:8px}", "the cell is narrow")
	must(t, spaBetween(html, "const netActs=", "\n"), `data-nmore="${esc(n.id)}" title="${tr('More')}"`, "networks have the same More button")
	must(t, html, "{label:tr('Delete'),icon:'trash',danger:true,on:()=>deleteNet(n)}", "and delete lives in their menu")
	must(t, spaFunctionLine(html, "networkRowHTML"), `<td><span class="netname">${esc(n.name||'')}${netCurBtn(n)}</span></td>${acts||''}`, "the network cell follows the name")
	offers := spaFunctionLine(html, "colCatalog")
	start := strings.Index(offers, "if(kind==='offers') return [")
	if start < 0 {
		t.Fatal("offers catalog not found")
	}
	block := offers[start:]
	block = block[:strings.Index(block, "];")]
	must(t, block, "DEP_COL", "DepSum is in the picker of the offers page")
	must(t, html, "const DEP_COL=['depsum','col.depsum',0];", "and it is the deposit column")
	must(t, block, "['revenue','col.revenue',1]", "revenue stays the payout column")
}

// TestOfferURLGrow checks that a long offer address can be stretched into a textarea without losing the macro
// colour or the braces button, and that the macro picker shows the whole address above the search and writes
// each edit back into the offer field.
func TestOfferURLGrow(t *testing.T) {
	html := spaSource()
	act := spaFunctionLine(html, "offerActionHTML")
	must(t, act, `id="ourl-grip" class="ourl-grip" hidden`, "the stretch grip stays hidden until the address overflows")
	must(t, act, `class="row ourl-row"`, "the braces button sits beside the address")
	must(t, act, `id="omacro-btn"`, "the braces button stays on the address")
	mustNot(t, act, `id="ourl" class="mono" style=`, "the address field is not stretched by its own style")
	grow := spaFunctionLine(html, "offerURLToTextarea")
	must(t, grow, "bindMacroOverlay(ta, true)", "a stretched address keeps the macro colour")
	must(t, grow, "ta.id='ourl'", "save still reads #ourl")
	must(t, grow, "parent.insertBefore(ta, next)", "the braces button stays next to the stretched field")
	must(t, spaFunctionLine(html, "offerURLOverflow"), "el.scrollWidth>el.clientWidth", "the grip follows a one-line address that does not fit")
	form := spaBetween(html, "const openOffer=(id)=>{", "const mkOff=canCreate")
	must(t, form, "bindOfferURLGrow(m, ()=>urlIn, el=>{urlIn=el})", "stretching keeps the field the picker and the save use")
	must(t, form, "bindMacroOverlay(urlIn, true);", "the one-line address is coloured")
	must(t, form, "token=>{urlIn.value=appendOfferMacro(urlIn.value,token)}", "a macro is still written with the same helper")
	must(t, form, "v=>{urlIn.value=v}", "an edit in the picker is written into #ourl")
	pick := spaFunctionLine(html, "macroPickNode")
	urlAt := strings.Index(pick, "data-macro-url")
	findAt := strings.Index(pick, "macro-find")
	if urlAt < 0 || findAt < 0 || urlAt > findAt {
		t.Error("the full address sits above the macro search")
	}
	must(t, pick, "bindSearch(find,", "the macro search stays")
	must(t, pick, "onEdit(slot.value)", "an edit of the address in the picker is reported")
	must(t, pick, "bindMacroOverlay(slot, true)", "macros in the picker address use the same colour")
	must(t, html, ".macro-pick .hl-field>textarea", "the address in the picker wraps instead of being cut")
	must(t, html, "overflow-wrap:anywhere", "a long address wraps onto the next line")
	mustNot(t, spaFunctionLine(html, "macroURLFit"), "text-overflow", "the address in the picker is not ellipsized")
	if n := strings.Count(html, "'off.url.grow':"); n != 3 {
		t.Errorf("off.url.grow is translated %d times, want 3", n)
	}
}

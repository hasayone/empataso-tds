package admin

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestGroupColor checks that a group badge color is saved on the group itself, that an empty color draws no background
// and is never stored as the word transparent, and that delete stays on data-gdel. The same badge is the group cell of
// campaigns, domains, offers, landings, networks and sources. It skips the node part when node is absent.
func TestGroupColor(t *testing.T) {
	html := spaSource()
	must(t, html, `data-gdel="${esc(r.g)}"`, "delete stays on data-gdel")
	must(t, spaFunctionLine(html, "openGroupWindow"), `icon('trash')`, "delete is a trash icon")
	must(t, spaFunctionLine(html, "openGroupWindow"), `aria-label="${esc(tr('Delete'))}"`, "delete keeps the Delete label")
	must(t, spaFunctionLine(html, "flowMetricCell"), `groupBadgeFrom(g,'folder','folder_color',GROUPS)`, "campaigns draw the badge")
	must(t, spaFunctionLine(html, "domainCell"), `class="grp"`, "domains keep the group column")
	must(t, spaFunctionLine(html, "domainCell"), `groupBadgeFrom(d,'group','group_color',DOMAINS)`, "domains draw the badge")
	must(t, spaFunctionLine(html, "offerRowHTML"), `groupBadgeFrom(o,'group','group_color',OFFERS)`, "offers draw the badge")
	must(t, spaFunctionLine(html, "landingRowHTML"), `groupBadgeFrom(row,'group','group_color',LANDINGS)`, "landings draw the badge")
	must(t, spaFunctionLine(html, "networkRowHTML"), `groupBadgeFrom(n,'group','group_color',NETS)`, "networks draw the badge")
	must(t, html, `groupBadgeFrom(s,'group','group_color',rows)`, "sources draw the badge")
	must(t, html, `'grp.color':'Colour'`, "colour in English")
	must(t, html, `'grp.color':'Цвет'`, "colour in Russian")
	must(t, html, `'grp.color':'Колір'`, "colour in Ukrainian")
	must(t, html, `hideOffBtn('flow-hide'`, "the campaigns eye stays")
	mustNot(t, html, `hideOffBtn('off-hide'`, "the offers eye is not on the networks toolbar")
	mustNot(t, spaFunctionLine(html, "groupBadge"), `background:transparent`, "an empty color is not a transparent fill")

	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not found — skipping the group color checks")
	}
	var src strings.Builder
	src.WriteString("const esc=s=>String(s).replace(/&/g,'&amp;').replace(/</g,'&lt;').replace(/>/g,'&gt;').replace(/\"/g,'&quot;');\n")
	src.WriteString("const calls=[];\nconst call=async(m,u,b)=>{ calls.push({m,u,b}); };\n")
	src.WriteString("const SNAP=new Map(), DIRTY=new Set();\nconst markDirty=()=>{};\nconst ensureGroupFull=async()=>{};\nconst groupParse=JSON.parse, groupJSON=JSON.stringify;\nlet GROUPS=[];\n")
	for _, name := range []string{"groupHex", "groupInk", "groupBadge", "groupLabelColor", "groupBadgeFrom", "stampGroupColor"} {
		src.WriteString(spaFunctionLine(html, name) + "\n")
	}
	src.WriteString("async " + spaFunctionLine(html, "setGroupColor") + "\n")
	src.WriteString("async " + spaFunctionLine(html, "setCampaignFolderColor") + "\n")
	src.WriteString(`
let failed = 0;
const eq = (a, b, w) => { if (a !== b) { failed++; console.log('FAIL ' + w + ': got ' + JSON.stringify(a) + ', want ' + JSON.stringify(b)); } };
const has = (s, n, w) => { if (String(s).indexOf(n) < 0) { failed++; console.log('FAIL ' + w + ': missing ' + n + ' in ' + s); } };
const no = (s, n, w) => { if (String(s).indexOf(n) >= 0) { failed++; console.log('FAIL ' + w + ': found ' + n + ' in ' + s); } };

const plain = groupBadge('APPS', '');
eq(plain, 'APPS', 'no color is the name');
no(plain, 'background', 'no color draws no background');
const word = groupBadge('APPS', 'transparent');
no(word, 'background', 'the word transparent draws no background');
const light = groupBadge('APPS', '#fff');
has(light, 'background:#ffffff', 'a short light color fills the badge');
has(light, 'color:#1a1d24', 'a light badge uses dark text');
const dark = groupBadge('APPS', '#111');
has(dark, 'background:#111111', 'a short dark color fills the badge');
has(dark, 'color:#f7f7f5', 'a dark badge uses light text');
has(groupBadge('A&B', '#abc'), 'A&amp;B', 'the name is escaped');
has(groupBadge('A&B', '#abc'), 'background:#aabbcc', 'a short color is stored expanded');

const borrowed = groupBadgeFrom({group:'APPS'}, 'group', 'group_color', [{group:'APPS', group_color:'#00ff00'}]);
has(borrowed, 'background:#00ff00', 'a row without its own color uses the group color');
const own = groupBadgeFrom({group:'APPS', group_color:'#111111'}, 'group', 'group_color', [{group:'APPS', group_color:'#00ff00'}]);
has(own, 'background:#111111', 'a row color wins over the rest of the group');

const cleared = stampGroupColor({group:'', group_color:'#111111'}, [], {group:'APPS', group_color:'#111111'});
eq(Object.prototype.hasOwnProperty.call(cleared, 'group_color'), false, 'an empty label removes the color');
no(JSON.stringify(cleared), 'transparent', 'an empty label does not store transparent');
const kept = stampGroupColor({group:'APPS'}, [], {group:'APPS', group_color:'#112233'});
eq(kept.group_color, '#112233', 'the same label keeps its color');
const moved = stampGroupColor({group:'Dating'}, [{group:'Dating', group_color:'#abcdef'}], {group:'APPS', group_color:'#111111'});
eq(moved.group_color, '#abcdef', 'a new label takes that group color, not the old one');
const fresh = stampGroupColor({group:'Solo'}, [{group:'APPS', group_color:'#111111'}], null);
eq(Object.prototype.hasOwnProperty.call(fresh, 'group_color'), false, 'a label with no color stores none');

(async () => {
  const rows = [{id:'a', name:'one', group:'APPS'}, {id:'b', name:'two', group:'APPS', group_color:'#aabbcc'}, {id:'c', name:'three', group:'Other'}];
  await setGroupColor('/api/domains', rows, 'APPS', '#abc');
  eq(calls.length, 1, 'a row that already has the color is not written');
  eq(calls[0].m + ' ' + calls[0].u, 'PUT /api/domains/a', 'the color is written to the row');
  eq(calls[0].b.group_color, '#aabbcc', 'a short color is saved as #rrggbb');
  eq(calls[0].b.name, 'one', 'the rest of the row is kept');
  no(JSON.stringify(calls[0].b), 'transparent', 'a color write does not store transparent');
  calls.length = 0;
  await setGroupColor('/api/domains', rows, 'APPS', '');
  eq(calls.length, 2, 'clearing writes every row of the group');
  eq(Object.prototype.hasOwnProperty.call(calls[0].b, 'group_color'), false, 'a clear omits group_color');
  no(JSON.stringify(calls), 'transparent', 'a clear does not store transparent');
  eq(rows[2].group, 'Other', 'another group is left alone');

  calls.length = 0;
  GROUPS = [{id:'c1', folder:'Offers', streams:[]}];
  SNAP.set(GROUPS[0], {id:'c1', json:JSON.stringify({id:'c1', name:'old', streams:[], folder:'Offers'})});
  await setCampaignFolderColor('Offers', '#fff');
  eq(calls.length, 1, 'the campaign color is written');
  eq(calls[0].u, '/api/groups/c1', 'the campaign color uses the group route');
  eq(calls[0].b.folder_color, '#ffffff', 'the campaign color is #rrggbb');
  eq(calls[0].b.folder, 'Offers', 'the folder label stays');
  no(JSON.stringify(calls[0].b), 'transparent', 'a campaign color is not the word transparent');
  calls.length = 0;
  await setCampaignFolderColor('Offers', '');
  eq(Object.prototype.hasOwnProperty.call(calls[0].b, 'folder_color'), false, 'clearing a campaign omits folder_color');
  no(JSON.stringify(calls[0].b), 'transparent', 'clearing a campaign does not store transparent');
  if (failed) process.exit(1);
})();
`)
	file := filepath.Join(t.TempDir(), "groupcolor.js")
	if err := os.WriteFile(file, []byte(src.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(node, file).CombinedOutput()
	if err != nil {
		t.Fatalf("group color logic: %v\n%s", err, out)
	}
}

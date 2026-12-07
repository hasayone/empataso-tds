package admin

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestGroweNameAndStatsTab checks that a network named Growe selects this engine before a save,
// that the selection is not written by the hint, and that an accepted key opens the statistics
// tab with no balance tab. The public driver has no balance method, so the show-balance switch stays hidden.
// It skips the node part when node is absent.
func TestGroweNameAndStatsTab(t *testing.T) {
	html := spaSource()
	if spec := (groweDriver{}).Spec(); spec.Balance || !spec.Stats || len(spec.Sites) != 0 || spec.Title != "Growe" {
		t.Fatalf("spec %+v", spec)
	}
	if groweHost != "api.growe.partners" {
		t.Fatalf("host %q", groweHost)
	}
	must(t, html, "showBox.hidden=!!(s&&s.id&&!s.balance)", "an engine without a balance hides the show-balance switch")
	hint := spaFunctionLine(html, "partnerHint")
	mustNot(t, hint, "call(", "the name hint does not call the API")
	mustNot(t, hint, "PUT", "the name hint does not write the cabinet")
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not found — skipping the Growe name and tab check")
	}
	var src strings.Builder
	src.WriteString(`const tr=k=>k;
const esc=s=>String(s==null?'':s).replace(/&/g,'&amp;').replace(/</g,'&lt;').replace(/>/g,'&gt;').replace(/"/g,'&quot;');
let ME=null;
`)
	line := spaConstAssign(html, "PARTNER_FIXED_HOST")
	if line == "" || !strings.Contains(line, "'growe'") {
		t.Fatal("PARTNER_FIXED_HOST is missing growe")
	}
	src.WriteString(line + "\n")
	for _, name := range []string{
		"partnerPlainName", "partnerLightBundle", "partnerHint",
		"curKey", "curSign", "moneyUnits", "moneyText", "partnerStatAmount",
		"isIPv4Address", "isIPv6Address", "isIPAddress", "ipLinkHTML",
		"partnerStatsSheet", "partnerStatsTable", "intSortHead",
		"partnerEffectiveDriver", "partnerEffectiveCaps",
		"partnerKeyAccepted", "partnerTabDefs",
	} {
		fn := spaFunctionLine(html, name)
		if fn == "" {
			t.Fatalf("%s not found in SPA", name)
		}
		src.WriteString(fn + "\n")
	}
	src.WriteString(groweNameChecks)
	file := filepath.Join(t.TempDir(), "growe-tabs.js")
	if err := os.WriteFile(file, []byte(src.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(node, file).CombinedOutput(); err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
}

// groweNameChecks is the node script of TestGroweNameAndStatsTab.
// The token stub tok_example must not appear in the drawn table.
const groweNameChecks = `
let failed=0;
const eq=(a,b,w)=>{ if(JSON.stringify(a)!==JSON.stringify(b)){ failed++; console.log('FAIL '+w+': got '+JSON.stringify(a)+', want '+JSON.stringify(b)); } };
const has=(s,part,w)=>{ if(!String(s).includes(part)){ failed++; console.log('FAIL '+w+': '+part); } };
const drivers=[
  {id:'growe', title:'Growe', balance:false, stats:true, conversions:false, offers:false, sites:[]},
  {id:'gambit', title:'Gambit', stats:true, sites:[]},
  {id:'maggico', title:'Maggico', balance:false, stats:true, sites:[]}
];
const pick={driver:'growe', site:''};
eq(partnerLightBundle('Growe', drivers), pick, 'Growe');
eq(partnerLightBundle('growe.com', drivers), pick, 'growe.com');
eq(partnerLightBundle('Growe.network', drivers), pick, 'Growe.network');
eq(partnerLightBundle('growe.partners', drivers), null, 'the API host is not a network name');
eq(partnerLightBundle('Maggico', drivers), null, 'Maggico stays unmatched');
eq(partnerHint({name:'Growe'}, drivers), pick, 'hint before save');
eq(partnerHint({driver_id:'affise', name:'Growe'}, drivers), null, 'a saved engine stays');
const base={driver_id:'growe', has_token:true, status:'stale', key_expired:false, name:'Growe', week_stats:[]};
const ids=row=>{
  const ok=partnerKeyAccepted(row);
  return partnerTabDefs(row, drivers, '', 'growe', {gateTabs:true}, ok).map(t=>t.id).join(',');
};
eq(ids(base), 'conn,stat', 'a stale saved key still has the statistics tab');
eq(ids(Object.assign({}, base, {status:'ok'})), 'conn,stat', 'an empty ok report keeps the statistics tab');
eq(ids(Object.assign({}, base, {status:'auth_error'})), 'conn', 'a refused key stays on settings');
eq(ids(Object.assign({}, base, {has_token:false, status:'ok'})), 'conn', 'a missing key stays on settings');
if(ids(base).includes('bal')){ failed++; console.log('FAIL balance tab'); }
const empty=partnerStatsTable([]);
has(empty, 'pt.stats.empty', 'an empty period says there are no rows');
const table=partnerStatsTable([{date:'2026-01-03', currency:'USD', profit:'1.25', extra:{ngr:'2.50', deposits:'3', rate:'12.5%'}}]);
has(table, '12.5%', 'a rate stays the cabinet text');
if(table.includes('13.75')||table.includes('15.75')||table.includes('tok_example')){
  failed++; console.log('FAIL a rate was added or the token stub was drawn');
}
if(failed) process.exit(1);
`

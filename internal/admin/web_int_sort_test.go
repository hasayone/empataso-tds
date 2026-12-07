//go:build uitest

package admin

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestIntegrationTablesSortAndStatus runs the table builders of the integrations page under node: the offers,
// statistics and conversions tables and the checker key preview get sortable headers, the number column ID sorts
// as a number and the others as text, a second click flips the direction, active and approval get different pill
// classes, and a word the cabinet sends that is not known stays a neutral pill. It skips when node is absent.
func TestIntegrationTablesSortAndStatus(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not found — skipping the integration table checks")
	}
	html := spaSource()
	var src strings.Builder
	src.WriteString(`const tr=k=>'T:'+k;
const esc=s=>String(s==null?'':s).replace(/&/g,'&amp;').replace(/</g,'&lt;').replace(/>/g,'&gt;').replace(/"/g,'&quot;');
const trFill=k=>'T:'+k;
const calloutHTML=()=>'';
let clickHandler=null;
const window={};
const document={addEventListener:(type,fn)=>{if(type==='click') clickHandler=fn}};
`)
	for _, name := range []string{"intStatusTone", "intStatusPill", "intSortHead", "intSortOrder", "intSortBind",
		"curKey", "curSign", "moneyUnits", "moneyText", "partnerStatAmount",
		"isIPv4Address", "isIPv6Address", "isIPAddress", "ipLinkHTML",
		"partnerStatsSheet", "partnerStatsTable", "partnerConvSheet", "partnerConvTable", "partnerOffTable", "checkerPreviewHTML"} {
		fn := spaFunctionLine(html, name)
		if fn == "" {
			t.Fatalf("%s not found in SPA", name)
		}
		src.WriteString(fn + "\n")
	}
	src.WriteString(`
let failed = 0;
const eq = (a, b, w) => { if (JSON.stringify(a) !== JSON.stringify(b)) { failed++; console.log('FAIL ' + w + ': got ' + JSON.stringify(a) + ', want ' + JSON.stringify(b)); } };
const has = (s, part, w) => { if (!s.includes(part)) { failed++; console.log('FAIL ' + w + ': ' + part + ' not in ' + s); } };

// status pills
eq(intStatusTone('active'), 'ok', 'active is green');
eq(intStatusTone('Approval'), 'warn', 'approval is amber, case is ignored');
eq(intStatusTone('rejected'), 'bad', 'rejected is red');
eq(intStatusTone('disabled'), 'off', 'disabled is muted');
eq(intStatusTone('Custom-Thing'), '', 'an unknown word has no tone');
eq(intStatusPill('active'), '<span class="pill ok">active</span>', 'active pill');
eq(intStatusPill('approval'), '<span class="pill warn">approval</span>', 'approval pill');
eq(intStatusPill('Custom-Thing'), '<span class="pill">Custom-Thing</span>', 'unknown pill keeps its text and stays neutral');
eq(intStatusPill(''), '', 'no status, no pill');
eq(intStatusPill('<b>'), '<span class="pill">&lt;b&gt;</span>', 'the text is escaped');

// sort order
eq(intSortOrder(['10','9','100','2'], 1), [3,1,0,2], 'a number column sorts as numbers');
eq(intSortOrder(['10','9','100','2'], -1), [2,0,1,3], 'descending flips numbers');
eq(intSortOrder(['б','а','В'], 1), [1,0,2], 'text sorts from А to Я');
eq(intSortOrder(['б','а','В'], -1), [2,0,1], 'descending flips text');
eq(intSortOrder(['b','','a'], 1), [2,0,1], 'an empty cell goes last ascending');
eq(intSortOrder(['b','','a'], -1), [0,2,1], 'an empty cell goes last descending');
eq(intSortOrder(['x','x'], -1), [0,1], 'equal cells keep their place');

// offers table markup
const offers = partnerOffTable([
  {id: 2751, title: 'GGbet CPA 21 countries ftd', status: 'active'},
  {id: 98, title: 'Another', status: 'approval'},
]);
has(offers, 'data-isort', 'offer headers are sortable');
has(offers, '<th data-col="pt-off-0" class="num" aria-sort="none">', 'ID header is a number column');
has(offers, '<span class="pill ok">active</span>', 'active offer is green');
has(offers, '<span class="pill warn">approval</span>', 'approval offer is amber');
if (offers.includes('pill ok">approval') || offers.includes('pill warn">active')) { failed++; console.log('FAIL active and approval share a class'); }

// statistics, conversions and checker preview
const usd = partnerStatsTable([{date: '2026-12-01', currency: 'USD', profit: '5'}]);
has(usd, 'data-isort', 'stats headers are sortable');
has(usd, '5.00 $', 'USD profit is grouped money with a dollar sign');
has(usd, 'T:pt.col.currency', 'a row that names a currency keeps the currency column');
const bare = partnerStatsTable([{date: '2026-11-30', currency: '', profit: '11768.06', extra: {loss_total_sum: '12944.449999999999', visits: '2687', difference: '20625.239999999998'}}]);
has(bare, '11,768.06', 'profit without a currency still has two fraction digits');
has(bare, '12,944.45', 'a float tail rounds to two fraction digits');
has(bare, '20,625.24', 'the other float tail rounds to two fraction digits');
has(bare, '>2687<', 'a count is not turned into money');
if (bare.includes('T:pt.col.currency') || bare.includes(' $') || bare.includes('USD')) { failed++; console.log('FAIL an empty currency is not invented and the blank column is omitted'); }
const conv = partnerConvTable([{id: 1, status: 'approved', created_at: '2026-12-01'}, {id: 2, status: 'rejected', created_at: '2026-12-02'}]);
has(conv, 'data-isort', 'conversion headers are sortable');
has(conv, '<span class="pill ok">approved</span>', 'approved conversion is green');
has(conv, '<span class="pill bad">rejected</span>', 'rejected conversion is red');
const prev = checkerPreviewHTML({fill: 1, keep: 0, no_key: 0, keys: [{keyword: 'k', campaigns: 1}], sample: [{num: 1, name: 'n', keyword: 'k'}]});
has(prev, 'data-col="chk-key-0"', 'checker keys are sortable');
has(prev, 'data-col="chk-sample-0"', 'checker sample is sortable');

// a click on the header sorts the rows, the second click flips them, the arrow follows
const mkCell = text => ({textContent: text});
const rowsData = [['2751','GGbet','active'], ['98','Another','approval'], ['100','Zeta','rejected']];
const body = {rows: rowsData.map(r => ({cells: r.map(mkCell)})), appendChild(row) { this.rows = this.rows.filter(x => x !== row); this.rows.push(row); }};
const mkHead = () => { const arrow = {textContent: ''}; const attrs = {'aria-sort': 'none'}; return {arrow, attrs, getAttribute: k => attrs[k], setAttribute: (k, v) => { attrs[k] = v }, querySelector: () => arrow}; };
const heads = [mkHead(), mkHead(), mkHead()];
const table = {tBodies: [body]};
heads.forEach(h => { h.closest = sel => sel === 'table' ? table : null; h.parentElement = {cells: heads}; });
const click = i => { const btn = {closest: sel => sel === 'th' ? heads[i] : null}; clickHandler({target: {closest: sel => sel === '[data-isort]' ? btn : null}}); };
const col = i => body.rows.map(r => r.cells[i].textContent);
if (typeof clickHandler !== 'function') { failed++; console.log('FAIL intSortBind did not bind a click handler'); } else {
  click(0);
  eq(col(0), ['98','100','2751'], 'first click sorts ID ascending as numbers');
  eq(heads[0].attrs['aria-sort'], 'ascending', 'aria-sort ascending');
  eq(heads[0].arrow.textContent, ' ↑', 'arrow up');
  click(0);
  eq(col(0), ['2751','100','98'], 'second click flips ID');
  eq(heads[0].arrow.textContent, ' ↓', 'arrow down');
  click(1);
  eq(col(1), ['Another','GGbet','Zeta'], 'name sorts as text');
  eq(heads[0].arrow.textContent, '', 'the old arrow is cleared');
  eq(heads[0].attrs['aria-sort'], 'none', 'the old column is inactive');
}
if (failed) process.exit(1);
`)
	file := filepath.Join(t.TempDir(), "intsort.js")
	if err := os.WriteFile(file, []byte(src.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(node, file).CombinedOutput(); err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
}

// TestIntegrationTablesWiring checks that the integration tables are built with the sortable header and the status pill,
// that the sort is not stored in the user settings, and that the pill has a muted style for a switched off status.
func TestIntegrationTablesWiring(t *testing.T) {
	html := spaSource()
	off := spaFunctionLine(html, "partnerOffTable")
	must(t, off, "intSortHead('pt-off-'+i,h,i===0)", "offers headers sort, ID as a number column")
	must(t, off, "intStatusPill(r.status)", "offers status is a pill")
	must(t, spaFunctionLine(html, "partnerStatsTable"), "intSortHead('pt-stat-'+i,h,i>(hasCur?1:0))", "statistics headers sort, and the amount columns stay on the right")
	conv := spaFunctionLine(html, "partnerConvTable")
	must(t, conv, "intSortHead('pt-conv-'+i,h)", "conversion headers sort")
	must(t, conv, "intStatusPill(c)", "conversion status is a pill")
	bind := spaFunctionLine(html, "intSortBind")
	for _, bad := range []string{"call(", "touchPageViews", "flushPageViews", "localStorage", "/api/ui"} {
		if strings.Contains(bind[:strings.Index(bind, "intSortBind();")], bad) {
			t.Errorf("the sort must not be stored: intSortBind uses %s", bad)
		}
	}
	must(t, html, ".pill.off{opacity:.7;border-style:dashed}", "a switched off status has a muted pill")
}

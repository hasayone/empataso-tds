package admin

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestSPAKeitaroLossOpen checks the warning disclosure of a Keitaro transfer.
// A click on the warning row or on the transfer card opens conflict, skipped,
// approximated and disabled. Conflict and skipped stay one row per entity.
// The same reason of the other kinds is one row with a count and a few names.
// A later paint of the same running job keeps the list open and shows the new rows.
// t is the test handle. It returns nothing. It fails when the card wiring or the node checks disagree.
// It skips the node part when node is absent.
func TestSPAKeitaroLossOpen(t *testing.T) {
	html := spaSource()
	card := spaFunctionLine(html, "ktDockCard")
	if card == "" {
		t.Fatal("ktDockCard missing")
	}
	must(t, card, "title:tr('kt.title')", "the running card is the Keitaro transfer")
	must(t, card, "ktDockLosses(j.losses,true,ktDryRun(j.counts),true)", "a running transfer draws the current warnings with overwrite disabled")
	must(t, card, "ktDockLosses(j.losses,false,ktDryRun(j.counts))", "a finished transfer draws the warnings")
	paint := spaFunctionLine(html, "ktJobPaint")
	must(t, paint, "ntcSwap(box, ktDockCard(", "each job read redraws the card")
	must(t, paint, "ktBindLoss(box)", "the card keeps the warning click")
	click := spaFunctionLine(html, "ktLossClick")
	must(t, click, "[data-ktloss-toggle],.ntc", "the warning row and the card open the list")
	must(t, click, "list.hidden=!KT_LOSS_OPEN", "the click shows the list already drawn from the job")
	groups := spaFunctionLine(html, "ktLossGroups")
	must(t, groups, "const KT_LOSS_FULL={conflict:1, skipped:1}", "conflict and skipped stay one row each")
	for _, key := range []string{"kt.kind.conflict", "kt.kind.skipped", "kt.kind.approximated", "kt.kind.disabled"} {
		if n := strings.Count(html, "'"+key+"':"); n != 3 {
			t.Errorf("%s is in %d dictionaries, want en, ru and uk", key, n)
		}
	}
	for _, label := range []string{
		`'kt.loss.show':'Show what was skipped'`, `'kt.loss.hide':'Hide the details'`,
		`'kt.loss.show':'Показать, что пропущено'`, `'kt.loss.hide':'Скрыть подробности'`,
		`'kt.loss.show':'Показати, що пропущено'`, `'kt.loss.hide':'Сховати подробиці'`,
	} {
		must(t, html, label, "warning toggle label")
	}

	runKtLossScript(t, html, ktLossChecks, "Keitaro loss disclosure")
}

// runKtLossScript runs checks in node against the Keitaro loss functions of the SPA.
// html is the SPA source; checks is the script after the functions; what names the failure.
// It skips when node is absent and fails when a function is missing or a check fails.
func runKtLossScript(t *testing.T, html, checks, what string) {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not found")
	}
	var src strings.Builder
	src.WriteString(ktLossPrelude)
	tonesAt := strings.Index(html, "const KT_KIND_TONES=")
	if tonesAt < 0 {
		t.Fatal("KT_KIND_TONES missing")
	}
	tonesEnd := strings.Index(html[tonesAt:], "\n")
	if tonesEnd < 0 {
		t.Fatal("KT_KIND_TONES line has no newline")
	}
	src.WriteString(html[tonesAt : tonesAt+tonesEnd])
	src.WriteByte('\n')
	for _, name := range []string{"ktKindTone", "ktKindPill", "ktLossGroups", "ktLossListHTML", "ktLossClick", "ktDockLosses"} {
		fn := spaFunctionLine(html, name)
		if fn == "" {
			t.Fatalf("%s missing", name)
		}
		src.WriteString(fn)
		src.WriteByte('\n')
	}
	src.WriteString(checks)
	f := filepath.Join(t.TempDir(), "ktloss.js")
	if err := os.WriteFile(f, []byte(src.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(node, f).CombinedOutput(); err != nil {
		t.Errorf("%s checks failed:\n%s", what, out)
	}
}

const ktLossPrelude = `
const esc = s => String(s==null?'':s).replace(/[&<>"']/g, c => ({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c]));
const tr = k => k;
const trFill = (k, map) => { let s = tr(k); Object.keys(map||{}).forEach(n => { s = s.split('{'+n+'}').join(map[n]==null?'':String(map[n])); }); return s; };
const fmt = n => String(+n||0);
`

const ktLossChecks = `
let failed = 0;
const ok = (cond, what) => { if (!cond) { failed++; console.log('FAIL ' + what); } };
const eq = (got, want, what) => {
  const g = JSON.stringify(got), w = JSON.stringify(want);
  if (g !== w) { failed++; console.log('FAIL ' + what + '\n  got  ' + g + '\n  want ' + w); }
};
const losses = [
  {kind:'conflict', ref:'camp-a', detail:'id taken'},
  {kind:'conflict', ref:'camp-b', detail:'id taken'},
  {kind:'skipped', ref:'offer 1', detail:'no url'},
  {kind:'skipped', ref:'a&b', detail:'no url'},
  {kind:'approximated', ref:'s1', detail:'rounded'},
  {kind:'approximated', ref:'s2', detail:'rounded'},
  {kind:'approximated', ref:'s3', detail:'other'},
  {kind:'disabled', ref:'d1', detail:'stream off'},
  {kind:'disabled', ref:'d2', detail:'stream off'},
  {kind:'disabled', ref:'d3', detail:'stream off'},
  {kind:'disabled', ref:'d4', detail:'stream off'}
];
const grouped = ktLossGroups(losses);
eq(grouped.filter(g => g.kind==='conflict' && g.full).map(g => g.names[0]), ['camp-a','camp-b'], 'each conflict is its own row');
eq(grouped.filter(g => g.kind==='skipped' && g.full).map(g => g.names[0]), ['offer 1','a&b'], 'each skip is its own row');
eq(grouped.filter(g => g.kind==='approximated').map(g => [g.detail, g.count, g.names]), [['rounded', 2, ['s1','s2']], ['other', 1, ['s3']]], 'the same approximated reason is one row, a different reason stays');
eq(grouped.filter(g => g.kind==='disabled').map(g => [g.detail, g.count, g.names]), [['stream off', 4, ['d1','d2','d3']]], 'the same disabled reason is one row and keeps a few names');
const html = ktLossListHTML(losses, false);
const sections = html.split('<section>').slice(1).map(s => (s.match(/kt\.kind\.([a-z_]+)/)||[])[1]);
eq(sections, ['conflict','approximated','skipped','disabled'], 'the open list shows the four kinds in that order');
const lis = s => (s.match(/<li>/g)||[]).length;
const body = kind => html.split('<section>').slice(1).find(s => s.includes('kt.kind.'+kind)) || '';
eq([lis(body('conflict')), body('conflict').includes('camp-a'), body('conflict').includes('camp-b')], [2, true, true], 'conflict rows name each entity');
eq([lis(body('skipped')), body('skipped').includes('offer 1'), body('skipped').includes('a&amp;b'), body('skipped').includes('a&b<')], [2, true, true, false], 'skipped rows name each entity and escape it');
eq([lis(body('approximated')), body('approximated').includes('rounded'), body('approximated').includes('2 · s1, s2'), body('approximated').includes('other')], [2, true, true, true], 'approximated rows are the reason, the count and the names');
eq([lis(body('disabled')), body('disabled').includes('stream off'), body('disabled').includes('4 · d1, d2, d3'), body('disabled').includes('d4')], [1, true, true, false], 'disabled rows group the reason and stop after a few names');

function hit(n, p) {
  if (p.startsWith('[') && p.endsWith(']')) return Object.prototype.hasOwnProperty.call(n.attrs, p.slice(1, -1));
  if (p.startsWith('.')) return String(n.attrs.class||'').split(/\s+/).includes(p.slice(1));
  return n.tag === p;
}
function el(tag, attrs, parent) {
  return { tag, attrs: attrs||{}, parent, hidden: false, title: '',
    setAttribute(k, v){ this.attrs[k] = String(v); },
    closest(sel) {
      const parts = sel.split(',').map(s => s.trim());
      let n = this;
      while (n) { if (parts.some(p => hit(n, p))) return n; n = n.parent; }
      return null;
    } };
}
const all = [];
const track = n => { all.push(n); return n; };
const qa = sel => all.filter(n => n.closest(sel) === n);
const card = el('div', {class:'ntc busy'});
const title = el('div', {class:'nt-t'}, card);
const toggle = track(el('div', {'data-ktloss-toggle':'', class:'nt-note'}, card));
const list = track(el('div', {'data-ktloss':'', class:'kt-loss'}, card));
list.hidden = true;
const hide = el('button', {'data-ktact':'hide'}, card);
const item = el('li', {}, list);
KT_LOSS_OPEN = false;
ktLossClick({target: toggle});
ok(KT_LOSS_OPEN === true && list.hidden === false && toggle.attrs['aria-expanded'] === 'true', 'the warning row opens the list');
ktLossClick({target: title});
ok(KT_LOSS_OPEN === false && list.hidden === true, 'the transfer card closes the list');
ktLossClick({target: card});
ok(KT_LOSS_OPEN === true && list.hidden === false, 'the transfer card opens the list');
ktLossClick({target: hide});
ok(KT_LOSS_OPEN === true, 'a button on the card does not toggle');
ktLossClick({target: item});
ok(KT_LOSS_OPEN === true && list.hidden === false, 'a click inside the list does not toggle');
const more = losses.concat([{kind:'skipped', ref:'offer-new', detail:'later'}]);
const painted = ktDockLosses(more, true, false);
ok(painted.includes('aria-expanded="true"') && !painted.includes('data-ktloss hidden'), 'a later poll of the running job keeps the list open: ' + painted.slice(0, 180));
ok(painted.includes('offer-new') && painted.includes('later') && lis(painted) === 8, 'a later poll shows the new skipped row');
KT_LOSS_OPEN = false;
const shut = ktDockLosses(more, true, false);
ok(shut.includes('data-ktloss hidden') && shut.includes('offer-new'), 'a closed list still carries the latest rows');
ok(ktDockLosses([], true, false) === '', 'a running job with no warnings shows no row');
if (failed) { console.log(failed + ' check(s) failed'); process.exit(1); }
`

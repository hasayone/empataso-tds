//go:build uitest

package admin

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestNetLinkedFilter checks the networks toolbar plug cycles three ways and the choice is stored
// with the account page view. Grey is every network, green is a saved engine, red is no engine.
// An empty filter is a table row. t is the test handle. It returns nothing.
func TestNetLinkedFilter(t *testing.T) {
	html := spaSource()
	must(t, html, `button#net-linked{color:var(--muted)}`, "idle plug is the muted grey")
	must(t, html, `button#net-linked.on,button#net-linked.on:hover{background:var(--surface-2);border-color:var(--border-strong);color:var(--ok)}`, "green uses the ok accent")
	must(t, html, `button#net-linked.off,button#net-linked.off:hover{background:var(--surface-2);border-color:var(--border-strong);color:var(--bad)}`, "red uses the bad accent")
	for _, pair := range []string{
		`'net.linked.all':'All networks'`, `'net.linked':'With integration'`, `'net.linked.off':'Without integration'`,
		`'net.linked.all':'Все сети'`, `'net.linked':'С интеграцией'`, `'net.linked.off':'Без интеграции'`,
		`'net.linked.all':'Усі мережі'`, `'net.linked':'З інтеграцією'`, `'net.linked.off':'Без інтеграції'`,
	} {
		must(t, html, pair, pair)
	}
	btn := spaFunctionLine(html, "netLinkedBtn")
	must(t, btn, `id="net-linked"`, "the plug keeps its id")
	must(t, btn, `icon('plug')`, "the plug icon stays")
	must(t, btn, `mode==='on'?' on':mode==='off'?' off':''`, "grey has no extra class, green is on, red is off")
	must(t, spaFunctionLine(html, "netLinkedPressed"), `return 'false'`, "grey is not pressed")
	must(t, spaFunctionLine(html, "netLinkedPressed"), `return 'true'`, "green is pressed")
	must(t, spaFunctionLine(html, "netLinkedPressed"), `return 'mixed'`, "red is the third pressed value")
	must(t, spaFunctionLine(html, "netLinkedLabel"), `tr('net.linked.all')`, "grey label goes through tr")
	must(t, spaFunctionLine(html, "netLinkedLabel"), `tr('net.linked')`, "green label goes through tr")
	must(t, spaFunctionLine(html, "netLinkedLabel"), `tr('net.linked.off')`, "red label goes through tr")
	net := spaFunctionLine(html, "networks")
	must(t, net, `linkedBtn=netLinkedBtn()`, "the toolbar draws the plug")
	must(t, net, `beforeRefresh:linkedBtn`, "the plug sits left of refresh")
	must(t, net, `NET_LINK=netLinkNext(NET_LINK)`, "a click advances one step")
	must(t, net, `paintNetLinked(netLinked)`, "a click repaints the plug")
	must(t, net, `flushPageViews()`, "the choice is saved with the account")
	must(t, net, `netLinkKeeps(NET_LINK`, "the table uses the filter")
	must(t, net, `const emptyMsg=(catalogFiltered('networks')||netLinkMode(NET_LINK))?tr('Nothing matches'):tr('net.empty')`, "an empty filter is a table sentence")
	must(t, net, "<tr><td colspan=\"${ncols+1}\">${emptyMsg}</td></tr>", "an empty filter is a table row")
	click := spaBetween(html, "if(netLinked) netLinked.onclick=()=>{", "q('#netexport')")
	mustNot(t, click, "toast(", "an empty filter is not an error")
	must(t, spaFunctionLine(html, "pageViewFromGlobals"), `net_linked:netLinkStored(NET_LINK)`, "the live filter is written into the account view")
	must(t, spaFunctionLine(html, "applyPageViewSnapshot"), `NET_LINK=netLinkMode(net.net_linked)`, "a saved view restores the filter")
	must(t, spaFunctionLine(html, "collectPageViews"), `out.networks.net_linked=netLinkStored(page('networks').net_linked)`, "the stored value is normalized on save")
	must(t, spaFunctionLine(html, "applyPageViews"), `net.net_linked==='off'`, "without integration is accepted from the account")
	runNetLinkScript(t, html)
}

// runNetLinkScript executes the filter cycle and the stored-value round trip under node.
// html is the SPA source. t is the test handle. It returns nothing. A failed check fails the test.
func runNetLinkScript(t *testing.T, html string) {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not found — skipping the filter cycle")
	}
	var src strings.Builder
	for _, name := range []string{"netLinkMode", "netLinkNext", "netLinkStored", "netLinkKeeps"} {
		fn := spaFunctionLine(html, name)
		if fn == "" {
			t.Fatalf("%s not found in SPA", name)
		}
		src.WriteString(fn)
		src.WriteByte('\n')
	}
	src.WriteString(netLinkChecks)
	f := filepath.Join(t.TempDir(), "netlink.js")
	if err := os.WriteFile(f, []byte(src.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(node, f).CombinedOutput(); err != nil {
		t.Errorf("integration filter checks failed:\n%s", out)
	}
}

const netLinkChecks = `
let failed = 0;
function eq(got, want, what){
  const a = JSON.stringify(got), b = JSON.stringify(want);
  if(a !== b){ failed++; console.error(what + '\n got  ' + a + '\n want ' + b); }
}
eq([netLinkNext(''), netLinkNext('on'), netLinkNext('off')], ['on', 'off', ''], 'one click: grey, green, red');
eq(netLinkNext(netLinkNext(netLinkNext(''))), '', 'the fourth click is grey again');
eq(netLinkMode(true), 'on', 'a saved true is green');
eq(netLinkMode(false), '', 'a saved false is grey');
eq(netLinkMode('off'), 'off', 'a saved off is red');
eq(netLinkMode('yes'), '', 'junk is grey');
eq(netLinkStored(''), false, 'grey is stored as false');
eq(netLinkStored('on'), true, 'green is stored as true');
eq(netLinkStored('off'), 'off', 'red is stored as off');
let mode = '';
const save = () => netLinkStored(mode);
const load = (v) => { mode = netLinkMode(v); };
eq(save(), false, 'the first save is no filter');
load(save());
eq(mode, '', 'grey reloads');
mode = netLinkNext(mode);
eq([mode, save()], ['on', true], 'the second click is stored as true');
load(true);
eq(mode, 'on', 'legacy true reloads as green');
mode = netLinkNext(mode);
eq([mode, save()], ['off', 'off'], 'the third click is stored as off');
load('off');
eq(mode, 'off', 'off reloads as red');
mode = netLinkNext(mode);
eq(mode, '', 'the next click clears the filter');
load('yes');
eq(mode, '', 'a bad stored value clears the filter');
eq(netLinkKeeps('', 'affise') && netLinkKeeps('', ''), true, 'grey keeps every network');
eq(netLinkKeeps('on', 'affise'), true, 'green keeps a saved engine');
eq(netLinkKeeps('on', ' '), false, 'green drops a blank engine');
eq(netLinkKeeps('off', ''), true, 'red keeps a network without an engine');
eq(netLinkKeeps('off', 'affise'), false, 'red drops a saved engine');
if(failed) process.exit(1);
`

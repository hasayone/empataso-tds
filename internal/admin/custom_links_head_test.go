package admin

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hasayone/empataso-tds/internal/config"
)

// TestCustomLinkSlotKeys checks the ten slot keys and the keys that are refused.
// custom_url is slot 1, custom_url_2 … custom_url_10 are slots 2…10, and
// config.CustomLinkKey names the same slots. custom_url2, custom_url_1, custom_url_02
// and custom_url_11 are custom-link keys outside the slots. t is the test handle.
func TestCustomLinkSlotKeys(t *testing.T) {
	for i := 0; i < 10; i++ {
		key := config.CustomLinkKey(i)
		if slot, custom := customLinkSlot(key); !custom || slot != i+1 {
			t.Errorf("%s: slot %d custom %v, want slot %d", key, slot, custom, i+1)
		}
	}
	if got := config.CustomLinkKey(1); got != "custom_url_2" {
		t.Errorf("second key %q, want custom_url_2", got)
	}
	for _, key := range []string{"custom_url2", "custom_url10", "custom_url_1", "custom_url_02", "custom_url_11"} {
		if slot, custom := customLinkSlot(key); !custom || slot != 0 {
			t.Errorf("%s: slot %d custom %v, want a refused custom key", key, slot, custom)
		}
	}
	for _, key := range []string{"custom_urls", "custom_url_", "custom_url_x", "name"} {
		if _, custom := customLinkSlot(key); custom {
			t.Errorf("%s is not a custom-link key", key)
		}
	}
}

// TestSPACustomLinksHead checks the labeled links under the campaign address.
// One link is a plain line with its address and no menu. Two or more show only the first,
// as the button that opens the «Кастомные ссылки» list with the rest. The editor row shows the
// read-only key custom_url_2, and a line separates the labeled links from the campaign addresses.
// t is the test handle. It skips the node part when node is absent.
func TestSPACustomLinksHead(t *testing.T) {
	html := spaSource()
	menu := spaFunctionLine(html, "openCustomLinksMenu")
	must(t, menu, "customURLList(g).map(", "the list holds every link, the first one too")
	mustNot(t, menu, ".slice(1)", "no link stays outside the list")
	must(t, menu, "closeMenu()", "a click on a link closes the list")
	flow := spaFunctionLine(html, "renderFlow")
	copyAt, moreAt := strings.Index(flow, `id="copylink"`), strings.Index(flow, "${customLinksHead(g)}")
	if copyAt < 0 || moreAt < copyAt || strings.Index(flow[copyAt:moreAt], "</div>") >= 0 {
		t.Error("the list button must sit in the address row, right after the copy button")
	}
	mustNot(t, flow, `id="curls"`, "no long line of links under the campaign address")
	must(t, menu, "esc(tr('lnk.custom'))", "the list tab is translated")
	must(t, html, `<div class="curl-sep" role="separator"></div>`, "the links tab separates its sections")
	must(t, html, ".curl-sep{height:1px;margin:14px 0;background:var(--border)}", "the separator uses the theme border")
	const playMark = `M3.609 1.814L13.792 12 3.61 22.186a.996.996 0 0 1-.61-.92V2.734a1 1 0 0 1 .609-.92z`
	must(t, html, `gplay:'<path fill="currentColor" stroke="none" d="`+playMark, "the store icon is the Google Play mark in currentColor")
	must(t, html, `gconsole:'<path fill="currentColor" stroke="none" d="`+playMark, "the console icon starts from the same mark")
	must(t, html, `<path d="M16 21h6"/>',`, "the console icon adds its own stroke, so it differs from the store icon")
	must(t, html, `notion:'<path fill="currentColor" stroke="none" d="M4.459 4.208c.746.606`, "the Notion icon is a currentColor path")
	must(t, spaFunctionLine(html, "reservedLinkEditRow"), "own?icon(own[2])", "the key strip of a reserved row carries its icon")
	must(t, html, `['checker_4','Чекер','checker']`, "the checker campaign link has the mark of the checker button, not the link icon")
	must(t, html, `checker:'<path d="M7 6h15.5v4.4H2.7z"/>`, "the checker mark is the three bars of the #chk-open button")

	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not found")
	}
	var src strings.Builder
	src.WriteString(customLinksPrelude)
	for _, name := range []string{"customURLKey", "customURLList", "customLinkLine", "customLinksHead", "openCustomLinksMenu", "customLinkEditRow", "customLinkSlotList", "customLinkRowsHTML", "customLinkFreeSlot", "collectCustomLinks"} {
		fn := spaFunctionLine(html, name)
		if fn == "" {
			t.Fatalf("%s missing", name)
		}
		src.WriteString(fn)
		src.WriteByte('\n')
	}
	src.WriteString(customLinksChecks)
	f := filepath.Join(t.TempDir(), "curls.js")
	if err := os.WriteFile(f, []byte(src.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(node, f).CombinedOutput(); err != nil {
		t.Errorf("campaign link header checks failed:\n%s", out)
	}
}

const customLinksPrelude = `
const esc = s => String(s==null?'':s).replace(/[&<>"']/g, c => ({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c]));
const tr = k => k;
const icon = n => '<svg class="ic" data-i="'+n+'"></svg>';
const qa = (sel, root) => root.rows.filter(r => sel === '[data-curl]' || r.fields[sel]);
const q = (sel, row) => row.fields[sel] || null;
`

const customLinksChecks = `
let failed = 0;
const ok = (cond, what) => { if (!cond) { failed++; console.log('FAIL ' + what); } };
const eq = (got, want, what) => ok(got === want, what + ': got ' + JSON.stringify(got));
eq(customURLKey(1), 'custom_url', 'first key');
eq(customURLKey(2), 'custom_url_2', 'second key');
eq(customURLKey(10), 'custom_url_10', 'tenth key');
const one = customLinksHead({custom_url:{name:'Bundle ID', url:'https://example.com/app'}});
ok(one.includes('id="curl-more"') && one.includes('aria-haspopup="menu"') && one.includes('title="lnk.custom"'), 'even one link is folded into the list button');
ok(!one.includes('Bundle ID') && !one.includes('example.com/app') && !one.includes('<a '), 'the header holds the button only: no name, address or link line');
const two = customLinksHead({custom_url:{name:'Bundle ID', url:'https://example.com/app'}, custom_url_2:{name:'Bundle ID2', url:'https://example.com/app2'}});
ok(two.startsWith('<button') && two.includes('id="curl-more"') && !two.includes('Bundle ID2'), 'several links are one button too');
ok(customLinksHead({custom_url_2:{name:'Only', url:'https://example.com/o'}}).includes('id="curl-more"'), 'one filled slot past the first is listed as well');
eq(customLinksHead({}), '', 'no link, no button');
let shown = null, closed = 0;
const document = {createElement: () => ({})};
const menu = (anchor, items, cls) => { shown = {anchor, node:items[0].node, cls}; };
const closeMenu = () => { closed++; };
openCustomLinksMenu('anchor', {custom_url:{name:'Mine', url:'https://example.com/m'}, checker_1:{name:'Notion', url:'https://notion.example/p'}, checker_4:{name:'', url:'https://checker.example/apps/1'}});
ok(shown && shown.cls === 'curl-menu' && shown.anchor === 'anchor', 'the list opens under the button');
const html = shown.node.innerHTML;
ok(html.includes('lnk.custom') && html.indexOf('Notion') < html.indexOf('Чекер') && html.indexOf('Чекер') < html.indexOf('Mine'), 'the list shows the checker links first, then the own ones, under the tab');
ok(html.includes('data-i="notion"') && html.includes('data-i="checker"') && html.includes('data-i="link"'), 'the list lines keep their icons');
ok((html.match(/<a href="https:\/\/[^"]+" class="curl-line" target="_blank" rel="noopener noreferrer">/g) || []).length === 3, 'every line is a link that opens in a new tab');
shown.node.onclick({target:{closest: s => s === 'a.curl-line' ? {} : null}});
shown.node.onclick({target:{closest: () => null}});
eq(closed, 1, 'a click on a line closes the list, a click beside it does not');
const reserved = customURLList({custom_url:{name:'Mine', url:'https://example.com/m'}, checker_2:{name:'', url:'https://play.example/app'}, checker_1:{name:'Notion', url:'https://notion.example/p'}, checker_3:{name:'Tara Studio', url:''}});
eq(reserved.map(x => x.key + '=' + x.name).join(','), 'checker_1=Notion,checker_2=Google Play,custom_url=Mine', 'the links of the checker lead the header, then the ten slots; a nameless one shows its default name, an empty one is left out');
const onlyReserved = customLinkLine({key:'checker_1', name:'Notion', url:'https://notion.example/p'});
ok(onlyReserved.includes('Notion</span> - ') && onlyReserved.includes('<a href="https://notion.example/p"'), 'a reserved link reads like a custom one: name, dash, address');
const lines = ['checker_1', 'checker_2', 'checker_3', 'checker_4', 'custom_url'].map(key => customLinkLine({key, name:'n', url:'https://x.example/' + key}));
eq(lines.map(l => l.match(/data-i="([a-z]+)"/)[1]).join(','), 'notion,gplay,gconsole,checker,link', 'Notion, store, console and the checker campaign have their own icons; only a custom_url uses the link icon');
eq(new Set(lines.slice(0, 4).map(l => l.match(/data-i="([a-z]+)"/)[1])).size, 4, 'the four icons differ');
ok(customLinkEditRow(2, 'Bundle ID2', 'https://example.com/app2').includes('<span class="curl-key mono">custom_url_2</span>'), 'editor shows the read-only key custom_url_2');
const four = customURLList({custom_url:{name:'Mine', url:'https://example.com/m'}, checker_4:{name:'', url:'https://checker.example/apps/1'}, checker_1:{name:'Notion', url:'https://notion.example/p'}});
eq(four.map(x => x.key + '=' + x.name).join(','), 'checker_1=Notion,checker_4=Чекер,custom_url=Mine', 'the checker campaign link sits with the checker links and keeps its default name');
ok(!customLinkEditRow(1, 'a', 'https://example.com/a').includes('data-curl-del'), 'the first row has no delete button');
for (const i of [2, 3, 10]) {
  const row = customLinkEditRow(i, 'a', 'https://example.com/a');
  ok(row.includes('data-curl-del') && row.includes('aria-label="lnk.custom.del"') && row.includes('title="lnk.custom.del"'), 'row ' + i + ' has a labeled delete button');
}
eq(customLinkSlotList({custom_url_3:{name:'c', url:'https://example.com/c'}, custom_url_2:{name:'', url:''}}).join(','), '1,3', 'an emptied slot is not painted and the next one keeps its number');
const gapRows = customLinkRowsHTML({custom_url:{name:'a', url:'https://example.com/a'}, custom_url_3:{name:'c', url:'https://example.com/c'}});
ok(gapRows.includes('data-curl="3"') && !gapRows.includes('data-curl="2"'), 'rows keep their slot numbers');
const mkRow = (i, name, url) => ({dataset:{curl:String(i)}, fields:{'[data-curl-name]':{value:name}, '[data-curl-url]':{value:url}}});
const rowsOf = list => ({rows: list});
eq(customLinkFreeSlot(rowsOf([mkRow(1, 'a', 'u'), mkRow(3, 'c', 'u')])), 2, 'the plus takes the lowest free number');
eq(customLinkFreeSlot(rowsOf(Array.from({length: 10}, (_, k) => mkRow(k + 1, 'n', 'u')))), 0, 'ten rows leave no free number');
const camp = {custom_url:{name:'a', url:'https://example.com/a'}, custom_url_2:{name:'b', url:'https://example.com/b'}, custom_url_3:{name:'c', url:'https://example.com/c'}, checker_1:{name:'Notion', url:'https://notion.example/p'}, checker_4:{name:'Чекер', url:'https://checker.example/apps/1'}};
collectCustomLinks(rowsOf([mkRow(1, 'a', 'https://example.com/a'), mkRow(3, 'c', 'https://example.com/c')]), camp);
ok(camp.custom_url_2 === undefined, 'the deleted second link is cleared');
ok(camp.custom_url && camp.custom_url.url === 'https://example.com/a' && camp.custom_url_3 && camp.custom_url_3.name === 'c', 'the first and the third link stay under their keys');
ok(camp.checker_1 && camp.checker_4 && camp.checker_1.url === 'https://notion.example/p', 'the checker links are not touched');
if (failed) process.exit(1);
`

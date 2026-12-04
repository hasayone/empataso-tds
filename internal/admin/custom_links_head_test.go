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
	must(t, menu, "customURLList(g).slice(1)", "the list holds the links after the first")
	must(t, menu, "esc(tr('lnk.custom'))", "the list tab is translated")
	must(t, html, `<div class="curl-sep" role="separator"></div>`, "the links tab separates its sections")
	must(t, html, ".curl-sep{height:1px;margin:14px 0;background:var(--border)}", "the separator uses the theme border")

	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not found")
	}
	var src strings.Builder
	src.WriteString(customLinksPrelude)
	for _, name := range []string{"customURLKey", "customURLList", "customLinkLine", "customLinksHead", "customLinkEditRow"} {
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
`

const customLinksChecks = `
let failed = 0;
const ok = (cond, what) => { if (!cond) { failed++; console.log('FAIL ' + what); } };
const eq = (got, want, what) => ok(got === want, what + ': got ' + JSON.stringify(got));
eq(customURLKey(1), 'custom_url', 'first key');
eq(customURLKey(2), 'custom_url_2', 'second key');
eq(customURLKey(10), 'custom_url_10', 'tenth key');
const one = customLinksHead({custom_url:{name:'Bundle ID', url:'https://example.com/app'}});
ok(!one.includes('curl-more') && !one.includes('aria-haspopup'), 'one link has no menu');
ok(one.includes('<a href="https://example.com/app"'), 'one link opens its address');
ok(one.includes('Bundle ID</span> - '), 'one link reads name, dash, address');
const two = customLinksHead({custom_url:{name:'Bundle ID', url:'https://example.com/app'}, custom_url_2:{name:'Bundle ID2', url:'https://example.com/app2'}});
ok(two.includes('id="curl-more"') && two.includes('aria-haspopup="menu"'), 'two links open the menu');
ok(two.includes('title="lnk.custom"'), 'the menu is the custom links tab');
ok(!two.includes('Bundle ID2') && !two.includes('example.com/app2'), 'the second link is not a header line');
ok(!two.includes('<a '), 'the first line inside the button is not a nested link');
ok(customLinksHead({custom_url_2:{name:'Only', url:'https://example.com/o'}}).includes('<a href="https://example.com/o"'), 'one filled slot past the first is still one line');
eq(customLinksHead({}), '', 'no link, no header');
const reserved = customURLList({custom_url:{name:'Mine', url:'https://example.com/m'}, change_me_2:{name:'', url:'https://play.example/app'}, change_me_1:{name:'Notion URL', url:'https://notion.example/p'}, change_me_3:{name:'Console URL', url:''}});
eq(reserved.map(x => x.key + '=' + x.name).join(','), 'custom_url=Mine,change_me_1=Notion URL,change_me_2=App URL', 'reserved links follow the ten slots, a nameless one shows its default name, an empty one is left out');
const onlyReserved = customLinksHead({change_me_1:{name:'Notion URL', url:'https://notion.example/p'}});
ok(onlyReserved.includes('Notion URL</span> - ') && onlyReserved.includes('<a href="https://notion.example/p"'), 'a reserved link reads like a custom one: name, dash, address');
ok(customLinkEditRow(2, 'Bundle ID2', 'https://example.com/app2').includes('<span class="curl-key mono">custom_url_2</span>'), 'editor shows the read-only key custom_url_2');
if (failed) process.exit(1);
`

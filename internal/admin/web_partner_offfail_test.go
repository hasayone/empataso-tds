//go:build uitest

package admin

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestPartnerOffersFailText runs the failure line of the offers tab under node: each partner_status
// of a 502 gets its own reason and never the text of another status, 409 asks to save the engine,
// and an error without partner_status keeps the usual error text. It skips when node is absent.
func TestPartnerOffersFailText(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not found — skipping the offers failure checks")
	}
	html := spaSource()
	var src strings.Builder
	src.WriteString("const tr=k=>'T:'+k;\nconst errText=e=>'E:'+e.message;\n")
	for _, name := range []string{"partnerErrStatus", "partnerFailText", "partnerProbePath"} {
		fn := spaFunctionLine(html, name)
		if fn == "" {
			t.Fatalf("%s not found in SPA", name)
		}
		src.WriteString(fn + "\n")
	}
	src.WriteString(`
let failed = 0;
const eq = (a, b, w) => { if (a !== b) { failed++; console.log('FAIL ' + w + ': got ' + JSON.stringify(a) + ', want ' + JSON.stringify(b)); } };
const bad = (status, message) => ({status: 502, message, body: {code: 'bad_gateway', error: message, params: {partner_status: status}}});
eq(partnerFailText(bad('auth_error', 'partner refused the key')), 'T:pt.why.auth_error', 'a refused key says so');
eq(partnerFailText(bad('platform_error', 'partner platform error')), 'T:pt.why.platform_error', 'a 5xx says platform error');
eq(partnerFailText(bad('stale', 'partner unavailable')), 'T:pt.why.stale', 'a cut or lost answer is not a changed format');
eq(partnerFailText(bad('format_changed', 'partner format changed')), 'T:pt.why.format_changed', 'only a missing list says changed format');
eq(partnerFailText({status: 409, message: 'no token', body: {}}), 'T:pt.stats.need', '409 asks to save the engine first');
eq(partnerFailText({status: 500, message: 'boom', body: {}}), 'E:boom', 'an error without partner_status keeps its text');
eq(partnerFailText(new Error('offline')), 'E:offline', 'a network error keeps its text');
eq(partnerFailText(bad('something_new', 'x')), 'E:x', 'an unknown status keeps the usual text');
eq(partnerFailText({status: 404, message: 'no_method', body: {code: 'no_method', error: 'no_method'}}), 'T:pt.why.no_method', 'a missing method is not a generic failure');
eq(partnerProbePath('fcp', {balance:true, offers:true}), '/api/partners/fcp/balance', 'a balance engine is checked on the balance');
eq(partnerProbePath('fcp', {balance:false, offers:true, stats:true}), '/api/partners/fcp/offers', 'Alanbase is checked on offers, not on a missing balance');
eq(partnerProbePath('n 1', {stats:true}, '2026-01-02'), '/api/partners/n%201/stats?from=2026-01-02&to=2026-01-02', 'statistics use one day and do not sum');
eq(partnerProbePath('n', {conversions:true}, '2026-01-02'), '/api/partners/n/conversions?from=2026-01-02&to=2026-01-02', 'conversions are the last probe');
eq(partnerProbePath('n', {}), '', 'an engine with no cabinet method is not called');
if (failed) process.exit(1);
`)
	file := filepath.Join(t.TempDir(), "offfail.js")
	if err := os.WriteFile(file, []byte(src.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(node, file).CombinedOutput(); err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
}

// TestPartnerOffersButtonWiring checks that Show of the offers tab asks GET /api/partners/{id}/offers,
// a live call, writes its failure through partnerFailText, and does not store the answer as the snapshot.
func TestPartnerOffersButtonWiring(t *testing.T) {
	html := spaSource()
	must(t, html, "await call('GET','/api/partners/'+encodeURIComponent(id)+'/offers')", "the button asks the live offers route")
	must(t, html, "outOff.innerHTML=calloutHTML('err',partnerFailText(err))", "a failure shows the reason of its partner_status")
	for _, status := range []string{"auth_error", "format_changed", "platform_error", "stale"} {
		for _, key := range []string{"'pt.why." + status + "':"} {
			if n := strings.Count(html, key); n != 3 {
				t.Errorf("%s is translated %d times, want 3 (en, ru, uk)", key, n)
			}
		}
	}
}

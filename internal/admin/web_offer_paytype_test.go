package admin

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestOfferPayTypeHelpers runs the payout type helpers of the offer dialog under node.
// The three radios CPA, CPC and CPL must keep what is stored: opening and saving an offer
// with cpl leaves cpl, an empty or unknown type reads as cpa, and the tables show the
// type in upper case. The test is skipped when node is not installed.
func TestOfferPayTypeHelpers(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not found: skipping the payout type helper checks")
	}
	html := spaSource()
	var prelude strings.Builder
	prelude.WriteString("const esc=s=>String(s), tr=k=>k;\n")
	prelude.WriteString("const OFFER_PAY_MODELS=" + spaBetween(html, "const OFFER_PAY_MODELS=", ";\n")[len("const OFFER_PAY_MODELS="):] + ";\n")
	for _, name := range []string{"offerPayModel", "offerPayKind", "offerPayChoice", "readOfferPayModel"} {
		fn := spaFunctionLine(html, name)
		if fn == "" {
			t.Fatalf("%s not found in SPA", name)
		}
		prelude.WriteString(fn)
		prelude.WriteByte('\n')
	}
	f := filepath.Join(t.TempDir(), "paytype.js")
	if err := os.WriteFile(f, []byte(prelude.String()+payTypeChecks), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(node, f).CombinedOutput(); err != nil {
		t.Errorf("payout type checks failed:\n%s", out)
	}
}

// payTypeChecks is the node script of TestOfferPayTypeHelpers; it exits 1 on the first wrong answer.
const payTypeChecks = `
let failed = 0;
const eq = (got, want, what) => {
  if (got !== want) { failed++; console.log('FAIL ' + what + ': got ' + JSON.stringify(got) + ', want ' + JSON.stringify(want)); }
};
eq(offerPayModel('cpl'), 'cpl', 'cpl stays cpl');
eq(offerPayModel(' CPL '), 'cpl', 'case and spaces are ignored');
eq(offerPayModel('cpc'), 'cpc', 'cpc stays cpc');
eq(offerPayModel('cpa'), 'cpa', 'cpa stays cpa');
eq(offerPayModel(''), 'cpa', 'empty is cpa');
eq(offerPayModel(undefined), 'cpa', 'missing is cpa');
eq(offerPayModel('revshare'), 'cpa', 'unknown is cpa');
eq(offerPayKind({payout_model:'cpl'}), 'CPL', 'table shows CPL');
eq(offerPayKind({payout_model:'cpc'}), 'CPC', 'table shows CPC');
eq(offerPayKind({payout_model:''}), 'CPA', 'empty model shows CPA');
eq(offerPayKind({}), 'CPA', 'no model shows CPA');
eq(offerPayKind(null), 'CPA', 'no offer shows CPA');
for (const m of ['cpa', 'cpc', 'cpl']) {
  const h = offerPayChoice('opay', m);
  eq((h.match(/type="radio"/g) || []).length, 3, 'three radios for ' + m);
  eq((h.match(/ checked/g) || []).length, 1, 'one radio checked for ' + m);
  eq(h.includes('id="om' + m + '" value="' + m + '" checked'), true, m + ' is the checked one');
}
var q = () => ({value: 'cpl'});
eq(readOfferPayModel({}), 'cpl', 'saving reads cpl and does not turn it into cpa');
q = () => null;
eq(readOfferPayModel({}), 'cpa', 'no radio checked saves cpa');
if (failed) process.exit(1);
`

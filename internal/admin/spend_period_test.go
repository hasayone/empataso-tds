package admin

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// TestSpendHitsPeriod checks the cost list against the header period.
// "Today" hides an entry that ended at the start of today. "All time" keeps it.
// An entry that starts yesterday and ends today stays, because the windows overlap.
// The previous cost is that hidden entry: Today still returns it, and All time does not repeat it.
func TestSpendHitsPeriod(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not found")
	}
	html := spaSource()
	var b []byte
	for _, name := range []string{"overlapShare", "spendHitsPeriod", "spendPrevEntry"} {
		fn := spaFunctionLine(html, name)
		if fn == "" {
			t.Fatalf("%s missing", name)
		}
		b = append(b, fn...)
		b = append(b, '\n')
	}
	b = append(b, []byte(spendPeriodChecks)...)
	f := filepath.Join(t.TempDir(), "spend-period.js")
	if err := os.WriteFile(f, b, 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(node, f).CombinedOutput(); err != nil {
		t.Fatalf("period filter failed:\n%s", out)
	}
}

const spendPeriodChecks = `
function eq(got, want, msg){
  if(got!==want){ console.error(msg+': got '+got+' want '+want); process.exitCode=1; }
}
const y0=Date.parse('2026-12-05T00:00:00Z');
const y1=Date.parse('2026-12-06T00:00:00Z');
const t1=Date.parse('2026-12-06T20:25:00Z');
const yesterday={from:new Date(y0).toISOString(), to:new Date(y1).toISOString()};
eq(spendHitsPeriod(yesterday, 'today', y1, t1), false, 'today hides an entry that is only yesterday');
eq(spendHitsPeriod(yesterday, 'all', y1, t1), true, 'all time shows the yesterday entry');
const cross={from:new Date(y0).toISOString(), to:new Date(y1+3600000).toISOString()};
eq(spendHitsPeriod(cross, 'today', y1, t1), true, 'an entry that reaches into today stays');
const older={id:'old', group_id:'g', from:new Date(y0-86400000).toISOString(), to:new Date(y0).toISOString()};
const yRow={id:'y', group_id:'g', from:new Date(y0).toISOString(), to:new Date(y1).toISOString()};
const tRow={id:'t', group_id:'g', from:new Date(y1).toISOString(), to:new Date(t1).toISOString()};
const prev=spendPrevEntry([older, yRow, tRow], 'g', 'today', y1, t1);
eq(prev&&prev.id, 'y', 'today still shows the cost that ended as today began');
eq(spendPrevEntry([tRow], 'g', 'today', y1, t1), null, 'today with no earlier cost has no previous row');
eq(spendPrevEntry([yRow, tRow], 'g', 'all', y1, t1), null, 'all time does not repeat a cost already in the list');
eq(spendPrevEntry([{id:'o', group_id:'other', from:new Date(y0).toISOString(), to:new Date(y1).toISOString()}, tRow], 'g', 'today', y1, t1), null, 'another campaign is not the previous cost');
`

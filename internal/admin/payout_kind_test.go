package admin

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/hasayone/empataso-tds/internal/config"
	"github.com/hasayone/empataso-tds/internal/store"
)

// kindOffers are the offers of the payout type tests: one of every type, one with no type, and the
// ids "gone" and "" that are not in the catalog.
var kindOffers = []config.Offer{
	{ID: "o-cpl", PayoutModel: "cpl"},
	{ID: "o-cpa", PayoutModel: "cpa"},
	{ID: "o-cpc", PayoutModel: "cpc"},
	{ID: "o-none"},
}

// kindWant is the payout type cell the journals and the report must show for each offer id.
var kindWant = map[string]string{"o-cpl": "CPL", "o-cpa": "CPA", "o-cpc": "CPC", "o-none": "CPA", "gone": "", "": ""}

// kindIDs lists the offer ids of kindWant in a fixed order.
var kindIDs = []string{"o-cpl", "o-cpa", "o-cpc", "o-none", "gone", ""}

// kindStats answers the click journal, the conversion journal and the period report with one row per offer id of kindIDs.
type kindStats struct{ fakeStats }

func (kindStats) Logs(context.Context, store.LogFilter) ([]store.LogRow, int64, error) {
	var rows []store.LogRow
	for i, id := range kindIDs {
		rows = append(rows, store.LogRow{CID: "c" + string(rune('a'+i)), OfferID: id})
	}
	return rows, int64(len(rows)), nil
}

func kindPostbacks() []store.PostbackRow {
	var rows []store.PostbackRow
	for i, id := range kindIDs {
		rows = append(rows, store.PostbackRow{CID: "c" + string(rune('a'+i)), Offer: id, Status: "sale"})
	}
	return rows
}

func (kindStats) QueryPostbacks(context.Context, store.PostbackQuery) ([]store.PostbackRow, store.PostbackTotals, error) {
	rows := kindPostbacks()
	return rows, store.PostbackTotals{Count: int64(len(rows))}, nil
}

func (kindStats) EachPostback(_ context.Context, _ store.PostbackQuery, _ int, prepare func(store.PostbackTotals) error, fn func(store.PostbackRow) error) (bool, error) {
	rows := kindPostbacks()
	if err := prepare(store.PostbackTotals{Count: int64(len(rows))}); err != nil {
		return false, err
	}
	for _, r := range rows {
		if err := fn(r); err != nil {
			return false, err
		}
	}
	return false, nil
}

func kindSlice() []store.SliceRow {
	var rows []store.SliceRow
	for i, id := range kindIDs {
		rows = append(rows, store.SliceRow{Group: "g", Stream: "s", Country: "ru", Offer: id, Hits: int64(10 - i)})
	}
	return rows
}

func (kindStats) Slice(context.Context, time.Time, time.Time) ([]store.SliceRow, error) {
	return kindSlice(), nil
}

func (kindStats) SliceFiltered(context.Context, time.Time, time.Time, []store.Cond) ([]store.SliceRow, error) {
	return kindSlice(), nil
}

// kindRig is an admin server over kindStats with the catalog kindOffers.
func kindRig(t *testing.T) *rolesRig {
	t.Helper()
	rig := newRolesRigStats(t, "", kindStats{})
	saveKindOffers(t, rig, kindOffers)
	return rig
}

// saveKindOffers replaces the offer catalog of the rig.
func saveKindOffers(t *testing.T, rig *rolesRig, list []config.Offer) {
	t.Helper()
	if err := rig.s.cfg.Offers.Save(context.Background(), list); err != nil {
		t.Fatal(err)
	}
}

// checkKinds fails when a row of offers has a payout type other than the one the catalog gives.
func checkKinds(t *testing.T, what string, offers, kinds []string) {
	t.Helper()
	if len(offers) != len(kindIDs) || len(kinds) != len(kindIDs) {
		t.Fatalf("%s: %d offers and %d kinds, want %d rows", what, len(offers), len(kinds), len(kindIDs))
	}
	for i, id := range offers {
		if kinds[i] != kindWant[id] {
			t.Errorf("%s: offer %q shows %q, want %q", what, id, kinds[i], kindWant[id])
		}
	}
}

func TestLogsShowPayoutKind(t *testing.T) {
	rig := kindRig(t)
	code, body := rig.get(t, rig.admin, "/api/logs")
	if code != 200 {
		t.Fatalf("logs %d %s", code, body)
	}
	var out struct {
		Rows []store.LogRow `json:"rows"`
	}
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatal(err)
	}
	var offers, kinds []string
	for _, r := range out.Rows {
		offers, kinds = append(offers, r.OfferID), append(kinds, r.PayoutKind)
	}
	checkKinds(t, "click journal", offers, kinds)
}

func TestPostbacksShowPayoutKind(t *testing.T) {
	rig := kindRig(t)
	code, body := rig.get(t, rig.admin, "/api/postbacks")
	if code != 200 {
		t.Fatalf("postbacks %d %s", code, body)
	}
	var out struct {
		Rows []store.PostbackRow `json:"rows"`
	}
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatal(err)
	}
	var offers, kinds []string
	for _, r := range out.Rows {
		offers, kinds = append(offers, r.Offer), append(kinds, r.PayoutKind)
	}
	checkKinds(t, "conversion journal", offers, kinds)

	saveKindOffers(t, rig, []config.Offer{{ID: "o-cpl", PayoutModel: "cpa"}, {ID: "o-cpa", PayoutModel: "cpl"}})
	_, body = rig.get(t, rig.admin, "/api/postbacks")
	out.Rows = nil
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatal(err)
	}
	if out.Rows[0].PayoutKind != "CPA" || out.Rows[1].PayoutKind != "CPL" || out.Rows[2].PayoutKind != "" {
		t.Fatalf("after the catalog changed the rows show %q %q %q, want the current types CPA CPL and an empty cell for a deleted offer",
			out.Rows[0].PayoutKind, out.Rows[1].PayoutKind, out.Rows[2].PayoutKind)
	}
}

// csvColumns reads the CSV body and returns the cells of the named columns, one slice per column.
func csvColumns(t *testing.T, body string, names ...string) [][]string {
	t.Helper()
	recs, err := csv.NewReader(strings.NewReader(body)).ReadAll()
	if err != nil || len(recs) < 2 {
		t.Fatalf("csv err=%v rows=%d", err, len(recs))
	}
	out := make([][]string, len(names))
	for n, name := range names {
		at := -1
		for i, h := range recs[0] {
			if h == name {
				at = i
			}
		}
		if at < 0 {
			t.Fatalf("no column %s in %v", name, recs[0])
		}
		for _, rec := range recs[1:] {
			out[n] = append(out[n], rec[at])
		}
	}
	return out
}

func TestExportsHavePayoutKindColumn(t *testing.T) {
	rig := kindRig(t)
	for _, path := range []string{"/api/logs/export", "/api/postbacks/export"} {
		code, body := rig.get(t, rig.admin, path)
		if code != 200 {
			t.Fatalf("%s %d %s", path, code, body)
		}
		cols := csvColumns(t, body, "offer_id", "payout_kind")
		checkKinds(t, path, cols[0], cols[1])
	}
	if head := logExportHeader(); head[indexOf(head, "offer_id")+1] != "payout_kind" {
		t.Errorf("the click export puts payout_kind after offer_id: %v", head)
	}
	if head := postbackExportHeader(); head[indexOf(head, "offer_id")+1] != "payout_kind" {
		t.Errorf("the conversion export puts payout_kind after offer_id: %v", head)
	}
}

// indexOf returns the position of name in list, or -1.
func indexOf(list []string, name string) int {
	for i, v := range list {
		if v == name {
			return i
		}
	}
	return -1
}

func TestReportShowsPayoutKind(t *testing.T) {
	rig := kindRig(t)
	for name, path := range map[string]string{"plain": "/api/report", "meta": "/api/report?meta=1", "paged": "/api/report?limit=50&sort=hits"} {
		code, body := rig.get(t, rig.admin, path)
		if code != 200 {
			t.Fatalf("%s %d %s", name, code, body)
		}
		var rows []store.SliceRow
		switch name {
		case "plain":
			if err := json.Unmarshal([]byte(body), &rows); err != nil {
				t.Fatal(err)
			}
		default:
			var out struct {
				Rows []store.SliceRow `json:"rows"`
			}
			if err := json.Unmarshal([]byte(body), &out); err != nil {
				t.Fatal(err)
			}
			rows = out.Rows
		}
		var offers, kinds []string
		for _, r := range rows {
			offers, kinds = append(offers, r.Offer), append(kinds, r.PayoutKind)
		}
		checkKinds(t, "report "+name, offers, kinds)
	}
}

// TestPayoutKindNotInPerformanceOrTotals checks the payout type stays out of the sums: the performance
// rows of the dashboard have no such key, and the total row of the report does not name the column.
func TestPayoutKindNotInPerformanceOrTotals(t *testing.T) {
	rig := newRolesRig(t, "")
	code, body := rig.get(t, rig.admin, "/api/stats/performance")
	if code != 200 {
		t.Fatalf("performance %d %s", code, body)
	}
	if strings.Contains(body, "payout_kind") {
		t.Errorf("the performance rows must not carry the payout type: %s", body)
	}
	if strings.Contains(spaFunctionLine(spaSource(), "reportTotalCells"), "payout_kind") {
		t.Error("the report total row must not carry the payout type")
	}
}

// TestPayoutKindHiddenWithOffer checks a viewer who may not see the offer does not see its payout type
// in the JSON or in the CSV.
func TestPayoutKindHiddenWithOffer(t *testing.T) {
	rig := kindRig(t)
	rig.hide(t, "offer_id")
	for _, path := range []string{"/api/logs", "/api/postbacks", "/api/report", "/api/logs/export", "/api/postbacks/export"} {
		code, body := rig.get(t, rig.user, path)
		if code != 200 {
			t.Fatalf("%s %d %s", path, code, body)
		}
		if strings.Contains(body, "payout_kind") || strings.Contains(body, "CPL") {
			t.Errorf("%s shows the payout type of a hidden offer: %s", path, body)
		}
	}
}

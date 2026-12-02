package admin

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestAffiseOffersAcceptsCabinetShapes checks the offer answers of a cabinet that the first
// parser took for a changed format: no status, status as text, the list inside data, a numeric
// or text id, a title as a number, fields and pagination written as empty lists.
func TestAffiseOffersAcceptsCabinetShapes(t *testing.T) {
	cases := []struct {
		name, body string
		want       []OfferRow
		total      int
		next       int
	}{
		{"no status, list in offers",
			`{"offers":[{"id":5,"title":"Five"}],"pagination":{"total_count":1,"next_page":0}}`,
			[]OfferRow{{5, "Five", "active"}}, 1, 0},
		{"status as text and id as text",
			`{"status":"1","offers":[{"id":"77","title":"Seventy","status":"active"}]}`,
			[]OfferRow{{77, "Seventy", "active"}}, 1, 0},
		{"list one level down in data",
			`{"status":1,"data":{"offers":[{"id":8,"title":"Eight","status":1}],"pagination":{"total_count":9,"next_page":2}}}`,
			[]OfferRow{{8, "Eight", "active"}}, 1, 0},
		{"list in result.offers with a status text",
			`{"status":"success","result":{"offers":[{"id":9,"name":"Nine","status":"stopped"}]}}`,
			[]OfferRow{{9, "Nine", "stopped"}}, 1, 0},
		{"offer_id instead of id, title as a number",
			`{"status":1,"offers":[{"offer_id":"31","title":12345}]}`,
			[]OfferRow{{31, "12345", "active"}}, 1, 0},
		{"empty fields written as lists, pagination as a list",
			`{"status":1,"offers":[{"id":4,"title":"Four","status":[],"stop_at":[],"required_approval":[],"payments":[]}],"pagination":[]}`,
			[]OfferRow{{4, "Four", "active"}}, 1, 0},
		{"approval as a number and as a text",
			`{"offers":[{"id":1,"title":"A","required_approval":1},{"id":2,"title":"B","required_approval":"true"},{"id":3,"title":"C","stop_at":"2026-12-31"}]}`,
			[]OfferRow{{1, "A", "approval"}, {2, "B", "approval"}, {3, "C", "stopped"}}, 3, 0},
		{"status as a boolean and null",
			`{"status":1,"offers":[{"id":1,"title":"On","status":true},{"id":2,"title":"Off","status":false},{"id":3,"title":"Null","status":null}]}`,
			[]OfferRow{{1, "On", "active"}, {2, "Off", "paused"}, {3, "Null", "active"}}, 3, 0},
		{"page with the next page and the total",
			`{"status":1,"offers":[{"id":1,"title":"A"}],"pagination":{"total_count":"40","next_page":"2"}}`,
			[]OfferRow{{1, "A", "active"}}, 40, 2},
		{"empty list",
			`{"status":1,"offers":[],"pagination":{"total_count":0}}`, []OfferRow{}, 0, 0},
		{"list written as null",
			`{"status":1,"offers":null}`, []OfferRow{}, 0, 0},
		{"list written as an empty object",
			`{"status":1,"offers":{}}`, []OfferRow{}, 0, 0},
	}
	for _, c := range cases {
		rows, total, next, err := parseAffiseOffers([]byte(c.body))
		if err != nil {
			t.Errorf("%s: err %v", c.name, err)
			continue
		}
		if !reflect.DeepEqual(rows, c.want) || total != c.total || next != c.next {
			t.Errorf("%s: rows %+v total %d next %d, want %+v total %d next %d", c.name, rows, total, next, c.want, c.total, c.next)
		}
	}
}

// TestAffiseOffersRealFormatChange keeps ErrFormat for answers that have no offer list at all.
func TestAffiseOffersRealFormatChange(t *testing.T) {
	for name, body := range map[string]string{
		"not json":       `<html>`,
		"status failure": `{"status":0,"offers":[]}`,
		"status error":   `{"status":"error","offers":[{"id":1}]}`,
		"no list":        `{"status":1,"pagination":{"total_count":0}}`,
		"list is a text": `{"status":1,"offers":"none"}`,
		"top is a list":  `[{"id":1}]`,
		"empty object":   `{}`,
	} {
		if _, _, _, err := parseAffiseOffers([]byte(body)); !errors.Is(err, ErrFormat) {
			t.Errorf("%s: err %v, want ErrFormat", name, err)
		}
	}
}

// TestAffiseFetchOffersFailureStatuses checks the status a failed offers call gets: 401 is a
// refused key, HTTP 5xx a platform error and only an unknown shape a changed format.
func TestAffiseFetchOffersFailureStatuses(t *testing.T) {
	for name, c := range map[string]struct {
		code   int
		body   string
		status string
	}{
		"key refused":   {401, "", partnerAuthError},
		"cabinet 503":   {503, "down", partnerPlatformError},
		"unknown shape": {200, `{"status":1}`, partnerFormatChange},
	} {
		f := newAffiseServer(t, c.code, c.body)
		_, err := affiseTestDriver(f.srv.URL).FetchOffers(context.Background(), Creds{Token: partnerTestToken})
		if err == nil || partnerFailStatus(err) != c.status {
			t.Errorf("%s: err %v status %q, want %q", name, err, partnerFailStatus(err), c.status)
		}
	}
}

// TestAffiseFetchOffersTextIDs checks that a cabinet answer with no status, text ids and the list
// in data gives rows through the driver, not a changed format.
func TestAffiseFetchOffersTextIDs(t *testing.T) {
	f := newAffiseServer(t, 200, `{"data":[{"id":"1","title":"One"}],"pagination":{"total_count":1}}`)
	rows, err := affiseTestDriver(f.srv.URL).FetchOffers(context.Background(), Creds{Token: partnerTestToken})
	if err != nil || len(rows) != 1 || rows[0].ID != 1 || rows[0].Title != "One" {
		t.Fatalf("rows %+v err %v", rows, err)
	}
}

// offersFake is a fake partner driver that also lists offers.
type offersFake struct {
	*fakePartner
	omu  sync.Mutex
	rows []OfferRow
	err  error
}

// FetchOffers returns the rows the test set.
func (o *offersFake) FetchOffers(ctx context.Context, c Creds) ([]OfferRow, error) {
	o.omu.Lock()
	defer o.omu.Unlock()
	return o.rows, o.err
}

// TestPartnerOffersShowKeepsSnapshot checks that «Показать» on the offers tab answers with the rows
// of the cabinet and leaves the stored snapshot, with its today and week data, as it was.
func TestPartnerOffersShowKeepsSnapshot(t *testing.T) {
	e := newPartnersEnv(t)
	base := registerFake(t, "test-p-offers", true, true)
	base.spec.Offers = true
	base.rows = []StatRow{{Date: "2026-12-01", Currency: "USD", Profit: "1"}}
	fake := &offersFake{fakePartner: base, rows: []OfferRow{{ID: 1, Title: "Synced", Status: "active"}}}
	RegisterDriver(fake)
	e.put(t, "1", map[string]any{"driver_id": "test-p-offers", "token": partnerTestToken})
	e.tick()
	read := func() partnerSnap {
		e.s.partners.mu.RLock()
		defer e.s.partners.mu.RUnlock()
		return e.s.partners.snaps["1"]
	}
	before := read()
	if len(before.TodayOffers) != 1 || len(before.WeekStats) == 0 {
		t.Fatalf("snapshot after sync %+v", before)
	}
	fake.omu.Lock()
	fake.rows = []OfferRow{{ID: 7, Title: "Shown", Status: "paused"}, {ID: 8, Title: "Second", Status: "active"}}
	fake.omu.Unlock()
	e.clock.advance(time.Minute)
	code, raw := e.do(t, http.MethodGet, "/api/partners/1/offers", nil)
	if code != http.StatusOK || !strings.Contains(raw, `"Shown"`) || !strings.Contains(raw, `"Second"`) {
		t.Fatalf("show %d %s", code, raw)
	}
	if after := read(); !reflect.DeepEqual(before, after) {
		t.Fatalf("snapshot changed by a manual show:\nbefore %+v\nafter  %+v", before, after)
	}
	fake.omu.Lock()
	fake.err = ErrFormat
	fake.omu.Unlock()
	code, raw = e.do(t, http.MethodGet, "/api/partners/1/offers", nil)
	if code != http.StatusBadGateway || !strings.Contains(raw, `"partner_status":"format_changed"`) {
		t.Fatalf("format error %d %s", code, raw)
	}
	if after := read(); !reflect.DeepEqual(before, after) {
		t.Fatalf("snapshot changed by a failed show: %+v", after)
	}
}

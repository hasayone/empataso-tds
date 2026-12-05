package admin

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/hasayone/empataso-tds/internal/store"
)

type sortCaptureStats struct {
	fakeStats
	lastLog store.LogFilter
	lastPB  store.PostbackQuery
}

func (s *sortCaptureStats) Logs(_ context.Context, f store.LogFilter) ([]store.LogRow, int64, error) {
	s.lastLog = f
	return nil, 0, nil
}

func (s *sortCaptureStats) QueryPostbacks(_ context.Context, q store.PostbackQuery) ([]store.PostbackRow, store.PostbackTotals, error) {
	s.lastPB = q
	return nil, store.PostbackTotals{}, nil
}

func TestJournalSortBadDir(t *testing.T) {
	st := &sortCaptureStats{}
	base, c := serverWithStats(t, st)
	resp, err := c.Get(base + "/api/logs?sort=country&dir=up")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d", resp.StatusCode)
	}
}

func TestJournalSortHiddenField(t *testing.T) {
	rig := newRolesRig(t, "")
	rig.hide(t, "country")
	code, body := rig.get(t, rig.user, "/api/logs?sort=country")
	if code != http.StatusBadRequest || !strings.Contains(body, "bad sort") {
		t.Fatalf("hidden sort: %d %s", code, body)
	}
}

func TestJournalSortReachesStore(t *testing.T) {
	st := &sortCaptureStats{}
	base, c := serverWithStats(t, st)
	resp, err := c.Get(base + "/api/logs?sort=country&dir=asc")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if st.lastLog.Sort != "country" || st.lastLog.Desc {
		t.Fatalf("log filter sort=%q desc=%v", st.lastLog.Sort, st.lastLog.Desc)
	}

	resp, err = c.Get(base + "/api/postbacks?sort=profit&dir=desc")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if st.lastPB.Sort != "profit" || !st.lastPB.Desc {
		t.Fatalf("postback sort=%q desc=%v", st.lastPB.Sort, st.lastPB.Desc)
	}
}

// TestPostbackSortCoversWholeMatch checks that the order and the page reach the store as
// two separate parameters: the store orders the whole filtered set and then cuts the page,
// so page two of a revenue sort continues the same order instead of re-sorting 50 rows.
func TestPostbackSortCoversWholeMatch(t *testing.T) {
	st := &sortCaptureStats{}
	base, c := serverWithStats(t, st)
	for _, dir := range []string{"desc", "asc"} {
		resp, err := c.Get(base + "/api/postbacks?sort=profit&dir=" + dir + "&limit=50&offset=50&status=sale")
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s: status = %d", dir, resp.StatusCode)
		}
		q := st.lastPB
		if q.Sort != "profit" || q.Desc != (dir == "desc") {
			t.Fatalf("%s: sort=%q desc=%v", dir, q.Sort, q.Desc)
		}
		if q.Limit != 50 || q.Offset != 50 || q.Status != "sale" {
			t.Fatalf("%s: limit=%d offset=%d status=%q", dir, q.Limit, q.Offset, q.Status)
		}
	}
}

package admin

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hasayone/empataso-tds/internal/config"
)

// TestKeitaroPurgeKinds checks that a purge removes only the named kinds and that an empty list removes nothing.
func TestKeitaroPurgeKinds(t *testing.T) {
	key := "fixture-key"
	fake := keitaroFake(t, "catalog")
	groups := &memGroups{list: []config.Group{{ID: "local", Name: "Local", Status: true}}}
	sink := &fakeSink{eventsN: 2}
	dir := t.TempDir()
	offers := NewJSONStore[config.Offer](filepath.Join(dir, "offers.json"))
	if err := offers.Save(context.Background(), []config.Offer{{
		ID: "keep", Name: "Keep", URL: "https://keep.example/a", Status: true,
	}}); err != nil {
		t.Fatal(err)
	}
	admin := newKeitaroAdmin(t, fake.URL, key, groups, sink, &keitaroFiles{dir: dir, offers: offers})
	postKeitaroImport(t, admin, map[string]any{
		"domains": true, "networks": true, "offers": true,
		"landings": true, "sources": true, "campaigns": true,
	})
	if job := waitKeitaroJob(t, admin); job.Stage != "done" || job.Error != "" {
		t.Fatalf("job %+v", job)
	}

	raw := keitaroGET(t, admin, "/api/keitaro/status?imported=1")
	if strings.Contains(string(raw), key) {
		t.Fatal("status contains key")
	}
	var st struct {
		Imported []string `json:"imported"`
	}
	if err := json.Unmarshal(raw, &st); err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, k := range st.Imported {
		got[k] = true
	}
	for _, k := range []string{"groups", "networks", "offers", "clicks"} {
		if !got[k] {
			t.Fatalf("imported %v missing %s", st.Imported, k)
		}
	}
	if got["conversions"] {
		t.Fatalf("imported listed conversions: %v", st.Imported)
	}

	raw, code := keitaroPOST(t, admin, "/api/keitaro/purge", map[string]any{"kinds": []string{}})
	if code != http.StatusBadRequest || !strings.Contains(string(raw), "kinds required") || strings.Contains(string(raw), key) {
		t.Fatalf("empty kinds %d %s", code, raw)
	}
	raw, code = keitaroPOST(t, admin, "/api/keitaro/purge", map[string]any{"kinds": []string{"certificates"}})
	if code != http.StatusBadRequest || !strings.Contains(string(raw), "unknown kind") || strings.Contains(string(raw), key) {
		t.Fatalf("unknown kind %d %s", code, raw)
	}
	if nets := readNets(t, filepath.Join(dir, "networks.json")); len(nets) != 1 || nets[0].ID != "9" {
		t.Fatalf("networks after refused purge %+v", nets)
	}
	if offersLeft := readOffers(t, filepath.Join(dir, "offers.json")); len(offersLeft) != 2 {
		t.Fatalf("offers after refused purge %+v", offersLeft)
	}

	raw, code = keitaroPOST(t, admin, "/api/keitaro/purge", map[string]any{"kinds": []string{"offers"}})
	if code != http.StatusOK || strings.Contains(string(raw), key) {
		t.Fatalf("purge offers %d %s", code, raw)
	}
	var purged struct {
		Removed struct {
			Offers, Networks, Groups int
			Events, Conversions      int64
		} `json:"removed"`
	}
	if err := json.Unmarshal(raw, &purged); err != nil {
		t.Fatal(err)
	}
	if purged.Removed.Offers != 1 || purged.Removed.Networks != 0 || purged.Removed.Groups != 0 || purged.Removed.Events != 0 || purged.Removed.Conversions != 0 {
		t.Fatalf("removed %+v", purged.Removed)
	}
	left := readOffers(t, filepath.Join(dir, "offers.json"))
	if len(left) != 1 || left[0].ID != "keep" {
		t.Fatalf("offers after selective purge %+v", left)
	}
	if nets := readNets(t, filepath.Join(dir, "networks.json")); len(nets) != 1 || nets[0].ID != "9" {
		t.Fatalf("networks after offer purge %+v", nets)
	}
	var promo bool
	for _, g := range groups.list {
		if g.ID == "promo" {
			promo = true
		}
	}
	if !promo || len(sink.purged) != 0 || len(sink.purgedEvents) != 0 {
		t.Fatalf("groups %+v warehouse %+v %+v", groups.list, sink.purged, sink.purgedEvents)
	}

	raw, code = keitaroPOST(t, admin, "/api/keitaro/purge", map[string]any{"kinds": []string{"clicks"}})
	if code != http.StatusOK || strings.Contains(string(raw), key) {
		t.Fatalf("purge clicks %d %s", code, raw)
	}
	host := keitaroHost(fake.URL)
	if len(sink.purged) != 0 || len(sink.purgedEvents) != 1 || sink.purgedEvents[0] != host || len(sink.purgedConvs) != 0 {
		t.Fatalf("warehouse events %v convs %v full %v host %s", sink.purgedEvents, sink.purgedConvs, sink.purged, host)
	}
	if nets := readNets(t, filepath.Join(dir, "networks.json")); len(nets) != 1 || nets[0].ID != "9" {
		t.Fatalf("networks after click purge %+v", nets)
	}
}

package main

import (
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/hasayone/empataso-tds/internal/detect"
)

// TestSub3ModeratorClick checks that a click's sub_id_3 is the value the bot
// decision compares, and that a saved user list is left on disk.
func TestSub3ModeratorClick(t *testing.T) {
	hdr := map[string]string{"User-Agent": uaWinChrome, "Accept-Language": "en"}
	h := testEnv(t, botFilterGroup())
	for _, model := range []string{"Secret SC-1224", "sdk_gphone64_arm64", "Ahlo 1", "SM-A065F"} {
		rec := do(t, h, "/g1?sub_id_3="+url.QueryEscape(model), "8.8.8.8", hdr)
		wantStream(t, rec, "Bots")
		wantHdr(t, rec, "X-Emtds-Bot", detect.BotSignUA)
		wantCode(t, rec, http.StatusOK)
	}
	rec := do(t, h, "/g1?sub_id_3=ordinary-click", "8.8.8.8", hdr)
	wantStream(t, rec, "Humans")
	wantHdr(t, rec, "X-Emtds-Bot", "-")

	dir := t.TempDir()
	const own = "only-mine\n"
	path := filepath.Join(dir, "signature_sub3.dat")
	if err := os.WriteFile(path, []byte(own), 0o644); err != nil {
		t.Fatal(err)
	}
	owned := testEnv(t, botFilterGroup(), func(d *engineDeps) {
		d.sigs = detect.NewSignatures(dir, discardLog())
		d.dataDir = dir
	})
	rec = do(t, owned, "/g1?sub_id_3="+url.QueryEscape("Secret SC-1224"), "8.8.8.8", hdr)
	wantStream(t, rec, "Humans")
	wantHdr(t, rec, "X-Emtds-Bot", "-")
	rec = do(t, owned, "/g1?sub_id_3=only-mine", "8.8.8.8", hdr)
	wantStream(t, rec, "Bots")
	wantHdr(t, rec, "X-Emtds-Bot", detect.BotSignUA)
	if b, err := os.ReadFile(path); err != nil || string(b) != own {
		t.Fatalf("user file = %q, err %v", b, err)
	}
}

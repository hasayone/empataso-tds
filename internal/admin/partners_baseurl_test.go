package admin

import (
	"strings"
	"testing"
)

func TestAffiseBaseURLReplacesSite(t *testing.T) {
	d := newAffiseDriver()
	got, err := d.requestURL("q3", "https://Cabinet.Example/", affiseBalancePath, nil)
	if err != nil || got != "https://cabinet.example"+affiseBalancePath {
		t.Fatalf("url %q err %v", got, err)
	}
	got, err = d.requestURL("", "https://cabinet.example", affiseBalancePath, nil)
	if err != nil || got != "https://cabinet.example"+affiseBalancePath {
		t.Fatalf("without site %q err %v", got, err)
	}
	got, err = d.requestURL("q3", "", affiseBalancePath, nil)
	if err != nil || got != "https://api-nsqnetwork.affise.com"+affiseBalancePath {
		t.Fatalf("site host %q err %v", got, err)
	}
	for _, raw := range []string{
		"http://cabinet.example",
		"https://cabinet.example/3.0",
		"https://cabinet.example?k=secret-value",
		"https://user:secret-value@cabinet.example",
		"ftp://cabinet.example",
	} {
		if _, err = d.requestURL("q3", raw, affiseBalancePath, nil); err == nil || strings.Contains(err.Error(), "secret-value") || strings.Contains(err.Error(), "cabinet.example") {
			t.Fatalf("raw %q err %v", raw, err)
		}
	}
}

func TestPartnerBaseURLSave(t *testing.T) {
	e := newPartnersEnv(t)
	row := e.put(t, "1", map[string]any{"driver_id": "affise", "base_url": "https://Cabinet.Example/", "token": partnerTestToken})
	if row.BaseURL != "https://cabinet.example" || row.Site != "" || row.DriverID != "affise" || !row.HasToken || row.Status == partnerNoSite {
		t.Fatalf("row %+v", row)
	}
	if set := e.s.partners.settings["1"]; set.BaseURL != "https://cabinet.example" || set.Token != partnerTestToken {
		t.Fatalf("stored %+v", set)
	}
	for _, raw := range []string{"http://cabinet.example", "https://cabinet.example/api", "https://cabinet.example?x=1", "https://user:secret-value@cabinet.example"} {
		code, body := e.do(t, "PUT", "/api/partners/1", map[string]any{"base_url": raw})
		if code != 400 || strings.Contains(body, "secret-value") {
			t.Fatalf("raw %q: %d %s", raw, code, body)
		}
	}
	if set := e.s.partners.settings["1"]; set.Token != partnerTestToken || set.BaseURL != "https://cabinet.example" {
		t.Fatalf("a refused url changed the record: %+v", set)
	}
	row = e.put(t, "1", map[string]any{"base_url": "https://other.example", "token": "tok-other-1"})
	if row.BaseURL != "https://other.example" || !row.HasToken {
		t.Fatalf("replaced %+v", row)
	}
	row = e.put(t, "1", map[string]any{"base_url": ""})
	if row.BaseURL != "" || row.HasToken || row.Status != partnerNoSite {
		t.Fatalf("cleared %+v", row)
	}
	row = e.put(t, "2", map[string]any{"driver_id": "scaleo", "token": partnerTestToken})
	if row.Status != partnerNoSite || row.BaseURL != "" {
		t.Fatalf("scaleo without url %+v", row)
	}
	e.tick()
	if got := e.rows(t)["2"]; got.Status != partnerNoSite {
		t.Fatalf("scaleo was polled: %+v", got)
	}
	row = e.put(t, "1", map[string]any{"site": "q3", "token": partnerTestToken})
	if row.Site != "q3" || row.SiteTitle != "Q3" || row.BaseURL != "" || !row.HasToken {
		t.Fatalf("old site %+v", row)
	}
	code, body := e.do(t, "PUT", "/api/partners/1", map[string]any{"driver_id": "vortex", "base_url": "https://cabinet.example"})
	if code != 400 || strings.Contains(body, "cabinet.example") {
		t.Fatalf("vortex url %d %s", code, body)
	}
	row = e.put(t, "2", map[string]any{"driver_id": "cellxpert", "base_url": "https://track.example", "token": partnerTestToken})
	if row.Status != partnerNoLogin || !row.HasToken || !row.Caps.NeedsLogin {
		t.Fatalf("cellxpert without login %+v", row)
	}
	row = e.put(t, "2", map[string]any{"login": "demo-user"})
	if row.Status == partnerNoLogin || row.Status == partnerNoSite || !row.HasLogin || row.BaseURL != "https://track.example" {
		t.Fatalf("cellxpert ready %+v", row)
	}
}

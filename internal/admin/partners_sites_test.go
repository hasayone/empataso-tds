package admin

import (
	"net/url"
	"strings"
	"testing"
)

// TestKnownCabinetHosts checks that a known site is the request host and that FCP does not
// use the FCP Latam host. An empty site still needs a typed address. No key is involved.
func TestKnownCabinetHosts(t *testing.T) {
	scheme, host, err := (cellxpertDriver{}).origin(Creds{Site: "fcp"})
	if err != nil || scheme != "https" || host != "go.firstclass-partners.com" {
		t.Fatalf("FCP cellxpert %s %s %v", scheme, host, err)
	}
	scheme, host, err = (cellxpertDriver{}).origin(Creds{Site: "coolaffs"})
	if err != nil || scheme != "https" || host != "track.coolaffs.com" {
		t.Fatalf("Coolaffs %s %s %v", scheme, host, err)
	}
	if _, _, err = (cellxpertDriver{}).origin(Creds{Site: "fcp-latam"}); err == nil || strings.Contains(err.Error(), "alanbase") || strings.Contains(err.Error(), "firstclasspartners") {
		t.Fatalf("FCP must not use the Latam host: %v", err)
	}
	scheme, host, err = (alanbaseDriver{}).origin(Creds{Site: "fcp-latam"})
	if err != nil || scheme != "https" || host != "firstclasspartners.partner.alanbase.com" {
		t.Fatalf("FCP Latam %s %s %v", scheme, host, err)
	}
	if _, _, err = (alanbaseDriver{}).origin(Creds{Site: "fcp"}); err == nil || strings.Contains(err.Error(), "firstclass") || strings.Contains(err.Error(), "cellxpert") {
		t.Fatalf("Latam engine must not use the FCP host: %v", err)
	}
	raw, err := (&scaleoDriver{sites: scaleoSites}).scaleoURL(Creds{Token: "em_example", Site: "city-affiliate"}, scaleoBalancePath, 0, 0)
	u, perr := url.Parse(raw)
	if err != nil || perr != nil || u.Host != "cityaffiliate.sclapi.com" {
		t.Fatalf("City Affiliate host %q err %v", u.Host, err)
	}
}

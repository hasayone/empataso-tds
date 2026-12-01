package store

import (
	"strings"
	"testing"
)

// TestPostbackDimExpr checks the breakdown expressions: every dimension of the
// summary has one, the keyword needs the ext wave, an unknown name has none,
// and a stream is not read from the country column.
func TestPostbackDimExpr(t *testing.T) {
	for dim, col := range map[string]string{
		DimCampaign: "group_name",
		DimStream:   "stream_name",
		DimCountry:  "country",
		DimDevice:   "device",
		DimKeyword:  "keyword",
	} {
		expr, ok := postbackDimExpr(dim, true)
		if !ok || !strings.Contains(expr, col) {
			t.Errorf("%s: %q %v", dim, expr, ok)
		}
	}
	if expr, _ := postbackDimExpr(DimStream, true); strings.Contains(expr, "country") {
		t.Errorf("stream reads the country: %q", expr)
	}
	if expr, ok := postbackDimExpr(DimKeyword, false); ok || expr == "" {
		t.Errorf("keyword without ext: %q %v", expr, ok)
	}
	if expr, ok := postbackDimExpr("nope", true); ok || expr != "" {
		t.Errorf("unknown dim: %q %v", expr, ok)
	}
}

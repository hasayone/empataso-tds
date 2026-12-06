package store

import (
	"strings"
	"testing"
)

// TestOfferTotalSQLSkipsAutoSale checks that the all-time seed leaves out a sale the tracker
// wrote, and that a store without the column does not name it.
func TestOfferTotalSQLSkipsAutoSale(t *testing.T) {
	sql := offerTotalSQL(true)
	if !strings.Contains(sql, "auto_sale = 0") || !strings.Contains(sql, confirmedStatusSQL("status")) {
		t.Fatalf("seed counts an auto-sale or dropped lead and sale: %s", sql)
	}
	plain := offerTotalSQL(false)
	if strings.Contains(plain, "auto_sale") {
		t.Fatalf("without the column the seed names auto_sale: %s", plain)
	}
}

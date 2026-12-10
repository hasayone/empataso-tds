package admin

import (
	"context"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hasayone/empataso-tds/internal/config"
	"github.com/hasayone/empataso-tds/internal/security"
)

// partnerAccessDriver is a cabinet for the access tests: balance, statistics and conversions.
type partnerAccessDriver struct {
	spec  DriverSpec
	stats []StatRow
	convs []ConversionRow
	snap  BalanceSnap
	calls atomic.Int32
}

func (d *partnerAccessDriver) Spec() DriverSpec { return d.spec }

func (d *partnerAccessDriver) FetchBalance(context.Context, Creds) (BalanceSnap, error) {
	d.calls.Add(1)
	return d.snap, nil
}

func (d *partnerAccessDriver) FetchStats(context.Context, Creds, time.Time, time.Time) ([]StatRow, error) {
	return d.stats, nil
}

func (d *partnerAccessDriver) FetchConversions(context.Context, Creds, time.Time, time.Time) ([]ConversionRow, error) {
	return d.convs, nil
}

// partnerDriverExtraKeys lists every StatRow.Extra key the partner drivers copy.
func partnerDriverExtraKeys() []string {
	keys := make([]string, 0, 80)
	keys = append(keys, scaleoStatExtra...)
	keys = append(keys, gambitStatExtra...)
	keys = append(keys, vortexExtraKeys...)
	keys = append(keys, groweExtraKeys...)
	keys = append(keys, maggicoExtraKeys...)
	for _, f := range xbetExtraKeys {
		keys = append(keys, f.key)
	}
	keys = append(keys, cellxpertMediaExtra...)
	keys = append(keys, cellxpertRegExtra...)
	keys = append(keys, cellxpertCommExtra...)
	keys = append(keys, affiseExtraKeys()...)
	keys = append(keys, alanbaseExtraKeys...)
	keys = append(keys, winExtraKeys...)
	keys = append(keys, lgamingExtraKeys...)
	keys = append(keys, ggbetExtraKeys...)
	keys = append(keys, gambeatStatExtra...)
	return keys
}

// TestPartnerMoneyKeysClassified fails when a driver extra key is not marked money or not.
func TestPartnerMoneyKeysClassified(t *testing.T) {
	money := map[string]bool{
		"pending_payout": true, "rejected_payout": true,
		"holdPayout": true, "epc": true, "epuClicks": true,
		"ngr": true, "NGR": true, "deposits": true, "Deposits": true, "revshare_income": true,
		"sum_dep": true, "sum_prof": true, "sum_new_dep": true,
		"PL": true, "Volume": true, "Net_PL": true, "Lot_Amount": true, "First_Deposit": true,
		"Withdrawals": true, "Net_Deposits": true,
		"charge": true, "earning": true,
		"confirmed_revenue": true, "pending_revenue": true, "declined_revenue": true, "hold_revenue": true,
		"hold_payout": true, "total_payout": true,
		"cpa_profit": true, "rs_profit": true,
		"deposits_sum": true, "loss_total_sum": true, "difference": true,
		"poker_rake_profit": true, "fantasy_rake_profit": true, "trading_profit": true,
		"totalDeposits": true,
		"first_deposit_amount": true, "in-out": true, "web_rev_paid_rate": true,
		"rd": true, "withdrawals": true, "comppoints": true,
		"GGR": true, "ng": true, "income": true, "web_cpa_income": true,
	}
	plain := []string{
		"clicks", "unique_clicks", "raw", "uniq", "count", "confirmed_count",
		"FTD", "crClicks", "affiliate", "GEO", "subid", "regs", "direct_link", "Brand",
		"Registrations", "Position_Count", "Deposit_Count", "TraderId",
		"cv_approved", "holdLeads", "ftd_count", "deposit_count", "Visitors", "total_count",
		"visits", "new_deposit", "deposits_amount",
		"unique", "uniqueToRegs", "regsToDeposits", "approvedDeposits", "pendingDeposits", "declinedDeposits",
		"hits", "hosts", "registrations_to_hosts_tds", "reg2paid_percent", "title",
		"conversionApproved", "offer",
	}
	seen := map[string]struct{}{}
	for _, key := range partnerDriverExtraKeys() {
		if _, ok := partnerMoneyKeys[key]; !ok {
			t.Errorf("extra key %q is not classified", key)
		}
		seen[key] = struct{}{}
	}
	for key, isMoney := range partnerMoneyKeys {
		if _, ok := seen[key]; !ok {
			t.Errorf("partnerMoneyKeys %q is not copied by a driver", key)
		}
		if isMoney != money[key] && (isMoney || money[key]) {
			t.Errorf("%q money=%v, oracle %v", key, isMoney, money[key])
		}
	}
	for key := range money {
		if !partnerMoneyKeys[key] {
			t.Errorf("%q must be money", key)
		}
	}
	for _, key := range plain {
		if _, ok := partnerMoneyKeys[key]; !ok {
			t.Errorf("plain key %q is not classified", key)
		}
		if partnerMoneyKeys[key] {
			t.Errorf("%q must not be money", key)
		}
	}
}

func partnerAddUser(t *testing.T, e partnersEnv, loginName string, acc security.Access) {
	t.Helper()
	if _, err := e.s.createUser(userDraft{
		Login: loginName, Password: "secret1", Type: security.UserRegular, Enabled: true, Access: acc,
	}); err != nil {
		t.Fatal(err)
	}
}

func partnerSession(t *testing.T, e partnersEnv, loginName string) (*http.Client, string) {
	t.Helper()
	c := newClient(t)
	code, csrf := login(t, c, e.srv.URL, loginName, "secret1")
	if code != http.StatusOK || csrf == "" {
		t.Fatalf("login %s: %d", loginName, code)
	}
	return c, csrf
}

func partnerCall(t *testing.T, c *http.Client, base, csrf, method, path string, body any) (int, []byte) {
	t.Helper()
	resp := csrfDo(t, c, method, base+path, csrf, body)
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, raw
}

func partnerList(t *testing.T, e partnersEnv, c *http.Client, csrf string) []partnerRow {
	t.Helper()
	code, raw := partnerCall(t, c, e.srv.URL, csrf, http.MethodGet, "/api/partners", nil)
	if code != http.StatusOK {
		t.Fatalf("list %d %s", code, raw)
	}
	var rows []partnerRow
	if err := json.Unmarshal(raw, &rows); err != nil {
		t.Fatalf("list json: %v %s", err, raw)
	}
	return rows
}

func partnerIDs(rows []partnerRow) []string {
	out := make([]string, len(rows))
	for i, row := range rows {
		out[i] = row.NetworkID
	}
	return out
}

func sameIDs(t *testing.T, got []string, want ...string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("ids %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("ids %v, want %v", got, want)
		}
	}
}

func partnerRowByID(rows []partnerRow, id string) (partnerRow, bool) {
	for _, row := range rows {
		if row.NetworkID == id {
			return row, true
		}
	}
	return partnerRow{}, false
}

func nearUSD(t *testing.T, got *float64, want float64) {
	t.Helper()
	if got == nil || math.Abs(*got-want) > 0.001 {
		t.Fatalf("usd %v, want %v", got, want)
	}
}

// TestPartnerAccessHTTP checks network visibility, totals, hidden profit and a read-only balance.
func TestPartnerAccessHTTP(t *testing.T) {
	e := newPartnersEnv(t)
	nets := []config.AffiliateNetwork{
		{ID: "1", Name: "Q3.network", Group: "vip"},
		{ID: "2", Name: "Other", Group: "plain"},
		{ID: "3", Name: "Away", Group: "vip", BoardID: "seo"},
	}
	if err := e.s.cfg.Networks.Save(context.Background(), nets); err != nil {
		t.Fatal(err)
	}
	day := e.s.partnerNow().UTC().Format("2006-01-02")
	stat := StatRow{
		Date: day, Currency: "USD", Profit: "12.5",
		Extra: map[string]string{"clicks": "9", "pending_payout": "3.00", "charge": "1.5", "raw": "8"},
	}
	conv := ConversionRow{
		ID: "cv1", Status: "confirmed", CreatedAt: day, Currency: "EUR", Payouts: "9.5", Country: "DE",
	}
	drv := &partnerAccessDriver{
		spec: DriverSpec{
			ID: "test-p-access", Title: "Access", Auth: AuthHeader,
			Balance: true, Stats: true, Conversions: true,
		},
		stats: []StatRow{stat},
		convs: []ConversionRow{conv},
		snap:  BalanceSnap{Balance: map[string]float64{"USD": 99}, Hold: map[string]float64{"USD": 1}, Available: map[string]float64{"USD": 1}},
	}
	RegisterDriver(drv)
	dropDriverOnCleanup(t, "test-p-access")
	e.put(t, "1", map[string]any{"driver_id": "test-p-access", "token": partnerTestToken})
	e.put(t, "2", map[string]any{"driver_id": "test-p-access", "token": partnerTestToken})
	now := e.s.partnerNow()
	e.s.partners.mu.Lock()
	e.s.partners.snaps["1"] = partnerSnap{
		Balance: map[string]float64{"USD": 10}, Hold: map[string]float64{"USD": 2}, Available: map[string]float64{"USD": 8},
		OKAt: now, FetchedAt: now, Status: partnerOK,
		WeekSynced: day, WeekFrom: "2026-11-25", WeekTo: day,
		WeekStats: []StatRow{stat}, WeekConversions: []ConversionRow{conv},
	}
	e.s.partners.snaps["2"] = partnerSnap{
		Balance: map[string]float64{"USD": 40}, Hold: map[string]float64{"USD": 7}, Available: map[string]float64{"USD": 30},
		OKAt: now, FetchedAt: now, Status: partnerOK,
	}
	e.s.partners.mu.Unlock()

	full := []string{
		string(secIntegrations), string(secIntegrationsBalance),
		string(secIntegrationsStats), string(secIntegrationsConversions),
	}
	partnerAddUser(t, e, "byid", security.Access{
		Sections: full,
		Grants:   map[string]security.Grant{resNetworks: {Mode: security.ModeSelected, IDs: []string{"1"}}},
	})
	partnerAddUser(t, e, "bylabel", security.Access{
		Sections: full,
		Grants:   map[string]security.Grant{resNetworks: {Mode: security.ModeSelected, Labels: []string{"vip"}}},
	})
	partnerAddUser(t, e, "reader", security.Access{Sections: full})
	partnerAddUser(t, e, "nobal", security.Access{Sections: []string{string(secIntegrations)}})
	partnerAddUser(t, e, "hid", security.Access{Sections: full, Hidden: []string{"profit"}})
	partnerAddUser(t, e, "costy", security.Access{Sections: full, Hidden: []string{"cost"}})
	partnerAddUser(t, e, "guest", security.Access{
		Sections: []string{string(secIntegrations), string(secIntegrationsBalance)},
		ReadOnly: true,
	})

	t.Run("selected", func(t *testing.T) {
		c, csrf := partnerSession(t, e, "byid")
		sameIDs(t, partnerIDs(partnerList(t, e, c, csrf)), "1")
		code, raw := partnerCall(t, c, e.srv.URL, csrf, http.MethodGet, "/api/partners/2/stats", nil)
		if code != http.StatusNotFound || !strings.Contains(string(raw), `"not_found"`) || strings.Contains(string(raw), "no_method") {
			t.Fatalf("foreign stats %d %s", code, raw)
		}
		code, raw = partnerCall(t, c, e.srv.URL, csrf, http.MethodGet, "/api/partners/1/stats", nil)
		if code != http.StatusOK || !strings.Contains(string(raw), `"profit":"12.5"`) || !strings.Contains(string(raw), `"currency":"USD"`) {
			t.Fatalf("own stats %d %s", code, raw)
		}
		lc, lcsrf := partnerSession(t, e, "bylabel")
		sameIDs(t, partnerIDs(partnerList(t, e, lc, lcsrf)), "1")
		code, raw = partnerCall(t, lc, e.srv.URL, lcsrf, http.MethodGet, "/api/partners/3/stats", nil)
		if code != http.StatusNotFound {
			t.Fatalf("other board %d %s", code, raw)
		}
		rc, rcsrf := partnerSession(t, e, "reader")
		sameIDs(t, partnerIDs(partnerList(t, e, rc, rcsrf)), "1", "2")
	})

	t.Run("totals", func(t *testing.T) {
		c, csrf := partnerSession(t, e, "nobal")
		code, raw := partnerCall(t, c, e.srv.URL, csrf, http.MethodGet, "/api/partners/totals", nil)
		if code != http.StatusForbidden {
			t.Fatalf("totals without balance %d %s", code, raw)
		}
		c, csrf = partnerSession(t, e, "byid")
		code, raw = partnerCall(t, c, e.srv.URL, csrf, http.MethodGet, "/api/partners/totals", nil)
		if code != http.StatusOK {
			t.Fatalf("totals %d %s", code, raw)
		}
		var tot struct {
			BalanceUSD   *float64 `json:"balance_usd"`
			HoldUSD      *float64 `json:"hold_usd"`
			AvailableUSD *float64 `json:"available_usd"`
		}
		if err := json.Unmarshal(raw, &tot); err != nil {
			t.Fatal(err)
		}
		nearUSD(t, tot.BalanceUSD, 10)
		nearUSD(t, tot.HoldUSD, 2)
		nearUSD(t, tot.AvailableUSD, 8)
	})

	t.Run("put", func(t *testing.T) {
		c, csrf := partnerSession(t, e, "byid")
		code, raw := partnerCall(t, c, e.srv.URL, csrf, http.MethodPut, "/api/partners/1", map[string]any{"token": "tok-other-5"})
		if code != http.StatusForbidden {
			t.Fatalf("put %d %s", code, raw)
		}
		if set := e.s.partners.settings["1"]; set.Token != partnerTestToken {
			t.Fatalf("put changed the token: %+v", set)
		}
	})

	t.Run("profit", func(t *testing.T) {
		c, csrf := partnerSession(t, e, "hid")
		rows := partnerList(t, e, c, csrf)
		row, ok := partnerRowByID(rows, "1")
		if !ok || row.Status != partnerOK || row.WeekFrom != "2026-11-25" {
			t.Fatalf("row %+v", row)
		}
		if row.Balance != nil || row.Hold != nil || row.Available != nil {
			t.Fatalf("balance leaked: %+v", row)
		}
		if len(row.WeekStats) != 1 || row.WeekStats[0].Profit != "" || row.WeekStats[0].Date != day || row.WeekStats[0].Currency != "USD" {
			t.Fatalf("stats %+v", row.WeekStats)
		}
		if row.WeekStats[0].Extra["clicks"] != "9" || row.WeekStats[0].Extra["raw"] != "8" || row.WeekStats[0].Extra["pending_payout"] != "" || row.WeekStats[0].Extra["charge"] != "" {
			t.Fatalf("extra %+v", row.WeekStats[0].Extra)
		}
		if len(row.WeekConversions) != 1 {
			t.Fatalf("conversions %+v", row.WeekConversions)
		}
		got := row.WeekConversions[0]
		if got.Payouts != "" || got.Status != "confirmed" || got.Currency != "EUR" || got.Country != "DE" || got.CreatedAt != day {
			t.Fatalf("conversion %+v", got)
		}
		code, raw := partnerCall(t, c, e.srv.URL, csrf, http.MethodGet, "/api/partners/1/stats", nil)
		if code != http.StatusOK {
			t.Fatalf("stats %d %s", code, raw)
		}
		var stats struct {
			Rows []StatRow `json:"rows"`
		}
		if err := json.Unmarshal(raw, &stats); err != nil {
			t.Fatal(err)
		}
		if len(stats.Rows) != 1 || stats.Rows[0].Profit != "" || stats.Rows[0].Currency != "USD" || stats.Rows[0].Date != day || stats.Rows[0].Extra["clicks"] != "9" || stats.Rows[0].Extra["pending_payout"] != "" {
			t.Fatalf("live stats %+v", stats.Rows)
		}
		code, raw = partnerCall(t, c, e.srv.URL, csrf, http.MethodGet, "/api/partners/1/conversions", nil)
		if code != http.StatusOK {
			t.Fatalf("conversions %d %s", code, raw)
		}
		var convs struct {
			Rows []ConversionRow `json:"rows"`
		}
		if err := json.Unmarshal(raw, &convs); err != nil {
			t.Fatal(err)
		}
		if len(convs.Rows) != 1 || convs.Rows[0].Payouts != "" || convs.Rows[0].Status != "confirmed" || convs.Rows[0].Currency != "EUR" || convs.Rows[0].Country != "DE" {
			t.Fatalf("live conversions %+v", convs.Rows)
		}
		code, raw = partnerCall(t, c, e.srv.URL, csrf, http.MethodGet, "/api/partners/totals", nil)
		if code != http.StatusOK || !strings.Contains(string(raw), `"balance_usd":null`) {
			t.Fatalf("hidden totals %d %s", code, raw)
		}
		cc, ccsrf := partnerSession(t, e, "costy")
		costRow, ok := partnerRowByID(partnerList(t, e, cc, ccsrf), "1")
		if !ok || costRow.WeekStats[0].Profit != "12.5" || costRow.WeekConversions[0].Payouts != "9.5" || costRow.Balance["USD"] != 10 {
			t.Fatalf("cost must keep partner money: %+v", costRow)
		}
	})

	t.Run("readonly balance", func(t *testing.T) {
		if drv.calls.Load() != 0 {
			t.Fatalf("balance already fetched %d", drv.calls.Load())
		}
		c, csrf := partnerSession(t, e, "guest")
		code, raw := partnerCall(t, c, e.srv.URL, csrf, http.MethodGet, "/api/partners/1/balance", nil)
		if code != http.StatusOK || drv.calls.Load() != 0 || !strings.Contains(string(raw), `"USD":10`) || strings.Contains(string(raw), `"USD":99`) {
			t.Fatalf("readonly balance calls=%d %d %s", drv.calls.Load(), code, raw)
		}
		ac := newClient(t)
		acode, acsrf := login(t, ac, e.srv.URL, "admin", "p@ss")
		if acode != http.StatusOK {
			t.Fatalf("admin login %d", acode)
		}
		code, raw = partnerCall(t, ac, e.srv.URL, acsrf, http.MethodGet, "/api/partners/1/balance", nil)
		if code != http.StatusOK || drv.calls.Load() != 1 || !strings.Contains(string(raw), `"USD":99`) {
			t.Fatalf("admin balance calls=%d %d %s", drv.calls.Load(), code, raw)
		}
	})
}

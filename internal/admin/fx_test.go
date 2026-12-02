package admin

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const fxFixtureBody = `{"amount":1,"base":"USD","date":"2026-12-01","rates":{"EUR":0.5,"RUB":100}}`

func TestFxTotalsInUSD(t *testing.T) {
	t.Parallel()
	toUSD := map[string]float64{"USD": 1, "EUR": 2, "RUB": 0.01}
	got := fxTotalsInUSD(
		map[string]float64{"EUR": 10, "USD": 5, "ZZZ": 99},
		map[string]float64{"RUB": 200},
		map[string]float64{"USD": 1},
		toUSD,
	)
	wantBal := 10.0*2 + 5.0*1
	if got.BalanceUSD != wantBal {
		t.Fatalf("balance_usd = %v, want %v", got.BalanceUSD, wantBal)
	}
	wantHold := 200 * 0.01
	if got.HoldUSD != wantHold {
		t.Fatalf("hold_usd = %v, want %v", got.HoldUSD, wantHold)
	}
	if got.AvailableUSD != 1 {
		t.Fatalf("available_usd = %v, want 1", got.AvailableUSD)
	}
	if len(got.Missing) != 1 || got.Missing[0] != "ZZZ" {
		t.Fatalf("missing = %v, want [ZZZ]", got.Missing)
	}
}

func TestFxUSDNoDoubleConvert(t *testing.T) {
	t.Parallel()
	toUSD := map[string]float64{"USD": 1, "EUR": 0.5}
	sum, miss, included := fxSumUSD(map[string]float64{"USD": 42}, toUSD)
	if len(miss) != 0 {
		t.Fatalf("missing = %v", miss)
	}
	if !included || sum != 42 {
		t.Fatalf("sum = %v included = %v, want 42 and included", sum, included)
	}
}

func TestFxTotalsSkipsUnratedWithoutZero(t *testing.T) {
	t.Parallel()
	got := fxTotalsInUSD(
		map[string]float64{"USD": 12.5, "EUR": 10},
		map[string]float64{},
		map[string]float64{"KZT": 5},
		map[string]float64{"USD": 1},
	)
	if !got.BalanceIncluded || got.BalanceUSD != 12.5 {
		t.Fatalf("balance = %v included %v, want 12.5", got.BalanceUSD, got.BalanceIncluded)
	}
	if got.HoldIncluded {
		t.Fatal("empty hold must not count as a sum")
	}
	if got.AvailableIncluded {
		t.Fatal("unrated available must not become zero")
	}
	if usdPtr(got.AvailableUSD, got.AvailableIncluded) != nil {
		t.Fatal("unrated available must encode as null")
	}
	if len(got.Missing) != 2 || got.Missing[0] != "EUR" || got.Missing[1] != "KZT" {
		t.Fatalf("missing = %v, want [EUR KZT]", got.Missing)
	}
}

func TestFxRatesForTotalsKeepsUSDWhenFeedDown(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "down", http.StatusBadGateway)
	}))
	defer srv.Close()

	oldURL := fxFrankfurterURL
	oldClient := fxHTTPClient
	defer func() {
		fxFrankfurterURL = oldURL
		fxHTTPClient = oldClient
		serverFx.mu.Lock()
		serverFx.rates = nil
		serverFx.expires = time.Time{}
		serverFx.mu.Unlock()
	}()
	serverFx.mu.Lock()
	serverFx.rates = nil
	serverFx.expires = time.Time{}
	serverFx.mu.Unlock()
	fxFrankfurterURL = srv.URL + "/latest?from=USD"
	fxHTTPClient = func() *http.Client { return srv.Client() }

	rates, date := fxRatesForTotals(context.Background())
	if date != "" || len(rates) != 1 || rates["USD"] != 1 {
		t.Fatalf("rates = %v date = %q, want only USD at 1", rates, date)
	}
	got := fxTotalsInUSD(map[string]float64{"USD": 8, "EUR": 3}, nil, nil, rates)
	if !got.BalanceIncluded || got.BalanceUSD != 8 {
		t.Fatalf("balance = %v included %v, want 8", got.BalanceUSD, got.BalanceIncluded)
	}
	if len(got.Missing) != 1 || got.Missing[0] != "EUR" {
		t.Fatalf("missing = %v, want [EUR]", got.Missing)
	}
}

func TestFxFrankfurterFetch(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/latest" && !strings.HasSuffix(r.URL.Path, "latest") {
			http.NotFound(w, r)
			return
		}
		fmt.Fprint(w, fxFixtureBody)
	}))
	defer srv.Close()

	oldURL := fxFrankfurterURL
	oldClient := fxHTTPClient
	defer func() {
		fxFrankfurterURL = oldURL
		fxHTTPClient = oldClient
		serverFx.mu.Lock()
		serverFx.rates = nil
		serverFx.expires = time.Time{}
		serverFx.mu.Unlock()
	}()

	fxFrankfurterURL = srv.URL + "/latest?from=USD"
	fxHTTPClient = func() *http.Client { return srv.Client() }

	rates, date, err := usdRatesFromFrankfurter(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if date != "2026-12-01" {
		t.Fatalf("date = %q", date)
	}
	if math.Abs(rates["EUR"]-2) > 1e-9 {
		t.Fatalf("EUR rate to USD = %v, want 2", rates["EUR"])
	}
	if math.Abs(rates["RUB"]-0.01) > 1e-9 {
		t.Fatalf("RUB rate to USD = %v, want 0.01", rates["RUB"])
	}
	if rates["USD"] != 1 {
		t.Fatalf("USD rate = %v", rates["USD"])
	}

	totals := fxTotalsInUSD(
		map[string]float64{"EUR": 10},
		map[string]float64{"RUB": 100},
		map[string]float64{"USD": 3, "XYZ": 1},
		rates,
	)
	if math.Abs(totals.BalanceUSD-20) > 1e-9 {
		t.Fatalf("balance_usd = %v, want 20", totals.BalanceUSD)
	}
	if math.Abs(totals.HoldUSD-1) > 1e-9 {
		t.Fatalf("hold_usd = %v, want 1", totals.HoldUSD)
	}
	if math.Abs(totals.AvailableUSD-3) > 1e-9 {
		t.Fatalf("available_usd = %v, want 3", totals.AvailableUSD)
	}
	if len(totals.Missing) != 1 || totals.Missing[0] != "XYZ" {
		t.Fatalf("missing = %v, want [XYZ]", totals.Missing)
	}
}
// fxResetCache clears the process-wide rates snapshot and returns a function that restores the URL, client and cache.
func fxResetCache(t *testing.T) func() {
	t.Helper()
	oldURL, oldClient := fxFrankfurterURL, fxHTTPClient
	clear := func() {
		serverFx.mu.Lock()
		serverFx.rates = nil
		serverFx.date = ""
		serverFx.expires = time.Time{}
		serverFx.mu.Unlock()
	}
	clear()
	return func() {
		fxFrankfurterURL, fxHTTPClient = oldURL, oldClient
		clear()
	}
}

func TestFxFrankfurterDefaultURLIsV1Host(t *testing.T) {
	t.Parallel()
	if !strings.HasPrefix(frankfurterLatestURL, "https://api.frankfurter.dev/v1/latest") || !strings.Contains(frankfurterLatestURL, "base=USD") {
		t.Fatalf("frankfurterLatestURL = %q, want the v1 host with base=USD", frankfurterLatestURL)
	}
}

func TestFxSeveralCurrenciesSumIntoOneUSD(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"amount":1,"base":"USD","date":"2026-12-02","rates":{"BRL":5,"EUR":0.5}}`)
	}))
	defer srv.Close()
	defer fxResetCache(t)()
	fxFrankfurterURL = srv.URL + "/v1/latest?base=USD"
	fxHTTPClient = func() *http.Client { return srv.Client() }

	rates, date := fxRatesForTotals(context.Background())
	if date != "2026-12-02" || math.Abs(rates["EUR"]-2) > 1e-9 {
		t.Fatalf("rates = %v date = %q, want EUR at 2 and the feed date", rates, date)
	}
	got := fxTotalsInUSD(
		map[string]float64{"USD": 100, "EUR": 50, "BRL": 0, "RUB": 0},
		map[string]float64{"USD": 10, "EUR": 5},
		map[string]float64{"USD": 90, "EUR": 45, "BRL": 10},
		rates,
	)
	if math.Abs(got.BalanceUSD-200) > 1e-9 || !got.BalanceIncluded {
		t.Fatalf("balance_usd = %v included %v, want 200", got.BalanceUSD, got.BalanceIncluded)
	}
	if math.Abs(got.HoldUSD-20) > 1e-9 {
		t.Fatalf("hold_usd = %v, want 20", got.HoldUSD)
	}
	if math.Abs(got.AvailableUSD-182) > 1e-9 {
		t.Fatalf("available_usd = %v, want 182", got.AvailableUSD)
	}
	if len(got.Missing) != 1 || got.Missing[0] != "RUB" {
		t.Fatalf("missing = %v, want [RUB]", got.Missing)
	}
}

func TestFxKeepsLastRatesWhenFeedFailsAfterSuccess(t *testing.T) {
	fail := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fail {
			http.Error(w, "down", http.StatusBadGateway)
			return
		}
		fmt.Fprint(w, fxFixtureBody)
	}))
	defer srv.Close()
	defer fxResetCache(t)()
	fxFrankfurterURL = srv.URL + "/v1/latest?base=USD"
	fxHTTPClient = func() *http.Client { return srv.Client() }

	if rates, _ := fxRatesForTotals(context.Background()); math.Abs(rates["EUR"]-2) > 1e-9 {
		t.Fatalf("first read: EUR = %v, want 2", rates["EUR"])
	}
	serverFx.mu.Lock()
	serverFx.expires = time.Time{}
	serverFx.mu.Unlock()
	fail = true
	rates, date := fxRatesForTotals(context.Background())
	if math.Abs(rates["EUR"]-2) > 1e-9 || date != "2026-12-01" {
		t.Fatalf("after failure rates = %v date = %q, want the last snapshot", rates, date)
	}
}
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
	sum, miss := fxSumUSD(map[string]float64{"USD": 42}, toUSD)
	if len(miss) != 0 {
		t.Fatalf("missing = %v", miss)
	}
	if sum != 42 {
		t.Fatalf("sum = %v, want 42 (USD not converted twice)", sum)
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
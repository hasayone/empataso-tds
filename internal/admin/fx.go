package admin

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hasayone/empataso-tds/internal/config"
	"github.com/hasayone/empataso-tds/internal/security"
)

const (
	// frankfurterLatestURL is the ECB rates feed: base USD, no API key. The old api.frankfurter.app
	// host answers 301 and the client does not follow redirects, so the v1 host is addressed directly.
	frankfurterLatestURL = "https://api.frankfurter.dev/v1/latest?base=USD"
	// fxCacheTTL is how long a successful rates snapshot is reused in the admin process.
	fxCacheTTL = 4 * time.Hour
	// fxBody is the largest Frankfurter response read, in bytes.
	fxBody = 64 << 10
	// fxTimeout bounds one Frankfurter request.
	fxTimeout = 15 * time.Second
)

// partnerTotalsUSD is GET /api/partners/totals: the three balance kinds summed in USD across
// connected networks, plus currencies that had no rate. balance_usd, hold_usd and available_usd
// never include each other. A null sum means nothing of that kind was converted: no snapshot
// amount, or every currency of that kind lacked a rate. A missing currency is not stored as zero.
type partnerTotalsUSD struct {
	BalanceUSD        *float64 `json:"balance_usd"`
	HoldUSD           *float64 `json:"hold_usd"`
	AvailableUSD      *float64 `json:"available_usd"`
	MissingCurrencies []string `json:"missing_currencies,omitempty"`
	RatesDate         string   `json:"rates_date,omitempty"`
}

// fxUSDTotals holds three USD sums and currencies skipped for lack of a rate.
// BalanceIncluded, HoldIncluded and AvailableIncluded are false when that kind
// had no amount that could be converted. The sum is then not a real zero.
type fxUSDTotals struct {
	BalanceUSD        float64
	HoldUSD           float64
	AvailableUSD      float64
	BalanceIncluded   bool
	HoldIncluded      bool
	AvailableIncluded bool
	Missing           []string
}

// fxStore holds the in-memory Frankfurter cache for the admin process.
type fxStore struct {
	mu      sync.Mutex
	rates   map[string]float64
	date    string
	expires time.Time
}

var serverFx fxStore

// frankfurterLatest is the JSON shape of Frankfurter latest rates with base USD.
type frankfurterLatest struct {
	Date  string             `json:"date"`
	Rates map[string]float64 `json:"rates"`
}

// fxFrankfurterURL is the rates URL; tests replace it with a httptest server address.
var fxFrankfurterURL = frankfurterLatestURL

// fxHTTPClient is the Frankfurter HTTP client; tests inject a client aimed at httptest.
var fxHTTPClient func() *http.Client = fxDefaultClient

// fxNow returns the current time; tests may override through fxStore expiry only.
var fxNow = func() time.Time { return time.Now().UTC() }

// fxDefaultClient builds the production Frankfurter client: GuardDial, timeout, no redirects.
func fxDefaultClient() *http.Client {
	dialer := &net.Dialer{Timeout: 10 * time.Second, Control: security.GuardDial}
	return &http.Client{
		Timeout:       fxTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport: &http.Transport{
			DialContext:           dialer.DialContext,
			TLSHandshakeTimeout:   10 * time.Second,
			ResponseHeaderTimeout: 12 * time.Second,
			MaxIdleConns:          2,
			IdleConnTimeout:       30 * time.Second,
		},
	}
}

// usdRatesFromFrankfurter reads the latest ECB-based rates with base USD from Frankfurter.
// On success it returns a map of upper-case currency code to multiplier to USD: USD is 1,
// other codes use 1/rate where rate is foreign units per one USD in the feed.
// The second value is the rate date from the feed. Errors mean the cache must not be updated.
func usdRatesFromFrankfurter(ctx context.Context) (map[string]float64, string, error) {
	u, err := url.Parse(fxFrankfurterURL)
	if err != nil {
		return nil, "", fmt.Errorf("fx: url: %w", err)
	}
	if u.Scheme != "https" {
		h := u.Hostname()
		if u.Scheme != "http" || (h != "127.0.0.1" && h != "localhost" && !strings.HasSuffix(h, ".localhost")) {
			return nil, "", fmt.Errorf("fx: url scheme")
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, "", err
	}
	resp, err := fxHTTPClient().Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("fx: http status %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, fxBody))
	if err != nil {
		return nil, "", err
	}
	var body frankfurterLatest
	if err := json.Unmarshal(raw, &body); err != nil {
		return nil, "", ErrFormat
	}
	toUSD := map[string]float64{"USD": 1}
	for code, perUSD := range body.Rates {
		c := strings.ToUpper(strings.TrimSpace(code))
		if c == "" || c == "USD" || perUSD <= 0 {
			continue
		}
		toUSD[c] = 1 / perUSD
	}
	if body.Date == "" {
		return toUSD, "", nil
	}
	return toUSD, body.Date, nil
}

// fxRatesForTotals returns multipliers to USD for the networks footer.
// When Frankfurter is down, only USD is 1 and the date is empty, so a USD snapshot
// still sums and every other currency is reported missing. It does not fail the call.
func fxRatesForTotals(ctx context.Context) (map[string]float64, string) {
	rates, date, err := fxRatesUSD(ctx)
	if err != nil || len(rates) == 0 {
		return map[string]float64{"USD": 1}, ""
	}
	if _, ok := rates["USD"]; !ok {
		rates["USD"] = 1
	}
	return rates, date
}

// usdPtr returns a pointer to sum when included is true.
// included is false when no currency of that kind was converted; the pointer is then nil
// so the JSON field is null instead of a zero that would hide a missing rate.
func usdPtr(sum float64, included bool) *float64 {
	if !included {
		return nil
	}
	v := sum
	return &v
}

// fxRatesUSD returns cached or freshly loaded multipliers to USD. The caller must pass a context
// that limits the upstream request. When the feed fails and an older snapshot exists, that snapshot
// is returned with its own date instead of an error; without any snapshot the error is returned.
func fxRatesUSD(ctx context.Context) (map[string]float64, string, error) {
	now := fxNow()
	serverFx.mu.Lock()
	if now.Before(serverFx.expires) && len(serverFx.rates) > 0 {
		rates := copyFxRates(serverFx.rates)
		date := serverFx.date
		serverFx.mu.Unlock()
		return rates, date, nil
	}
	serverFx.mu.Unlock()

	rates, date, err := usdRatesFromFrankfurter(ctx)
	if err != nil {
		serverFx.mu.Lock()
		defer serverFx.mu.Unlock()
		if len(serverFx.rates) > 0 {
			return copyFxRates(serverFx.rates), serverFx.date, nil
		}
		return nil, "", err
	}
	serverFx.mu.Lock()
	serverFx.rates = rates
	serverFx.date = date
	serverFx.expires = now.Add(fxCacheTTL)
	out := copyFxRates(serverFx.rates)
	serverFx.mu.Unlock()
	return out, date, nil
}

// copyFxRates returns a copy of in so callers cannot mutate the cache.
func copyFxRates(in map[string]float64) map[string]float64 {
	out := make(map[string]float64, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// fxSumUSD walks amounts by currency code, multiplies each by the rate to USD and returns the sum,
// the codes that had no rate, and whether any code was converted. Zero amounts with a known rate
// count as converted. Unknown codes are not treated as zero and are listed for the caller.
// included is false when amounts is empty or every code lacked a rate.
func fxSumUSD(amounts map[string]float64, toUSD map[string]float64) (sum float64, missing map[string]struct{}, included bool) {
	missing = make(map[string]struct{})
	for code, amt := range amounts {
		c := strings.ToUpper(strings.TrimSpace(code))
		if c == "" {
			continue
		}
		rate, ok := toUSD[c]
		if !ok {
			missing[c] = struct{}{}
			continue
		}
		sum += amt * rate
		included = true
	}
	return sum, missing, included
}

// fxTotalsInUSD converts three currency maps with the same rate table. balance, hold and available
// are converted separately; missing currency codes from all three maps are merged and sorted.
func fxTotalsInUSD(balance, hold, available map[string]float64, toUSD map[string]float64) fxUSDTotals {
	bal, missB, balOK := fxSumUSD(balance, toUSD)
	h, missH, holdOK := fxSumUSD(hold, toUSD)
	av, missA, availOK := fxSumUSD(available, toUSD)
	allMiss := make(map[string]struct{})
	for m := range missB {
		allMiss[m] = struct{}{}
	}
	for m := range missH {
		allMiss[m] = struct{}{}
	}
	for m := range missA {
		allMiss[m] = struct{}{}
	}
	out := fxUSDTotals{
		BalanceUSD:        bal,
		HoldUSD:           h,
		AvailableUSD:      av,
		BalanceIncluded:   balOK,
		HoldIncluded:      holdOK,
		AvailableIncluded: availOK,
	}
	if len(allMiss) > 0 {
		out.Missing = make([]string, 0, len(allMiss))
		for c := range allMiss {
			out.Missing = append(out.Missing, c)
		}
		slices.Sort(out.Missing)
	}
	return out
}

// partnerConnected reports whether a network is wired for partner balance polling.
func partnerConnected(set partnerSettings) bool {
	return set.enabled() && set.DriverID != "" && set.Token != ""
}

// partnerAmountMaps sums balance, hold and available maps across connected networks that hold
// a successful snapshot. Extra cabinets of a network are added by currency. Rates are not added.
// The caller must hold partners.mu for reading.
func (s *Server) partnerAmountMaps(nets []config.AffiliateNetwork) (balance, hold, available map[string]float64) {
	balance = make(map[string]float64)
	hold = make(map[string]float64)
	available = make(map[string]float64)
	for _, n := range nets {
		set := s.partners.settings[n.ID]
		if !partnerConnected(set) {
			continue
		}
		snap, ok := s.partners.snaps[n.ID]
		if !ok {
			continue
		}
		if snap.hasData() {
			fxAddMap(balance, snap.Balance)
			fxAddMap(hold, snap.Hold)
			fxAddMap(available, snap.Available)
		}
		for _, c := range snap.Cabinets {
			if c.OKAt.IsZero() {
				continue
			}
			fxAddMap(balance, c.Balance)
			fxAddMap(hold, c.Hold)
			fxAddMap(available, c.Available)
		}
	}
	return balance, hold, available
}

// fxAddMap adds src amounts into dst by upper-cased currency code.
func fxAddMap(dst, src map[string]float64) {
	for code, amt := range src {
		c := strings.ToUpper(strings.TrimSpace(code))
		if c == "" {
			continue
		}
		dst[c] += amt
	}
}
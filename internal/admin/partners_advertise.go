package admin

import "context"

// advertiseDriver is the Advertise.net client.
// The saved webmaster manual documents one call: GET https://export.advertise.net/links_generator.
// Its query carries user_id and token and the answer is a list of tracking links.
// That call is not a balance, a day report, an offer list or a conversions report, so this
// driver does not perform it. The cabinet menu also names stats, offers, landings and discounts,
// and those paths answer on the same host, but the saved manual does not give their parameters
// or JSON, so they are not called either. There is no balance path in that manual.
// NeedsLogin means a later method would read the user id from Creds.Login. No method does that today.
type advertiseDriver struct{}

// Spec describes Advertise.net.
// The token is a query parameter and a call would also need the user id from Creds.Login.
// Balance, statistics, conversions and offers are false: the saved manual does not describe them.
func (advertiseDriver) Spec() DriverSpec {
	return DriverSpec{
		ID:         "advertise",
		Title:      "Advertise.net",
		Auth:       AuthQuery,
		NeedsLogin: true,
		Balance:    false,
		Stats:      false,
	}
}

// FetchBalance reports that the saved Advertise.net manual has no balance method.
// ctx and creds are ignored. Creds.Login and Creds.Token are not read.
// It returns a zero BalanceSnap and ErrNoMethod. It does not perform an HTTP call.
func (advertiseDriver) FetchBalance(context.Context, Creds) (BalanceSnap, error) {
	return BalanceSnap{}, ErrNoMethod
}

func init() {
	RegisterDriver(advertiseDriver{})
}

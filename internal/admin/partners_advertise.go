package admin

import "context"

// advertiseDriver is the Advertise.net stub.
// The saved documentation describes a tracking-link builder, not a balance or a day report.
// This driver does not build links and does not invent day_stats. NeedsLogin means a later
// method would read the user id from Creds.Login. No method does that today.
type advertiseDriver struct{}

// Spec describes Advertise.net.
// The token is a query parameter and the call needs a user id. There is no balance method
// and no statistics method.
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

// FetchBalance reports that Advertise.net has no balance method.
// ctx and creds are ignored. Creds.Login is not read.
// It returns a zero BalanceSnap and ErrNoMethod. It does not perform an HTTP call.
func (advertiseDriver) FetchBalance(context.Context, Creds) (BalanceSnap, error) {
	return BalanceSnap{}, ErrNoMethod
}

func init() {
	RegisterDriver(advertiseDriver{})
}

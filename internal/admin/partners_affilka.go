package admin

import "context"

// affilkaID is the id of the one Affilka engine; the cabinet is a site setting inside it.
const affilkaID = "affilka"

// affilkaDriver is a partner stub for the Affilka cabinets.
// The saved Swagger pages named the sections and did not include methods,
// so this driver does not invent requests. It has no balance and no statistics method.
// The sites are Windice and Bigbetty. No host is stored: nothing is called.
type affilkaDriver struct{}

// Spec describes the Affilka engine and its two sites.
// The token would be a header. There is no login, no balance method, and no statistics method.
func (affilkaDriver) Spec() DriverSpec {
	return DriverSpec{
		ID:         affilkaID,
		Title:      "Affilka",
		Auth:       AuthHeader,
		NeedsLogin: false,
		Balance:    false,
		Stats:      false,
		Sites: []DriverSite{
			{ID: "windice", Title: "Windice"},
			{ID: "bigbetty", Title: "Bigbetty"},
		},
	}
}

// FetchBalance reports that Affilka has no confirmed balance method.
// ctx and creds are ignored.
// It returns a zero BalanceSnap and ErrNoMethod. It does not perform an HTTP call.
func (affilkaDriver) FetchBalance(context.Context, Creds) (BalanceSnap, error) {
	return BalanceSnap{}, ErrNoMethod
}

func init() {
	RegisterDriver(affilkaDriver{})
}

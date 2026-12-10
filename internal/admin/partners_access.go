package admin

import (
	"context"

	"github.com/hasayone/empataso-tds/internal/config"
	"github.com/hasayone/empataso-tds/internal/security"
)

// partnerMoneyKeys classifies every StatRow.Extra key the partner drivers copy.
// true is money: a payout, a revenue, a deposit sum, NGR, EPC or a trading total.
// false is a count, a rate, a label or an id. A key that is not here is not
// classified; TestPartnerMoneyKeysClassified fails when a driver starts copying one.
// Profit, conversion payouts and the balance maps are stripped beside this table.
var partnerMoneyKeys = map[string]bool{
	// Scaleo and Gambit. approved_payout is StatRow.Profit, not an extra key.
	"clicks": false, "unique_clicks": false,
	"cv_approved": false, "cv_pending": false, "cv_rejected": false,
	"pending_payout": true, "rejected_payout": true,
	// Vortex. payout is StatRow.Profit.
	"affiliate": false, "uniqueClicks": false,
	"approvedLeads": false, "approvedSales": false,
	"holdLeads": false, "holdSales": false, "holdPayout": true,
	"crClicks": false, "crUniqueClicks": false,
	"epc": true, "epuClicks": true,
	"click2lead": false, "lead2sale": false,
	// Growe and Maggico.
	"brand": false, "tracker_name": false,
	"ngr": true, "NGR": true,
	"deposits": true, "Deposits": true, "revshare_income": true,
	"ftd_count": false, "registration": false, "cpa_count": false, "deposit_count": false,
	"GEO": false, "rotator": false,
	"first_deposit_count": false, "registrations": false,
	// 1xBet / Melbet. Income is StatRow.Profit.
	"subid": false, "direct_link": false, "regs": false,
	"sum_dep": true, "sum_prof": true, "sum_new_dep": true,
	"count_reg_dep": false, "count_ftd": false,
	// Cellxpert. Commission is StatRow.Profit.
	"Brand": false, "Impressions": false, "Visitors": false, "Unique_Visitors": false,
	"Leads": false, "Unique_Leads": false, "Unique_Pre_Reals": false,
	"FTD": false, "QFTD": false, "Demo": false, "Unique_Demo": false,
	"Registrations": false, "Position_Count": false, "Deposit_Count": false, "TraderId": false,
	"PL": true, "Volume": true, "Net_PL": true, "Lot_Amount": true, "First_Deposit": true,
	"Withdrawals": true, "Net_Deposits": true,
	// Affise. The revenue and count keys follow affiseStatusSlices.
	"raw": false, "uniq": false, "charge": true, "earning": true, "count": false,
	"confirmed_revenue": true, "confirmed_count": false,
	"pending_revenue": true, "pending_count": false,
	"declined_revenue": true, "declined_count": false,
	"hold_revenue": true, "hold_count": false,
	// Alanbase. confirmed payout is StatRow.Profit.
	"hold_payout": true, "total_payout": true, "total_count": false,
	// 1win. profit_total_sum plus the detailed income fields is StatRow.Profit. regs is the same count key as 1xBet.
	"visits": false, "new_deposit": false, "deposits_amount": false, "cpa_profit": true, "rs_profit": true,
	"deposits_sum": true, "loss_total_sum": true, "difference": true,
	"poker_rake_profit": true, "fantasy_rake_profit": true, "trading_profit": true,
	// LGaming. The public API has no commission and no currency. totalDeposits and epc are the money columns.
	// uniqueToRegs and regsToDeposits are rates and are not added.
	"totalDeposits": true,
	"unique":        false, "uniqueToRegs": false, "regsToDeposits": false,
	"approvedDeposits": false, "pendingDeposits": false, "declinedDeposits": false,
	// GGBet. web_cpa_income and revshare_income are also StatRow.Profit. Rates and counts are not money.
	// NGR, deposits, revshare_income, GEO, rotator, first_deposit_count and registrations are already listed.
	"landing_hits": false, "landing_hosts": false, "tds_unique_redirects": false,
	"hits": false, "hosts": false, "registrations_to_hosts_tds": false,
	"withdrawals_count": false, "reg2paid_percent": false,
	"first_deposit_amount": true, "deposits_count": false, "in-out": true, "web_rev_paid_rate": true,
	"rd_count": false, "rd": true, "withdrawals": true, "comppoints": true,
	"GGR": true, "ng": true, "income": true,
	"web_cpa_income": true, "approved_cpa": false, "rejected_cpa": false,
	"utm_sub_id": false, "sub_id_2": false, "sub_id_3": false, "sub_id_4": false, "sub_id_5": false,
	"title": false, "qual_cpa_count": false,
	// Gambeat. The statistics example has counts and an offer label. Profit stays empty.
	"conversionApproved": false, "offer": false,
}

// partnerExtraIsMoney reports whether key is a money column of a partner report.
// An absent key is not money. It does not return an error.
func partnerExtraIsMoney(key string) bool {
	return partnerMoneyKeys[key]
}

// hidesProfit reports whether sess must not see profit figures.
// Administrators always see them. A missing account does not hide them.
// The check is the journal field "profit", including a no-stats access.
func (s *Server) hidesProfit(sess security.Session) bool {
	if s.isAdmin(sess) {
		return false
	}
	u, ok := s.sessionUser(sess)
	if !ok {
		return false
	}
	v := viewer{hidden: expandHidden(s.accessOf(u).Hidden)}
	return v.hides("profit")
}

// partnerVisible reports whether the caller of ctx may see network n.
// The decision is the network catalog's: the row's section, then the networks grant.
// An unknown network is not decided here. There is no error.
func (s *Server) partnerVisible(ctx context.Context, n config.AffiliateNetwork) bool {
	cat := s.networkCatalog()
	return len(visibleCatalog(s.viewerFrom(ctx), cat.hooks, cat.idOf, []config.AffiliateNetwork{n})) == 1
}

// visiblePartnerNets keeps the networks of nets the caller of ctx may see.
// The filter is the network catalog's. nets is not modified. There is no error.
func (s *Server) visiblePartnerNets(ctx context.Context, nets []config.AffiliateNetwork) []config.AffiliateNetwork {
	cat := s.networkCatalog()
	return visibleCatalog(s.viewerFrom(ctx), cat.hooks, cat.idOf, nets)
}

// stripPartnerMoney clears balance and report money on row.
// Counts, dates, statuses and offer titles stay. The row is returned.
// It does not fail.
func stripPartnerMoney(row partnerRow) partnerRow {
	row.Balance, row.Hold, row.Available = nil, nil, nil
	row.WeekStats = stripStatMoney(row.WeekStats)
	row.WeekConversions = stripConvMoney(row.WeekConversions)
	return row
}

// stripStatMoney clears profit and money extras on each row of rows.
// A nil slice stays nil. Date, currency and other extra keys stay. It does not fail.
func stripStatMoney(rows []StatRow) []StatRow {
	if rows == nil {
		return nil
	}
	out := make([]StatRow, len(rows))
	for i, row := range rows {
		row.Profit = ""
		row.Extra = stripMoneyExtra(row.Extra)
		out[i] = row
	}
	return out
}

// stripConvMoney clears the payout and money extras of each conversion.
// A nil slice stays nil. Status, currency, country, the date and count extras stay. It does not fail.
func stripConvMoney(rows []ConversionRow) []ConversionRow {
	if rows == nil {
		return nil
	}
	out := make([]ConversionRow, len(rows))
	for i, row := range rows {
		row.Payouts = ""
		row.Extra = stripMoneyExtra(row.Extra)
		out[i] = row
	}
	return out
}

// stripMoneyExtra returns extra without money keys.
// A nil or emptied map is nil. Keys that are not money stay. It does not fail.
func stripMoneyExtra(extra map[string]string) map[string]string {
	if len(extra) == 0 {
		return nil
	}
	out := make(map[string]string, len(extra))
	for k, v := range extra {
		if partnerExtraIsMoney(k) {
			continue
		}
		out[k] = v
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

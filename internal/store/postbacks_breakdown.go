package store

import (
	"context"
	"fmt"
	"math"
)

// Names of the conversion breakdowns PostbackBreakdowns accepts.
const (
	DimCampaign = "campaign"
	DimStream   = "stream"
	DimCountry  = "country"
	DimDevice   = "device"
	DimKeyword  = "keyword"
)

// DimSum is the payout of one value of a breakdown, for example one campaign.
type DimSum struct {
	Name   string
	Profit float64
}

// DimBreakdown is one breakdown of a period: the largest values and the rest.
// Top is ordered by payout, largest first, then by name. Rest is how many
// further values there are and RestProfit is their payout, so the payout of
// Top plus RestProfit is the payout of every conversion that has a value.
type DimBreakdown struct {
	Top        []DimSum
	Rest       int64
	RestProfit float64
}

// postbackDimExpr is the SQL expression that names one value of a breakdown.
// dim is one of the Dim constants. ext tells whether the keyword column is on
// the conversions table. The expression reads columns of the conversion union
// and does not start a new SELECT. ok is false for an unknown dim and for the
// keyword breakdown while the column is missing. expr is empty only for an
// unknown dim; the keyword expression is returned with ok false. It does not fail.
func postbackDimExpr(dim string, ext bool) (expr string, ok bool) {
	switch dim {
	case DimCampaign:
		return "trimBoth(group_name)", true
	case DimStream:
		return "trimBoth(stream_name)", true
	case DimCountry:
		return "upper(trimBoth(country))", true
	case DimDevice:
		const raw = "trimBoth(device)"
		return "multiIf(lower(" + raw + ") IN ('computer', 'desktop'), 'computer', lower(" + raw + ") = 'phone', 'phone', lower(" + raw + ") = 'tablet', 'tablet', " + raw + ")", true
	case DimKeyword:
		return "trimBoth(keyword)", ext
	}
	return "", false
}

// PostbackBreakdowns sums the payout of every conversion of a period by dim.
// ctx bounds the queries. q selects the period and the filters; its paging
// and sort are not used. dims lists the Dim names wanted. top is how many
// values each breakdown lists before the rest. A conversion with an empty
// value is left out of that breakdown. The keyword breakdown is empty while
// the column is missing. The payout is the one PostbackTotals.Profit counts:
// the whole match, with voided rows left out, not a page of rows.
// Returns one DimBreakdown per requested dim. An unknown dim, a filter error
// and a ClickHouse error are returned as-is.
func (c *CH) PostbackBreakdowns(ctx context.Context, q PostbackQuery, dims []string, top int) (map[string]DimBreakdown, error) {
	if top < 0 {
		top = 0
	}
	exprs := make(map[string]string, len(dims))
	for _, dim := range dims {
		expr, ok := postbackDimExpr(dim, c.extConv)
		if expr == "" {
			return nil, fmt.Errorf("store: unknown breakdown %q", dim)
		}
		if !ok {
			expr = ""
		}
		exprs[dim] = expr
	}
	out := make(map[string]DimBreakdown, len(dims))
	ctx = c.analyticsCtx(ctx, 0)
	c.maybeRefreshOriginWave()
	_, where, args, from, skip, err := c.postbackMatch(ctx, q, c.originConv.Load(), c.ready("conversions", waveRoot))
	if err != nil || skip {
		return out, err
	}
	for _, dim := range dims {
		expr := exprs[dim]
		if expr == "" {
			out[dim] = DimBreakdown{}
			continue
		}
		res, err := c.postbackBreakdown(ctx, expr, from, where, args, top)
		if err != nil {
			return nil, err
		}
		out[dim] = res
	}
	return out, nil
}

// postbackBreakdown runs the two queries of one breakdown.
// expr names a value, from and where are the shared conversion match and args
// its placeholders. top is the number of listed values. It returns a
// ClickHouse error as-is.
func (c *CH) postbackBreakdown(ctx context.Context, expr, from, where string, args []any, top int) (DimBreakdown, error) {
	named := "SELECT " + expr + " AS k, profit FROM (" + from + ") WHERE " + where
	var res DimBreakdown
	if top > 0 {
		rows, err := c.conn.Query(ctx, "SELECT k, sum(profit) AS s FROM ("+named+") WHERE k != '' GROUP BY k ORDER BY s DESC, k ASC LIMIT ?", append(append([]any{}, args...), top)...)
		if err != nil {
			return DimBreakdown{}, err
		}
		defer rows.Close()
		for rows.Next() {
			var d DimSum
			if err := rows.Scan(&d.Name, &d.Profit); err != nil {
				return DimBreakdown{}, err
			}
			res.Top = append(res.Top, d)
		}
		if err := rows.Err(); err != nil {
			return DimBreakdown{}, err
		}
	}
	var names uint64
	var total float64
	if err := c.conn.QueryRow(ctx, "SELECT uniqExact(k), sum(profit) FROM ("+named+") WHERE k != ''", args...).Scan(&names, &total); err != nil {
		return DimBreakdown{}, err
	}
	shown := 0.0
	for _, d := range res.Top {
		shown += d.Profit
	}
	if rest := int64(names) - int64(len(res.Top)); rest > 0 {
		res.Rest = rest
		res.RestProfit = math.Round((total-shown)*1e6) / 1e6
	}
	return res, nil
}

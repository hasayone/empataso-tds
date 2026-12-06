//go:build uitest

// The offers and networks summary follows the ticked rows, the same way the campaign
// summary follows FLOW_PICK. Requires node; run:
//
//	go test -tags=uitest ./internal/admin/ -run TestCatalogSumLogic
package admin

import "testing"

// TestCatalogSumLogic checks the dock total of offers and networks.
// An empty tick is every filtered row. A tick sums only those rows.
// ROI and the click-to-conversion rate are taken from the sums, not added as percents.
// A ticked network adds a balance only when the loaded row has one, and keeps each currency separate.
func TestCatalogSumLogic(t *testing.T) {
	html := spaSource()
	dock := spaFunctionLine(html, "paintCatalogDock")
	sum := spaFunctionLine(html, "paintMetricSum")
	chips := spaFunctionLine(html, "partnerTotalsDockHTML")
	fold := spaFunctionLine(html, "foldPackedMetrics")
	if dock == "" || sum == "" || chips == "" || fold == "" {
		t.Fatal("paintCatalogDock, paintMetricSum, partnerTotalsDockHTML or foldPackedMetrics not found")
	}
	must(t, dock, "catalogSumRows(", "the dock sums the ticked rows")
	must(t, dock, "CAT_PICK.networks.size?basis:null", "no network tick keeps the server balance total")
	must(t, dock, "sectionAllowed(ME,'integrations_balance')", "hidden balance stays off the summary")
	must(t, sum, "opts.partnerRows||null", "ticked balances reach the chips")
	must(t, sum, "hiddenCols(ME)", "hidden money stays hidden for a tick")
	must(t, sum, "metricROI(acc.rev, acc.cost, ready)", "ROI is computed from the summed revenue and spend")
	must(t, chips, "partnerPickSum(", "ticked chips sum the loaded rows")
	must(t, chips, "t[key]==null", "an empty server total stays a dash")
	mustNot(t, fold, "acc.roi", "the fold does not add ROI")
	mustNot(t, chips, "balance_usd+hold_usd", "the three sums are not added together")

	runSPANode(t, nodeEq+`
const CAT_PICK={offers:new Set(), networks:new Set()};
const FACTS={ready:true};
const PARTNERS=new Map([
  ['n1', {balance:{USD:10}, hold:{USD:1.5}, available:{USD:8.5}}],
  ['n2', {balance:{USD:20, EUR:5}, hold:null, available:{USD:0}}],
  ['n3', {balance:null, hold:null, available:null}],
  ['n4', {driver_id:'x', caps:{balance:false}, balance:{USD:999}, hold:{USD:1}, available:{USD:1}}],
  ['n5', {balance:{USD:10, EUR:0}, hold:{USD:0}, available:{EUR:4}}],
]);
const pack=(hits,uniq,conv,sales,rev,cents)=>({hits,uniq,conv,sales,rev,depsum:0,costBy:cents?{USD:cents}:{},ready:true});
`, []string{"curKey", "curSign", "moneyUnits", "moneyText", "normBy", "roiPct", "metricROI", "cellRatio", "foldPackedMetrics", "catalogSumRows", "partnerOf", "partnerAmounts", "partnerPickSum"}, `
const offers=[
  {id:'a', m:pack(10,8,2,1,100,5000)},
  {id:'b', m:pack(10,4,8,3,10,5000)},
  {id:'c', m:pack(100,40,50,20,1000,10000)},
];
const grand=()=>foldPackedMetrics(catalogSumRows('off', offers).map(r=>r.m));
eq(grand().acc.hits, 120, 'no offer tick sums every offer');
eq(grand().acc.rev, 1110, 'no offer tick sums every revenue');
CAT_PICK.offers.add('a'); CAT_PICK.offers.add('b');
const sub=foldPackedMetrics(catalogSumRows('off', offers).map(r=>r.m));
eq([sub.acc.hits, sub.acc.uniq, sub.acc.conv, sub.acc.sales, sub.acc.rev], [20,12,10,4,110], 'two ticked offers');
eq(metricROI(sub.acc.rev, sub.acc.cost, sub.ready), '10.00%', 'offer ROI comes from the sums');
const roiAdded=parseFloat(metricROI(100,{USD:5000},true))+parseFloat(metricROI(10,{USD:5000},true));
eq(parseFloat(metricROI(sub.acc.rev, sub.acc.cost, true))===roiAdded, false, 'offer ROI is not a sum of percents');
eq(cellRatio(sub.acc.conv, sub.acc.hits), '50.00%', 'offer CR comes from the summed clicks and conversions');
const crAdded=parseFloat(cellRatio(2,10))+parseFloat(cellRatio(8,10));
eq(parseFloat(cellRatio(sub.acc.conv, sub.acc.hits))===crAdded, false, 'offer CR is not a sum of percents');
const uepc=sub.acc.rev/sub.acc.uniq;
eq(Math.abs(uepc-110/12)<1e-9, true, 'offer uEPC is revenue over unique clicks');
eq(Math.abs(uepc-(100/8+10/4))<1e-9, false, 'offer uEPC is not a sum of rates');
CAT_PICK.offers.clear();
eq(grand().acc.hits, 120, 'a cleared offer tick is the grand total again');
CAT_PICK.offers.add('5');
eq(catalogSumRows('off', [{id:5, m:pack(1,1,0,0,0,0)}]).length, 1, 'a numeric offer id matches the tick');

const nets=[
  {id:'n1', m:pack(5,5,1,1,20,1000)},
  {id:'n2', m:pack(7,3,2,0,30,2000)},
  {id:'n3', m:pack(100,100,40,10,400,0)},
];
const netGrand=()=>foldPackedMetrics(catalogSumRows('net', nets).map(r=>r.m));
eq(netGrand().acc.hits, 112, 'no network tick sums every network');
CAT_PICK.offers.add('a');
eq(netGrand().acc.hits, 112, 'an offer tick does not narrow networks');
CAT_PICK.networks.add('n1'); CAT_PICK.networks.add('n2');
const nsub=foldPackedMetrics(catalogSumRows('net', nets).map(r=>r.m));
eq([nsub.acc.hits, nsub.acc.rev, nsub.acc.conv, nsub.acc.sales], [12,50,3,1], 'two ticked networks');
eq(metricROI(nsub.acc.rev, nsub.acc.cost, true), metricROI(50,{USD:3000},true), 'network ROI comes from the sums');
CAT_PICK.offers.clear();
eq(catalogSumRows('off', offers).length, offers.length, 'a network tick does not narrow offers');
CAT_PICK.networks.clear();
eq(netGrand().acc.hits, 112, 'a cleared network tick is the grand total again');

const prow=id=>({id});
eq(partnerPickSum([prow('n3')], 'balance').empty, true, 'a dash balance is not zero');
eq(partnerPickSum([prow('n1'), prow('n3')], 'balance'), {empty:false, text:moneyText(10,'USD',2), ok:true}, 'a dash is left out of the balance');
eq(partnerPickSum([prow('n4')], 'balance').empty, true, 'an engine without a balance is left out');
eq(partnerPickSum([prow('n4')], 'hold').empty, true, 'an engine without a balance does not add hold');
const mix=partnerPickSum([prow('n1'), prow('n2')], 'balance');
eq(mix.text, moneyText(5,'EUR',2)+' · '+moneyText(30,'USD',2), 'USD and EUR stay listed');
eq(mix.text===moneyText(35,'USD',2), false, 'EUR is not folded into USD');
eq(partnerPickSum([prow('n2')], 'available'), {empty:false, text:moneyText(0,'USD',2), ok:false}, 'a stored zero stays zero');
eq(partnerPickSum([prow('n2')], 'hold').empty, true, 'a missing hold stays empty');
eq(partnerPickSum([prow('n1'), prow('n2')], 'hold'), {empty:false, text:moneyText(1.5,'USD',2), ok:true}, 'hold sums the rows that have it');
eq(partnerPickSum([prow('n5')], 'balance').text, moneyText(10,'USD',2), 'a zero in another currency does not split the sum');
eq(partnerPickSum([prow('n5')], 'available').text, moneyText(4,'EUR',2), 'a single other currency stays in that currency');
if (failed) process.exit(1);
`)
}

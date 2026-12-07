//go:build uitest

// Logic of the Tools geo downloads, the IP check history and the postback log page, run under node with the real dictionaries.
// Requires node; run:
//
//	go test -tags=uitest ./internal/admin/ -run TestToolsPostbackLogLogic
package admin

import "testing"

// TestToolsPostbackLogLogic checks the geo action cell for each slot and right, the reasons of a refused
// download, the postback log query and result labels, and that every new key has a text in each language.
func TestToolsPostbackLogLogic(t *testing.T) {
	html := spaSource()
	must(t, spaFunctionLine(html, "openPostbacks"), "id=\"pb-log\"", "the postbacks popup has the log button")
	must(t, spaFunctionLine(html, "profile"), "postbackLogPage()", "settings/pblog opens the log page")
	must(t, spaFunctionLine(html, "tools"), "loadLookupHistory(run)", "the Tools page lists the history")
	hist := spaFunctionLine(html, "loadLookupHistory")
	must(t, hist, "lookupOrgHTML(e.org, e.proxy)", "the organization cell uses one helper")
	mustNot(t, hist, "position:sticky", "the history title is not sticky")
	mustNot(t, hist, "position:fixed", "the history title is not fixed")
	row := cssRuleBodies(t, html, `^#lk-hist>\.row\.wrap$`)
	if len(row) != 1 {
		t.Fatalf("history title row: found %d", len(row))
	}
	must(t, row[0], "position:static", "the history title scrolls with the page")
	mustNot(t, row[0], "position:sticky", "the history title is not stuck over the table")
	prelude := nodeEq + `
let LANG='ru';
const uiLang=()=>LANG;
const esc=s=>String(s==null?'':s);
const dash=(s)=>(!s||s==='-')?'':s;
const icon=()=>'';
let GEO_WAIT=null, GEO_POLL_TIMER=0;
` + spaLangDicts(html, "PHRASE_EXTRA") + spaLangDicts(html, "I18N") + spaLangDicts(html, "PHRASE") +
		spaStatement(t, html, "const PBLOG=") + spaStatement(t, html, "const PBLOG_PAGE=") +
		spaStatement(t, html, "const PBLOG_PERIODS=") + spaStatement(t, html, "const PBLOG_OUTCOMES=")
	names := []string{"tr", "trFill", "isDBIPURL", "geoKindLabel", "geoErrText", "geoActionHTML", "lookupOrgHTML", "pblogOutcomeLabel", "pblogTone", "pblogQS"}
	runSPANode(t, prelude, names, `
const keys = ['geo.kind.city','geo.kind.asn','geo.kind.dbip','geo.action','geo.download','geo.update','geo.auto','geo.guard.run','geo.guard.err','geo.needkey',
  'geo.ask','geo.nocron','geo.running','geo.waiting','geo.dead','geo.last.ok','geo.last.err','geo.requested','geo.done','geo.timeout',
  'geo.nocity','geo.err.needs_key','geo.err.no_path','geo.err.source_set','geo.dbip.by',
  'hist.title','hist.empty','hist.user','hist.all','hist.clear','hist.clear.q','hist.clear.all','hist.clear.user','hist.cleared',
  'hist.range','hist.newer','hist.older','hist.again','hist.proxy',
  'pblog.title','pblog.sub','pblog.period','pblog.result','pblog.network','pblog.net.all','pblog.apply','pblog.empty','pblog.range','pblog.denied',
  'pblog.o.all','pblog.method','pblog.path','pblog.ua','pblog.campaign','pblog.conversion','pblog.conv','pblog.conv.dup',
  'pblog.conv.none','pblog.param','pblog.value','pblog.noparams',
  ...PBLOG_OUTCOMES.map(o=>'pblog.o.'+o), ...Object.keys(PBLOG_PERIODS).map(p=>'pblog.p.'+p)];
for (const lang of ['en','ru','uk']) { LANG = lang; for (const k of keys) eq(tr(k) !== k, true, lang + ' text of ' + k); }
LANG = 'ru';

eq(isDBIPURL('https://download.db-ip.com/free/dbip-city-lite-{YYYY-MM}.mmdb.gz'), true, 'DB-IP host');
eq(isDBIPURL('https://download.maxmind.com/x'), false, 'MaxMind host');
eq(geoKindLabel('city'), 'Город и страна', 'city label');

const st = {cron:true, can_download:true, job:{}};
const city = {kind:'city', loaded:false, ready:true, needs_key:false, source:'dbip'};
eq(geoActionHTML(city, st), '<span class="subtle">Скачивается автоматически</span>', 'a city database that is not there downloads by itself');
eq(geoActionHTML(city, {cron:true, can_download:false}), geoActionHTML(city, st), 'the automatic city download needs no right');
eq(geoActionHTML(city, st).includes('data-geo'), false, 'no button for a missing city database');
eq(geoActionHTML({kind:'city', loaded:true, ready:true}, st).includes('Обновить сейчас'), true, 'a loaded city database may be updated now');
eq(geoActionHTML({kind:'asn', ready:false, needs_key:true}, st).includes('data-geo'), false, 'keyless ASN has no button');
eq(geoActionHTML({kind:'dbip_asn', ready:true, loaded:true}, st).includes('Обновить сейчас'), true, 'a loaded ready slot updates');
eq(geoActionHTML({kind:'dbip_asn', ready:true, loaded:false}, st).includes('Скачать'), true, 'an empty ready slot downloads');
eq(geoActionHTML({kind:'asn', ready:true, loaded:true}, {cron:true, can_download:false}), '<span class="subtle">попросите администратора</span>', 'no right asks the administrator');
eq(geoActionHTML({kind:'asn', ready:true, loaded:true}, {cron:false, can_download:true}).includes('cron'), true, 'no cron says so');
eq(geoActionHTML({kind:'dbip_asn', ready:true}, {cron:true, can_download:true, job:{running:true}}).includes('disabled'), true, 'a running job disables the button');

const refused = reason => ({message:'x', body:{params:{reason}}});
eq(geoErrText(refused('needs_key')).includes('MaxMind'), true, 'needs_key reason');
eq(geoErrText(refused('nope')), 'x', 'an unknown reason keeps the server text');

eq(pblogOutcomeLabel({outcome:'ok', duplicate:true}), 'Дубль', 'an accepted repeat is a duplicate');
eq(pblogOutcomeLabel({outcome:'bad_key'}), 'Неверный ключ или подпись', 'bad key');
eq(pblogOutcomeLabel({outcome:'404'}), '404', 'an unknown outcome stays');
eq(pblogTone({outcome:'ok'}), 'ok', 'accepted tone');
eq(pblogTone({outcome:'ok', duplicate:true}), 'warn', 'duplicate tone');
eq(pblogTone({outcome:'click_not_found'}), 'bad', 'rejected tone');

Object.assign(PBLOG, {period:'7d', outcome:'duplicate', network:'n1', ip:'', cid:'c 1', offset:50});
const qs = new URLSearchParams(pblogQS());
eq(qs.get('direction'), 'in', 'inbound lines only');
eq(qs.get('limit'), String(PBLOG_PAGE+1), 'one row more than a page');
eq(qs.get('offset'), '50', 'offset');
eq([qs.get('outcome'), qs.get('network'), qs.get('cid'), qs.has('ip')], ['duplicate','n1','c 1',false], 'filters');
eq(Math.round((Date.parse(qs.get('to'))-Date.parse(qs.get('from')))/3600e3), 168, 'seven days');

const badge = '<span class="pill warn">'+tr('hist.proxy')+'</span>';
eq(lookupOrgHTML('', true), badge, 'an empty organization with a proxy is only the badge');
eq(lookupOrgHTML('-', true), badge, 'the geo dash with a proxy is only the badge');
eq(lookupOrgHTML('—', true), badge, 'an em dash with a proxy is only the badge');
eq(lookupOrgHTML('Example ISP', true), 'Example ISP '+badge, 'a named proxy keeps the name and the badge');
eq(lookupOrgHTML('', false), '—', 'nothing is one dash');
eq(lookupOrgHTML('-', false), '—', 'a lone geo dash is one dash');
eq(lookupOrgHTML('Example ISP', false), 'Example ISP', 'a name without a proxy');
if (failed) process.exit(1);
`)
}

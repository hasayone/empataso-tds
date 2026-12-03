package admin

import (
	"context"
	"os"
	"strings"
	"testing"
	"testing/fstest"

)

// TestAssistantWikiSkipsSecretPages checks the index drops the named pages and any page that
// mentions a setup token, Cloudflare or integration keys, and that a safe page is searchable.
func TestAssistantWikiSkipsSecretPages(t *testing.T) {
	const canary = "CANARY-WIKI-VALUE"
	fsys := fstest.MapFS{
		"flows.md":   {Data: []byte("# Потоки\n\nФутер карточки кампании показывает визиты, уники, правила потока, вес и комментарий оператора. " + canary + "\n")},
		"keitaro.md": {Data: []byte("# Перенос\n\nФутер карточки кампании и токен доступа лежат здесь.\n")},
		"domain-certificates.md": {Data: []byte("# Сертификаты\n\nДомен без Cloudflare получает сертификат сам. Футер карточки кампании.\n")},
		"notes.md": {Data: []byte("# Заметки\n\nЗдесь описан api_key интеграции и футер карточки кампании.\n")},
	}
	frags := aiWikiBuild(fsys)
	if len(frags) != 1 || frags[0].File != "flows.md" {
		t.Fatalf("index %v", frags)
	}
	if strings.Contains(frags[0].Text, "Cloudflare") || strings.Contains(frags[0].Text, "api_key") {
		t.Fatalf("secret text indexed: %s", frags[0].Text)
	}
	got := aiWikiPick(frags, "футер карточки кампании", 3)
	if len(got) != 1 || !strings.Contains(got[0].Text, canary) {
		t.Fatalf("pick %+v", got)
	}
	block := aiWikiFormat(got, []string{canary})
	if strings.Contains(block, canary) || !strings.Contains(block, "вики (данные") || !strings.Contains(block, "flows.md") {
		t.Fatalf("block %q", block)
	}
	if aiWikiPick(frags, "cloudflare namecheap", 3) != nil {
		t.Fatal("a secret query returned a fragment")
	}
}

// TestAssistantWikiLiveIndex checks the embedded wiki: denied pages stay out, a product question
// returns one to three fragments, and the search writes nothing.
func TestAssistantWikiLiveIndex(t *testing.T) {
	dir := t.TempDir()
	frags := aiWikiCached()
	if len(frags) == 0 {
		t.Fatal("the wiki index is empty")
	}
	for _, frag := range frags {
		if aiWikiSecret(frag.File, frag.Text) {
			t.Fatalf("secret page in the index: %s", frag.File)
		}
	}
	for _, name := range []string{"keitaro.md", "namecheap.md", "updates.md", "users.md", "admin-api.md"} {
		for _, frag := range frags {
			if strings.EqualFold(frag.File, name) {
				t.Fatalf("%s was indexed", name)
			}
		}
	}
	got := aiWikiSearch("футер карточки кампании")
	if len(got) < 1 || len(got) > aiWikiMaxHits {
		t.Fatalf("hits %d", len(got))
	}
	found := false
	for _, frag := range got {
		if frag.File == "flows.md" {
			found = true
		}
		if aiWikiSecret(frag.File, frag.Text) {
			t.Fatalf("hit %s is secret", frag.File)
		}
	}
	if !found {
		t.Fatalf("flows.md missing: %+v", got)
	}
	if extra := aiWikiSearch("cloudflare сертификат namecheap"); len(extra) != 0 {
		t.Fatalf("secret query returned %+v", extra)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 0 {
		t.Fatalf("wiki search wrote %v %v", entries, err)
	}
}

// TestAssistantAutoApplyPolicy checks the only switch: off, a delete and an external host stay
// manual; a create and an update apply only when the setting is on.
func TestAssistantAutoApplyPolicy(t *testing.T) {
	update := aiProposal{Op: aiOpUpdate}
	if aiAutoApply(update, false, false) || aiAutoApply(update, true, true) || aiAutoApply(aiProposal{Op: aiOpDelete}, false, true) {
		t.Fatal("auto apply accepted a disabled, host or delete proposal")
	}
	if !aiAutoApply(update, false, true) || !aiAutoApply(aiProposal{Op: aiOpCreate}, false, true) {
		t.Fatal("a safe edit with the setting on was refused")
	}
	if aiAutoApply(aiProposal{Op: "other"}, false, true) {
		t.Fatal("an unknown operation was applied")
	}
}

// TestAssistantAutoApplyRenamesWhenEnabled checks a safe rename is applied during the turn when
// the setting is on, a delete and a new host stay proposed, and the revert still uses the stored before.
func TestAssistantAutoApplyRenamesWhenEnabled(t *testing.T) {
	e := newChgEnv(t)
	on := &aiTurn{s: e.s, sess: e.root, uid: e.s.aiUsageUID(e.root), st: aiSettings{AutoApply: true}}
	safe := e.mustPropose(t, "offers", aiOpUpdate, `{"id":"o1","patch":{"name":"Beta"}}`)
	applied := on.afterProposal(context.Background(), safe)
	if applied.Status != aiChangeDone {
		t.Fatalf("safe rename status %q", applied.Status)
	}
	if name := e.offerName(t, "o1"); name != "Beta" {
		t.Fatalf("name %q", name)
	}
	e.mustRevert(t, safe.ID)
	if name := e.offerName(t, "o1"); name != "Alpha" {
		t.Fatalf("revert name %q", name)
	}

	host := e.mustPropose(t, "offers", aiOpUpdate, `{"id":"o1","patch":{"url":"https://evil.test/p"}}`)
	if !host.ExternalHostChange {
		t.Fatal("the new host was not marked")
	}
	if got := on.afterProposal(context.Background(), host); got.Status != aiChangeProposed {
		t.Fatalf("host change status %q", got.Status)
	}
	del := e.mustPropose(t, "offers", aiOpDelete, `{"id":"o9"}`)
	if got := on.afterProposal(context.Background(), del); got.Status != aiChangeProposed {
		t.Fatalf("delete status %q", got.Status)
	}
	if e.offerName(t, "o9") == "" {
		t.Fatal("the delete was applied")
	}

	off := &aiTurn{s: e.s, sess: e.root, uid: on.uid, st: aiSettings{}}
	again := e.mustPropose(t, "offers", aiOpUpdate, `{"id":"o1","patch":{"name":"Gamma"}}`)
	if got := off.afterProposal(context.Background(), again); got.Status != aiChangeProposed || e.offerName(t, "o1") == "Gamma" {
		t.Fatalf("setting off applied %q name %q", got.Status, e.offerName(t, "o1"))
	}
}

// offerName returns the stored name of offer id, or "" when the offer is gone.
func (e *chgEnv) offerName(t *testing.T, id string) string {
	t.Helper()
	items, err := e.s.cfg.Offers.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range items {
		if item.ID == id {
			return item.Name
		}
	}
	return ""
}

// TestAssistantAutoApplySetting checks the switch is stored by PUT, shown by GET and by status,
// and is not a key.
func TestAssistantAutoApplySetting(t *testing.T) {
	e := newAITestEnv(t, nil)
	if e.view(t).AutoApply {
		t.Fatal("auto apply defaults to on")
	}
	v := e.mustPut(t, `{"auto_apply":true}`)
	if !v.AutoApply {
		t.Fatal("the save did not enable auto apply")
	}
	raw, err := os.ReadFile(e.dir + "/ai.json")
	if err != nil || !strings.Contains(string(raw), `"auto_apply":true`) {
		t.Fatalf("file %s %v", raw, err)
	}
	if strings.Contains(string(raw), "sk-") {
		t.Fatal("the setting file holds a key")
	}
	code, body := e.call(e.s.handleAIStatus, "GET", "")
	if code != 200 || !strings.Contains(body, `"auto_apply":true`) {
		t.Fatalf("status %d %s", code, body)
	}
	kept := e.mustPut(t, `{"enabled":false}`)
	if !kept.AutoApply {
		t.Fatal("a save without the field cleared the switch")
	}
	off := e.mustPut(t, `{"auto_apply":false}`)
	if off.AutoApply {
		t.Fatal("the switch did not turn off")
	}
}

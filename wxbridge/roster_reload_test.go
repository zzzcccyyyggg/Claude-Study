package wxbridge

import "testing"

func rosterAlias(t *testing.T) (*Bridge, Connection) {
	t.Helper()
	b := testBridge(t)
	c := Connect(ConnectionInput{
		Workspace: "ws01", Environments: []string{"ws01"}, Contacts: []byte(sampleControl),
		Config: []byte(`{"defaultTarget":"Writer","targets":{"Writer":{"environment":"ws01"},"Analyst":{"environment":"ws01","agent":"codex"},"codex":{"environment":"ws01","agent":"codex"}}}`),
	})
	if !c.Ready {
		t.Fatal(c)
	}
	b.SetConnection(c)
	if r := b.Handle(epoch, direct("/新 analyst")); r.Thread != "ext-Analyst" {
		t.Fatal(r)
	}
	return b, c
}

func TestRosterReloadOfflineKeepsAliasAndPending(t *testing.T) {
	b, c := rosterAlias(t)
	ocr := direct("")
	ocr.OCR = "核对资料"
	if r := b.Handle(epoch, ocr); r.Reason != "pending" || r.Thread != "ext-Analyst" {
		t.Fatal(r)
	}
	if !b.SetBusy("ext-Analyst", true) {
		t.Fatal("missing alias")
	}
	b.SetConnection(Connection{Why: "no-orca"})
	if err := b.ReloadControl([]byte(`{"contacts":[{"name":"Me"},{"name":"主控"}]}`)); err != nil {
		t.Fatal(err)
	}
	if r := b.Handle(epoch, direct("离线")); r.Reason != "not-ready" {
		t.Fatal(r)
	}
	b.SetConnection(c)
	if got, ok := b.SavedRoute("主控", false); !ok || got != (SavedRoute{Current: "Analyst", Default: "Writer"}) {
		t.Fatal(got)
	}
	if _, ok := b.ModelFor("Me", "Analyst"); ok {
		t.Fatal("alias moved to reordered primary contact")
	}
	if r := b.Handle(epoch, direct("/模型 new ultra")); r.ModelChanged || r.Thread != "ext-Analyst" {
		t.Fatal("lost busy marker", r)
	}
	if r := b.Handle(epoch, direct("/确认")); r.Action != "forward" || r.Thread != "ext-Analyst" || r.Body != "核对资料" {
		t.Fatal(r)
	}
}

func TestRosterReloadChangedDefaultAndBufferedAlias(t *testing.T) {
	b, c := rosterAlias(t)
	for _, e := range []Event{fileEvent("a.txt", "one"), direct("@Analyst 读一下")} {
		if r := b.Handle(epoch, e); r.Action != "buffer" {
			t.Fatal(r)
		}
	}
	if err := b.ReloadControl([]byte(`{"contacts":[{"name":"主控","agent":"codex","model":"Base","effort":"high"}]}`)); err != nil {
		t.Fatal(err)
	}
	b.SetConnection(c)
	if got, ok := b.SavedRoute("主控", false); !ok || got != (SavedRoute{Current: "codex", Default: "codex"}) {
		t.Fatal(got)
	}
	if got, ok := b.ModelFor("主控", ""); !ok || got != (ModelChoice{Agent: "codex", Model: "base", Effort: "high"}) {
		t.Fatal(got)
	}
	if got := b.FlushPending(epoch, true, false); len(got) != 1 || got[0].Thread != "ext-Analyst" ||
		got[0].Body != "读一下 data/transfer/in/a.txt" || got[0].Model != "" || len(got[0].Attachments) != 1 {
		t.Fatal(got)
	}
	if got := b.FlushPending(epoch, true, false); len(got) != 0 {
		t.Fatal("repeated delivery", got)
	}
}

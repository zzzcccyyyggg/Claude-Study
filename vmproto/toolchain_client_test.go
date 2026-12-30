package vmproto

import (
	"slices"
	"testing"
)

func TestToolchainClientAndGuestCatalogs(t *testing.T) {
	pins, err := ClientCatalog()
	if err != nil || len(pins) != 13 {
		t.Fatal(len(pins), err)
	}
	old, err := Catalog("amd64")
	if err != nil {
		t.Fatal(err)
	}
	var extra []string
	for _, p := range pins {
		if !slices.Contains(old, p) {
			extra = append(extra, p.ID)
		}
		q := ToolchainRequest{Op: "add", Tool: p.ID, SHA256: p.SHA256}
		if q.ValidateClient() != nil {
			t.Fatal(p.ID)
		}
		q.Packages = []string{"jq"}
		if q.ValidateClient() == nil {
			t.Fatal("unexpected package list", p.ID)
		}
		q.Packages = nil
		q.SHA256 = "invalid"
		if q.ValidateClient() == nil {
			t.Fatal("invalid digest accepted", p.ID)
		}
		q.SHA256 = ""
		q.Op = "rm"
		if q.ValidateClient() != nil || q.Validate() != nil {
			t.Fatal("retired tool cannot be removed", q)
		}
	}
	if !slices.Equal(extra, []string{"node@24", "python@3.10", "python@3.13"}) {
		t.Fatal(extra)
	}
	pins[0].SHA256 = ""
	again, err := ClientCatalog()
	if err != nil || again[0] != old[0] {
		t.Fatal("caller mutated the pin source", err)
	}
}

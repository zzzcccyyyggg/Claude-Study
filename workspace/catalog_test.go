package workspace

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

var catalogFixtures = []Record{{ID: "ws02", State: "running"}, {ID: "ws01", State: "running"}, {ID: "ws03", State: "stopped"}}

func catalogCall(t *testing.T, c *SourceCatalog, op, raw string, at int64) catalogRow {
	t.Helper()
	v, e := c.Apply(op, []byte(raw), at, catalogFixtures)
	if e != nil {
		t.Fatalf("%s %s: %v", op, raw, e)
	}
	return v.(catalogRow)
}
func TestCatalogReferenceLifecycle(t *testing.T) {
	var c SourceCatalog
	call := func(op, raw string) catalogRow { return catalogCall(t, &c, op, raw, 100) }
	call("add", `{"kind":"manual","name":"示例甲"}`)
	pick := &CatalogRef{"s1", "示例甲"}
	if c.SetReference("ws01", "follow", nil, 100) != nil || c.SetReference("ws02", "pinned", pick, 100) != nil {
		t.Fatal("bind")
	}
	call("default", `{"source":"s1","name":"示例甲"}`)
	call("add", `{"kind":"subscription","name":"样例","via":{"source":"s1","name":"示例甲"},"nodes":[{"name":"甲"},{"name":"乙"}],"groups":[{"name":"组","members":["甲","乙"]}]}`)
	call("update", `{"id":"s1","name":"示例乙"}`)
	for _, id := range []string{"ws01", "ws02"} {
		if p := c.Reference(id, 100); p.Effective == nil || p.Effective.Name != "示例乙" {
			t.Fatal(p)
		}
	}
	raw, _ := json.Marshal(call("list", ""))
	if strings.Contains(string(raw), "示例甲") {
		t.Fatal("stale name")
	}
	rev := c.Revision()
	result := call("remove", `{"id":"s1"}`)
	if result["removed"] != false || len(result["refs"].([]string)) != 3 || c.Revision() != rev {
		t.Fatal(result)
	}
	call("remove", `{"id":"s1","block":true}`)
	if c.Reference("ws02", 100).Mode != "blocked" || c.Reference("ws01", 100).Reason != "no-default" {
		t.Fatal("stale pick")
	}
	if call("refresh", `{"id":"s2","nodes":[{"name":"甲"}]}`)["error"] != "via" {
		t.Fatal("stale via")
	}
	call("update", `{"id":"s2","via":null}`)
	call("default", `{"source":"s2","name":"组"}`)
	if c.SetReference("ws02", "pinned", &CatalogRef{"s2", "组"}, 100) != nil {
		t.Fatal("group")
	}
	call("refresh", `{"id":"s2","nodes":[{"name":"甲"}]}`)
	call("refresh", `{"id":"s2","nodes":[{"name":"甲"}],"groups":[{"name":"组","members":["甲"]}]}`)
	if c.Reference("ws01", 100).Reason != "pick-missing" || c.Reference("ws02", 100).Mode != "blocked" {
		t.Fatal("stale authorization")
	}
	call("default", `{"source":"s2","name":"组"}`)
	if c.Reference("ws01", 100).Effective == nil {
		t.Fatal("not reselected")
	}
}
func TestCatalogPreviewAndExpiry(t *testing.T) {
	var c SourceCatalog
	add := `{"kind":"subscription","name":"样例","nodes":[{"name":"甲"}],"interval":1,"info":{"expire":4000}}`
	preview := catalogCall(t, &c, "add", add[:len(add)-1]+`,"dryRun":true}`, 100)
	if c.Revision() != 0 {
		t.Fatal(preview)
	}
	catalogCall(t, &c, "add", add[:len(add)-1]+fmt.Sprintf(`,"check":"%s"}`, preview["check"]), 100)
	p := &CatalogRef{"s1", "甲"}
	if c.SetReference("ws01", "pinned", p, 101) != nil {
		t.Fatal("pick")
	}
	p.Name = "tampered"
	if c.Reference("ws01", 101).Pick.Name != "甲" {
		t.Fatal("alias")
	}
	if catalogCall(t, &c, "test", `{"source":"s1","name":"甲","delay":0}`, 200)["ok"] != true {
		t.Fatal("delay")
	}
	check := catalogCall(t, &c, "default", `{"source":"s1","name":"甲","dryRun":true}`, 200)["check"]
	catalogCall(t, &c, "update", `{"id":"s1","nodes":[{"name":"甲","version":2}],"info":{"expire":4000}}`, 200)
	rev := c.Revision()
	if _, e := c.Apply("default", []byte(fmt.Sprintf(`{"source":"s1","name":"甲","check":"%s"}`, check)), 201, catalogFixtures); e != ErrState || c.Revision() != rev {
		t.Fatal("stale preview", e)
	}
	if catalogCall(t, &c, "reconcile", "", 3799)["due"] != nil || catalogCall(t, &c, "reconcile", "", 3800)["due"] != "s1" {
		t.Fatal("schedule")
	}
	catalogCall(t, &c, "reconcile", `{"id":"s1","nodes":[{"name":"甲"}]}`, 3800)
	if c.Reference("ws01", 4000).Reason != "expired" {
		t.Fatal("forgot expiry")
	}
	catalogCall(t, &c, "refresh", `{"id":"s1","error":"revoked","dryRun":true}`, 4001)
	catalogCall(t, &c, "refresh", `{"id":"s1","nodes":[{"name":"甲"}],"info":{"expire":6000}}`, 4002)
	if c.Reference("ws01", 4002).Reason != "revoked" {
		t.Fatal("revoked")
	}
	catalogCall(t, &c, "update", `{"id":"s1","nodes":[{"name":"甲"}]}`, 4003)
	catalogCall(t, &c, "verify", `{"id":"ws01","verified":true}`, 4004)
	catalogCall(t, &c, "ready", `{"id":"ws01","ready":true}`, 4004)
}

func TestCatalogRejectsUnsafeAndInvalid(t *testing.T) {
	var c SourceCatalog
	for _, raw := range []string{
		`{"kind":"manual","name":"https://invalid.example"}`,
		`{"kind":"manual","name":"192.0.2.1"}`,
		`{"kind":"manual","name":"DIRECT"}`,
		`{"kind":"manual","name":"A","password":"x"}`,
		`{"kind":"manual","name":"A","name":"B"}`,
		`{"kind":"file","name":"A","content":"text"}`,
		`{"kind":"subscription","name":"A","nodes":[{"name":"X","server":"invalid"}]}`,
		`{"kind":"subscription","name":"A","nodes":[{"name":"X"}],"interval":169}`,
		`{"kind":"file","name":"A","nodes":[{"name":"甲"}],"groups":[{"name":"组","members":["组"]}]}`,
		`{"kind":"file","name":"A","nodes":[{"name":"甲"}],"groups":[{"name":"组","members":["乙"]}]}`,
	} {
		if _, e := c.Apply("add", []byte(raw), 100, nil); e == nil || c.Revision() != 0 {
			t.Fatal(raw, e)
		}
	}
}

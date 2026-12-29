package workspace

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestPanelCreateDefaultsAndOverrides(t *testing.T) {
	display := strings.Repeat("研", 40)
	contact := strings.Repeat("甲", 32)
	for _, tc := range []struct {
		body string
		want PanelCreate
	}{
		{`{"name":"研发"}`, PanelCreate{Name: "研发", Request: CreateRequest{Role: Work}}},
		{`{"name":" A_1-组 ","role":"work","user":null}`,
			PanelCreate{Name: " A_1-组 ", Request: CreateRequest{Role: Work}}},
		{`{"name":"` + display + `","user":"","cpus":1024,"memoryMB":16777216}`,
			PanelCreate{Name: display, Request: CreateRequest{Role: Work, CPUs: 1024, MemoryMB: 16777216}}},
		{`{"name":"A","user":"ab","cpus":1.0,"memoryMB":1e0}`,
			PanelCreate{Name: "A", Request: CreateRequest{Role: Work, User: "ab", CPUs: 1, MemoryMB: 1}}},
		{`{"name":"联络","role":"comm","target":"ws08"}`,
			PanelCreate{Name: "联络", Request: CreateRequest{Role: Comm, Target: "ws08", Contact: "主控"}, AutoPair: true}},
		{`{"name":"会话","role":"comm","target":"ws01","orcalink":false,"user":"sample_2","contact":"` + contact + `"}`,
			PanelCreate{Name: "会话", Request: CreateRequest{Role: Comm, Target: "ws01", Contact: contact, User: "sample_2"}}},
	} {
		got, err := ParsePanelCreate([]byte(tc.body))
		if err != nil || got != tc.want {
			t.Errorf("body %s, got %+v (%v), want %+v", tc.body, got, err, tc.want)
		}
	}
}

func TestPanelCreateRejectsInvalidDraft(t *testing.T) {
	for _, body := range []string{
		"", "null", "[]", "{}", `{"name":"A"} {}`, "{\"name\":\"a\xff\"}",
		`{"name":false}`, `{"name":null}`, `{"name":""}`, `{"name":"  "}`,
		`{"name":"组/一"}`, `{"name":"` + strings.Repeat("工", 41) + `"}`,
		`{"name":"A","n\u0061me":"B"}`, `{"name":"A","Role":"work"}`,
		`{"name":"A","user":"root"}`, `{"name":"A","user":"ws01f"}`,
		`{"name":"A","user":"a"}`, `{"name":"A","user":"abcdefghijklmnopq"}`,
		`{"name":"A","role":""}`, `{"name":"A","role":"other"}`,
		`{"name":"A","target":""}`, `{"name":"A","role":"work","contact":""}`,
		`{"name":"A","role":"work","orcalink":false}`,
		`{"name":"C","role":"comm","target":"ws09"}`,
		`{"name":"C","role":"comm","target":"ws01","contact":""}`,
		`{"name":"C","role":"comm","target":"ws01","contact":"甲(2)"}`,
		`{"name":"C","role":"comm","target":"ws01","contact":" 甲"}`,
		`{"name":"C","role":"comm","target":"ws01","contact":"` + strings.Repeat("甲", 33) + `"}`,
		`{"name":"C","role":"comm","target":"ws01","orcalink":"false"}`,
		`{"name":"C","role":"comm","target":"ws01","orcalink":null}`,
		`{"name":"A","cpus":0}`, `{"name":"A","cpus":1.1}`, `{"name":"A","cpus":1025}`,
		`{"name":"A","memoryMB":"3072"}`, `{"name":"A","memoryMB":16777217}`,
		`{"name":"A","memoryMB":1e999}`,
	} {
		got, err := ParsePanelCreate([]byte(body))
		if !errors.Is(err, ErrInvalid) || got != (PanelCreate{}) {
			t.Errorf("invalid draft %q returned %+v (%v)", body, got, err)
		}
	}
}

func TestPanelRemovalRequiresExplicitChoice(t *testing.T) {
	const path = "/api/workspaces/ws08/destroy"
	for _, tc := range []struct {
		value, flag string
		deleteHome  bool
	}{
		{"false", "--keep-home", false},
		{"true", "--delete-home", true},
	} {
		body := []byte(`{"name":" 项目 2 ","deleteHome":` + tc.value + `}`)
		name, del, err := PanelRemoval(body)
		if err != nil || name != " 项目 2 " || del != tc.deleteHome {
			t.Fatalf("unexpected confirmation %q %v %v", name, del, err)
		}
		steps, err := PlanPanel("POST", path, body)
		if err != nil || len(steps) != 1 || !slices.Equal(steps[0].Argv, []string{"destroy", "ws08", tc.flag}) || len(steps[0].Payload) != 0 {
			t.Fatalf("unexpected removal plan %+v (%v)", steps, err)
		}
	}
	for _, body := range []string{
		`{"name":"甲"}`, `{"deleteHome":false}`, `{"name":" ","deleteHome":true}`,
		`{"name":"甲","deleteHome":null}`, `{"name":"甲","deleteHome":"false"}`,
		`{"name":"甲","deleteHome":1}`, `{"name":"甲","DeleteHome":true}`,
		`{"name":"甲","deleteHome":false,"delete\u0048ome":true}`,
		`{"name":"甲","deleteHome":true,"id":"ws01"}`,
		`{"name":"甲","deleteHome":true}{}`,
	} {
		name, del, err := PanelRemoval([]byte(body))
		if !errors.Is(err, ErrInvalid) || name != "" || del {
			t.Errorf("invalid confirmation %s returned %q %v (%v)", body, name, del, err)
		}
		if steps, err := PlanPanel("POST", path, []byte(body)); !errors.Is(err, ErrInvalid) || steps != nil {
			t.Errorf("invalid confirmation %s produced %+v (%v)", body, steps, err)
		}
	}
}

func TestPanelCollectionPayloadLimit(t *testing.T) {
	pad := func(s string) []byte { return []byte(s + strings.Repeat(" ", 4096-len(s))) }
	create := pad(`{"name":"甲"}`)
	if got, err := ParsePanelCreate(create); err != nil || got.Name != "甲" {
		t.Errorf("creation at limit returned %+v (%v)", got, err)
	}
	if got, err := ParsePanelCreate(append(create, ' ')); !errors.Is(err, ErrInvalid) || got != (PanelCreate{}) {
		t.Errorf("oversized creation returned %+v (%v)", got, err)
	}
	const path = "/api/workspaces/ws01/destroy"
	destroy := pad(`{"name":"甲","deleteHome":false}`)
	if steps, err := PlanPanel("POST", path, destroy); err != nil || len(steps) != 1 {
		t.Errorf("removal at limit returned %+v (%v)", steps, err)
	}
	if steps, err := PlanPanel("POST", path, append(destroy, ' ')); !errors.Is(err, ErrInvalid) || steps != nil {
		t.Errorf("oversized removal returned %+v (%v)", steps, err)
	}
}

func TestPanelRejectsInvalidAgentActions(t *testing.T) {
	for _, body := range []string{
		`{"action":"check"}`, `{"agent":"all"}`, `{"agent":"all","action":"update"}`,
		`{"action":"check","agent":"codex"}`, `{"action":"repair","agent":"claude"}`,
		`{"action":"install","agent":"Codex"}`, `{"action":"uninstall","agent":null}`,
		`{"action":"install","agent":"grok","argv":[]}`,
		`{"action":"check","agent":"all","a\u0063tion":"install"}`,
	} {
		if steps, err := PlanPanel("POST", "/api/workspaces/ws01/agents", []byte(body)); !errors.Is(err, ErrInvalid) || steps != nil {
			t.Errorf("invalid agent request %s produced %+v (%v)", body, steps, err)
		}
	}
}

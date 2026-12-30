package wxbridge

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestListEnvironments(t *testing.T) {
	data := []byte(`{"result":{"environments":[
		{"name":"ws08","other":123}, {"name":"ws03"}, {"name":"ws08"},
		{"name":"WS01"},{"name":"ws00"},{"name":"ws0"},{"name":"ws09"},
		{"name":"ws01 "},{"name":"ws01\n"},1,"ws02",null,{},{"Name":"ws02"},
		{"name":"ws01"},{"name":1},{"name":"ws03"}]}}`)
	if got := ListEnvironments(data); !slices.Equal(got, []string{"ws08", "ws03", "ws01"}) {
		t.Fatalf("order, filtering or duplicates: %v", got)
	}
	for _, raw := range []string{"", `{}`, `{"result":null}`, `[1]`, `{"environments":[{"name":"ws01"}]}`,
		`{"result":{"environments":"ws01"}}`, `{"result":{"environments":[{"name":"ws01","name":"ws02"}]}}`,
		`{"result":{"environments":[{"name":"ws01"}]}} {}`, string(data) + strings.Repeat(" ", 64<<10)} {
		if names := ListEnvironments([]byte(raw)); len(names) != 0 {
			t.Errorf("unexpected environment %v", names)
		}
	}
}

func TestConnectionErrorPriority(t *testing.T) {
	many := []string{"ws01", "ws02"}
	for _, tc := range []struct {
		raw  string
		env  []string
		want string
	}{
		{`[1]`, many, "bad-config"},
		{`{"quote":"drop","quote":"inline"}`, nil, "bad-config"},
		{`{"worktree":"","targets":{}}`, many, "bad-worktree"},
		{`{"worktree":false}`, nil, "bad-worktree"},
		{`{"worktree":"bad:secret-label"}`, nil, "bad-worktree"},
		{`{"targets":{}}`, nil, "bad-targets"},
		{`{"worktree":"name:目标","targets":{"claude":{"environment":"ws09"}}}`, many, "bad-targets"},
		{`{"targets":{"claude":{"environment":"ws02"}}}`, many, "bad-targets"},
		{`{"targets":{"claude":{"environment":"ws01","mode":"attach","terminal":" "}}}`, many, "bad-targets"},
		{`{"targets":{"codex":{"environment":"ws01","command":"secret-label"}}}`, nil, "bad-targets"},
		{`{"targets":{"codex":{"environment":"ws01","title":"微信"}}}`, nil, "bad-targets"},
		{`{"targets":null}`, many, "many-orca"},
		{`{}`, []string{"ws02"}, "no-orca"},
		{"", []string{"ws00", "WS01", "ws01 "}, "no-orca"},
		{"", nil, "no-orca"},
	} {
		c := Connect(ConnectionInput{Config: json.RawMessage(tc.raw), Environments: tc.env, Workspace: "ws01",
			Contacts: json.RawMessage(`{"contacts":[{"name":"示例","agent":"codex"}]}`)})
		if c.Ready || c.Why != tc.want || c.Text == "" || c.Text != ConnectionText(tc.want) ||
			strings.Contains(c.Text, "secret-label") || c.Targets.Workspace() != "" || c.Workspace != "" || c.DefaultTarget != "" ||
			len(c.Peers) != 1 || c.Peers[0].DefaultTarget != "" || c.Contact != "示例" || c.ContactsBad {
			t.Errorf("expected %s, got %+v", tc.want, c)
		}
	}
	if ConnectionText("unknown") != "" || ConnectionText("") != "" {
		t.Fatal("unknown error was echoed")
	}
	for _, raw := range []string{"", "null", "false", "[]", "0", `""`, `{"worktree":null,"targets":null}`} {
		c := Connect(ConnectionInput{Config: json.RawMessage(raw), Environments: []string{"ws05", "ws00", "ws05"}})
		if !c.Ready || c.Workspace != "ws05" || c.Contact != "主控" || c.Quote != "drop" || c.ContactsBad || c.Targets.Fallback() != "path:/home/ws05" {
			t.Fatalf("empty saved value %q: %+v", raw, c)
		}
	}
}

func TestConnectionControlAndStablePrimary(t *testing.T) {
	var in ConnectionInput
	raw := `{
	"config":{"worktree":"name:共享","contact":"失效","quote":"inline","defaultTarget":"codex",
	"targets":{"codex":{"environment":"ws01","worktree":"branch:专用"},"claude":{"environment":"ws01"}}},
	"contacts":{"contacts":[{"name":"乙","agent":"codex","model":"Model-A","effort":"minimal"},{"name":"甲","agent":"claude"}],
	"groups":[{"name":"测试群","self":"@＠小号 ","members":["@成员甲","＠成员乙"],"agent":"codex"}]},
	"workspace":"ws01","environments":["ws03","ws02"],"target_home":"/home/synthetic",
	"slots":{"peers":{"slots":{"甲":1,"已退":2},"next":7},"groups":{"slots":{"测试群":3}}}}`
	if err := json.Unmarshal([]byte(raw), &in); err != nil {
		t.Fatal(err)
	}
	before, _ := json.Marshal(in)
	c := Connect(in)
	if !c.Ready || c.Workspace != "ws01" || c.Why != "" || c.Text != "" || c.Quote != "inline" || c.Contact != "乙" || c.DefaultTarget != "codex" || c.ContactsBad {
		t.Fatalf("explicit table should bypass discovery: %+v", c)
	}
	want := []ConnectionPeer{
		{Name: "乙", Slot: "7", Agent: "codex", DefaultTarget: "codex", Model: "Model-A", Effort: "minimal"},
		{Name: "甲", Slot: "1", Agent: "claude", DefaultTarget: "claude"},
		{Name: "测试群", Slot: "g3", Kind: "group", Self: "小号", Members: []string{"成员甲", "成员乙"}, Agent: "codex", DefaultTarget: "codex"},
	}
	if !reflect.DeepEqual(c.Peers, want) {
		t.Fatalf("peers %+v", c.Peers)
	}
	if got := c.PeerTargets("乙")["codex"]; got != (ConnectionTarget{
		Environment: "ws01", Terminal: "codex-7", Agent: "codex", Mode: "own", Title: "ext-codex-7",
		Command: "codex -m model-a -c model_reasoning_effort=minimal", Worktree: "name:共享"}) {
		t.Fatalf("model applied to wrong target: %+v", got)
	}
	if got := c.PeerTargets("测试群"); len(got) != 2 || got["codex"].Command != "codex" ||
		got["claude"].Title != "ext-claude-g3" || len(c.PeerTargets("已退")) != 0 {
		t.Fatalf("group and retired peer: %+v", got)
	}
	for thread, want := range map[string]string{"ext-codex": "branch:专用", "ext-codex-7": "name:共享", "ext-codex-g3": "name:共享"} {
		if got, err := c.Targets.Select("codex", thread); err != nil || got != want {
			t.Errorf("%s: got %q, %v", thread, got, err)
		}
	}
	after, _ := json.Marshal(in)
	if string(before) != string(after) {
		t.Fatal("snapshot modified")
	}
	in.Slots.Peers = json.RawMessage(`{"next":9223372036854775807}`)
	if c = Connect(in); c.Ready || c.Why != "bad-config" {
		t.Fatalf("corrupt slots accepted: %+v", c)
	}
}

func TestConnectionFallbackAndAgentChoice(t *testing.T) {
	in := ConnectionInput{Config: json.RawMessage(`{"contact":" 旧主控 ","defaultTarget":"codex","quote":"other"}`), TargetHome: "/home/test_acct\n",
		Environments: []string{"ws04"}, DiagContact: " 诊断名 "}
	c := Connect(in)
	if !c.Ready || c.Contact != "旧主控" || c.DefaultTarget != "codex" || c.Targets.Fallback() != "path:/home/test_acct" || c.Quote != "drop" || c.ContactsBad {
		t.Fatal(c)
	}
	in.Contacts = json.RawMessage(`{"contacts":[{"name":"首位"}]}`)
	if c = Connect(in); c.DefaultTarget != "claude" || c.Contact != "首位" {
		t.Fatal(c)
	}
	in.Config = json.RawMessage(`{"targets":{"codex":{"environment":"ws04"}}}`)
	in.Environments = nil
	if c = Connect(in); !c.Ready || c.DefaultTarget != "codex" || c.Workspace != "ws04" {
		t.Fatal(c)
	}
	if _, err := c.Targets.Select("codex", "ext-codex"); err == nil || err.Error() != "no-worktree" {
		t.Fatal("own entry acquired a fallback directory")
	}
	if got := c.PeerTargets("首位"); len(got) != 1 || got["codex"].Worktree != "" || got["codex"].Title != "ext-codex" {
		t.Fatalf("unexpected explicit table %+v", got)
	}
	in.Config = json.RawMessage(`{"contact":"  "}`)
	in.Environments = []string{"ws04"}
	for _, raw := range []string{`{}`, `{"contacts":[]}`, `{"contacts":[{"name":"A"},{"name":"a"}]}`,
		`{"contacts":[{"name":"甲","effort":"minimal"}]}`, `{"contacts":[{"name":"甲","effort":"HIGH"}]}`,
		`{"contacts":[{"name":"甲","model":123}]}`, `{"contacts":[{"name":"甲/乙"}]}`,
		`{"contacts":[{"name":"甲","agent":"unknown"}],"groups":[{"name":"群","self":"小号","members":["乙"]}]}`} {
		in.Contacts = json.RawMessage(raw)
		if c = Connect(in); !c.Ready || !c.ContactsBad || c.Contact != "诊断名" || len(c.Peers) != 1 {
			t.Errorf("bad roster %s: %+v", raw, c)
		}
	}
}

func TestConnectionDisabledFeatures(t *testing.T) {
	in := ConnectionInput{Contacts: json.RawMessage(`{"private":false,"contacts":[{"name":"保留"}],"groups":[{"name":"群","self":"小号","members":["乙"]}]}`)}
	c := Connect(in)
	if c.Why != "no-orca" || c.Contact != "" || c.ContactsBad || len(c.Peers) != 1 || c.Peers[0].Slot != "g1" {
		t.Fatal(c)
	}
	in.Environments = []string{"ws01"}
	if c = Connect(in); !c.Ready || c.Contact != "" || c.DefaultTarget != "claude" {
		t.Fatal(c)
	}
	for _, raw := range []string{`{"contacts":[{"name":"甲"}],"groups":[{"name":"甲","self":"小号","members":["乙"]}]}`,
		`{"contacts":[{"name":"甲"}],"groups":[{"name":"群","self":"小号","members":["乙","@乙"]}]}`,
		`{"contacts":[{"name":"甲"}],"groups":[{"name":"群(7)","self":"小号","members":["乙"]}]}`} {
		in.Contacts = json.RawMessage(raw)
		if c = Connect(in); !c.Ready || c.Contact != "甲" || len(c.Peers) != 1 || !c.ContactsBad {
			t.Errorf("bad groups: %+v", c)
		}
	}
	in.Contacts = json.RawMessage(`{"private":false,"group":false,"contacts":[],"groups":[false]}`)
	in.Config = json.RawMessage(`{"worktree":false}`)
	in.Environments = nil
	if c = Connect(in); c.Ready || c.Why != "no-peers" || c.Text == "" || c.Contact != "" || len(c.Peers) != 0 || c.ContactsBad {
		t.Fatal(c)
	}
}

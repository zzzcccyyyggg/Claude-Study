package wxbridge

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"unicode/utf8"

	"wscompute/orca"
	"wscompute/workspace"
)

// ConnectionInput contains snapshots, never paths to read. Workspace pins the
// already authorized assignment. Discovery cannot confer that authorization.
type ConnectionInput struct {
	Config       json.RawMessage `json:"config,omitempty"`
	Contacts     json.RawMessage `json:"contacts,omitempty"`
	Environments []string        `json:"environments"`
	Workspace    string          `json:"workspace,omitempty"`
	TargetHome   string          `json:"target_home,omitempty"`
	DiagContact  string          `json:"diag_contact,omitempty"`
	Slots        PeerSlotFiles   `json:"slots,omitempty"`
}

// Connection is a decision, not a live route. The fallback names in Peers
// describe basic_config and must never replace the manager's access list.
type Connection struct {
	Ready         bool              `json:"ready"`
	Why           string            `json:"why,omitempty"`
	Text          string            `json:"text,omitempty"`
	Workspace     string            `json:"workspace,omitempty"`
	Contact       string            `json:"contact,omitempty"`
	ContactsBad   bool              `json:"contactsBad"`
	Quote         string            `json:"quote"`
	DefaultTarget string            `json:"defaultTarget,omitempty"`
	Peers         []ConnectionPeer  `json:"peers"`
	OutAuto       *bool             `json:"outAuto,omitempty"`
	Targets       orca.TargetConfig `json:"-"`
}

// Slot follows PeerSlot: 1 and 2 are private, g1 is a group.
// Only the private slot numbered 1 uses an explicit target table.
type ConnectionPeer struct {
	Name          string   `json:"name"`
	Agent         string   `json:"agent"`
	Slot          string   `json:"slot"`
	Kind          string   `json:"kind,omitempty"`
	Self          string   `json:"self,omitempty"`
	Members       []string `json:"members,omitempty"`
	Model         string   `json:"model,omitempty"`
	Effort        string   `json:"effort,omitempty"`
	DefaultTarget string   `json:"defaultTarget,omitempty"`
}

// ConnectionTarget describes an effective chat target for inspection.
// Command is reconstructed display text, never an executable or a value
// copied from a supplied command field. Worktree may be missing on an
// explicit entry: connecting and creating that terminal are separate checks.
type ConnectionTarget struct {
	Environment string `json:"environment"`
	Terminal    string `json:"terminal"`
	Agent       string `json:"agent"`
	Mode        string `json:"mode"`
	Title       string `json:"title"`
	Command     string `json:"command"`
	Worktree    string `json:"worktree,omitempty"`
}

// PeerTargets projects the configured targets per stable slot. A group's
// complete configuration is for status only, not permission to switch agent.
func (c Connection) PeerTargets(name string) map[string]ConnectionTarget {
	out := map[string]ConnectionTarget{}
	if !c.Ready || c.Targets.Workspace() == "" {
		return out
	}
	for _, p := range c.Peers {
		if p.Name != name {
			continue
		}
		suffix := ""
		if p.Slot != "1" {
			suffix = "-" + p.Slot
		}
		names := []string{"claude", "codex"}
		if suffix == "" {
			names = c.Targets.PrimaryNames()
		}
		for _, key := range names {
			terminal := key + suffix
			title := "ext-" + terminal
			engine, mode := key, "own"
			if suffix == "" {
				spec, _ := c.Targets.Chat(key)
				engine, mode, terminal = spec.Engine, spec.Mode, spec.Terminal
			}
			tree, _ := c.Targets.Select(key, title)
			cmd := engine
			if p.Agent == key {
				cmd = (ModelChoice{Agent: engine, Model: p.Model, Effort: p.Effort}).Command()
			}
			if mode == "attach" {
				cmd, title = "", ""
			}
			out[key] = ConnectionTarget{Environment: c.Targets.Workspace(), Terminal: terminal, Agent: engine, Mode: mode, Title: title, Command: cmd, Worktree: tree}
		}
		break
	}
	return out
}

// ConnectionText is a closed vocabulary. Failure details from a process or
// malformed configuration must not appear in a chat reply.
func ConnectionText(why string) string {
	switch why {
	case "no-orca":
		return "通讯区里还没有 Orca 环境。到管理页面打开这个通讯区的「Orca 通道」开关，等它显示「已连到」目标工作区；之后半分钟内微信桥自己接上，不用重新登录桌面"
	case "many-orca":
		return "通讯区里的 Orca 环境不止一个，微信桥不知道该连哪一个"
	case "bad-config":
		return "微信桥的配置文件 config.json 读不懂"
	case "bad-worktree":
		return "微信桥配置里的 worktree 不对。用 wxbridge worktree path:/目标家目录 重新设置"
	case "bad-targets":
		return "微信桥配置里的目标表（config.json 的 targets）不对"
	case "no-peers":
		return "名单里一个微信号、一个群都没有（这台服务器的通讯区没开私聊时，要在管理页面「高级 → 微信群」里配群）"
	}
	return ""
}

// connectionObject uses exact keys. In particular, a mistyped or repeated
// feature switch must not silently replace an earlier authorization decision.
func connectionObject(raw []byte) map[string]json.RawMessage {
	if len(raw) > 64<<10 || !utf8.Valid(raw) || !json.Valid(raw) {
		return nil
	}
	m := map[string]json.RawMessage{}
	if slotObject(raw, func(k string, v json.RawMessage) error {
		m[k] = v
		return nil
	}) != nil {
		return nil
	}
	return m
}

// ListEnvironments reads only the result of a successful list invocation.
// Missing executable, nonzero exit and timeout are all represented by nil.
// Unlike terminal responses, the reference does not require an ok field.
func ListEnvironments(raw []byte) []string {
	out := []string{}
	result := connectionObject(connectionObject(raw)["result"])
	var items []json.RawMessage
	if json.Unmarshal(result["environments"], &items) != nil {
		return out
	}
	for _, item := range items {
		name := peerString(connectionObject(item)["name"])
		if len(name) == 4 && name[:3] == "ws0" && name[3] >= '1' && name[3] <= '8' && !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	return out
}

func connectionName(s string, plain bool) bool {
	return validLabel(s) && utf8.RuneCountInString(s) <= 32 && !strings.ContainsAny(s, "/\\") &&
		(!plain || !strings.ContainsAny(s, "()（）[]【】"))
}

func mentionName(s string) string {
	return workspace.GroupNickname(s)
}

// A bad group list discards all groups, leaving valid private contacts
// intact. A bad private list prevents using the groups as well.
func connectionPeers(root map[string]json.RawMessage, group bool, taken map[string]bool) ([]ConnectionPeer, bool) {
	flag, key := "private", "contacts"
	if group {
		flag, key = "group", "groups"
	}
	if string(root[flag]) == "false" || group && root[key] == nil {
		return nil, true
	}
	var entries []json.RawMessage
	if json.Unmarshal(root[key], &entries) != nil || entries == nil || len(entries) > 5 || !group && len(entries) == 0 {
		return nil, false
	}
	var peers []ConnectionPeer
	for _, entry := range entries {
		m := connectionObject(entry)
		p := ConnectionPeer{Name: peerString(m["name"]), Agent: "claude"}
		if raw := m["agent"]; raw != nil {
			p.Agent = peerString(raw)
		}
		name := workspace.RosterNameKey(p.Name)
		if !connectionName(p.Name, group) || taken[name] || p.Agent != "claude" && p.Agent != "codex" {
			return nil, false
		}
		taken[name] = true
		if m["model"] != nil && json.Unmarshal(m["model"], &p.Model) != nil ||
			m["effort"] != nil && json.Unmarshal(m["effort"], &p.Effort) != nil ||
			strings.ToLower(p.Effort) != p.Effort || !validModel(p.Agent, p.Model, p.Effort) {
			return nil, false
		}
		if group {
			p.Kind, p.Self = "group", mentionName(peerString(m["self"]))
			if !connectionName(p.Self, true) || json.Unmarshal(m["members"], &p.Members) != nil ||
				len(p.Members) < 1 || len(p.Members) > 10 {
				return nil, false
			}
			seen := map[string]bool{}
			for i, member := range p.Members {
				member = mentionName(member)
				key := workspace.RosterNameKey(member)
				if !connectionName(member, true) || seen[key] {
					return nil, false
				}
				seen[key] = true
				p.Members[i] = member
			}
		}
		peers = append(peers, p)
	}
	return peers, true
}

func basicConnection(in ConnectionInput, saved map[string]json.RawMessage) (Connection, bool) {
	c := Connection{Quote: "drop", Peers: []ConnectionPeer{}}
	if peerString(saved["quote"]) == "inline" {
		c.Quote = "inline"
	}
	root := connectionObject(in.Contacts)
	taken := map[string]bool{}
	private, listed := connectionPeers(root, false, taken)
	if !listed {
		c.ContactsBad = in.Contacts != nil
		name := strings.TrimSpace(peerString(saved["contact"]))
		if name == "" {
			name = strings.TrimSpace(in.DiagContact)
		}
		if name == "" {
			name = "主控"
		}
		private = []ConnectionPeer{{Name: name, Agent: "claude"}}
	}
	if len(private) > 0 {
		c.Contact = private[0].Name
		c.Peers = append(c.Peers, private...)
	}
	if listed {
		groups, ok := connectionPeers(root, true, taken)
		c.ContactsBad = !ok
		c.Peers = append(c.Peers, groups...)
	}
	return c, listed
}

func (c *Connection) assignSlots(files PeerSlotFiles) bool {
	private, err := readSlots(files.Peers)
	if err != nil {
		return false
	}
	groups, err := readSlots(files.Groups)
	if err != nil {
		return false
	}
	for i := range c.Peers {
		p := &c.Peers[i]
		slots := &private
		if p.Kind == "group" {
			slots = &groups
		}
		p.Slot = strings.TrimPrefix(slots.assign(p.Name, p.Kind == "group"), "-")
		if p.Slot == "" {
			p.Slot = "1"
		}
		if slots.last > maxIssuedSlot {
			return false
		}
	}
	return true
}

func (c Connection) blocked(why string) Connection {
	c.Why, c.Text = why, ConnectionText(why)
	return c
}

// Connect preserves the reference order of checks. The no-peer idle path
// has priority over any connection issue. Explicit targets bypass discovery
// and must remain in the authorized workspace.
func Connect(in ConnectionInput) Connection {
	return connect(in, false)
}

// ConnectLegacy replays the fixed own-only table used through revision 9.
// It must never treat an old rejected alias as an authorized live target.
func ConnectLegacy(in ConnectionInput) Connection {
	return connect(in, true)
}

func connect(in ConnectionInput, legacy bool) Connection {
	config := bytes.TrimSpace(in.Config)
	// Empty saved values are equivalent to an absent config in load_config.
	switch string(config) {
	case "", "null", "false", "0", "[]", `""`:
		config = []byte("{}")
	}
	saved := connectionObject(config)
	c, listed := basicConnection(in, saved)
	if len(c.Peers) == 0 {
		return c.blocked("no-peers")
	}
	if !c.assignSlots(in.Slots) || saved == nil {
		return c.blocked("bad-config")
	}
	if raw := saved["outAuto"]; raw != nil {
		if string(raw) != "true" && string(raw) != "false" {
			return c.blocked("bad-config")
		}
		auto := string(raw) == "true"
		c.OutAuto = &auto
		delete(saved, "outAuto")
		config, _ = json.Marshal(saved)
	}
	env := in.Environments
	if table := saved["targets"]; table != nil && string(table) != "null" {
		if in.Workspace != "" {
			env = []string{in.Workspace}
		} else {
			// Pure inspection of a snapshot without a live assignment.
			env = []string{"ws01", "ws02", "ws03", "ws04", "ws05", "ws06", "ws07", "ws08"}
		}
	}
	parse := orca.ParseChatTargets
	if legacy {
		parse = orca.ParseTargetConfig
	}
	targets, err := parse(config, env, in.TargetHome)
	if err != nil {
		return c.blocked(err.Error())
	}
	if in.Workspace != "" && in.Workspace != targets.Workspace() {
		return c.blocked("no-orca")
	}
	for i := range c.Peers {
		p := &c.Peers[i]
		p.DefaultTarget = p.Agent
		if p.Slot == "1" && (!listed || !targets.HasPrimaryTarget(p.Agent)) {
			p.DefaultTarget = targets.Default()
		}
	}
	c.Ready, c.Workspace, c.Targets = true, targets.Workspace(), targets
	c.DefaultTarget = c.Peers[0].DefaultTarget
	return c
}

// SetLegacyConnection scopes the older group filter and selection rules
// to the duration of a single recorded event.
func (b *Bridge) SetLegacyConnection(legacy bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.legacyConnection = legacy
}

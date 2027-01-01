package wxbridge

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// StatusContacts reads an offline snapshot of the deployment roster, or
// the earlier flat list of private names. A bad list must not introduce a
// fallback contact into a wrong-chat diagnosis.
func StatusContacts(raw json.RawMessage) []string {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || len(raw) > 64<<10 || !utf8.Valid(raw) {
		return nil
	}
	if raw[0] == '[' {
		var names []string
		if json.Unmarshal(raw, &names) != nil || len(names) > 5 {
			return nil
		}
		seen := map[string]bool{}
		for _, name := range names {
			key := strings.ToLower(name)
			if !connectionName(name, false) || seen[key] {
				return nil
			}
			seen[key] = true
		}
		return names
	}
	peers, ok := connectionPeers(connectionObject(raw), false, map[string]bool{})
	if !ok {
		return nil
	}
	var names []string
	for _, p := range peers {
		names = append(names, p.Name)
	}
	return names
}

const (
	statusEntry      = "/usr/local/lib/workspace-mgr/wxbridge/wxbridge"
	statusSwitch     = "管理页面 → 这个通讯区 → 高级 → 服务状态 → 「微信桥」开关"
	statusMaxAge     = 90
	statusStartLimit = 30
)

// StartMessage is the desktop start command's stdout, including its final LF.
// The caller models the actual start request separately.
func StartMessage() string {
	return "已在后台拉起微信桥（已经在跑的话什么也没做）。十几秒后执行  " + statusEntry + " status  看它的状态\n"
}

// StatusSample holds a local desktop observation. Status and Title contain
// status.json and title.json. Contacts are already validated private names in
// display order. Never send the title or the resulting diagnosis to a peer.
type StatusSample struct {
	Status   json.RawMessage `json:"status,omitempty"`
	Title    json.RawMessage `json:"title,omitempty"`
	Contacts []string        `json:"contacts,omitempty"`
	Off      bool            `json:"off,omitempty"`
}

// StatusResult captures wxbridge status, omitting the last line ending.
// Fresh means a recent observation was used, not that the bridge can deliver.
type StatusResult struct {
	Code  int    `json:"code"`
	Text  string `json:"text"`
	Fresh bool   `json:"fresh"`
}

// The desktop status reader uses isinstance(value, int), which includes
// booleans but excludes 1.0 and "1". Only use this conversion for display.
func statusInteger(raw json.RawMessage) (int64, bool) {
	switch string(raw) {
	case "true":
		return 1, true
	case "false":
		return 0, true
	}
	n, err := strconv.ParseInt(string(raw), 10, 64)
	return n, err == nil
}

func statusRecent(now time.Time, updated int64, since *int64) bool {
	return (since == nil || updated >= *since) && timingWall(now)-float64(updated) <= statusMaxAge
}

// FreshStatus tests the timestamp alone. A paused or disconnected loop may
// still write a fresh status. The lower bound, when supplied, is inclusive.
func FreshStatus(raw json.RawMessage, now time.Time, since *int64) bool {
	updated, ok := statusInteger(connectionObject(raw)["updatedAt"])
	return ok && statusRecent(now, updated, since)
}

func statusTiming(raw json.RawMessage) *Timing {
	fields := connectionObject(raw)
	if fields == nil {
		return nil
	}
	t := &Timing{}
	for k, v := range fields {
		n, ok := statusInteger(v)
		if !ok {
			return nil
		}
		switch k {
		case "read":
			t.Read = &n
		case "send":
			t.Send = &n
		case "ack":
			t.Ack = n
		}
	}
	return t
}

func statusHint(state, why string) string {
	switch state {
	case "running":
		return "主控发 /桥 应回状态"
	case "starting":
		return "刚起来，十几秒后再看"
	case "paused":
		return "只看不动。要恢复：" + statusEntry + " pause off"
	case "not-ready":
		if why != "" {
			return why
		}
		return "原因不明"
	case "diag":
		return "诊断或校准正在用鼠标和内存，做完会自己回来"
	case "no-window":
		return "微信没在运行：双击桌面上的「微信」图标"
	case "logged-out":
		return "在浏览器桌面里用小号手机扫码登录微信"
	case "needs-calibration":
		return "微信窗口放不到固定的位置和大小：多半是被最大化了、被拖动了，或者开着别的微信窗口（看图、搜一搜）。把多余的微信窗口关掉、微信窗口还原，半分钟内自己好；一直这样再双击「校准微信桥」（装好以后一般只做一次）"
	case "wrong-chat":
		return "微信里切不到主控那个对话：确认小号的对话列表里有主控（名字要对得上）"
	case "off":
		return statusSwitch
	}
	return ""
}

func (s StatusSample) titleNote() string {
	raw := connectionObject(s.Title)["title"]
	var title string
	if len(raw) == 0 || raw[0] != '"' || json.Unmarshal(raw, &title) != nil {
		return ""
	}
	var parts []string
	for _, p := range strings.Split(title, "\n") {
		if strings.TrimFunc(p, outputSpace) != "" {
			parts = append(parts, p)
		}
	}
	shown := strings.Join(parts, " / ")
	if shown == "" {
		shown = "（什么字也没认出来）"
	}
	names := ""
	if len(s.Contacts) > 0 {
		names = "，名单里是：" + strings.Join(s.Contacts, "、")
	}
	return "最近一次认出来的对话标题是「" + shown + "」" + names + "。标题要和名单里的名字整个对上（两头的符号不算）；对不上就截图微信窗口顶上标题那一块发给开发"
}

// Describe renders a local desktop status without touching the files,
// the clock, or the bridge. The administrative control has priority.
func (s StatusSample) Describe(now time.Time) StatusResult {
	if s.Off {
		return StatusResult{Text: "微信桥：已被管理员关闭。要打开：" + statusSwitch}
	}
	fields := connectionObject(s.Status)
	updated, ok := statusInteger(fields["updatedAt"])
	state := peerString(fields["state"])
	label := timingLabel(timingStates, state)
	if raw := fields["state"]; len(raw) == 0 || string(raw) == "null" {
		label = "None"
	}
	if !ok || !statusRecent(now, updated, nil) {
		head := "微信桥：没在跑（从没写过状态）。正常是登录通讯区桌面时自动拉起的。"
		if ok {
			minutes := int64((timingWall(now) - float64(updated)) / 60)
			head = fmt.Sprintf("微信桥：没在跑（状态停在 %d 分钟前，当时是「%s」）。", minutes, label)
		}
		return StatusResult{Text: head + "\n要拉起它（已经在跑的话什么也不做）：\n" + statusEntry + " start"}
	}
	why := ConnectionText(peerString(fields["why"]))
	lines := []string{"微信桥：" + label + "。" + statusHint(state, why)}
	if state != "not-ready" && why != "" {
		lines = append(lines, "另外还没连上工作区："+why)
	}
	if t := statusTiming(fields["timing"]); t != nil {
		lines = append(lines, t.Text())
	}
	if state == "wrong-chat" {
		if note := s.titleNote(); note != "" {
			lines = append(lines, note)
		}
	}
	if string(fields["contactsBad"]) == "true" {
		lines = append(lines, "另外：管理页面写的微信号名单读不懂，微信桥只认了一个号。在管理页面「高级 → 微信号」里重新保存一次")
	}
	return StatusResult{Text: strings.Join(lines, "\n"), Fresh: true}
}

// StatusWait records synthetic seconds advanced and actual polls made.
type StatusWait struct {
	Started bool `json:"started"`
	Elapsed int  `json:"elapsed"`
	Checks  int  `json:"checks"`
}

func statusAt(samples []json.RawMessage, second int) json.RawMessage {
	if len(samples) == 0 {
		return nil
	}
	return samples[min(second, len(samples)-1)]
}

// WaitStarted replays exactly one observation per second starting at now.
// The last observation holds until replaced. The deadline is exclusive and
// bounded by the desktop's 30-second window. No real sleep or start occurs.
func WaitStarted(samples []json.RawMessage, now time.Time, since int64, limit int) StatusWait {
	var w StatusWait
	for w.Elapsed < min(limit, statusStartLimit) {
		w.Checks++
		if FreshStatus(statusAt(samples, w.Elapsed), now.Add(time.Duration(w.Elapsed)*time.Second), &since) {
			w.Started = true
			break
		}
		w.Elapsed++
	}
	return w
}

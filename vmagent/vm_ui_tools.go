package vmagent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"unicode/utf8"
	"wscompute/station"
	"wscompute/vmproto"
)

// VMOwnerTool mirrors station.VMOwnerTool in the installed desktop binary.
type VMOwnerTool struct {
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	Status    string `json:"status"`
	Removable bool   `json:"removable"`
	Reason    string `json:"reason,omitempty"`
}

func toolUIError(code int, text string) station.VMUIReply {
	return station.VMUIReply{Status: code, Header: map[string]string{"Content-Type": "text/plain; charset=utf-8"}, Body: []byte(text)}
}
func toolUIJSON(v any) station.VMUIReply {
	b, e := json.Marshal(v)
	if e != nil {
		return toolUIError(500, "无法读取虚拟机状态")
	}
	return station.VMUIReply{Status: 200, Header: map[string]string{"Content-Type": "application/json"}, Body: b}
}
func validOwnerTool(kind, name string) bool {
	switch kind {
	case "fixed":
		return (vmproto.ToolchainRequest{Op: "rm", Tool: name}).Validate() == nil
	case "apt":
		return (vmproto.ToolchainRequest{Op: "owner-apt-remove", Packages: []string{name}}).IsOwnerRemove()
	}
	return false
}
func decodeToolRemove(body []byte) (string, string, bool) {
	if len(body) > 4096 || !utf8.Valid(body) {
		return "", "", false
	}
	d := json.NewDecoder(bytes.NewReader(body))
	if t, e := d.Token(); e != nil || t != json.Delim('{') {
		return "", "", false
	}
	fields := map[string]string{}
	for d.More() {
		key, e := d.Token()
		if e != nil || key != "kind" && key != "name" {
			return "", "", false
		}
		k := key.(string)
		var v string
		if _, found := fields[k]; found || d.Decode(&v) != nil || v == "" {
			return "", "", false
		}
		fields[k] = v
	}
	if t, e := d.Token(); e != nil || t != json.Delim('}') {
		return "", "", false
	}
	kind, name := fields["kind"], fields["name"]
	_, e := d.Token()
	return kind, name, e == io.EOF && validOwnerTool(kind, name)
}

var errGuestTools = errors.New("虚拟机返回的工具清单无效")

func (g *GuestSession) ownerTools(ctx context.Context) ([]VMOwnerTool, error) {
	tools := make([]VMOwnerTool, 0)
	after := ""
	for {
		m, e := vmproto.NewMsg("toolchain.inventory", 0, vmproto.ToolInventoryQuery{After: after})
		if e != nil {
			return nil, e
		}
		value, e := g.Handle(ctx, m)
		if e != nil {
			return nil, e
		}
		page, ok := value.(vmproto.ToolInventoryPage)
		if !ok || len(page.Items) > 64 || page.More && len(page.Items) != 64 {
			return nil, errGuestTools
		}
		if len(tools)+len(page.Items) > 65536 {
			return nil, errors.New("虚拟机返回的工具清单过大")
		}
		for _, row := range page.Items {
			cursor := row.Kind + "/" + row.Name
			if cursor <= after || !validOwnerTool(row.Kind, row.Name) {
				return nil, errGuestTools
			}
			after = cursor
			item := VMOwnerTool{Kind: row.Kind, Name: row.Name, Removable: !row.Base, Status: "已安装"}
			if !row.Installed {
				item.Status = "待恢复"
			}
			if row.Base {
				item.Reason = "系统盘自带的软件包"
			}
			tools = append(tools, item)
		}
		if !page.More {
			return tools, nil
		}
	}
}

// Re-read the current offline receipts under the guest and job locks.
// A stale UI row is not authorization to remove a missing or base package.
// No real package manager, filesystem outside the replay root or network.
func (g *GuestSession) removeOwnerTool(ctx context.Context, kind, name string) station.VMUIReply {
	j := g.jobs
	j.guestMu.Lock()
	defer j.guestMu.Unlock()
	if j.guest != g || !g.configured || g.stopping {
		return toolUIError(409, "请先启动虚拟机")
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if ctx.Err() != nil || j.closing {
		return toolUIError(409, "操作已取消")
	}
	r, e := j.toolDir()
	if e != nil {
		return toolUIError(500, "无法读取工具清单")
	}
	defer r.Close()
	state, e := readReceipts(r)
	if e != nil {
		return toolUIError(500, "无法读取工具清单")
	}
	missing := func() station.VMUIReply { return toolUIError(409, "工具清单中没有这个软件包") }
	if kind == "fixed" {
		i := slices.IndexFunc(state.Tools, func(row archiveToolReceipt) bool { return row.ID == name })
		if i < 0 {
			return missing()
		}
		state.Tools = slices.Delete(state.Tools, i, i+1)
	} else {
		a := &state.Apt
		if slices.Contains(state.Base, name) {
			return toolUIError(409, "系统盘自带的软件包不能删除")
		}
		if !slices.Contains(a.Packages, name) && !slices.Contains(a.Pending, name) {
			return missing()
		}
		if a.Removing != "" {
			return toolUIError(409, "正在处理系统包")
		}
		remove := func(v string) bool { return v == name }
		a.Packages = slices.DeleteFunc(a.Packages, remove)
		a.Pending = slices.DeleteFunc(a.Pending, remove)
		a.Failed = slices.DeleteFunc(a.Failed, remove)
		if len(a.Failed) == 0 {
			a.Reason = ""
		}
	}
	if ctx.Err() != nil {
		return toolUIError(409, "操作已取消")
	}
	if saveReceipts(r, state) != nil {
		return toolUIError(500, "未能删除工具，请核对工具清单并查看活动记录")
	}
	return toolUIJSON(struct{}{})
}

// HandleToolsUI adapts the settings page's two owner operations to the
// running simulated guest. The owner supplies a session, never a path.
func (g *GuestSession) HandleToolsUI(ctx context.Context, method, path string, body []byte) station.VMUIReply {
	allowed := "GET"
	switch path {
	case "/api/vm/tools":
	case "/api/vm/tools/remove":
		allowed = "POST"
	default:
		return toolUIError(404, "没有这个操作")
	}
	if method != allowed {
		r := toolUIError(405, "请求方式不正确")
		r.Header["Allow"] = allowed
		return r
	}
	var kind, name string
	if method == "POST" {
		var ok bool
		kind, name, ok = decodeToolRemove(body)
		if !ok {
			return toolUIError(400, "工具名称无效")
		}
	} else if len(body) > 0 {
		return toolUIError(400, "读取状态时不应提交参数")
	}
	if g == nil {
		return toolUIError(409, "请先启动虚拟机")
	}
	if ctx.Err() != nil {
		return toolUIError(409, "操作已取消")
	}
	if method == "POST" {
		return g.removeOwnerTool(ctx, kind, name)
	}
	tools, e := g.ownerTools(ctx)
	if e != nil {
		var pe *vmproto.Error
		if errors.As(e, &pe) && (pe.Code == "busy" || pe.Code == "setup_required") {
			return toolUIError(409, "请先启动虚拟机")
		}
		return toolUIError(500, "没有读到虚拟机里的工具清单")
	}
	return toolUIJSON(map[string]any{"tools": tools})
}

package workspace

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"unicode/utf8"
)

const (
	maxOpenPorts     = 4
	maxHostOpenPorts = 16
	maxOpenRequest   = 1024
)

type OpenPortError struct {
	Code    int    `json:"code"`
	Step    string `json:"step"`
	Message string `json:"message"`
}

func (e *OpenPortError) Error() string { return e.Message }
func (e *OpenPortError) Unwrap() error {
	switch e.Code {
	case 7:
		return ErrNotFound
	case 3:
		return ErrDenied
	case 6:
		if e.Step == "单元文件冲突" {
			return ErrUnitConflict
		}
	}
	return ErrState
}

func openPortDenied(msg string) error { return &OpenPortError{3, "白名单端口", msg} }
func openPortMissing() error          { return &OpenPortError{7, "状态", "编号不存在"} }
func openPortFailed() error           { return &OpenPortError{6, "白名单端口", "这一步失败"} }

// This fixed table is the local lab profile, independent of the OS or browser.
var openPortReservations = []struct {
	lo, hi int
	usage  string
}{
	{2222, 2222, "文件通道"}, {5901, 5901, "桌面（Xvnc）"},
	{6768, 6779, "工作区和管理页面"}, {6788, 6807, "安装面板和桥接"},
	{7768, 7779, "工作区和管理页面（1 组）"}, {8768, 8779, "工作区和管理页面（2 组）"}, {9768, 9779, "工作区和管理页面（3 组）"},
	{10800, 10899, "连接脚本的 SOCKS"}, {15001, 15001, "代理出口"}, {15053, 15053, "代理出口"},
	{17880, 17899, "Mihomo 入口"}, {26768, 26775, "Orca 客户端隧道"},
	{27768, 27775, "Orca 客户端隧道（1 组）"}, {28768, 28775, "Orca 客户端隧道（2 组）"}, {29768, 29775, "Orca 客户端隧道（3 组）"},
	{33890, 33999, "远程桌面"}, {35890, 35999, "浏览器桌面"},
}

// OpenPortReservedReason evaluates a number using a synthetic management port.
// An empty string means the number is eligible for the next admission checks.
func OpenPortReservedReason(port, sshPort int) string {
	switch {
	case port < 1 || port > 65535:
		return "端口要是 1024 到 65535 的整数"
	case port < 1024:
		return fmt.Sprintf("%d 是特权端口（小于 1024）", port)
	case port == sshPort:
		return fmt.Sprintf("%d 是这台服务器的 SSH 端口", port)
	}
	for _, r := range openPortReservations {
		if port >= r.lo && port <= r.hi {
			return fmt.Sprintf("%d 是系统自己的端口（%s）", port, r.usage)
		}
	}
	switch port {
	case 1719, 1720, 1723, 2049, 3659, 4045, 4190, 5060, 5061, 6000, 6566, 6665, 6666, 6667, 6668, 6669, 6679, 6697, 10080:
		return fmt.Sprintf("%d 是浏览器不让打开的端口", port)
	}
	return ""
}

var openPortName = regexp.MustCompile(`^[A-Za-z0-9一-鿿](?:[A-Za-z0-9一-鿿 _.-]{0,14}[A-Za-z0-9一-鿿])?$`)

func ValidOpenPortName(name string) bool { return openPortName.MatchString(name) }

type OpenPortRequest struct {
	Ports []int             `json:"ports"`
	Names map[string]string `json:"names"`
}

func ValidateOpenPortsJSON(raw []byte) bool {
	_, err := ParseOpenPorts(raw)
	return err == nil
}

// ParseOpenPorts checks the request shape only. Reservations, current owners,
// and host capacity are checked together inside the manager transaction.
func ParseOpenPorts(raw []byte) (OpenPortRequest, error) {
	var empty OpenPortRequest
	invalid := openPortDenied("请求不合法")
	var obj map[string]json.RawMessage
	if len(raw) > maxOpenRequest || !utf8.Valid(raw) || json.Unmarshal(raw, &obj) != nil || obj["ports"] == nil || len(obj) > 2 || len(obj) == 2 && obj["names"] == nil {
		return empty, invalid
	}
	var numbers []json.RawMessage
	if json.Unmarshal(obj["ports"], &numbers) != nil || numbers == nil {
		return empty, invalid
	}
	req := OpenPortRequest{Ports: make([]int, len(numbers)), Names: map[string]string{}}
	for i, n := range numbers {
		if string(n) == "null" || json.Unmarshal(n, &req.Ports[i]) != nil {
			return empty, invalid
		}
	}
	if len(numbers) > maxOpenPorts {
		return empty, openPortDenied("每套最多 4 个白名单端口")
	}
	keys := map[string]bool{}
	for i, p := range req.Ports {
		if i > 0 && p <= req.Ports[i-1] {
			return empty, openPortDenied("端口要按从小到大写、不能重复")
		}
		keys[strconv.Itoa(p)] = true
	}
	if names := obj["names"]; names != nil {
		var labels map[string]json.RawMessage
		if json.Unmarshal(names, &labels) != nil || labels == nil {
			return empty, invalid
		}
		// Preserve input order for the first error, and last-value JSON semantics.
		d := json.NewDecoder(bytes.NewReader(names))
		_, _ = d.Token()
		for d.More() {
			k, _ := d.Token()
			key := k.(string)
			var skip json.RawMessage
			_ = d.Decode(&skip)
			if !keys[key] {
				return empty, openPortDenied("别名只能给这一套白名单里的端口起")
			}
			var value string
			if json.Unmarshal(labels[key], &value) != nil || !ValidOpenPortName(value) {
				return empty, openPortDenied("别名最多 16 个字，只能用字母、数字、汉字和中间的空格 - _ .")
			}
			req.Names[key] = value
		}
	}
	return req, nil
}

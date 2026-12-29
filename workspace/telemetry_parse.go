package workspace

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
	"wscompute/proto"
)

type telemetryBody struct {
	TelemetryFields
	Online  bool   `json:"online"`
	Paused  bool   `json:"paused,omitempty"`
	Target  string `json:"update_target,omitempty"`
	VMFiles bool   `json:"vm_files_supported,omitempty"`
}

func telemetryObject(raw []byte) map[string]json.RawMessage {
	var m map[string]json.RawMessage
	if len(raw) > proto.MaxFrame || !utf8.Valid(raw) || json.Unmarshal(raw, &m) != nil {
		return nil
	}
	return m
}

func telemetryValue[T any](raw []byte) *T {
	var v *T
	if len(raw) == 0 || json.Unmarshal(raw, &v) != nil {
		return nil
	}
	return v
}

func telemetryString(raw []byte) string {
	if s := telemetryValue[string](raw); s != nil {
		return *s
	}
	return ""
}

func telemetryCount(raw []byte, lo, hi int64) *int64 {
	n := telemetryValue[int64](raw)
	if n == nil || *n < lo || *n > hi {
		return nil
	}
	return n
}

func telemetryTransfer(raw []byte) *proto.XferStat {
	m := telemetryObject(raw)
	kind, at := telemetryString(m["kind"]), telemetryString(m["at"])
	n, ms := telemetryCount(m["bytes"], 1, 1<<53), telemetryCount(m["ms"], 1, 1<<53)
	if _, ok := telemetryTime(at); !ok || n == nil || ms == nil || kind != "put" && kind != "get" {
		return nil
	}
	return &proto.XferStat{Kind: kind, At: at, Bytes: *n, Ms: *ms}
}

var (
	telemetryID      = regexp.MustCompile(`^[a-z2-7]{26}$`)
	telemetryTask    = regexp.MustCompile(`^[A-Za-z一-鿿]{1,24}$`)
	telemetryVersion = regexp.MustCompile(`^(?:0|[1-9][0-9]{0,5})(?:\.(?:0|[1-9][0-9]{0,5})){2}$`)
)

func telemetryWorkload(raw []byte) *proto.Workload {
	m := telemetryObject(raw)
	maxJobs := telemetryCount(m["max_jobs"], 1, 16)
	cpu := telemetryCount(m["cpu_percent"], 10, 100)
	memory := telemetryCount(m["memory_mb"], 512, 1<<20)
	rows := telemetryValue[[]json.RawMessage](m["running"])
	if maxJobs == nil || cpu == nil || memory == nil || rows == nil || len(*rows) > 24 {
		return nil
	}
	w := &proto.Workload{MaxJobs: int(*maxJobs), CPUPercent: int(*cpu), MemoryMB: int(*memory), Running: []proto.ActiveJob{}}
	for _, item := range *rows {
		v := telemetryObject(item)
		id, task, state := telemetryString(v["id"]), telemetryString(v["task"]), telemetryString(v["state"])
		if telemetryID.MatchString(id) && telemetryTask.MatchString(task) && (state == "running" || state == "cancelling") {
			w.Running = append(w.Running, proto.ActiveJob{ID: id, Task: task, State: state})
		}
	}
	return w
}

// Unknown payload fields, command text and free-form error details are
// discarded at the observation boundary, before any data is projected.
func readTelemetryBody(raw []byte) telemetryBody {
	var b telemetryBody
	m := telemetryObject(raw)
	if on := telemetryValue[bool](m["online"]); on != nil {
		b.Online = *on
	}
	if paused := telemetryValue[bool](m["paused"]); paused != nil {
		b.Paused = *paused
	}
	if v := telemetryString(m["version"]); telemetryVersion.MatchString(v) || v == "offline-station" {
		b.Version = v
	}
	b.Queue = telemetryCount(m["queue"], 0, 1<<53)
	b.UsedMB = telemetryCount(m["used_mb"], 0, 1<<53)
	b.LimitMB = telemetryCount(m["limit_mb"], 0, 1<<53)
	switch why := telemetryString(m["reason"]); why {
	case "offline", "timeout", "unavailable", "paused", "算力站连接已关闭", "算力站刚连上，还没报状态",
		"电脑主人暂停了本地算力站", "这台服务器安装时没开本地算力站的任何一档", "这一套没开本地算力站", "电脑上没同意（或已暂停）":
		b.Reason = why
	}
	if !b.Online {
		return b
	}
	b.Workload = telemetryWorkload(m["workload"])
	b.VMWebSharing = telemetryValue[bool](m["vm_web_sharing"])
	b.VMDesktopConnected = telemetryValue[bool](m["vm_desktop_connected"])
	b.RTTms = telemetryCount(m["rtt_ms"], 1, 10_000_000)
	b.LastXfer = telemetryTransfer(m["last_xfer"])
	if since := telemetryString(m["since"]); since != "" {
		if _, ok := telemetryTime(since); ok {
			b.Since = since
		}
	}
	if supported := telemetryValue[bool](m["vm_files_supported"]); supported != nil {
		b.VMFiles = *supported
	}
	if target, ok := m["update_target"]; ok && string(target) != "null" {
		switch v := telemetryString(target); v {
		case "windows-amd64", "windows-arm64", "darwin-amd64", "darwin-arm64":
			b.Target = v
		default:
			b.Target = "unknown"
		}
	}
	return b
}

// Numeric ordering without leading zeros. Three six-digit fields fit int64.
func stationVersionNumber(s string) int64 {
	if !telemetryVersion.MatchString(s) {
		return -1
	}
	var result int64
	for _, p := range strings.Split(s, ".") {
		n, _ := strconv.Atoi(p)
		result = result*1_000_000 + int64(n)
	}
	return result
}

func (q TelemetryFixture) updateFor(b telemetryBody) string {
	v := stationVersionNumber(b.Version)
	if v < 0 {
		return ""
	}
	target := b.Target
	if target == "" {
		switch {
		case v < stationVersionNumber("0.37.7") && b.VMFiles:
			target = "darwin-amd64"
		case v > stationVersionNumber("0.6.0"):
			target = "windows-amd64"
		}
	}
	var candidate string
	switch target {
	case "windows-amd64", "windows-arm64":
		candidate = strings.TrimSpace(q.WindowsVersion)
	case "darwin-amd64", "darwin-arm64":
		if q.MacBytes > 0 && q.MacBytes <= 64<<20 {
			candidate = q.MacVersion
		}
	}
	if stationVersionNumber(candidate) > v {
		return candidate
	}
	return ""
}

// DecodeTelemetryFrame consumes one complete message, returning a sanitized
// status body for replies only. A partial frame consumes zero bytes. An
// unrelated frame or invalid reply shape is an unavailable observation.
func DecodeTelemetryFrame(raw []byte) (json.RawMessage, int, error) {
	if len(raw) < 4 {
		return nil, 0, nil
	}
	n := binary.BigEndian.Uint32(raw)
	if n == 0 || n > proto.MaxFrame {
		return nil, 0, proto.ErrProtocol
	}
	end := 4 + int(n)
	if len(raw) < end {
		return nil, 0, nil
	}
	message, err := proto.ReadMsg(bytes.NewReader(raw[:end]))
	if err != nil {
		return nil, 0, proto.ErrProtocol
	}
	if message.T != "reply" || telemetryObject(message.Body) == nil {
		return nil, end, nil
	}
	body, _ := json.Marshal(readTelemetryBody(message.Body))
	return body, end, nil
}

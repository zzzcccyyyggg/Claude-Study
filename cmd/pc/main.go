// Command pc is the user-facing client for a workspace's local compute gate.
// It speaks the same length-prefixed JSON protocol as the original /usr/local/bin/pc
// and deliberately contains no shell execution or host path interpolation.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"wscompute/proto"
	"wscompute/vmproto"
)

const maxRead = vmproto.MaxRead

// maxToolReadBytes follows the station-side collector bound. Keeping the
// direct CLI bounded avoids an untrusted job growing the client without
// truncating ordinary multi-segment receipts at an arbitrary 40 pages.
const maxToolReadBytes = 32 << 20
const maxToolReadSegments = maxToolReadBytes / maxRead

// oneShotStation is set only while run is dispatching a single command. It
// models the original `pc --站 N` and PC_STATION selectors without writing the
// persistent station chosen by `pc 用 N`.
var oneShotStation atomic.Int32

type client struct {
	conn net.Conn
	next uint64
}

type remoteError struct {
	Code string
	Msg  string
}

func (e *remoteError) Error() string {
	if e.Msg != "" {
		return e.Msg
	}
	if e.Code != "" {
		return e.Code
	}
	return "算力站请求失败"
}

func (c *client) close() { _ = c.conn.Close() }

func (c *client) call(kind string, body any, out any) error {
	c.next++
	m, err := proto.NewMsg(kind, c.next, body)
	if err != nil {
		return err
	}
	if err = proto.WriteMsg(c.conn, m); err != nil {
		return err
	}
	r, err := proto.ReadMsg(c.conn)
	if err != nil {
		return err
	}
	if r.ID != m.ID {
		return errors.New("算力站回复编号不一致")
	}
	if r.T == "error" {
		var e proto.ErrorBody
		if r.Decode(&e) == nil {
			return &remoteError{Code: e.Code, Msg: e.Msg}
		}
		return errors.New("算力站请求失败")
	}
	if r.T != "reply" {
		return errors.New("算力站回复无效")
	}
	if out != nil && r.Decode(out) != nil {
		return errors.New("算力站回复格式无效")
	}
	return nil
}

func connect(path string) (*client, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, errors.New("套接字路径必须是绝对路径")
	}
	c, err := net.DialTimeout("unix", path, 10*time.Second)
	if err != nil {
		return nil, fmt.Errorf("本地算力站不在线（%w）", err)
	}
	return &client{conn: c}, nil
}

func socketPath() string {
	if p := os.Getenv("PC_SOCKET"); p != "" {
		return p
	}
	if p := os.Getenv("COMPUTE_GATE_SOCKET"); p != "" {
		return p
	}
	base := "/run/compute/gate.sock"
	if slot := int(oneShotStation.Load()); slot >= 1 && slot <= 3 {
		return stationSocketPath(base, slot)
	}
	return stationSocketPath(base, selectedStation())
}

func parseStationSelector(args []string) ([]string, int, error) {
	if len(args) > 0 && args[0] == "--站" {
		if len(args) < 3 {
			return nil, 0, errors.New("用法：pc --站 编号 命令…（编号 1、2、3）")
		}
		slot, err := strconv.Atoi(args[1])
		if err != nil || slot < 1 || slot > 3 {
			return nil, 0, errors.New("用法：pc --站 编号 命令…（编号 1、2、3）")
		}
		return args[2:], slot, nil
	}
	if raw := os.Getenv("PC_STATION"); raw != "" {
		slot, err := strconv.Atoi(raw)
		if err != nil || slot < 1 || slot > 3 {
			return nil, 0, errors.New("环境变量 PC_STATION 只能是 1、2、3")
		}
		return args, slot, nil
	}
	return args, 0, nil
}

// selectedStation reads the last explicit `pc 用 N` choice.  An absent or
// damaged state file leaves the primary station selected, matching the
// deployment default without inventing a station entry.
func selectedStation() int {
	b, err := os.ReadFile(statePath())
	if err != nil {
		return 1
	}
	slot, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || slot < 1 || slot > 3 {
		return 1
	}
	return slot
}

// stationSocketPath maps the selected slot onto the gate naming convention.
// Keep the slash spelling because these are Unix paths even when the client
// is cross-built on another host.  Unknown base names are returned unchanged.
func stationSocketPath(base string, slot int) string {
	if slot < 1 || slot > 3 {
		return base
	}
	if slot == 1 {
		return base
	}
	slash := strings.LastIndexByte(base, '/')
	if slash < 0 {
		return base
	}
	dir, name := base[:slash+1], base[slash+1:]
	if name != "gate.sock" {
		return base
	}
	return dir + "gate-" + strconv.Itoa(slot) + ".sock"
}

func statusText(s proto.PcStatus) string {
	if !s.Online {
		return "本地算力站不在线"
	}
	lines := []string{"本地算力站：在线"}
	if s.Paused {
		lines[0] += "（已暂停）"
	}
	if s.Version != "" {
		lines = append(lines, "  版本："+s.Version)
	}
	for _, item := range []struct {
		name string
		on   bool
	}{{"固定任务", contains(s.Effective, "task")}, {"受控程序", contains(s.Effective, "script")}, {"原生运行", contains(s.Effective, "native")}} {
		state := "没开"
		if item.on {
			state = "开着"
		}
		lines = append(lines, "  "+item.name+"："+state)
	}
	if s.Queue > 0 {
		lines = append(lines, fmt.Sprintf("  排队的活：%d", s.Queue))
	}
	if s.LimitMB > 0 {
		lines = append(lines, fmt.Sprintf("  文件夹：已用 %d MB，上限 %d MB", s.UsedMB, s.LimitMB))
	}
	if s.VMState != "" {
		lines = append(lines, "  Linux 虚拟机："+s.VMState)
	}
	if s.Reason != "" {
		lines = append(lines, "  说明："+s.Reason)
	}
	return strings.Join(lines, "\n")
}

func contains(a []string, s string) bool {
	for _, v := range a {
		if v == s {
			return true
		}
	}
	return false
}

func stations(path string) ([]map[string]any, error) {
	b, err := os.ReadFile(filepath.Join(filepath.Dir(path), "stations.json"))
	if err != nil {
		return []map[string]any{{"slot": 1}}, nil
	}
	var doc struct {
		Stations []map[string]any `json:"stations"`
	}
	if json.Unmarshal(b, &doc) != nil || len(doc.Stations) == 0 {
		return []map[string]any{{"slot": 1}}, nil
	}
	return doc.Stations, nil
}

func statePath() string {
	base := os.Getenv("XDG_STATE_HOME")
	if base == "" {
		h, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		base = filepath.Join(h, ".local", "state")
	}
	return filepath.Join(base, "pc", "station")
}

func selectStation(slot int) error {
	if slot < 1 || slot > 3 {
		return errors.New("站号必须是 1、2 或 3")
	}
	p := statePath()
	if p == "" {
		return errors.New("无法确定状态目录")
	}
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		return err
	}
	return os.WriteFile(p, []byte(strconv.Itoa(slot)+"\n"), 0600)
}

var fixedTasks = []string{"自检", "工具自检", "文件校验", "ZIP打包", "ZIP解包", "表格概览", "表格统计", "表格转Excel", "表格查询", "图片改尺寸", "图片转格式", "图片裁剪", "图片放大", "图片批量", "OCR文字识别", "文档转Word", "文档转PDF", "PDF合并", "PDF拆分", "PDF转图片", "视频信息", "视频抽帧", "视频截取", "视频转码", "视频预览", "视频缩略图", "视频拼接", "提取音频", "按剪辑单渲染", "字幕直显", "加字幕", "响度统一", "音频切分", "语音转文字"}

func toolRequest(args []string) (vmproto.ToolchainRequest, error) {
	if len(args) == 0 {
		return vmproto.ToolchainRequest{}, errors.New("toolchain 需要子命令")
	}
	q := vmproto.ToolchainRequest{Op: args[0]}
	switch {
	case q.Op == "list" && len(args) == 1:
	case q.Op == "rm" && len(args) == 2:
		q.Tool = args[1]
	case q.Op == "add" && len(args) == 2:
		pins, err := vmproto.ClientCatalog()
		if err != nil {
			return q, err
		}
		for _, p := range pins {
			if p.ID == args[1] {
				q.Tool, q.SHA256 = p.ID, p.SHA256
				break
			}
		}
	case q.Op == "apt" && len(args) >= 2:
		if len(args) == 3 && args[1] == "--组" {
			switch args[2] {
			case "基础":
				q.Packages = strings.Fields("jq rsync bc wget zstd sqlite3 openssh-client cmake netcat-openbsd strace lsof htop")
			case "浏览器":
				q.Packages = []string{"chromium"}
			default:
				return q, errors.New("未知系统包组")
			}
		} else {
			q.Packages = append([]string(nil), args[1:]...)
		}
	default:
		return q, errors.New("工具链参数无效")
	}
	if err := q.ValidateClient(); err != nil {
		return q, errors.New("工具链参数无效")
	}
	return q, nil
}

func readTool(c *client, job proto.ActiveJob) (string, int, error) {
	var text strings.Builder
	var off int64
	for i := 0; i < maxToolReadSegments; i++ {
		var out vmproto.ExecOutput
		err := c.call("exec.read", vmproto.ExecRead{ID: job.ID, Offset: off, Max: maxRead, WaitMs: 10000}, &out)
		if err != nil {
			return "", 1, err
		}
		if out.Offset != off || out.Offset < 0 || out.Next < out.Offset ||
			out.Next-out.Offset != int64(len(out.Data)) || out.Next-off > int64(maxRead) {
			return "", 1, errors.New("工具链分段偏移无效")
		}
		text.Write(out.Data)
		off = out.Next
		if out.Done {
			if out.Exit == nil {
				return "", 1, errors.New("工具链结束回复缺少退出信息")
			}
			if out.Exit.ID != job.ID {
				return "", 1, errors.New("工具链结束回执编号不一致")
			}
			return text.String(), out.Exit.Code, nil
		}
	}
	return "", 1, errors.New("工具链输出超时")
}

func requestVMPower(c *client, op string) (map[string]any, error) {
	if op != "ensure" && op != "stop" {
		return nil, errors.New("虚拟机操作无效")
	}
	var out map[string]any
	if err := c.call("vm."+op, struct{}{}, &out); err != nil {
		return nil, err
	}
	if out == nil {
		out = map[string]any{}
	}
	return out, nil
}

func parseGlobalJSON(args []string) ([]string, bool) {
	jsonOut := false
	filtered := make([]string, 0, len(args))
	separator := false
	for _, arg := range args {
		if !separator && arg == "--json" {
			jsonOut = true
			continue
		}
		filtered = append(filtered, arg)
		if arg == "--" {
			separator = true
		}
	}
	return filtered, jsonOut
}

func run(args []string) error {
	previousStation := oneShotStation.Swap(0)
	defer oneShotStation.Store(previousStation)
	args, jsonOut := parseGlobalJSON(args)
	var station int
	var err error
	if args, station, err = parseStationSelector(args); err != nil {
		return err
	}
	if station != 0 {
		oneShotStation.Store(int32(station))
	}
	if len(args) == 0 {
		return errors.New("用法：pc [--json] status|站|用|jobs|run|script|exec|wait|cancel|ls|du|mv|rm|put|get|sync|port|toolchain|vm|tasks")
	}
	if args[0] == "用" {
		if len(args) != 2 {
			return errors.New("用法：pc 用 1")
		}
		n, err := strconv.Atoi(args[1])
		if err != nil {
			return err
		}
		return selectStation(n)
	}
	if args[0] == "站" {
		rows, err := stations(socketPath())
		if err != nil {
			return err
		}
		if jsonOut {
			return json.NewEncoder(os.Stdout).Encode(rows)
		}
		for _, row := range rows {
			fmt.Printf("%v\t%v\n", row["slot"], row["label"])
		}
		return nil
	}
	if args[0] == "tasks" {
		if len(args) != 1 {
			return errors.New("用法：pc tasks")
		}
		if jsonOut {
			return json.NewEncoder(os.Stdout).Encode(fixedTasks)
		}
		_, err := fmt.Fprintln(os.Stdout, strings.Join(fixedTasks, "\n"))
		return err
	}
	if args[0] == "vm" && (len(args) < 2 || args[1] != "ensure" && args[1] != "stop" && args[1] != "put" && args[1] != "get" && args[1] != "open" && args[1] != "放" && args[1] != "取" && args[1] != "开" && args[1] != "connect") {
		return errors.New("用法：pc vm ensure|stop|put|get|open")
	}
	if args[0] == "vm" && args[1] == "connect" {
		return runVMConnect()
	}
	c, err := connect(socketPath())
	if err != nil {
		return err
	}
	defer c.close()
	switch args[0] {
	case "status":
		var out proto.PcStatus
		if err = c.call("status", struct{}{}, &out); err == nil {
			if jsonOut {
				err = json.NewEncoder(os.Stdout).Encode(out)
			} else {
				_, err = fmt.Fprintln(os.Stdout, statusText(out))
			}
		}
	case "jobs":
		var out struct {
			Jobs []proto.ActiveJob `json:"jobs"`
		}
		err = c.call("jobs", struct{}{}, &out)
		if err == nil {
			if jsonOut {
				err = json.NewEncoder(os.Stdout).Encode(out.Jobs)
			} else {
				for _, j := range out.Jobs {
					fmt.Printf("%s\t%s\t%s\n", j.ID, j.State, j.Task)
				}
			}
		}
	case "run":
		err = runFixedJob(c, args[1:], jsonOut)
	case "script":
		err = runScript(c, args[1:], jsonOut)
	case "exec":
		err = runSafeExec(c, args[1:], jsonOut)
	case "wait":
		err = waitFixedJobCommand(c, args[1:], jsonOut)
	case "cancel":
		err = cancelFixedJob(c, args[1:], jsonOut)
	case "ls":
		path, e := folderArgs(args[1:])
		if e != nil {
			return e
		}
		out, e := listFolder(c, path)
		if e != nil {
			err = e
		} else {
			err = printFolderList(out, jsonOut)
		}
	case "du":
		path, e := folderArgs(args[1:])
		if e != nil {
			return e
		}
		out, e := folderUsage(c, path)
		if e != nil {
			err = e
		} else {
			err = printFolderUsage(out, jsonOut)
		}
	case "mv":
		if len(args) != 3 {
			return errors.New("用法：pc mv 源路径 目标路径")
		}
		err = moveFolder(c, args[1], args[2])
		if err == nil && jsonOut {
			err = printJSON(map[string]any{"moved": true})
		} else if err == nil {
			_, err = fmt.Fprintln(os.Stdout, "已移动")
		}
	case "rm":
		recursive := false
		force := false
		params := append([]string(nil), args[1:]...)
		for len(params) > 0 {
			switch params[0] {
			case "-r", "--recursive":
				recursive, params = true, params[1:]
			case "-f", "--force":
				force, params = true, params[1:]
			default:
				goto flagsDone
			}
		}
	flagsDone:
		if len(params) != 1 {
			return errors.New("用法：pc rm [-r] [-f] 路径")
		}
		out, e := removeFolder(c, params[0], recursive, force)
		if e != nil {
			err = e
		} else if jsonOut {
			err = printJSON(out)
		} else {
			_, err = fmt.Fprintf(os.Stdout, "已删除 %d 项\n", out.Removed)
		}
	case "put":
		err = runPut(c, args[1:], jsonOut)
	case "get":
		err = runGet(c, args[1:], jsonOut)
	case "sync":
		err = runSync(c, args[1:], jsonOut)
	case "port":
		if len(args) < 2 {
			return errors.New("用法：pc port list|open|close [端口]")
		}
		q := proto.VMPortRequest{Op: args[1]}
		if q.Op != "list" {
			if len(args) != 3 {
				return errors.New("需要端口")
			}
			q.Port, err = strconv.Atoi(args[2])
			if err != nil {
				return err
			}
		}
		var out proto.VMPortReply
		if err == nil {
			err = c.call("port", q, &out)
		}
		if err == nil {
			if jsonOut {
				err = json.NewEncoder(os.Stdout).Encode(out)
			} else {
				fmt.Println(strings.Trim(fmt.Sprint(out.Ports), "[]"))
			}
		}
	case "toolchain":
		q, e := toolRequest(args[1:])
		if e != nil {
			return e
		}
		var job proto.ActiveJob
		if err = c.call("toolchain", q, &job); err == nil {
			var output string
			output, code, readErr := readTool(c, job)
			if readErr != nil {
				return readErr
			}
			if output != "" {
				fmt.Fprint(os.Stdout, output)
			}
			if code != 0 {
				return fmt.Errorf("工具链退出码 %d", code)
			}
		}
	case "vm":
		if args[1] == "put" || args[1] == "get" || args[1] == "放" || args[1] == "取" {
			err = runVMFile(c, args[1], args[2:], jsonOut)
		} else if args[1] == "open" || args[1] == "开" {
			if len(args) != 3 {
				return errors.New("用法：pc vm open http(s)://127.0.0.1[:端口]/路径")
			}
			err = openVMPage(c, args[2], jsonOut)
		} else {
			out, e := requestVMPower(c, args[1])
			if e != nil {
				err = e
			} else if jsonOut {
				err = json.NewEncoder(os.Stdout).Encode(out)
			} else if args[1] == "stop" {
				_, err = fmt.Fprintln(os.Stdout, "Linux 虚拟机已关机")
			} else {
				_, err = fmt.Fprintln(os.Stdout, "Linux 虚拟机启动请求已发送")
			}
		}
	default:
		return errors.New("暂不支持该 pc 子命令")
	}
	return err
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(pcExitCode(err))
	}
}

// pcExitCode keeps the original user-facing distinction between malformed
// invocations, an offline local gate and other failures. The command helpers
// predate this classifier and return fixed Chinese diagnostics, so the stable
// prefixes are intentionally kept here rather than exposing arbitrary remote
// text as a new protocol.
func pcExitCode(err error) int {
	if err == nil {
		return 0
	}
	var remote *remoteError
	if errors.As(err, &remote) && remote.Code == "offline" {
		return 3
	}
	message := err.Error()
	if strings.HasPrefix(message, "本地算力站不在线") || strings.HasPrefix(message, "算力站不在线") {
		return 3
	}
	var numberError *strconv.NumError
	if errors.As(err, &numberError) ||
		strings.HasPrefix(message, "strconv.") ||
		strings.HasPrefix(message, "用法") ||
		strings.HasPrefix(message, "环境变量 PC_STATION") ||
		strings.HasPrefix(message, "站号必须") ||
		strings.HasPrefix(message, "需要端口") ||
		strings.HasPrefix(message, "toolchain 需要") ||
		message == "暂不支持该 pc 子命令" {
		return 2
	}
	return 1
}

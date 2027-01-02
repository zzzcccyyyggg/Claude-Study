package workspace

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"
	"unicode/utf8"
)

const (
	offlineStateDir = "var/lib/workspace-ctl"
	offlineLock     = ".offline-ctl.lock"
)

// RunOfflineRoot handles only fixed, file-backed actions on a copied v1
// inventory. It does not invoke a host runner, inspect operating system
// accounts, connect to a service, or interpret input as a shell command.
func RunOfflineRoot(root string, argv []string, in io.Reader) (any, error) {
	return runOfflineRoot(root, argv, in, time.Now)
}

type offlineControl struct {
	root, stateDir *os.Root
	state          offlineFile
	manager        *Manager
	portGroup      offlinePortGroup
	limits         string
	now            time.Time
}

func offlineStateFailure() error {
	return &SetupError{6, "状态文件校验", "状态文件校验失败"}
}

func runOfflineRoot(name string, argv []string, in io.Reader, clock func() time.Time) (any, error) {
	cmd, err := ParseCommand(argv)
	if err != nil {
		return nil, err
	}
	readCompute := cmd.Name == "compute" && cmd.Option == "status"
	readOnly := readCompute || oneOfCommandWords(cmd.Name, "status", "wxbridge-status", "files-list", "host-status")
	recordComponent := cmd.Name == "set-component" && cmd.Option == "on" &&
		oneOfCommandWords(cmd.Component, "desktop", "rdp", "files")
	var limit int
	switch {
	case cmd.Name == "set-contacts":
		limit = 16384
	case cmd.Name == "set-resources":
		limit = 512
	case cmd.Name == "compute" && (cmd.Option == "stations" || cmd.Option == "set"):
		limit = 4096
	case readOnly, recordComponent, cmd.Name == "fw-compat", cmd.Name == "wxbridge-mode",
		cmd.Name == "set-component" && cmd.Component == "wxbridge":
	default:
		return nil, &SetupError{2, "离线目录", "该命令不支持离线目录"}
	}
	root, err := offlineRoot(name)
	if err != nil {
		return nil, &SetupError{2, "离线目录", "需要一个已存在的本地绝对目录"}
	}
	defer root.Close()
	// cli.main checks the configured group before invoking any handler.
	// Invalid configuration must not create a lock or consume a request.
	group, err := readOfflinePortGroup(root)
	if err != nil {
		return nil, err
	}
	stateDir, err := offlineDir(root, offlineStateDir, false)
	if err != nil {
		return nil, &SetupError{3, "状态目录", "状态目录不存在或不可用"}
	}
	defer stateDir.Close()
	if !readOnly {
		// Indexed exports bind their contents to digests or a replay log.
		// Editing individual files would invalidate that backup.
		if !offlineMutable(root) {
			return nil, &SetupError{3, "离线目录", "不能直接修改带索引或历史的备份"}
		}
		if err := stateDir.Mkdir(offlineLock, 0700); err != nil {
			if errors.Is(err, os.ErrExist) {
				return nil, &SetupError{5, "状态锁", "离线目录正在操作"}
			}
			return nil, &SetupError{6, "状态锁", "无法锁定离线目录"}
		}
		defer stateDir.Remove(offlineLock)
	}
	state, err := offlineRead(stateDir, "state.json", 512<<10)
	if err != nil {
		return nil, offlineStateFailure()
	}
	m, err := LoadNativeState(state.data)
	if err != nil {
		if (cmd.Name == "files-list" || cmd.Name == "host-status") && offlineMutable(root) {
			return offlineRetiredSummary(root, state.data, cmd.Name, group)
		}
		return nil, offlineStateFailure()
	}
	if cmd.Name == "files-list" {
		return offlineFilesList(root, m.List()), nil
	}
	var rec Record
	if cmd.Name != "fw-compat" && cmd.Name != "host-status" {
		var ok bool
		rec, ok = m.Get(cmd.ID)
		if !ok || rec.State == "destroyed" && (cmd.Name == "wxbridge-status" || cmd.Name == "wxbridge-mode") {
			return nil, &SetupError{7, "状态", "编号不存在"}
		}
	}
	if cmd.Name == "status" {
		// The inventory belongs only to this command. No live observation
		// or host profile is needed to project the recorded fields.
		return offlineRecordStatus(root, rec, m.records[cmd.ID].setup), nil
	}
	if cmd.Name == "wxbridge-status" {
		if rec.Role != Comm {
			return nil, &SetupError{3, "状态", "只有通讯区有微信桥"}
		}
		raw, err := ReadBridgeHome(filepath.Join(name, "home"), rec.User)
		if err != nil && !errors.Is(err, ErrHomeMissing) {
			raw = []byte{}
		}
		status := ParseBridgeStatus(raw, clock().Unix())
		status.ID = cmd.ID
		return status, nil
	}
	ctl := offlineControl{root: root, stateDir: stateDir, state: state, manager: m, portGroup: group}
	if recordComponent {
		// components.run only saves the choice on a stopped or failed unit.
		// An off request would stop services even on a stopped workspace.
		if rec.State != "stopped" && rec.State != "failed" {
			return nil, &SetupError{3, "状态", "离线目录只允许在已停止或失败时记录组件开启选择"}
		}
		result, err := m.ApplyComponent(cmd.ID, cmd.Component, true, nil)
		if err != nil {
			return nil, err
		}
		if !result.Written || result.Applied {
			return nil, &SetupError{3, "组件", "离线目录不能执行组件服务操作"}
		}
		if err := ctl.prepareWrite(clock); err != nil {
			return nil, err
		}
		if err := ctl.saveState(cmd.ID); err != nil {
			return nil, err
		}
		return result, nil
	}
	if cmd.Name == "wxbridge-mode" {
		if rec.Role != Comm {
			return nil, &SetupError{3, "微信桥模式", "只有通讯区有微信桥"}
		}
		if rec.State == "destroying" {
			return nil, &SetupError{3, "状态", "这一套正在拆除"}
		}
		if err := ctl.prepareWrite(clock); err != nil {
			return nil, err
		}
		mode, err := NativeMode(cmd.Option, ctl.now.UnixMilli())
		if err == nil {
			err = ctl.writeMode(cmd.ID, mode)
		}
		if err != nil {
			return nil, &SetupError{6, "微信桥模式", "没能写给微信桥"}
		}
		return map[string]string{"id": cmd.ID, "mode": cmd.Option}, nil
	}
	ctl.limits, err = offlineLimits(root)
	if err != nil {
		return nil, err
	}
	features := ParseHostFeatures(ctl.limits)
	if cmd.Name == "host-status" {
		return ctl.hostStatus(features)
	}
	comm := Features{features.Comm.Comm, features.Comm.Private, features.Comm.Group}
	if cmd.Name == "fw-compat" {
		if err := ctl.prepareWrite(clock); err != nil {
			return nil, err
		}
		return ctl.refreshOfflineFiles(comm), nil
	}
	m.SetFeatures(comm)
	if err := offlinePrecondition(cmd, rec, features); err != nil {
		return nil, err
	}
	var raw []byte
	if limit != 0 && in != nil {
		raw, err = offlineRequest(in, limit)
		if err != nil || len(raw) > limit {
			return nil, &SetupError{2, "参数校验", "请求不合法"}
		}
	}
	if readCompute {
		ctl.now = clock().UTC()
		return ctl.computeStatus(rec, features)
	}
	if err := ctl.prepareWrite(clock); err != nil {
		return nil, err
	}
	switch cmd.Name {
	case "set-resources":
		return ctl.resize(rec, raw)
	case "compute":
		if cmd.Option == "set" {
			return ctl.setTaskPolicy(rec, raw)
		}
		return ctl.stations(rec, raw, features.MaxStations)
	case "set-contacts":
		return ctl.contacts(rec, raw, features.Comm)
	default:
		result, err := m.ApplyComponent(cmd.ID, "wxbridge", cmd.Option == "on", nil)
		if err != nil {
			return nil, err
		}
		if err = ctl.saveState(cmd.ID); err != nil {
			return nil, err
		}
		if err := ctl.syncControl(cmd.ID); err != nil {
			return nil, &SetupError{6, "微信桥开关", "这一步失败"}
		}
		return result, nil
	}
}

func offlineLimits(root *os.Root) (string, error) {
	limits, err := offlineOptional(root, "etc/workspace-mgr", "limits.conf", ManagedReadLimit)
	if err != nil || !utf8.Valid(limits) {
		return "", &SetupError{3, "整机准备", "无法读取功能配置"}
	}
	return string(limits), nil
}

// The CLI accepts a single bounded document. Do not hold a lock indefinitely
// when the sending process keeps its pipe open after writing a partial JSON.
func offlineRequest(in io.Reader, limit int) ([]byte, error) {
	read := func() ([]byte, error) {
		return io.ReadAll(io.LimitReader(in, int64(limit)+1))
	}
	file, ok := in.(*os.File)
	if !ok {
		return read()
	}
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeCharDevice != 0 {
		return nil, nil
	}
	if info.Mode()&os.ModeNamedPipe == 0 {
		return read()
	}
	type response struct {
		raw []byte
		err error
	}
	done := make(chan response, 1)
	go func() {
		data, err := read()
		done <- response{data, err}
	}()
	select {
	case r := <-done:
		return r.raw, r.err
	case <-time.After(5 * time.Second):
		return nil, ErrInvalid
	}
}

func offlineMutable(root *os.Root) bool {
	study, err := offlineDir(root, "study", false)
	if err != nil {
		return errors.Is(err, os.ErrNotExist)
	}
	defer study.Close()
	for _, marker := range []string{"host.json", "session.bin"} {
		if _, err := study.Lstat(marker); !errors.Is(err, os.ErrNotExist) {
			return false
		}
	}
	return true
}

func offlinePrecondition(cmd Command, rec Record, features HostFeatures) error {
	switch cmd.Name {
	case "set-contacts":
		if rec.Role != Comm {
			return &SetupError{3, "微信号", "只有通讯区有微信号名单"}
		}
		if rec.State == "destroying" || rec.State == "destroyed" {
			return &SetupError{3, "状态", "这一套已经拆除或正在拆除"}
		}
	case "set-resources":
		if rec.State != "stopped" && rec.State != "failed" {
			return &SetupError{3, "状态", "运行中要先停止，再改资源"}
		}
	case "compute":
		if rec.Role == Comm {
			return &SetupError{3, "本地算力站", "通讯区没有本地算力站"}
		}
		if rec.State == "destroying" || rec.State == "destroyed" {
			return &SetupError{3, "本地算力站", "这一套已经拆除或正在拆除"}
		}
		if cmd.Option != "status" && !features.Compute.Enabled {
			msg, _ := features.Compute.Describe()
			return &SetupError{3, "本地算力站", msg}
		}
	}
	return nil
}

func (c *offlineControl) saveState(id string) error {
	// This manager is local to one locked command and is never shared.
	c.manager.records[id].native.updated = c.now.Format("2006-01-02T15:04:05Z")
	raw, err := c.manager.NativeState()
	if err != nil || offlineReplace(c.stateDir, "state.json", c.state, append(raw, '\n')) != nil {
		return offlineStateFailure()
	}
	return nil
}

func (c *offlineControl) writeMode(id string, data []byte) error {
	dir, err := offlineDir(c.root, commRoleControl+id, true)
	if err != nil {
		return err
	}
	defer dir.Close()
	return offlineWrite(dir, "mode.json", 16<<10, data)
}

func (c *offlineControl) syncControl(id string) error {
	files, err := c.manager.NativeControl(id)
	if err != nil {
		return err
	}
	dir, err := offlineDir(c.root, commRoleControl+id, true)
	if err != nil {
		return err
	}
	defer dir.Close()
	// The independently requested mode survives a roster or switch refresh.
	for _, name := range []string{"off", "target-home", "contacts.json"} {
		if err := offlineWrite(dir, name, 16<<10, files[name]); err != nil {
			return err
		}
	}
	return nil
}

func (c *offlineControl) contacts(rec Record, raw []byte, features CommFeatures) (any, error) {
	if len(raw) == 0 {
		return nil, &SetupError{2, "参数校验", "没有名单"}
	}
	if !json.Valid(raw) || !pairedRosterEscapes(raw) {
		return nil, &SetupError{2, "参数校验", "名单不是 JSON"}
	}
	if err := c.manager.SetContactsJSON(rec.ID, raw); err != nil {
		if errors.Is(err, ErrDenied) {
			msg := features.Describe()
			if features.Comm && !features.Private {
				msg = "这台服务器的通讯区没有装私聊，微信号不能改"
			} else if features.Comm && !features.Group {
				msg = "这台服务器的通讯区没有装群聊，微信群不能改"
			}
			return nil, &SetupError{3, "微信号", msg}
		}
		return nil, &SetupError{2, "参数校验", "名单格式不对"}
	}
	if err := c.saveState(rec.ID); err != nil {
		return nil, err
	}
	if err := c.syncControl(rec.ID); err != nil {
		return nil, &SetupError{6, "微信号", "名单记下了，但没能写给微信桥（下次启动通讯区时会补上）"}
	}
	updated, _ := c.manager.Get(rec.ID)
	return map[string]any{"id": rec.ID, "contacts": updated.Contacts, "groups": updated.Groups}, nil
}

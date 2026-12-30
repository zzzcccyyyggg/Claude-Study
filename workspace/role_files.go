package workspace

import (
	"path"
	"strings"
)

const (
	commRoleControl = "etc/workspace-mgr/wxbridge/"
	commRoleLegacy  = "run/wxbridge-control"
	commRoleConf    = "50-workspace-comm.conf"
)

type commDropIn struct {
	name, text string
}

// Unit names depend on the workspace ID, not its optional login name.
// Keep the order of role.dropins: a later conflict does not undo earlier writes.
func commRolePlan(id string) [4]commDropIn {
	makeFile := func(unit, note, body string) commDropIn {
		name := "etc/systemd/system/" + id + unit + ".d/" + commRoleConf
		text := inventoryMarker + "\n# 通讯区（共享型，设计 24）：" + note + "。由 workspace-ctl 生成，拆除时删除。\n" + body
		return commDropIn{name, text}
	}
	const service = "[Service]\nOOMScoreAdjust=800\n"
	const desktop = service + "Environment=WS_ROLE=comm\n"
	bind := "BindReadOnlyPaths=/" + commRoleControl + id + ":/tmp/.wxbridge-control\n"
	return [4]commDropIn{
		makeFile(".slice", "忙的时候让着工作区", "[Slice]\nCPUWeight=20\n"),
		makeFile(".service", "整机内存不够时先回收", service),
		makeFile("-desktop.service", "整机内存不够时先回收；桌面里装的是微信；微信桥的开关目录", desktop+bind),
		makeFile("-setup.service", "安装微信和 OCR，不装智能体和 Chrome", desktop),
	}
}

// CommRoleFiles returns four UTF-8 previews relative to a synthetic host root.
// It does not inspect or change the local system.
func CommRoleFiles(id string) (map[string][]byte, error) {
	if !commandID(id) {
		return nil, ErrInvalid
	}
	out := make(map[string][]byte, 4)
	for _, f := range commRolePlan(id) {
		out[f.name] = []byte(f.text)
	}
	return out, nil
}

// Role files use the deployed marker, unlike the local template preview.
func commRoleManaged(e ManagedEntry) bool {
	return e.Kind == "file" && !e.Unreadable &&
		inventorySourceManaged(managedText(e.Data[:min(len(e.Data), ManagedReadLimit)]))
}

// Paths are map keys only. Ancestors may be implicit, but an explicit
// non-directory or unreadable ancestor cannot be traversed.
func commRoleDir(entries map[string]ManagedEntry, dir string) bool {
	if dir == "" || path.IsAbs(dir) || path.Clean(dir) != dir || dir == ".." || strings.HasPrefix(dir, "../") {
		return false
	}
	for ; dir != "."; dir = path.Dir(dir) {
		if e, ok := entries[dir]; ok && (e.Kind != "dir" || e.Unreadable) {
			return false
		}
	}
	return true
}

// WriteCommRoleFiles models role.write against an in-memory set of entries.
// The bool records completed file writes, including those before a failure.
// An unchanged file is skipped without adjusting any owner or permissions.
func WriteCommRoleFiles(id string, entries map[string]ManagedEntry) (bool, error) {
	if !commandID(id) || entries == nil {
		return false, ErrInvalid
	}
	changed := false
	for _, f := range commRolePlan(id) {
		dir := path.Dir(f.name)
		if !commRoleDir(entries, dir) {
			return changed, ErrManagedIO
		}
		old, exists := entries[f.name]
		if exists && old.Kind == "file" && !old.Unreadable && len(old.Data) == len(f.text) && string(old.Data) == f.text {
			continue
		}
		if entries[dir].Blocked {
			return changed, ErrManagedIO
		}
		entries[dir] = ManagedEntry{Name: dir, Kind: "dir", Mode: 0755}
		if exists {
			if !commRoleManaged(old) {
				return changed, ErrUnitConflict
			}
			if old.Blocked {
				return changed, ErrManagedIO
			}
		}
		entries[f.name] = ManagedEntry{Name: f.name, Kind: "file", Mode: 0644, Data: []byte(f.text)}
		changed = true
	}
	return changed, nil
}

// Empty directory cleanup is best effort. Blocked represents an rmdir
// failure (including a busy mount). Never follow even an empty-looking link.
func removeEmptyCommDir(entries map[string]ManagedEntry, dir string) bool {
	if e := entries[dir]; e.Kind != "dir" || e.Blocked || !commRoleDir(entries, dir) {
		return false
	}
	for name := range entries {
		if strings.HasPrefix(name, dir+"/") {
			return false
		}
	}
	delete(entries, dir)
	return true
}

// remove_plain unlinks a link itself. Its target is never read.
func removeCommPlain(entries map[string]ManagedEntry, name string) (bool, error) {
	if path.Clean(name) != name || name == "." || name == ".." || !commRoleDir(entries, path.Dir(name)) {
		return false, ErrManagedIO
	}
	e, ok := entries[name]
	if !ok {
		return false, nil
	}
	if e.Blocked || (e.Kind != "file" && e.Kind != "link") {
		return false, ErrManagedIO
	}
	delete(entries, name)
	return true, nil
}

// RemoveCommRoleFiles models role.remove. The four plain control names
// belong to this role and do not use the drop-in ownership marker.
func RemoveCommRoleFiles(id string, entries map[string]ManagedEntry) (bool, error) {
	if !commandID(id) || entries == nil {
		return false, ErrInvalid
	}
	changed := false
	for _, f := range commRolePlan(id) {
		dir := path.Dir(f.name)
		if !commRoleDir(entries, dir) {
			return changed, ErrUnitConflict
		}
		if prev, ok := entries[f.name]; ok {
			if !commRoleManaged(prev) {
				return changed, ErrUnitConflict
			}
			if prev.Blocked {
				return changed, ErrManagedIO
			}
			delete(entries, f.name)
			changed = true
		}
		if removeEmptyCommDir(entries, dir) {
			changed = true
		}
	}
	dir := commRoleControl + id
	for _, leaf := range []string{"off", "contacts.json", "mode.json", "target-home"} {
		removed, err := removeCommPlain(entries, dir+"/"+leaf)
		if err != nil {
			return changed, err
		}
		changed = changed || removed
	}
	return removeEmptyCommDir(entries, dir) || changed, nil
}

// RemoveLegacyCommMount matches the startup guard in lifecycle._prepare_comm.
// The caller supplies the number of running communication workspaces.
func RemoveLegacyCommMount(entries map[string]ManagedEntry, runningComm int) bool {
	return runningComm == 0 && removeEmptyCommDir(entries, commRoleLegacy)
}

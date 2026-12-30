package workspace

import (
	"maps"
	"path"
	"reflect"
	"strings"
	"testing"
)

func TestCommRoleFilesExact(t *testing.T) {
	for _, id := range []string{"ws01", "ws02", "ws03", "ws04", "ws05", "ws06", "ws07", "ws08"} {
		base := "etc/systemd/system/" + id
		const end = ".d/50-workspace-comm.conf"
		const header = "# managed-by: workspace-mgr\n# 通讯区（共享型，设计 24）："
		const footer = "。由 workspace-ctl 生成，拆除时删除。\n"
		want := map[string]string{
			base + ".slice" + end:   header + "忙的时候让着工作区" + footer + "[Slice]\nCPUWeight=20\n",
			base + ".service" + end: header + "整机内存不够时先回收" + footer + "[Service]\nOOMScoreAdjust=800\n",
			base + "-desktop.service" + end: header + "整机内存不够时先回收；桌面里装的是微信；微信桥的开关目录" + footer +
				"[Service]\nOOMScoreAdjust=800\nEnvironment=WS_ROLE=comm\nBindReadOnlyPaths=/etc/workspace-mgr/wxbridge/" + id + ":/tmp/.wxbridge-control\n",
			base + "-setup.service" + end: header + "安装微信和 OCR，不装智能体和 Chrome" + footer +
				"[Service]\nOOMScoreAdjust=800\nEnvironment=WS_ROLE=comm\n",
		}
		files, err := CommRoleFiles(id)
		if err != nil || len(files) != 4 {
			t.Fatal(id, err, len(files))
		}
		for name, text := range want {
			if string(files[name]) != text {
				t.Fatalf("%s: %q", name, files[name])
			}
			clear(files[name])
		}
		entries := map[string]ManagedEntry{}
		if changed, e := WriteCommRoleFiles(id, entries); !changed || e != nil || len(entries) != 8 {
			t.Fatal(id, e, changed, len(entries))
		}
		for name, text := range want {
			d := path.Dir(name)
			if !reflect.DeepEqual(entries[d], ManagedEntry{Name: d, Kind: "dir", Mode: 0755}) ||
				!reflect.DeepEqual(entries[name], ManagedEntry{Name: name, Kind: "file", Mode: 0644, Data: []byte(text)}) {
				t.Fatal(entries[d], entries[name])
			}
		}
		if changed, e := WriteCommRoleFiles(id, entries); changed || e != nil {
			t.Fatal(id, e, changed)
		}
		if changed, e := RemoveCommRoleFiles(id, entries); !changed || e != nil || len(entries) != 0 {
			t.Fatal(id, e, changed, len(entries))
		}
		if changed, e := RemoveCommRoleFiles(id, entries); changed || e != nil {
			t.Fatal(id, e, changed)
		}
	}
}

func TestCommRoleFilesRejectInvalidIDs(t *testing.T) {
	for _, id := range []string{"", "ws00", "ws09", "ws1", "ws10", "WS01", "ws01/../ws02", "ws02\n", "ws０１"} {
		files := map[string]ManagedEntry{}
		if m, e := CommRoleFiles(id); m != nil || e != ErrInvalid {
			t.Fatal(id, m, e)
		}
		if c, e := WriteCommRoleFiles(id, files); c || e != ErrInvalid || len(files) > 0 {
			t.Fatal(id, c, e)
		}
		if c, e := RemoveCommRoleFiles(id, files); c || e != ErrInvalid || len(files) > 0 {
			t.Fatal(id, c, e)
		}
	}
	if c, e := WriteCommRoleFiles("ws01", nil); c || e != ErrInvalid {
		t.Fatal(c, e)
	}
	if c, e := RemoveCommRoleFiles("ws01", nil); c || e != ErrInvalid {
		t.Fatal(c, e)
	}
}

func TestCommRoleFilesUpgrade(t *testing.T) {
	const ws = "ws04"
	files := map[string]ManagedEntry{}
	if _, e := WriteCommRoleFiles(ws, files); e != nil {
		t.Fatal(e)
	}
	const desktop = "etc/systemd/system/ws04-desktop.service.d/50-workspace-comm.conf"
	expected := maps.Clone(files)
	// Unchanged files and their directories are not chmod'd or rewritten.
	const unit = "etc/systemd/system/ws04.service.d/50-workspace-comm.conf"
	for _, s := range []string{unit, path.Dir(unit)} {
		locked := files[s]
		locked.Mode, locked.Owner, locked.Blocked = 0700, 42, true
		files[s], expected[s] = locked, locked
	}
	old := files[desktop]
	old.Data = []byte(strings.Replace(string(old.Data), "/tmp/.wxbridge-control", "/run/wxbridge-control", 1))
	old.Mode = 0600
	files[desktop] = old
	files[path.Dir(desktop)] = ManagedEntry{Kind: "dir", Owner: 42, Mode: 0700}
	if changed, e := WriteCommRoleFiles(ws, files); !changed || e != nil || !reflect.DeepEqual(files, expected) {
		t.Fatal(changed, e, files[desktop])
	}
	if changed, e := WriteCommRoleFiles(ws, files); changed || e != nil {
		t.Fatal(changed, e)
	}
}

func TestCommRoleFilesMarkerAndOrder(t *testing.T) {
	const base = "etc/systemd/system/ws02"
	const end = ".d/50-workspace-comm.conf"
	const slice = base + ".slice" + end
	const service = base + ".service" + end
	const desktop = base + "-desktop.service" + end
	const setup = base + "-setup.service" + end
	const marker = "# managed-by: workspace-mgr"
	old := ManagedEntry{Kind: "file", Data: []byte("\r\n\v\u2028\f \x1f" + marker + " \r\nold")}
	for _, conflict := range []ManagedEntry{
		{Kind: "file", Data: []byte(ManagedMarker + "\n")},
		{Kind: "file", Data: []byte(" " + marker + " more")},
		{Kind: "file", Data: []byte("\n\n\n\n\n" + marker)},
		{Kind: "file", Data: []byte(marker), Unreadable: true},
		{Kind: "link"}, {Kind: "dir"},
	} {
		files := map[string]ManagedEntry{slice: old, desktop: conflict, setup: old}
		if changed, e := WriteCommRoleFiles("ws02", files); !changed || e != ErrUnitConflict {
			t.Fatal(changed, e)
		}
		if !strings.Contains(string(files[slice].Data), "CPUWeight=20") || files[service].Mode != 0644 ||
			!reflect.DeepEqual(files[desktop], conflict) || !reflect.DeepEqual(files[setup], old) {
			t.Fatal(files)
		}
		if changed, e := RemoveCommRoleFiles("ws02", files); !changed || e != ErrUnitConflict {
			t.Fatal(changed, e)
		}
		if files[slice].Kind != "" || files[service].Kind != "" || !reflect.DeepEqual(files[desktop], conflict) ||
			!reflect.DeepEqual(files[setup], old) {
			t.Fatal(files)
		}
	}
}

func TestCommRoleFilesBlocked(t *testing.T) {
	const name = "etc/systemd/system/ws03.slice.d/50-workspace-comm.conf"
	blocked := ManagedEntry{Kind: "file", Blocked: true, Data: []byte("# managed-by: workspace-mgr\nold\n")}
	entries := map[string]ManagedEntry{name: blocked}
	if c, e := WriteCommRoleFiles("ws03", entries); c || e != ErrManagedIO || !reflect.DeepEqual(entries[name], blocked) {
		t.Fatal(c, e, entries)
	}
	if c, e := RemoveCommRoleFiles("ws03", entries); c || e != ErrManagedIO || !reflect.DeepEqual(entries[name], blocked) {
		t.Fatal(c, e, entries)
	}
	for _, dir := range []string{"etc", "etc/systemd/system", path.Dir(name)} {
		rows := map[string]ManagedEntry{dir: {Kind: "link"}}
		if c, e := WriteCommRoleFiles("ws03", rows); c || e != ErrManagedIO || len(rows) != 1 {
			t.Fatal(c, e, rows)
		}
		if c, e := RemoveCommRoleFiles("ws03", rows); c || e != ErrUnitConflict || len(rows) != 1 {
			t.Fatal(c, e, rows)
		}
	}
}

func TestCommRoleFilesRemoveOnlyOwned(t *testing.T) {
	const parent = "etc/workspace-mgr/wxbridge"
	const control = parent + "/ws02"
	const slice = "etc/systemd/system/ws02.slice.d"
	const busy = "etc/systemd/system/ws02.service.d"
	entries := map[string]ManagedEntry{
		parent:                    {Kind: "dir", Mode: 0700},
		parent + "/ws01/off":      {Kind: "file"},
		control:                   {Kind: "dir"},
		control + "/keep":         {Kind: "file", Data: []byte("other")},
		slice + "/90-custom.conf": {Kind: "file", Data: []byte("user")},
		busy:                      {Kind: "dir", Blocked: true},
	}
	if _, e := WriteCommRoleFiles("ws01", entries); e != nil {
		t.Fatal(e)
	}
	expected := maps.Clone(entries)
	delete(entries, busy)
	if _, e := WriteCommRoleFiles("ws02", entries); e != nil {
		t.Fatal(e)
	}
	expected[slice] = entries[slice]
	entries[busy] = expected[busy]
	for _, leaf := range []string{"off", "contacts.json", "mode.json"} {
		entries[control+"/"+leaf] = ManagedEntry{Kind: "file"}
	}
	entries[control+"/target-home"] = ManagedEntry{Kind: "link"}
	if c, e := RemoveCommRoleFiles("ws02", entries); !c || e != nil || !reflect.DeepEqual(entries, expected) {
		t.Fatal(c, e, entries)
	}
	if c, e := RemoveCommRoleFiles("ws02", entries); c || e != nil {
		t.Fatal(c, e)
	}
	delete(entries, control+"/keep")
	if c, e := RemoveCommRoleFiles("ws02", entries); !c || e != nil || entries[parent].Kind != "dir" || entries[control].Kind != "" {
		t.Fatal(c, e)
	}
	entries[control+"/off"] = ManagedEntry{Kind: "dir"}
	if c, e := RemoveCommRoleFiles("ws02", entries); c || e != ErrManagedIO {
		t.Fatal(c, e)
	}
}

func TestCommRoleFilesLegacyMount(t *testing.T) {
	const dir = "run/wxbridge-control"
	for _, rows := range []map[string]ManagedEntry{
		{}, {dir: {Kind: "link"}}, {dir: {Kind: "file"}}, {dir: {Kind: "dir", Blocked: true}},
		{dir: {Kind: "dir", Unreadable: true}}, {dir: {Kind: "dir"}, dir + "/child": {Kind: "file"}},
		{dir: {Kind: "dir"}, "run": {Kind: "link"}},
	} {
		before := maps.Clone(rows)
		if RemoveLegacyCommMount(rows, 0) || !reflect.DeepEqual(rows, before) {
			t.Fatal(rows)
		}
	}
	rows := map[string]ManagedEntry{dir: {Kind: "dir"}, dir + "-other": {Kind: "file"}}
	for _, n := range []int{-1, 1, 3} {
		if RemoveLegacyCommMount(rows, n) || len(rows) != 2 {
			t.Fatal(n, rows)
		}
	}
	if !RemoveLegacyCommMount(rows, 0) || RemoveLegacyCommMount(rows, 0) || len(rows) != 1 || rows[dir+"-other"].Kind != "file" {
		t.Fatal(rows)
	}
}

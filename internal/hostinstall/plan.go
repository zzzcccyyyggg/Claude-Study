// Package hostinstall projects a validated host export into a separate Linux
// filesystem tree. It never creates login accounts or starts services on the host.
package hostinstall

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"io/fs"
	"maps"
	"path"
	"slices"
	"strings"

	"wscompute/workspace"
	"wscompute/wxbridge"
)

// Entry is a relative install location. The report contains metadata only.
type Entry struct {
	Path       string `json:"path"`
	Kind       string `json:"kind"`
	UID        int    `json:"uid"`
	GID        int    `json:"gid"`
	Mode       string `json:"mode"`
	SharedWith int    `json:"file_uid,omitempty"`
	data       []byte
}

type Plan struct {
	Identities  []Identity `json:"identities"`
	Entries     []Entry    `json:"entries"`
	Files       int        `json:"files"`
	Directories int        `json:"directories"`
	Zones       int        `json:"zones"`
	Shared      int        `json:"shared"`
	Source      string     `json:"source_sha256"`
}

type layout map[string]Entry

func (l layout) add(name, kind, mode string, uid, gid, share int, data []byte) error {
	if name == "." || !fs.ValidPath(name) || strings.ContainsAny(name, "\\\x00") {
		return workspace.ErrInvalid
	}
	if old, ok := l[name]; ok {
		if old.Kind == "dir" && kind == "dir" && old.Mode == mode && old.UID == uid && old.GID == gid && old.SharedWith == share {
			return nil
		}
		return workspace.ErrInvalid
	}
	l[name] = Entry{Path: name, Kind: kind, Mode: mode, UID: uid, GID: gid, SharedWith: share, data: bytes.Clone(data)}
	return nil
}

// Fill missing parents only after explicit ownership boundaries have been set.
// No user subtree inherits administrative ownership.
func (l layout) parents() error {
	for _, k := range slices.Sorted(maps.Keys(l)) {
		for dir := path.Dir(k); dir != "."; dir = path.Dir(dir) {
			if p, ok := l[dir]; ok {
				if p.Kind != "dir" {
					return workspace.ErrInvalid
				}
				break
			}
			if err := l.add(dir, "dir", "0755", 0, 0, 0, nil); err != nil {
				return err
			}
		}
	}
	return nil
}

func (l layout) homeFile(k string, data []byte, user Identity, share int) error {
	base := "home/" + user.Name
	mode, dirMode := "0600", "0700"
	if share != 0 {
		mode, dirMode = "0660", "0770"
	}
	for dir := path.Dir(k); dir != base; dir = path.Dir(dir) {
		if !strings.HasPrefix(dir, base+"/") {
			return workspace.ErrInvalid
		}
		if err := l.add(dir, "dir", dirMode, user.UID, user.GID, share, nil); err != nil {
			return err
		}
	}
	return l.add(k, "file", mode, user.UID, user.GID, share, data)
}

// Build must follow the full native host importer. In particular, pending
// work, file ownership, role drop-ins and station inventory must agree with it.
func Build(records []workspace.Record, gateIDs []string, tree wxbridge.BridgeTree) (*Plan, error) {
	if wxbridge.ValidateHostTree(tree) != nil || len(tree[wxbridge.HostIndexFile]) == 0 || len(tree[wxbridge.HostStateFile]) == 0 {
		return nil, workspace.ErrInvalid
	}
	if _, ok := tree[wxbridge.HostHistoryFile]; ok {
		return nil, workspace.ErrInvalid
	}
	ids, err := IdentitiesWithGates(records, gateIDs)
	if err != nil {
		return nil, err
	}
	passwd, group, err := AccountFiles(ids)
	if err != nil {
		return nil, err
	}
	p := &Plan{Identities: ids, Source: fmt.Sprintf("%x", sha256.Sum256(tree[wxbridge.HostIndexFile]))}
	l := layout{}
	users := map[string]Identity{}
	byID := map[string]Identity{}
	shared := map[string]int{}
	gates := map[string]Identity{}
	for _, id := range ids {
		switch id.Role {
		case "work", "comm":
			byID[id.ID] = id
			users[id.Name] = id
			p.Zones++
		case "file":
			shared[id.ID] = id.UID
		case "gate":
			gates[id.ID] = id
		}
	}
	if p.Zones == 0 {
		return nil, workspace.ErrState
	}
	// All directories and generated files use fixed paths, not strings from
	// service commands, file contents, or absolute homes in state.json.
	put := func(k, mode string, uid, gid int, data []byte) {
		if err == nil {
			err = l.add(k, "file", mode, uid, gid, 0, data)
		}
	}
	dir := func(k, mode string, uid, gid int) {
		if err == nil {
			err = l.add(k, "dir", mode, uid, gid, 0, nil)
		}
	}
	put("etc/passwd", "0644", 0, 0, passwd)
	put("etc/group", "0644", 0, 0, group)
	dir("var/lib/workspace-ctl", "0750", 0, 6100)
	dir("etc/workspace-mgr/wxbridge", "0700", 0, 0)
	for _, id := range ids {
		home := strings.TrimPrefix(id.Home, "/")
		switch id.Role {
		case "file":
			dir(home, "0700", id.UID, id.GID)
		case "gate":
			owner := byID[id.ID]
			dir(home, "0755", 0, 0)
			dir("run/workspace-compute/"+id.ID, "0750", id.UID, owner.GID)
			line := fmt.Sprintf("# managed-by: workspace-mgr\nd /run/workspace-compute/%s 0750 %s %s -\n", id.ID, id.Name, owner.Name)
			put("etc/tmpfiles.d/workspace-compute-"+id.ID+".conf", "0644", 0, 0, []byte(line))
		default:
			dir(home, "0750", id.UID, id.GID)
			fileUID := shared[id.ID]
			if fileUID == 0 {
				dir(home+"/data", "0700", id.UID, id.GID)
			} else if err == nil {
				err = l.add(home+"/data", "dir", "0770", id.UID, id.GID, fileUID, nil)
			}
			if id.Role == workspace.Comm {
				dir(home+"/.wxbridge", "0700", id.UID, id.GID)
				dir("etc/workspace-mgr/wxbridge/"+id.ID, "0755", 0, 0)
				files, e := workspace.CommRoleFiles(id.ID)
				if e != nil {
					return nil, e
				}
				for k, data := range files {
					put(k, "0644", 0, 0, data)
				}
			}
		}
	}
	if err != nil {
		return nil, err
	}
	for k, data := range tree {
		switch {
		case k == wxbridge.HostStateFile:
			put(k, "0640", 0, 6100, data)
		case k == wxbridge.HostLimitsFile:
			put(k, "0644", 0, 0, data)
		case strings.HasPrefix(k, "study/"):
			continue
		case strings.HasPrefix(k, "etc/systemd/system/"):
			// Re-render the four fixed drop-ins. Never install arbitrary unit text.
			if v, ok := l[k]; !ok || !bytes.Equal(v.data, data) {
				return nil, workspace.ErrInvalid
			}
		case strings.HasPrefix(k, "etc/workspace-mgr/wxbridge/"):
			id := path.Base(path.Dir(k))
			if byID[id].Role != workspace.Comm {
				return nil, workspace.ErrInvalid
			}
			put(k, "0644", 0, 0, data)
		case strings.HasPrefix(k, "var/lib/workspace-compute/"):
			id := path.Base(path.Dir(k))
			if byID[id].Role != workspace.Work {
				return nil, workspace.ErrInvalid
			}
			mode := "0644"
			if strings.HasPrefix(path.Base(k), "seen") {
				mode = "0600"
			}
			put(k, mode, 0, 0, data)
		case strings.HasPrefix(k, "run/workspace-compute/"):
			id := path.Base(path.Dir(k))
			if byID[id].Role != workspace.Work {
				return nil, workspace.ErrInvalid
			}
			// The exporter also supplies an empty station list for an untouched work area.
			if _, ok := gates[id]; ok {
				put(k, "0640", 0, byID[id].GID, data)
			}
		case strings.HasPrefix(k, "home/"):
			fields := strings.SplitN(k, "/", 3)
			if len(fields) != 3 {
				return nil, workspace.ErrInvalid
			}
			u, ok := users[fields[1]]
			if !ok {
				return nil, workspace.ErrInvalid
			}
			share := 0
			switch {
			case u.Role == workspace.Comm && strings.HasPrefix(fields[2], ".wxbridge/"):
			case u.Role == workspace.Work && fields[2] == ".local/state/pc/station":
			case u.Role == workspace.Work && strings.HasPrefix(fields[2], "data/transfer/"):
				share = shared[u.ID]
				if share == 0 {
					return nil, workspace.ErrDenied
				}
			default:
				return nil, workspace.ErrInvalid
			}
			if e := l.homeFile(k, data, u, share); e != nil {
				return nil, e
			}
		default:
			return nil, workspace.ErrInvalid
		}
		if err != nil {
			return nil, err
		}
	}
	if err = l.parents(); err != nil {
		return nil, err
	}
	for _, k := range slices.Sorted(maps.Keys(l)) {
		e := l[k]
		p.Entries = append(p.Entries, e)
		if e.Kind == "file" {
			p.Files++
		} else {
			p.Directories++
		}
		if e.SharedWith != 0 {
			p.Shared++
		}
	}
	return p, nil
}

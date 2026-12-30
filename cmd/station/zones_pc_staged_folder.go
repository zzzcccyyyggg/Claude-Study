package main

import (
	"context"
	"path"
	"slices"
	"strings"

	"wscompute/station"
)

func (st *pcStage) contains(rel string) bool {
	_, file := st.entries[rel]
	return rel == "" || file || st.dirs[rel]
}

// List only committed logical names, excluding provisional files after a
// failed upload. No physical path is returned to the assistant.
func (s *localSlot) stagedFolder(ctx context.Context, st *pcStage, q pcFolderRequest) (*pcFolderReply, error) {
	rel := q.Path
	if !st.contains(rel) || ctx.Err() != nil {
		return nil, errNoTurn
	}
	switch q.Op {
	case "pc-ls":
		if rel == "" && len(st.dirs) == 0 && len(st.entries) == 0 {
			return &pcFolderReply{List: &station.LsReply{Dir: true, Entries: []station.Entry{}}}, nil
		}
		physical := strings.TrimSuffix(st.prefix+rel, "/")
		var list station.LsReply
		if err := s.call(&labTask{}, "ls", station.PathReq{Path: physical}, &list); err != nil ||
			list.Path != physical || list.Entries == nil || list.Truncated {
			return nil, errNoTurn
		}
		list.Path = rel
		if info, file := st.entries[rel]; file {
			if list.Dir || len(list.Entries) != 1 || list.Entries[0].Name != path.Base(rel) ||
				list.Entries[0].Other || list.Entries[0].Size != info.size {
				return nil, errNoTurn
			}
		} else {
			if !list.Dir {
				return nil, errNoTurn
			}
			list.Entries = slices.DeleteFunc(list.Entries, func(e station.Entry) bool {
				return e.Other || !station.ValidSharedName(e.Name) || !st.contains(path.Join(rel, e.Name))
			})
		}
		return &pcFolderReply{List: &list}, nil
	case "pc-du":
		u := station.DuReply{Path: rel}
		for dir := range st.dirs {
			if rel == "" || strings.HasPrefix(dir, rel+"/") {
				u.Dirs++
			}
		}
		for name, meta := range st.entries {
			if rel != "" && name != rel && !strings.HasPrefix(name, rel+"/") {
				continue
			}
			p := st.prefix + name
			var item station.DuReply
			if ctx.Err() != nil || s.call(&labTask{}, "du", station.PathReq{Path: p}, &item) != nil ||
				item.Path != p || item.Files != 1 || item.Bytes != meta.size || item.Dirs != 0 || item.Truncated {
				return nil, errNoTurn
			}
			u.Files++
			u.Bytes += item.Bytes
		}
		return &pcFolderReply{Usage: &u}, nil
	default:
		return nil, errNoTurn
	}
}

// The task's collected result remains under 成果. Only the virtual root
// needs a merged view of the two independent trees.
func (s *localSlot) stageWithResult(ctx context.Context, st *pcStage, f stationFolder, q pcFolderRequest) (*pcFolderReply, error) {
	v, err := s.stagedFolder(ctx, st, q)
	if err != nil || q.Path != "" || !f.hasResult() {
		return v, err
	}
	if v.List != nil {
		var top station.LsReply
		if s.call(&labTask{}, "ls", station.PathReq{}, &top) != nil || top.Path != "" || !top.Dir {
			return nil, errNoTurn
		}
		for _, e := range top.Entries {
			if e.Name == "成果" && e.Dir && !e.Other {
				v.List.Entries = append(v.List.Entries, e)
				slices.SortFunc(v.List.Entries, func(a, b station.Entry) int { return strings.Compare(a.Name, b.Name) })
				return v, nil
			}
		}
		return nil, errNoTurn
	}
	u, err := s.folderUsage(ctx, f, "")
	if err != nil {
		return nil, err
	}
	v.Usage.Dirs += u.Dirs
	v.Usage.Bytes += u.Bytes
	v.Usage.Files += u.Files
	v.Usage.Truncated = u.Truncated
	return v, nil
}

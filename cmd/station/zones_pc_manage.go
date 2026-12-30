package main

import (
	"context"
	"fmt"
	"maps"
	"path"
	"strings"

	"wscompute/station"
)

// Only a live, unsubmitted batch created by pc put can be edited. These
// commands never accept an OS path, a job result or a borrowed task folder.
func parsePCManage(c pcCommand, args []string) (pcCommand, error) {
	bad := func() (pcCommand, error) { return pcCommand{}, errNoTurn }
	c.Op = "pc-" + args[0]
	flags := true
	for _, a := range args[1:] {
		if flags && a == "--" {
			flags = false
			continue
		}
		if flags && a != "-" && strings.HasPrefix(a, "-") {
			if c.Op != "pc-rm" {
				return bad()
			}
			switch a {
			case "--recursive":
				c.Recursive = true
			case "--force":
				c.Force = true
			default:
				for _, r := range a[1:] {
					switch r {
					case 'r', 'R':
						c.Recursive = true
					case 'f':
						c.Force = true
					default:
						return bad()
					}
				}
			}
			continue
		}
		c.Params = append(c.Params, pcRemoteName(a))
	}
	if len(c.Params) == 0 {
		return bad()
	}
	if c.Op == "pc-mv" {
		if len(c.Params) != 2 {
			return bad()
		}
		if c.Params[1] == "" || strings.HasSuffix(c.Params[1], "/") {
			c.Params[1] += path.Base(c.Params[0])
		}
	}
	return c, nil
}

func (z *zoneSession) pcManage(ctx context.Context, q zoneInput) (row, error) {
	t, n, err := z.pcFolderOwner(q)
	if err != nil || z.replaying || !t.canCompute || t.job != nil || t.stationJobID != "" || t.stationAnswer != "" || z.slots[n] == nil {
		return nil, errNoTurn
	}
	c := stationCall{Op: q.Op, ID: t.id, Params: q.Params, Force: strings.Contains(q.Mode, "f"), Recursive: strings.Contains(q.Mode, "r")}
	v, err := z.slots[n].managePC(ctx, c)
	if err != nil || v == nil {
		return nil, errNoTurn
	}
	out := pcReply(q.Op, t.work, n, 0, v.Text)
	out["id"], out["requests"] = t.id, v.Trace
	if q.Op == "pc-rm" {
		out["removed"] = v.Removed
	}
	return out, nil
}

type pcChange struct {
	Trace   []string
	Text    string
	Removed int64
}

func pcChangePath(raw string) (string, error) {
	p, e := station.CleanRel(raw)
	if e != nil || station.Protected(p) || !pcPutName(path.Base(p), p) {
		return "", errNoTurn
	}
	return p, nil
}

func (s *localSlot) managePC(ctx context.Context, c stationCall) (*pcChange, error) {
	if ctx.Err() != nil || len(c.Params) == 0 {
		return nil, errNoTurn
	}
	if s.proxy != nil {
		v, e := s.remote(c, nil)
		return v.Change, e
	}
	st := s.pcStageFor(c.ID)
	if st == nil || !st.hasUploads || st.job != "" {
		return nil, errNoTurn
	}
	switch c.Op {
	case "pc-mv":
		return s.pcMove(ctx, st, c.Params)
	case "pc-rm":
		return s.pcRemove(ctx, st, c)
	}
	return nil, errNoTurn
}

// Compare each child of a directory with the committed set before asking
// the worker to move or recursively remove it. Never sweep a sibling added
// outside the intake path, even under this request's private prefix.
func (s *localSlot) checkStageTree(ctx context.Context, st *pcStage, rel string) error {
	if ctx.Err() != nil {
		return errNoTurn
	}
	physical := st.prefix + rel
	var list station.LsReply
	if s.call(&labTask{}, "ls", station.PathReq{Path: physical}, &list) != nil ||
		list.Truncated || list.Path != physical || list.Dir != st.dirs[rel] {
		return errNoTurn
	}
	if !list.Dir {
		f, known := st.entries[rel]
		if !known || len(list.Entries) != 1 || list.Entries[0].Other || list.Entries[0].Dir ||
			list.Entries[0].Name != path.Base(rel) || list.Entries[0].Size != f.size {
			return errNoTurn
		}
		return nil
	}
	expected := 0
	for p := range st.dirs {
		if path.Dir(p) == rel {
			expected++
		}
	}
	for p := range st.entries {
		if path.Dir(p) == rel {
			expected++
		}
	}
	if len(list.Entries) != expected {
		return errNoTurn
	}
	for _, v := range list.Entries {
		name := rel + "/" + v.Name
		if !station.ValidSharedName(v.Name) || v.Other || !st.contains(name) || st.dirs[name] != v.Dir {
			return errNoTurn
		}
		if v.Dir {
			if s.checkStageTree(ctx, st, name) != nil {
				return errNoTurn
			}
		} else if v.Size != st.entries[name].size {
			return errNoTurn
		}
	}
	return nil
}

func inPCSubtree(name, root string) bool {
	return name == root || strings.HasPrefix(name, root+"/")
}

func (s *localSlot) pcMove(ctx context.Context, st *pcStage, args []string) (*pcChange, error) {
	if len(args) != 2 {
		return nil, errNoTurn
	}
	src, e1 := pcChangePath(args[0])
	dst, e2 := pcChangePath(args[1])
	if e1 != nil || e2 != nil || !st.contains(src) || st.contains(dst) || inPCSubtree(dst, src) ||
		path.Dir(dst) != "." && !st.dirs[path.Dir(dst)] || !st.dirs[src] && !pcPutName(path.Base(src), dst) {
		return nil, errNoTurn
	}
	files := maps.Clone(st.entries)
	dirs := maps.Clone(st.dirs)
	for name, info := range st.entries {
		if strings.EqualFold(name, dst) {
			return nil, errNoTurn
		}
		if inPCSubtree(name, src) {
			newName := dst + strings.TrimPrefix(name, src)
			if !pcPutName(path.Base(name), newName) {
				return nil, errNoTurn
			}
			delete(files, name)
			files[newName] = info
		}
	}
	for name := range st.dirs {
		if strings.EqualFold(name, dst) {
			return nil, errNoTurn
		}
		if inPCSubtree(name, src) {
			newName := dst + strings.TrimPrefix(name, src)
			if _, err := station.CleanRel(st.prefix + newName); err != nil {
				return nil, errNoTurn
			}
			delete(dirs, name)
			dirs[newName] = true
		}
	}
	if s.checkStageTree(ctx, st, src) != nil {
		return nil, errNoTurn
	}
	var reply struct{ Moved bool }
	var task labTask
	if s.call(&task, "mv", station.MoveReq{From: st.prefix + src, To: st.prefix + dst}, &reply) != nil || !reply.Moved {
		return nil, errNoTurn
	}
	st.entries, st.dirs = files, dirs
	return &pcChange{Trace: task.Trace, Text: "已挪好：「" + pcVisible(args[0]) + "」 → 「" + pcVisible(args[1]) + "」"}, nil
}

func (st *pcStage) dropTree(rel string) int64 {
	n := len(st.entries) + len(st.dirs)
	maps.DeleteFunc(st.entries, func(p string, _ pcStagedFile) bool { return inPCSubtree(p, rel) })
	maps.DeleteFunc(st.dirs, func(p string, _ bool) bool { return inPCSubtree(p, rel) })
	return int64(n - len(st.entries) - len(st.dirs))
}

func (s *localSlot) pcRemove(ctx context.Context, st *pcStage, c stationCall) (*pcChange, error) {
	// Predict removals in argument order. Do not make a destructive call
	// if one of the other targets is missing, unbound, or protected.
	plan := *st
	plan.dirs, plan.entries = maps.Clone(st.dirs), maps.Clone(st.entries)
	type removal struct {
		raw, rel string
		count    int64
	}
	var paths []removal
	for _, raw := range c.Params {
		rel, err := pcChangePath(raw)
		if err != nil {
			return nil, err
		}
		if !plan.contains(rel) {
			if c.Force {
				continue
			}
			return nil, errNoTurn
		}
		if plan.dirs[rel] && !c.Recursive || s.checkStageTree(ctx, st, rel) != nil {
			return nil, errNoTurn
		}
		paths = append(paths, removal{raw, rel, plan.dropTree(rel)})
	}
	var lines []string
	task := labTask{Trace: []string{}}
	var count int64
	for _, r := range paths {
		var reply station.RmReply
		req := station.PathReq{Path: st.prefix + r.rel, Recursive: c.Recursive}
		if ctx.Err() != nil || s.call(&task, "rm", req, &reply) != nil || reply.Removed != r.count {
			return nil, errNoTurn
		}
		st.dropTree(r.rel)
		count += r.count
		text := "已删除 「" + pcVisible(r.raw) + "」"
		if r.count > 1 {
			text += fmt.Sprintf("（连同里面的 %d 项）", r.count-1)
		}
		lines = append(lines, text)
	}
	return &pcChange{Removed: count, Trace: task.Trace, Text: strings.Join(lines, "\n")}, nil
}

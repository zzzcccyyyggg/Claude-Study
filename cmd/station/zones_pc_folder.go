package main

import (
	"context"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"

	"wscompute/gate"
	"wscompute/station"
)

// A slot can serve several conversations. Track just the actual input
// bindings, then add a result only after collection. The supervisor keeps
// these grants with the live folder, never in a workspace snapshot.
type stationFolder struct {
	job, request string
	imageBatch   bool
	fixedTask    string
	deferred     station.OutputFile
	batches      []folderBatch
	results      []string
	tree         string
}

type folderBatch struct {
	dir    string
	inputs []string
}

func (s *localSlot) recordFolder(id string, a *uploadAttempt, paths []string) {
	if a.request == "" {
		return
	}
	f := stationFolder{job: id, request: a.request, imageBatch: a.imageBatch}
	if len(paths) > 0 {
		f.batches = []folderBatch{{strings.TrimSuffix(batchDir(a.batch), "/"), slices.Clone(paths)}}
	}
	if len(s.folders) >= station.FixedHistory {
		s.folders = slices.Delete(s.folders, 0, 1)
	}
	s.folders = append(s.folders, f)
}

func (s *localSlot) folderResult(id, name string, tree bool) *stationFolder {
	for i := len(s.folders) - 1; i >= 0; i-- {
		if f := &s.folders[i]; f.job == id {
			f.fixedTask, f.deferred = "", station.OutputFile{}
			if tree {
				f.tree = name
			} else {
				f.results = []string{name}
			}
			return f
		}
	}
	return nil
}

type pcFolderRequest struct {
	Op, Job, Request, Path string
}
type pcFolderReply struct {
	List   *station.LsReply
	Usage  *station.DuReply
	Member *labTask
}

func (f stationFolder) hasResult() bool { return f.tree != "" || len(f.results) != 0 }

func (f stationFolder) batchDir(rel string) bool {
	return slices.ContainsFunc(f.batches, func(b folderBatch) bool { return b.dir == rel })
}

func (f stationFolder) contains(rel string) bool {
	return rel == "" || rel == "成果" && f.hasResult() || slices.Contains(f.results, rel) ||
		f.tree != "" && (rel == f.tree || strings.HasPrefix(rel, f.tree+"/")) ||
		slices.ContainsFunc(f.batches, func(b folderBatch) bool {
			return rel == "素材" || rel == b.dir || slices.Contains(b.inputs, rel)
		})
}

// A batch has one turn but a separate job for each image. The job selected
// by the workspace changes as waits arrive. Require that live binding before
// joining the other image grants for this request on this slot.
func (s *localSlot) folderFor(q pcFolderRequest) stationFolder {
	if s == nil || q.Job == "" {
		return stationFolder{}
	}
	i := slices.IndexFunc(s.folders, func(f stationFolder) bool {
		return f.job == q.Job && f.request == q.Request
	})
	if i < 0 {
		return stationFolder{}
	}
	f := s.folders[i]
	if !f.imageBatch {
		return f
	}
	for j, v := range s.folders {
		if j != i && v.imageBatch && v.request == q.Request {
			f.batches = append(f.batches, v.batches...)
			f.results = append(f.results, v.results...)
		}
	}
	return f
}

func (s *localSlot) readPCFolder(ctx context.Context, q pcFolderRequest) (*pcFolderReply, error) {
	rel, err := station.CleanRel(q.Path)
	if err != nil || rel != q.Path || ctx.Err() != nil || q.Request == "" {
		return nil, errNoTurn
	}
	if s != nil && s.proxy != nil {
		budget, _ := ctx.Value(stationResultBudget{}).(int64)
		v, e := s.remote(stationCall{Op: "folder", Folder: &q, Budget: budget}, nil)
		return v.Folder, e
	}
	f := s.folderFor(q)
	if q.Op == "pc-tree-ls" {
		// Recursive downloads must see a complete, authorized page.
		// Do not merge staged files or filter entries as for a visible ls.
		return s.readPCTreeFolder(ctx, f, q)
	}
	var staged *pcFolderReply
	var st *pcStage
	if q.Op == "pc-get-fixed" {
		// Authenticate the flat result before combining any virtual stage
		// or VM paths. Both the wait receipt and this live grant must agree.
		if f.job != q.Job || f.request != q.Request || f.imageBatch || f.tree != "" ||
			len(f.results) != 1 || f.results[0] != rel || f.deferred.Path != rel ||
			!validDeferredOutput(f.job, f.fixedTask, f.deferred) {
			return nil, errNoTurn
		}
	} else {
		st = s.pcStageFor(q.Request)
	}
	if st != nil && (st.job == q.Job || st.job == "" && f.imageBatch) {
		for name := range st.results {
			f.results = append(f.results, name)
		}
		if st.contains(rel) {
			if len(f.batches) == 0 || rel != "" && rel != "素材" {
				return s.stageWithResult(ctx, st, f, q)
			}
			// An image batch can mix pc put paths and direct attachments.
			// The two views share only the root and possibly 素材.
			staged, err = s.stagedFolder(ctx, st, q)
			if err != nil {
				return nil, err
			}
		}
	}
	if !f.contains(rel) {
		return nil, errNoTurn
	}
	switch q.Op {
	case "pc-du":
		u, err := s.folderUsage(ctx, f, rel)
		if err != nil {
			return nil, err
		}
		if staged != nil {
			u.Files += staged.Usage.Files
			u.Bytes += staged.Usage.Bytes
			u.Dirs += staged.Usage.Dirs
			if rel == "" && st.dirs["素材"] {
				u.Dirs--
			}
		}
		return &pcFolderReply{Usage: &u}, nil
	case "pc-ls", "pc-get", "pc-get-fixed":
		if q.Op == "pc-get" && (f.tree == "" || !strings.HasPrefix(rel, f.tree+"/")) {
			return nil, errNoTurn
		}
		list := station.LsReply{Path: rel, Dir: true, Entries: []station.Entry{}}
		if len(f.batches) > 0 || f.hasResult() {
			err := s.nativeRequest(ctx, &labTask{}, "ls", station.PathReq{Path: rel}, &list)
			if gate.IsLocalDisconnect(err) {
				return nil, err
			}
			if err != nil || list.Path != rel || list.Entries == nil {
				return nil, errNoTurn
			}
			if list.Dir {
				list.Entries = slices.DeleteFunc(list.Entries, func(e station.Entry) bool {
					return !station.ValidSharedName(e.Name) || station.InternalLeaf(e.Name) || !f.contains(path.Join(rel, e.Name))
				})
				if rel == "" || rel == "素材" || rel == "成果" || f.batchDir(rel) {
					list.Truncated = false
				}
			} else if len(list.Entries) != 1 || list.Entries[0].Name != path.Base(rel) {
				return nil, errNoTurn
			}
		}
		if q.Op == "pc-ls" {
			if staged != nil {
				for _, entry := range staged.List.Entries {
					if rel != "" || entry.Name != "素材" {
						list.Entries = append(list.Entries, entry)
					}
				}
				slices.SortFunc(list.Entries, func(a, b station.Entry) int { return strings.Compare(a.Name, b.Name) })
			}
			return &pcFolderReply{List: &list}, nil
		}
		if list.Dir || list.Truncated {
			return nil, errNoTurn
		}
		e := list.Entries[0]
		if e.Other || e.Dir || e.Size < 0 || e.Size > gate.LocalAttachmentLimit || ctx.Err() != nil {
			return nil, errNoTurn
		}
		task := labTask{ID: f.job, Task: "ZIP解包", State: "done"}
		if q.Op == "pc-get-fixed" {
			// A later listing cannot upgrade a frame-only wait into a
			// block-transfer grant. A known size must still match exactly.
			if e.Size == 0 || f.deferred.Bytes == -1 && e.Size > station.InlineBytes ||
				f.deferred.Bytes != -1 && e.Size != f.deferred.Bytes {
				return nil, errNoTurn
			}
			task.Task = f.fixedTask
		}
		data, err := s.fetchOutput(ctx, &task, station.OutputFile{Path: rel, Bytes: e.Size}, true)
		if err != nil {
			s.clearReceiver(f.job)
			return nil, err
		}
		task.File = &labFile{Name: e.Name, Data: data}
		return &pcFolderReply{Member: &task}, nil
	}
	return nil, errNoTurn
}

// The shared ancestors are virtual. Never expose an aggregate for someone
// else's inputs, even if a sibling is added to this batch later.
func (s *localSlot) folderUsage(ctx context.Context, f stationFolder, rel string) (station.DuReply, error) {
	u := station.DuReply{Path: rel}
	var paths []string
	if rel == "" || rel == "素材" || rel == "成果" || f.batchDir(rel) {
		if rel == "" && len(f.batches) > 0 {
			u.Dirs++
		}
		for _, b := range f.batches {
			if rel != "" && rel != "素材" && rel != b.dir {
				continue
			}
			// The batch is flat. A single listing avoids spending one
			// gateway request per input when several were submitted.
			var files station.LsReply
			if s.nativeRequest(ctx, &labTask{}, "ls", station.PathReq{Path: b.dir}, &files) != nil ||
				files.Path != b.dir || !files.Dir || files.Truncated {
				return u, errNoTurn
			}
			before := u.Files
			for _, entry := range files.Entries {
				if !slices.Contains(b.inputs, b.dir+"/"+entry.Name) {
					continue
				}
				if entry.Dir || entry.Other || entry.Size < 0 {
					return u, errNoTurn
				}
				u.Files++
				u.Bytes += entry.Size
			}
			if u.Files-before != int64(len(b.inputs)) {
				return u, errNoTurn
			}
			if rel != b.dir {
				u.Dirs++
			}
		}
		if f.hasResult() && (rel == "" || rel == "成果") {
			paths = slices.Clone(f.results)
			slices.Sort(paths)
			if f.tree != "" {
				paths = append(paths, f.tree)
				u.Dirs++
			}
			if rel == "" {
				u.Dirs++
			}
		}
	} else {
		paths = []string{rel}
	}
	for _, p := range paths {
		var v station.DuReply
		if s.nativeRequest(ctx, &labTask{}, "du", station.PathReq{Path: p}, &v) != nil || v.Path != p || v.Bytes < 0 || v.Files < 0 || v.Dirs < 0 {
			return u, errNoTurn
		}
		u.Files += v.Files
		u.Dirs += v.Dirs
		u.Bytes += v.Bytes
		u.Truncated = u.Truncated || v.Truncated
	}
	return u, nil
}

func (z *zoneSession) pcFolderOwner(q zoneInput) (*zoneTurn, int, error) {
	t := z.turns[q.ID]
	if t == nil || t.treeDetached || !t.managed() || !z.canInspect(t) || t.manualBackend || t.guest != nil || t.upload != nil ||
		!z.ingressReady() || z.manager.AuthorizeFiles(z.comm, t.work) != nil {
		return nil, 0, errNoTurn
	}
	slot, e := z.manager.RouteStation(z.comm, t.work, q.Slot)
	if e != nil {
		return nil, 0, errNoTurn
	}
	return t, slot.Slot, nil
}

func (z *zoneSession) pcFolder(ctx context.Context, q zoneInput) (row, error) {
	t, n, err := z.pcFolderOwner(q)
	if err != nil || z.replaying || len(q.Params) != 1 {
		return nil, errNoTurn
	}
	rel, err := station.CleanRel(q.Params[0])
	if err != nil {
		return nil, errNoTurn
	}
	job := ""
	if t.stationSlot == n {
		job = t.stationJobID
		if t.scripts != nil {
			job = t.scripts.parent
		}
	}
	v, err := z.slots[n].readPCFolder(ctx, pcFolderRequest{q.Op, job, t.id, rel})
	if err != nil || v == nil {
		return nil, errNoTurn
	}
	var out string
	switch {
	case q.Op == "pc-ls" && v.List != nil:
		if q.Mode == "json" {
			out = pcOutputJSON(v.List)
		} else {
			view, e := z.manager.LocaleStatus(t.work)
			if e != nil {
				return nil, errNoTurn
			}
			loc, e := time.LoadLocation(view.Identity.Timezone)
			if e != nil {
				return nil, errNoTurn
			}
			out = pcListText(v.List, loc)
		}
	case q.Op == "pc-du" && v.Usage != nil:
		u := v.Usage
		if q.Mode == "json" {
			out = pcOutputJSON(u)
		} else {
			label := "算力站文件夹"
			if q.Params[0] != "" {
				label = "「" + pcVisible(q.Params[0]) + "」"
			}
			out = fmt.Sprintf("%s：%d 个文件，%d 个文件夹，共 %s（%d 字节）", label, u.Files, u.Dirs, pcSize(float64(u.Bytes)), u.Bytes)
			if u.Truncated {
				out += "\n（文件太多或统计太久，只统计了一部分）"
			}
		}
	default:
		return nil, errNoTurn
	}
	return pcReply(q.Op, z.work, n, 0, out), nil
}

func pcListText(list *station.LsReply, loc *time.Location) string {
	var lines []string
	if len(list.Entries) == 0 && list.Dir {
		lines = append(lines, "（空文件夹）")
	}
	for _, e := range list.Entries {
		name, size := pcVisible(e.Name), "-"
		switch {
		case e.Other:
			name += "  （链接或特殊文件，不处理）"
		case e.Dir:
			name += "/"
		default:
			size = pcSize(float64(e.Size))
		}
		lines = append(lines, fmt.Sprintf("%s  %10s  %s", e.MTime.In(loc).Format("2006-01-02 15:04"), size, name))
	}
	if list.Truncated {
		lines = append(lines, fmt.Sprintf("……只列出了前 %d 个（文件太多）", len(list.Entries)))
	}
	return strings.Join(lines, "\n")
}

package main

import (
	"context"
	"path"
	"slices"
	"strconv"
	"strings"

	"wscompute/station"
	"wscompute/vmagent"
)

// References are used only for a single dispatch. The durable event is the
// normal compute outcome, so replay cannot open an expired station folder.
type pcPreparedPaths struct{}

// A VM result lives directly under 成果, outside the private input batch.
// Remove exactly one generated prefix before finding the shared directory
// of the archive members. Preserve all logical user subdirectories.
func pcArchivePath(name string) string {
	tail, found := strings.CutPrefix(name, "素材/批次-")
	if found {
		batch, relative, ok := strings.Cut(tail, "/")
		if n, err := strconv.ParseUint(batch, 10, 64); ok && err == nil && batchDir(n)+relative == name {
			return relative
		}
	}
	return name
}

func (z *zoneSession) pcPreparedRun(ctx context.Context, q zoneInput) (context.Context, zoneInput, error) {
	t, n, err := z.pcFolderOwner(q)
	if err != nil || z.replaying || !t.canCompute || t.job != nil || t.stationJobID != "" || t.stationAnswer != "" || ctx.Err() != nil {
		return ctx, q, errNoTurn
	}
	s := z.slots[n]
	if s == nil || s.disconnected() {
		return ctx, q, errNoTurn
	}
	count, e := s.pcPlan(t.id, q.Task, q.Params)
	if e != nil || count < 1 || count > len(q.Params) {
		return ctx, q, errNoTurn
	}
	for _, name := range q.Params[:count] {
		if flatPCResult(name) {
			slot, e := z.manager.RouteVMFiles(z.comm, t.work, n)
			if !s.vmEnabled || e != nil || slot.Slot != n || !vmFilesAllowed(s.gateway.LocalStatus()) {
				return ctx, q, errNoTurn
			}
			break
		}
	}
	ctx = context.WithValue(ctx, pcPreparedPaths{}, slices.Clone(q.Params[:count]))
	q.Params = slices.Clone(q.Params[count:])
	q.Op = "compute"
	return ctx, q, nil
}

// Validate at the owner before claiming the turn. Validate the exact same
// references again at submission, with no file bytes crossing the pipe.
func (s *localSlot) pcPlan(id, kind string, args []string) (int, error) {
	if s.proxy != nil {
		v, e := s.remote(stationCall{Op: "pc-plan", ID: id, Task: kind, Params: args}, nil)
		return v.Bound, e
	}
	st := s.pcStageFor(id)
	if st == nil || st.job != "" {
		return 0, errNoTurn
	}
	for i, p := range args {
		if _, _, ok := st.source(p); !ok {
			break
		}
		if _, _, err := st.task(kind, args[:i+1], args[i+1:]); err == nil {
			return i + 1, nil
		}
	}
	return 0, errNoTurn
}

// Only the station's receipt can make a guest result a task input.
// The caller cannot choose the physical prefix of staged attachments.
func (st *pcStage) source(name string) (string, pcStagedFile, bool) {
	if flatPCResult(name) {
		meta, ok := st.results[name]
		return name, meta, ok
	}
	meta, ok := st.entries[name]
	return st.prefix + name, meta, ok
}

func (st *pcStage) task(kind string, src, params []string) (station.TaskRequest, []string, error) {
	if kind == "表格查询" {
		return st.tableQuery(src, params)
	}
	bad := func() (station.TaskRequest, []string, error) { return station.TaskRequest{}, nil, errNoTurn }
	// The edit list embeds additional filenames. It needs the separate
	// rewrite performed by zoneTask on the original inbound attachments.
	if st == nil || st.job != "" || len(src) == 0 || len(src) > 5 || kind == "按剪辑单渲染" {
		return bad()
	}
	if kind == "ZIP打包" {
		// ZIP members retain the paths below their common parent. Do not
		// flatten these station references into ordinary inbox filenames.
		if len(params) != 0 {
			return bad()
		}
		paths := make([]string, len(src))
		upper, lower := map[string]bool{}, map[string]bool{}
		for i, p := range src {
			physical, _, ok := st.source(p)
			if !ok || !strings.Contains(p, "/") || pcArchivePath(physical) != p {
				return bad()
			}
			// Keep both the client's full uppercase mapping and the
			// station's lowercase collision check on the full logical path.
			u, l := pcZIPKey(p), strings.ToLower(p)
			if upper[u] || lower[l] {
				return bad()
			}
			upper[u], lower[l] = true, true
			paths[i] = physical
		}
		// Keep the original input limit for physical paths. Unpacking
		// reserves its own prefix after removing the common logical parent.
		q := station.TaskRequest{Task: kind, Args: paths}
		if q.Validate() != nil || vmagent.ValidateZIPMembers(src) != nil {
			return bad()
		}
		return q, paths, nil
	}
	var files []labFile
	for _, p := range src {
		if _, _, ok := st.source(p); !ok || !strings.Contains(p, "/") {
			return bad()
		}
		files = append(files, labFile{Name: path.Base(p)})
	}
	for _, p := range params {
		if strings.HasPrefix(p, nativeInput) {
			return bad()
		}
	}
	q, paths, _, e := zoneTask(kind, st.prefix, files, params)
	if e != nil {
		return bad()
	}
	for i, p := range src {
		paths[i], _, _ = st.source(p)
		q.Args[i] = paths[i]
	}
	if q.Validate() != nil {
		return bad()
	}
	return q, paths, nil
}

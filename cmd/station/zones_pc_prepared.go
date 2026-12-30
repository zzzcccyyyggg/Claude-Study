package main

import (
	"context"
	"path"
	"slices"
	"strings"

	"wscompute/station"
)

// References are used only for a single dispatch. The durable event is the
// normal compute outcome, so replay cannot open an expired station folder.
type pcPreparedPaths struct{}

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
		if _, ok := st.entries[p]; !ok {
			break
		}
		if _, _, err := st.task(kind, args[:i+1], args[i+1:]); err == nil {
			return i + 1, nil
		}
	}
	return 0, errNoTurn
}

func (st *pcStage) task(kind string, src, params []string) (station.TaskRequest, []string, error) {
	bad := func() (station.TaskRequest, []string, error) { return station.TaskRequest{}, nil, errNoTurn }
	// The edit list embeds additional filenames. It needs the separate
	// rewrite performed by zoneTask on the original inbound attachments.
	if st == nil || st.job != "" || len(src) == 0 || len(src) > 5 || kind == "按剪辑单渲染" {
		return bad()
	}
	var files []labFile
	seen := map[string]bool{}
	for _, p := range src {
		if _, ok := st.entries[p]; !ok || !strings.Contains(p, "/") {
			return bad()
		}
		key := pcZIPKey(path.Base(p))
		if kind == "ZIP打包" && seen[key] {
			return bad()
		}
		seen[key] = true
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
		paths[i] = st.prefix + p
		q.Args[i] = paths[i]
	}
	if q.Validate() != nil {
		return bad()
	}
	return q, paths, nil
}

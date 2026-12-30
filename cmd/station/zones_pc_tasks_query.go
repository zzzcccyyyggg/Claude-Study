package main

import (
	"path"
	"slices"
	"strings"

	"wscompute/gate"
	"wscompute/station"
)

// The last positional argument is the query. Numbered tables follow argv,
// independent of attachment arrival order. No SQL is interpreted here.
func parsePCTableQuery(c pcCommand, args []string, files []labFile, staged bool) (pcCommand, error) {
	bad := func() (pcCommand, error) { return pcCommand{}, errNoTurn }
	if len(files) == 0 || len(files) > 5 || len(args) < 2 || len(args) > 9 || strings.HasPrefix(args[len(args)-1], nativeInput) {
		return bad()
	}
	if !strings.HasPrefix(args[0], nativeInput) {
		if !staged {
			return bad()
		}
		// Bare logical names are allowed after pc put. Validate with the
		// batch prefix, then require a live exact match in pcStage.task.
		q := station.TaskRequest{Task: c.Task, Args: slices.Clone(args)}
		for i, name := range args[:len(args)-1] {
			if !flatPCResult(name) {
				if !pcPutName(path.Base(name), name) {
					return bad()
				}
				q.Args[i] = batchDir(1) + name
			}
		}
		if q.Validate() != nil {
			return bad()
		}
		c.Op, c.Params = "pc-run", slices.Clone(args)
		return c, nil
	}
	// Keep the old SQL-only event for an exact ordered set of inputs.
	if slices.EqualFunc(args[:len(args)-1], files, func(src string, f labFile) bool {
		return src == nativeInput+f.Name
	}) {
		args = args[len(args)-1:]
	}
	if _, _, _, err := zoneTask(c.Task, batchDir(1), files, args); err != nil {
		return bad()
	}
	c.Params = slices.Clone(args)
	return c, nil
}

// Select only exact names from this turn. Repeated table positions share
// one transfer, so the transfer and the folder list have no duplicate rows.
func querySelection(files []labFile, args []string) ([]labFile, error) {
	if len(files) == 0 || len(files) > 5 || len(args) < 2 || len(args) > 9 || strings.HasPrefix(args[len(args)-1], nativeInput) {
		return nil, errJobArgs
	}
	seen := map[string]bool{}
	for _, f := range files {
		key := strings.ToLower(f.Name)
		if !station.ValidSharedName(f.Name) || len(f.Data) > gate.LocalAttachmentLimit || seen[key] {
			return nil, errJobArgs
		}
		seen[key] = true
	}
	var selected []labFile
	for i, src := range args[:len(args)-1] {
		if slices.Contains(args[:i], src) {
			continue
		}
		n := slices.IndexFunc(files, func(f labFile) bool { return src == nativeInput+f.Name })
		if n < 0 {
			return nil, errJobArgs
		}
		selected = append(selected, files[n])
	}
	return selected, nil
}

// Staged inputs are already distinct by full path. Two different folders
// may contain identically named tables, so do not bind by basename here.
func (st *pcStage) tableQuery(src, params []string) (station.TaskRequest, []string, error) {
	bad := func() (station.TaskRequest, []string, error) { return station.TaskRequest{}, nil, errNoTurn }
	if st == nil || st.job != "" || len(src) == 0 || len(src) > 8 || len(params) != 1 || strings.HasPrefix(params[0], nativeInput) {
		return bad()
	}
	paths := make([]string, len(src))
	selected := map[string]bool{}
	for i, name := range src {
		p, _, ok := st.source(name)
		if !ok || strings.HasPrefix(name, nativeInput) {
			return bad()
		}
		selected[name] = true
		paths[i] = p
	}
	q := station.TaskRequest{Task: "表格查询", Args: append(slices.Clone(paths), params[0])}
	if len(selected) > 5 || q.Validate() != nil {
		return bad()
	}
	return q, paths, nil
}

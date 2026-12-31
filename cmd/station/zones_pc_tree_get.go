package main

import (
	"context"
	"fmt"
	"path"
	"slices"
	"strings"

	"wscompute/orca"
	"wscompute/wxbridge"
)

// Work against a verified copy. Ordinary read failures keep completed
// members, while an invalid request leaves the original selection intact.
type treeSelection struct {
	files   map[string]pcTreeFile
	prior   []nativeResultFile
	changed []string
}

func (z *zoneSession) startTree(t *zoneTurn) (*treeSelection, error) {
	if !validPCTreeFiles(t) {
		return nil, errNoTurn
	}
	state := &treeSelection{files: make(map[string]pcTreeFile)}
	for name, f := range t.treeFiles {
		state.files[name] = f
	}
	raw := wxbridge.BridgeTree{}
	var prev nativeResult
	if z.copyResultFiles(raw, t, &prev) != nil || len(prev.Files) != len(t.zipSources) {
		return nil, errNoTurn
	}
	for i, meta := range prev.Files {
		state.files[pcOutDir+meta.Name] = pcTreeFile{t.zipSources[i], raw[nativeOutputRoot+meta.Name]}
	}
	state.prior = prev.Files
	return state, nil
}

func (s *treeSelection) directory(dir string) bool {
	if dir == "." || dir == strings.TrimSuffix(pcOutDir, "/") {
		return true
	}
	for name := range s.files {
		if strings.HasPrefix(name, dir+"/") {
			return true
		}
	}
	return false
}

func (s *treeSelection) replace(local string, f pcTreeFile) bool {
	for name := range s.files {
		if name != local && treeCollision(name, local) {
			return false
		}
	}
	s.files[local] = f
	if directTreeOutput(local) {
		s.changed = append(s.changed, local)
	}
	return len(s.files) <= maxPCMembers
}

// Preserve order and timestamps of untouched items. Put replacements after
// them, as new observations. Never present a nested name to the bridge.
func (s *treeSelection) commit(ctx context.Context, z *zoneSession, t *zoneTurn) error {
	var saved []nativeResultFile
	var files []*labFile
	pending := &zoneTurn{stationTask: t.stationTask, stationJobID: t.stationJobID, stationAnswer: t.stationAnswer, treeFiles: s.files}
	appendTop := func(local string) bool {
		f, ok := s.files[local]
		if !ok {
			return false
		}
		for _, src := range pending.zipSources {
			if strings.EqualFold(src, f.Source) {
				return false
			}
		}
		delete(s.files, local)
		name := path.Base(local)
		files = append(files, &labFile{Name: name, Data: f.Data})
		meta := orca.FileMeta{Name: name, Size: int64(len(f.Data))}
		pending.members = append(pending.members, pcMemberMeta{meta, digestFile(f.Data)})
		pending.zipSources = append(pending.zipSources, f.Source)
		return true
	}
	for _, meta := range s.prior {
		local := pcOutDir + meta.Name
		if !slices.Contains(s.changed, local) {
			if !appendTop(local) {
				return errNoTurn
			}
			saved = append(saved, meta)
		}
	}
	for _, local := range s.changed {
		if !appendTop(local) {
			return errNoTurn
		}
	}
	if len(files) > 0 {
		pending.output = files[0]
	}
	if !validPCTreeFiles(pending) || ctx.Err() != nil {
		return errNoTurn
	}
	if len(s.changed) > 0 {
		if !z.pcMemberSpace(t, files) || z.publishPCSeries(ctx, t, files, saved) != nil {
			return errNoTurn
		}
		t.zipSources = pending.zipSources
	}
	if len(s.files) > 0 {
		t.treeFiles = s.files
	}
	return nil
}

func (z *zoneSession) pcGetTree(ctx context.Context, q zoneInput) (row, error) {
	if z.legacyV27 || !validPCTreeRequest(q) {
		return nil, errNoTurn
	}
	t, n, err := z.pcFolderOwner(q)
	if err != nil || t.stationSlot != n || t.member != "" || t.job != nil || t.canCompute || t.treeDetached ||
		t.presented || t.decision != nil || t.stationTask != "ZIP解包" || t.stationJobID == "" ||
		pcTreeSourceJob(q.Params[0]) != t.stationJobID {
		return nil, errNoTurn
	}
	s, err := z.startTree(t)
	if err != nil {
		return nil, err
	}
	var o *recordedJob
	if z.replaying {
		o, z.outcome = z.outcome, nil
		if !z.checkPCDownload(q, n, o) || o.Tree == nil || o.Tree.Job != t.stationJobID {
			return nil, errNoTurn
		}
	} else {
		if z.slots[n] == nil {
			return nil, errNoTurn
		}
		o = &recordedJob{Tree: &pcTreeReceipt{Job: t.stationJobID}}
	}
	sources := q.Params[:len(q.Params)-1]
	force := strings.Contains(q.Mode, "-f")
	var stdout, stderr []string
	code, listed := 0, 0
	results := []row{}
	var reserved, charged int64
	limit, limited := ctx.Value(stationResultBudget{}).(int64)
	for i, root := range sources {
		parent := treeTarget(q, i)
		entries, failure, err := s.listTreeSource(ctx, z, t, n, q, o.Tree, i)
		if err != nil || len(entries) > maxPCMembers-listed {
			return nil, errNoTurn
		}
		if failure != "" {
			stderr = append(stderr, treeRootMessage(failure, root, parent, q))
			code = 1
			if failure == "offline" {
				code = 3
				break
			}
			if failure == "destination" {
				if !strings.HasSuffix(q.Params[len(q.Params)-1], "/") {
					code = 2
				}
				break
			}
			continue
		}
		first := listed
		listed += len(entries)
		for _, e := range entries {
			if !validTreeEntry(root, parent, e) {
				return nil, errNoTurn
			}
		}
		if limited && !z.replaying && z.history != nil {
			budget, ok := z.eventMemberBudget(q, listed)
			if !ok || budget < charged {
				return nil, errHistoryCapacity
			}
			limit = min(limit, budget)
		}
		if !pcTreeFits(entries, reserved, q.Mode) {
			if z.legacyV32 {
				return nil, errNoTurn
			}
			code = 1
			stderr = append(stderr, treeBudgetError(root, entries, reserved))
			continue
		}
		var tally treeTally
		// walk_remote reports every skip before attempting the first GET.
		for _, e := range entries {
			if e.Size < 0 {
				stdout = append(stdout, "跳过 "+pcVisible(e.Path)+"（链接、特殊文件或名字这里放不了）")
				tally.skipped++
			}
		}
		for j, e := range entries {
			if ctx.Err() != nil {
				return nil, errNoTurn
			}
			src, local := root+"/"+e.Path, parent+"/"+e.Path
			sub := ctx
			var saved *labTask
			if z.replaying {
				saved = &o.Members[len(results)]
			} else if limited {
				sub = context.WithValue(ctx, stationResultBudget{}, limit-charged)
			}
			event := treeEventAt(q.TreeEvents, first+j+1)
			member, err := s.treeMember(sub, z, t, n, src, local, e.Size, force, event, saved)
			if err != nil {
				return nil, err
			}
			item := row{"path": src, "local": local, "name": path.Base(local), "state": member.State, "requests": []string{}}
			if len(member.Trace) > 0 {
				item["requests"] = member.Trace
			}
			switch member.State {
			case "kept":
				tally.kept++
			case "skipped":
			case "failed":
				item["reason"] = member.Text
				stdout = append(stdout, treeFailureLine(src, local, member.Text))
				tally.failed++
				code = 1
				if member.Text == "failed" || member.Text == "checksum" {
					reserved += e.Size
				}
			case "offline":
				item["reason"] = member.Text
				stderr = append(stderr, treeOfflineMessage)
				code = 3
			case "done":
				if member.File == nil || !s.replace(local, pcTreeFile{src, member.File.Data}) {
					return nil, errNoTurn
				}
				if !z.replaying {
					o.Job.Status = z.slots[n].downloadStatus()
				}
				charged += (e.Size + 2) / 3 * 3
				reserved += e.Size
				tally.done++
				tally.bytes += e.Size
				stdout = append(stdout, fmt.Sprintf("已取到 %s（%s）", pcVisible(local), pcSize(float64(e.Size))))
			default:
				return nil, errNoTurn
			}
			if !z.replaying {
				o.Members = append(o.Members, member)
			}
			if f, ok := s.files[local]; ok && (member.State == "kept" || member.State == "done") {
				item["size"], item["sha256"] = len(f.Data), digestFile(f.Data)
			}
			results = append(results, item)
			if code == 3 {
				break
			}
		}
		stdout = append(stdout, tally.summary())
		if code == 3 {
			break
		}
	}
	if !z.replaying && !z.checkPCDownload(q, n, o) {
		return nil, errNoTurn
	}
	if s.commit(ctx, z, t) != nil {
		return nil, errNoTurn
	}
	z.commitPCDownload(t.work, n, o)
	out := pcReply(q.Op, t.work, n, code, strings.Join(stdout, "\n"))
	if len(stderr) != 0 {
		out["stderr"] = strings.Join(stderr, "\n")
	}
	out["id"], out["job"], out["files"] = t.id, t.stationJobID, results
	return out, nil
}

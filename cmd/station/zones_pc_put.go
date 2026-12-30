package main

import (
	"context"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"
	"time"

	"wscompute/gate"
	"wscompute/proto"
	"wscompute/station"
	"wscompute/wxbridge"
)

// The workspace refers to an attachment by its exact inbound receipt.
// Each live station keeps a separate directory per turn, outside history.
type pcStage struct {
	request, prefix, job string
	hasUploads           bool
	entries              map[string]pcStagedFile
	dirs                 map[string]bool
	guests               map[string]pcVMFile
	project              string
	backups              []map[string]pcVMFile
	results              map[string]pcStagedFile
}
type pcStagedFile struct {
	size   int64
	digest string
}
type pcPutReply struct {
	Sizes    []int64
	Trace    []string
	Messages []string
}

func pcRemoteName(p string) string {
	for strings.HasPrefix(p, "./") {
		p = p[2:]
	}
	p = strings.TrimLeft(p, "/")
	if p == "." {
		p = ""
	}
	return p
}

func pcPutName(src, dst string) bool {
	clean, err := station.CleanRel(dst)
	if err != nil || clean != dst || station.Protected(clean) || !station.ValidSharedName(src) ||
		!wxbridge.VisibleOutputName(path.Base(dst)) || !strings.EqualFold(path.Ext(src), path.Ext(dst)) {
		return false
	}
	root, _, _ := strings.Cut(dst, "/")
	if root == "成果" || root == "工具箱" || strings.HasPrefix(dst, "素材/批次-") ||
		strings.HasPrefix(strings.ToLower(dst), "data/transfer/") {
		return false
	}
	_, err = station.CleanRel(batchDir(^uint64(0)) + dst)
	return err == nil
}

func parsePCPut(c pcCommand, args []string, files []labFile) (pcCommand, error) {
	bad := func() (pcCommand, error) { return pcCommand{}, errNoTurn }
	flags := true
	var rest []string
	for _, a := range args {
		if flags && strings.HasPrefix(a, "-") && a != "-" {
			switch {
			case a == "--":
				flags = false
			case a == "--force" || strings.Trim(a[1:], "f") == "":
				c.Force = true
			default:
				return bad()
			}
			continue
		}
		rest = append(rest, a)
	}
	n := len(rest) - 1
	if n < 1 || n > 5 || n > len(files) {
		return bad()
	}
	dir := pcRemoteName(rest[n])
	folder := dir == "" || strings.HasSuffix(dir, "/")
	if n > 1 && !folder {
		return bad()
	}
	c.Op = "pc-put"
	for _, src := range rest[:n] {
		name, ok := strings.CutPrefix(src, nativeInput)
		if !ok || !slices.ContainsFunc(files, func(f labFile) bool { return f.Name == name }) {
			return bad()
		}
		dst := dir
		if folder {
			dst += name
		}
		if !pcPutName(name, dst) {
			return bad()
		}
		for i := 1; i < len(c.Params); i += 2 {
			if strings.EqualFold(c.Params[i], dst) {
				return bad()
			}
		}
		c.Params = append(c.Params, name, dst)
	}
	return c, nil
}

func (z *zoneSession) pcPut(ctx context.Context, q zoneInput) (row, error) {
	t, n, err := z.pcFolderOwner(q)
	if err != nil || z.replaying || !t.canCompute || t.job != nil || t.stationJobID != "" || t.stationAnswer != "" ||
		len(q.Params) < 2 || len(q.Params)%2 != 0 || len(q.Params) > 10 || ctx.Err() != nil {
		return nil, errNoTurn
	}
	var paths []string
	var files []labFile
	for i := 0; i < len(q.Params); i += 2 {
		index := slices.IndexFunc(t.inputs, func(f labFile) bool { return f.Name == q.Params[i] })
		if index < 0 {
			return nil, errNoTurn
		}
		files = append(files, t.inputs[index])
		paths = append(paths, q.Params[i+1])
	}
	view, err := z.manager.LocaleStatus(t.work)
	if err != nil {
		return nil, errNoTurn
	}
	run, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	s, err := z.prepareStation(run, n, proto.WorkspaceRegion{Timezone: view.Identity.Timezone, Locale: view.Identity.Locale})
	if err != nil {
		return nil, errNoTurn
	}
	v, err := s.putPCFiles(run, t.id, files, paths, q.Mode == "f")
	if err != nil || v == nil || len(v.Sizes) != len(files) || len(v.Messages) != len(files) {
		return nil, errNoTurn
	}
	out := pcReply(q.Op, t.work, n, 0, strings.Join(v.Messages, "\n"))
	out["id"], out["paths"], out["sizes"], out["requests"] = t.id, paths, v.Sizes, v.Trace
	return out, nil
}

func (s *localSlot) rememberStage(st *pcStage) {
	if s.pcStageFor(st.request) == nil {
		if len(s.stages) >= station.FixedHistory {
			s.stages = slices.Delete(s.stages, 0, 1)
		}
		s.stages = append(s.stages, st)
	}
}

func (s *localSlot) pcStageFor(id string) *pcStage {
	if s != nil && id != "" {
		for _, v := range s.stages {
			if v.request == id {
				return v
			}
		}
	}
	return nil
}

// Reject case aliases and file/directory collisions even on a case-sensitive
// host. Check the whole batch before writing the first file.
func (v *pcStage) checkPut(files []labFile, paths []string, force bool) ([]pcStagedFile, error) {
	known := maps.Clone(v.entries)
	meta := make([]pcStagedFile, len(files))
	for i, f := range files {
		dst := paths[i]
		if !pcPutName(f.Name, dst) || len(f.Data) > gate.LocalAttachmentLimit || slices.Contains(paths[:i], dst) {
			return nil, errNoTurn
		}
		if v.dirs[dst] {
			return nil, errNoTurn
		}
		for dir := dst; dir != "."; dir = path.Dir(dir) {
			for p := range v.dirs {
				if dir != p && strings.EqualFold(dir, p) {
					return nil, errNoTurn
				}
			}
		}
		a := strings.Split(dst, "/")
		for p := range known {
			if p == dst {
				continue
			}
			b := strings.Split(p, "/")
			for j := 0; j < min(len(a), len(b)); j++ {
				if !strings.EqualFold(a[j], b[j]) {
					break
				}
				if a[j] != b[j] || j+1 == min(len(a), len(b)) {
					return nil, errNoTurn
				}
			}
		}
		meta[i] = pcStagedFile{size: int64(len(f.Data)), digest: digestFile(f.Data)}
		if old, ok := known[dst]; ok && old != meta[i] && !force {
			return nil, errNoTurn
		}
		known[dst] = meta[i]
	}
	if len(known) > 5 {
		return nil, errNoTurn
	}
	return meta, nil
}

func (s *localSlot) putPCFiles(ctx context.Context, id string, files []labFile, paths []string, force bool) (*pcPutReply, error) {
	if id == "" || len(files) == 0 || len(files) > 5 || len(files) != len(paths) || ctx.Err() != nil {
		return nil, errNoTurn
	}
	if s.proxy != nil {
		v, e := s.remote(stationCall{Op: "pc-put", ID: id, Inputs: files, Params: paths, Force: force}, nil)
		return v.Put, e
	}
	stage := s.pcStageFor(id)
	if stage == nil {
		stage = &pcStage{request: id, prefix: batchDir(s.seq + 1), entries: map[string]pcStagedFile{}, dirs: map[string]bool{}}
	}
	if stage.job != "" {
		return nil, errNoTurn
	}
	meta, err := stage.checkPut(files, paths, force)
	if err != nil {
		return nil, err
	}
	out := new(pcPutReply)
	for i, f := range files {
		if ctx.Err() != nil {
			return nil, errNoTurn
		}
		dst, info := paths[i], meta[i]
		_, owned := stage.entries[dst]
		physical := stage.prefix + dst
		var same bool
		var from string
		if info.size <= station.InlineBytes {
			var reply proto.PutReply
			var task labTask
			req := proto.PutReq{Path: physical, Size: info.size, Sha256: info.digest, Data: f.Data, Force: force && owned}
			if e := s.call(&task, "put", req, &reply); e != nil || reply.Done == reply.Same || reply.Xfer != "" {
				return nil, errNoTurn
			}
			out.Trace = append(out.Trace, task.Trace...)
			same, from = reply.Same, reply.From
		} else {
			s.seq++
			trace, v, e := s.gateway.PutLocalFile(ctx, s.seq, physical, f.Data, force && owned)
			if e != nil {
				return nil, e
			}
			out.Trace = append(out.Trace, trace...)
			same, from = v.Same, v.From
		}
		stage.hasUploads = true
		s.rememberStage(stage)
		label := "「" + pcVisible(dst) + "」"
		text := fmt.Sprintf("已放好 %s（%s）", label, pcSize(float64(info.size)))
		if same {
			text = "电脑上的 " + label + " 已经是同样的内容，没有再传"
		} else if source, ok := strings.CutPrefix(from, stage.prefix); ok && stage.entries[source] == info {
			text = "电脑上已有同样内容的 「" + pcVisible(source) + "」，在电脑上复制了一份放到 " + label + "，没有再传"
		}
		stage.entries[dst] = info
		for dir := path.Dir(dst); dir != "."; dir = path.Dir(dir) {
			stage.dirs[dir] = true
		}
		out.Sizes = append(out.Sizes, info.size)
		out.Messages = append(out.Messages, text)
	}
	return out, nil
}

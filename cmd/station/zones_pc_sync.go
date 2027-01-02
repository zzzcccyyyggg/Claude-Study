package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"
	"time"

	"wscompute/gate"
	"wscompute/proto"
	"wscompute/station"
	"wscompute/vmproto"
	"wscompute/wxbridge"
)

const (
	pcSyncDir      = "/home/dev/项目/in"
	pcBackupPrefix = "/home/dev/.pc/sync/盖掉之前/"
)

// The only directory mounted for this turn is the isolation workspace's
// inbound receipt. Never resolve a command argument against the host.
func parsePCSync(c pcCommand, args []string, files []labFile) (pcCommand, error) {
	flags := true
	for _, a := range args {
		switch {
		case flags && a == "--":
			flags = false
		case flags && a == "--试运行":
			c.DryRun = true
		case flags && a == "--带git":
			c.WithGit = true
		default:
			if len(c.Params) > 0 || strings.Contains(a, "..") || path.IsAbs(a) || path.Clean(a)+"/" != nativeInput {
				return pcCommand{}, errNoTurn
			}
			c.Params = []string{strings.TrimSuffix(nativeInput, "/")}
		}
	}
	if len(c.Params) != 1 || len(files) == 0 || len(files) > 5 {
		return pcCommand{}, errNoTurn
	}
	c.Op = "pc-sync"
	return c, nil
}

type pcSyncSource struct {
	entries []vmproto.ProjectSyncEntry
	data    map[string][]byte
}

func pcSyncFiles(files []labFile, git bool) (pcSyncSource, error) {
	src := pcSyncSource{data: map[string][]byte{}}
	if len(files) == 0 || len(files) > 5 {
		return src, errNoTurn
	}
	for _, f := range files {
		if f.Name == ".git" && !git {
			continue
		}
		if !wxbridge.VisibleOutputName(f.Name) || path.Base(f.Name) != f.Name || !station.ValidSharedName(f.Name) ||
			len(f.Data) > gate.LocalAttachmentLimit || restrictedAttachment(f.Name, f.Data) ||
			slices.ContainsFunc(src.entries, func(e vmproto.ProjectSyncEntry) bool { return strings.EqualFold(e.Path, f.Name) }) {
			return src, errNoTurn
		}
		digest := digestFile(f.Data)
		e := vmproto.ProjectSyncEntry{Kind: "file", Path: f.Name, Size: int64(len(f.Data)), Hash: digest}
		if e.Validate() != nil {
			return src, errNoTurn
		}
		src.entries = append(src.entries, e)
		src.data[digest] = f.Data
	}
	slices.SortFunc(src.entries, func(a, b vmproto.ProjectSyncEntry) int { return strings.Compare(a.Path, b.Path) })
	return src, nil
}

func (z *zoneSession) pcSync(ctx context.Context, q zoneInput) (row, error) {
	if len(q.Params) != 1 || q.Params[0]+"/" != nativeInput {
		return nil, errNoTurn
	}
	t, n, err := z.pcGuestOwner(ctx, q)
	if err != nil {
		return nil, err
	}
	src, err := pcSyncFiles(t.inputs, strings.HasSuffix(q.Mode, "git"))
	if err != nil {
		return nil, errNoTurn
	}
	view, err := z.manager.LocaleStatus(t.work)
	if err != nil {
		return nil, errNoTurn
	}
	run, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	s, err := z.prepareStation(run, n, proto.WorkspaceRegion{Timezone: view.Identity.Timezone, Locale: view.Identity.Locale})
	if err != nil || !s.vmEnabled || s.proxy != nil || !s.gateway.LocalStatus().VMSyncSupported {
		return nil, errNoTurn
	}
	defer func() { status := s.gateway.LocalStatus(); z.captureStation(t.work, n, &status) }()
	st := s.pcStageFor(t.id)
	if st == nil {
		st = &pcStage{request: t.id, prefix: batchDir(s.seq + 1), entries: map[string]pcStagedFile{}, dirs: map[string]bool{}}
	}
	if st.job != "" {
		return nil, errNoTurn
	}
	project := st.project
	if project == "" {
		project = rand.Text()
	}
	// Never mistake a separately named file for a tracked entry, even
	// on a case-insensitive backing filesystem.
	for name, f := range st.guests {
		if name == pcSyncDir || strings.HasPrefix(pcSyncDir, name+"/") {
			return nil, errNoTurn
		}
		if rel, ok := strings.CutPrefix(name, pcSyncDir+"/"); ok && f.private != syncGuestPath(project, rel) {
			return nil, errNoTurn
		}
	}
	count := len(st.guests)
	for _, e := range src.entries {
		name := pcSyncDir + "/" + e.Path
		if _, ok := st.guests[name]; !ok {
			if !st.canAddGuest(name) {
				return nil, errNoTurn
			}
			count++
		}
	}
	if count > 5 {
		return nil, errNoTurn
	}
	task := new(labTask)
	status, err := s.ensureCopyGuest(run, task)
	if err != nil || !status.VMSyncSupported {
		return nil, errNoTurn
	}
	dry := strings.HasPrefix(q.Mode, "dry")
	result, err := s.sendPCProject(run, task, project, src, dry)
	if err != nil {
		return nil, errNoTurn
	}
	// A positive commit receipt must survive cancellation during the
	// final round trip. Otherwise its files and backups lose their owner.
	if !dry {
		if err := st.commitProject(project, src, result); err != nil {
			return nil, errNoTurn
		}
		s.rememberStage(st)
	}
	out := pcReply(q.Op, t.work, n, 0, result.text(len(src.entries), dry))
	out["id"], out["path"], out["project"], out["dry_run"] = t.id, pcSyncDir, "in", dry
	out["requests"], out["ops"] = task.Trace, result.ops
	out["entries"], out["needs"], out["bytes"] = len(src.entries), len(result.needs), result.bytes
	out["backups"], out["deletes"] = result.backups, result.deletes
	if result.backupDir != "" {
		out["backup_dir"] = result.backupDir
	}
	return out, nil
}

func syncGuestPath(project, rel string) string { return "/home/dev/项目/" + project + "/" + rel }

func (st *pcStage) commitProject(project string, src pcSyncSource, v *pcSyncResult) error {
	if len(v.backups) > 0 {
		batch := map[string]pcVMFile{}
		for _, rel := range v.backups {
			f, ok := st.guests[pcSyncDir+"/"+rel]
			if !ok {
				return errNoTurn
			}
			f.private = v.backupDir + "/" + rel
			batch[f.private] = f
		}
		if len(st.backups) >= 5 {
			st.backups = slices.Delete(st.backups, 0, 1)
		}
		st.backups = append(st.backups, batch)
	}
	st.project = project
	if st.guests == nil {
		st.guests = make(map[string]pcVMFile)
	}
	for _, rel := range v.deletes {
		delete(st.guests, pcSyncDir+"/"+rel)
	}
	for _, e := range src.entries {
		st.guests[pcSyncDir+"/"+e.Path] = pcVMFile{private: syncGuestPath(project, e.Path), meta: pcStagedFile{size: e.Size, digest: e.Hash}}
	}
	return nil
}

type pcSyncSession struct{ project, id string }
type pcSyncResult struct {
	needs, backups, deletes, ops []string
	bytes                        int64
	backupDir                    string
}

func (v *pcSyncResult) text(entries int, dry bool) string {
	if dry {
		return fmt.Sprintf("试运行：清单 %d 项，预计传输 %d 份不同内容（%d 字节），删除 %d 项，备份 %d 项", entries, len(v.needs), v.bytes, len(v.deletes), len(v.backups))
	}
	msg := fmt.Sprintf("已同步到 %s，清单 %d 项，传输 %d 份内容，删除 %d 项", pcSyncDir, entries, len(v.needs), len(v.deletes))
	if len(v.backups) > 0 {
		msg += "\n虚拟机里改过的文件已备份到 " + pcVisible(v.backupDir)
		for _, rel := range v.backups {
			msg += "\n  " + pcVisible(rel)
		}
	}
	return msg
}

type pcSyncCall func(vmproto.ProjectSyncRequest) (vmproto.ProjectSyncResult, error)

func (v *pcSyncResult) plan(src pcSyncSource, call pcSyncCall) error {
	sets := map[string]map[string]bool{"need": {}, "delete": {}, "backup": {}}
	var offset int64
	for {
		r, err := call(vmproto.ProjectSyncRequest{Op: "plan", Offset: offset})
		if err != nil {
			return err
		}
		if len(r.Items) > vmproto.MaxSyncPage || r.Next != offset+int64(len(r.Items)) || r.Next > 3*vmproto.MaxSyncEntries || !r.Done && len(r.Items) == 0 {
			return errNoTurn
		}
		for _, item := range r.Items {
			set := sets[item.Kind]
			if set == nil || set[item.Value] {
				return errNoTurn
			}
			if item.Kind == "need" {
				raw, ok := src.data[item.Value]
				if !ok {
					return errNoTurn
				}
				v.bytes += int64(len(raw))
			} else if e := (vmproto.ProjectSyncEntry{Kind: "dir", Path: item.Value}); e.Validate() != nil || strings.Contains(e.Path, "\\") {
				return errNoTurn
			}
			set[item.Value] = true
		}
		offset = r.Next
		if r.Done {
			break
		}
	}
	v.needs = slices.Sorted(maps.Keys(sets["need"]))
	v.deletes = append([]string{}, slices.Sorted(maps.Keys(sets["delete"]))...)
	v.backups = append([]string{}, slices.Sorted(maps.Keys(sets["backup"]))...)
	return nil
}

// There is a single event reader and a single open transaction per local
// guest. Keep a pending transaction only until the next retry or shutdown.
// A failed commit is ambiguous. Never retransmit it.
func (s *localSlot) sendPCProject(ctx context.Context, task *labTask, project string, src pcSyncSource, dry bool) (*pcSyncResult, error) {
	v := &pcSyncResult{}
	abort := func() error {
		tx := s.unfinished
		v.ops = append(v.ops, "abort")
		var r vmproto.ProjectSyncResult
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		err := s.nativeRequest(cleanup, task, "sync.project", vmproto.ProjectSyncRequest{Op: "abort", Project: tx.project, ID: tx.id}, &r)
		if err != nil && !strings.HasPrefix(err.Error(), "sync_expired ") {
			return err
		}
		s.unfinished = nil
		return err
	}
	if s.unfinished != nil {
		if err := abort(); err != nil && s.unfinished != nil {
			return nil, err
		}
	}
	var id [16]byte
	rand.Read(id[:])
	tx := &pcSyncSession{project, hex.EncodeToString(id[:])}
	s.unfinished = tx
	call := func(q vmproto.ProjectSyncRequest) (vmproto.ProjectSyncResult, error) {
		var r vmproto.ProjectSyncResult
		if err := ctx.Err(); err != nil {
			return r, err
		}
		q.Project, q.ID = project, tx.id
		v.ops = append(v.ops, q.Op)
		if q.Op == "commit" {
			var raw json.RawMessage
			if err := s.nativeRequest(ctx, task, "sync.project", q, &raw); err != nil {
				return r, err
			}
			return vmproto.DecodeProjectCommitReply(raw)
		}
		err := s.nativeRequest(ctx, task, "sync.project", q, &r)
		return r, err
	}
	if _, err := call(vmproto.ProjectSyncRequest{Op: "begin"}); err != nil {
		return nil, err
	}
	finishing := false
	defer func() {
		if !finishing {
			_ = abort()
		}
	}()
	offset := int64(0)
	for page := range slices.Chunk(src.entries, vmproto.MaxSyncPage) {
		if _, err := call(vmproto.ProjectSyncRequest{Op: "manifest", Offset: offset, Entries: page}); err != nil {
			return nil, err
		}
		offset += int64(len(page))
	}
	if err := v.plan(src, call); err != nil {
		return nil, err
	}
	if dry {
		finishing = true
		return v, abort()
	}
	for _, hash := range v.needs {
		data := src.data[hash]
		if len(data) > vmproto.MaxSyncInline {
			s.seq++
			v.ops = append(v.ops, "sync.put")
			trace, err := s.gateway.PutLocalProject(ctx, s.seq, project, tx.id, hash, data)
			task.Trace = append(task.Trace, trace...)
			if err != nil {
				return nil, err
			}
		} else {
			if digestFile(data) != hash {
				return nil, errNoTurn
			}
			if _, err := call(vmproto.ProjectSyncRequest{Op: "blob", Hash: hash, Data: data, Final: true}); err != nil {
				return nil, err
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	finishing = true
	r, err := call(vmproto.ProjectSyncRequest{Op: "commit"})
	if err != nil {
		return nil, err
	}
	if !r.Done || (len(v.backups) != 0) != (r.BackupDir != "") {
		return nil, errNoTurn
	}
	if r.BackupDir != "" {
		name, ok := strings.CutPrefix(r.BackupDir, pcBackupPrefix)
		stamp, okID := strings.CutSuffix(name, "-"+tx.id)
		if _, err := time.Parse("20060102T150405Z", stamp); !ok || !okID || err != nil {
			return nil, errNoTurn
		}
		v.backupDir = r.BackupDir
	}
	// Preserve the pending ID on any unconfirmed outcome, including a
	// syntactically valid backup that belongs to a different transaction.
	s.unfinished = nil
	return v, nil
}

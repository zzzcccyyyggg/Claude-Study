package main

import (
	"context"
	"fmt"
	"path"
	"reflect"
	"strings"

	"wscompute/gate"
	"wscompute/wxbridge"
)

// A private file is addressed relative to this assistant turn, never the
// working directory of the process. Immediate children of transfer/out live
// in the ordinary delivery channel, not in this map as well.
type pcTreeFile struct {
	Source string
	Data   []byte
}

// A listing for each requested source, including empty directories.
// Members follow traversal order. Retained and skipped files have no body.
type pcTreeReceipt struct {
	Sources []string        `json:"sources,omitempty"`
	Job     string          `json:"job"`
	Lists   [][]pcTreeEntry `json:"lists"`
}

func pcTreeMode(mode string) bool {
	switch mode {
	case "tree", "tree-f", "tree-yes", "tree-f-yes":
		return true
	}
	return false
}

func treeTarget(q zoneInput, i int) string {
	dest := q.Params[len(q.Params)-1]
	if dest == "" {
		return path.Base(q.Params[i])
	}
	if len(q.Params) > 2 || strings.HasSuffix(dest, "/") {
		return path.Join(dest, path.Base(q.Params[i]))
	}
	return dest
}

func directTreeOutput(local string) bool {
	return path.Dir(local) == strings.TrimSuffix(pcOutDir, "/")
}

func treeMarker(job, state string) labTask {
	return labTask{ID: job, State: state, Task: "ZIP解包"}
}

func treeCollision(a, b string) bool {
	x, y := strings.Split(a, "/"), strings.Split(b, "/")
	for i := 0; i < min(len(x), len(y)); i++ {
		if !strings.EqualFold(x[i], y[i]) && pcZIPKey(x[i]) != pcZIPKey(y[i]) {
			return false
		}
	}
	return true
}

func pcTreeShadows(files map[string]pcTreeFile, name string) bool {
	for dst := range files {
		if treeCollision(dst, pcOutDir+name) {
			return true
		}
	}
	return false
}

// Check that independent copies of the same station member agree, and
// that their distinct sources fit the original extraction receipt.
func validPCTreeFiles(t *zoneTurn) bool {
	if t == nil || t.stationTask != "ZIP解包" || !slotJobID.MatchString(t.stationJobID) ||
		len(t.treeFiles)+len(t.zipSources) > maxPCMembers {
		return false
	}
	var count, total int64
	if !summaryNumbers(t.stationAnswer, "解包完成，共 %d 个文件，%d 字节。", &count, &total) {
		return false
	}
	type stamp struct {
		size int64
		hash string
	}
	seen := make(map[string]stamp)
	var names []string
	add := func(dst, src string, size int64, hash string) bool {
		if pcTreeSourceJob(src) != t.stationJobID || flatPCResult(src) || !validPCTreePath(dst) ||
			size <= 0 || size > gate.LocalAttachmentLimit || hash == "" {
			return false
		}
		for _, prior := range names {
			if treeCollision(prior, dst) {
				return false
			}
		}
		names = append(names, dst)
		v := stamp{size, hash}
		if prev, ok := seen[src]; ok {
			return prev == v
		}
		seen[src] = v
		total -= size
		return total >= 0 && int64(len(seen)) <= count
	}
	for local, f := range t.treeFiles {
		if directTreeOutput(local) || path.Base(local) != path.Base(f.Source) ||
			restrictedAttachment(path.Base(local), f.Data) || !add(local, f.Source, int64(len(f.Data)), digestFile(f.Data)) {
			return false
		}
	}
	if t.output == nil {
		if len(t.zipSources) != 0 || len(t.members) != 0 {
			return false
		}
	} else {
		if len(t.zipSources) != max(1, len(t.members)) {
			return false
		}
		for i, src := range t.zipSources {
			meta, hash := t.fileMeta, t.digest
			if t.members != nil {
				meta, hash = t.members[i].item, t.members[i].digest
			}
			if !validPCNames(src, meta.Name) || i == 0 && meta.Name != t.output.Name ||
				!add(pcOutDir+meta.Name, src, meta.Size, hash) {
				return false
			}
		}
	}
	return int64(len(seen)) < count || total == 0
}

// Validate the persisted transcript separately from live station state.
func validTreeOutcome(q zoneInput, o *recordedJob, revision uint8) bool {
	if !validPCTreeRequest(q) || o == nil || o.Tree == nil || o.Failed || o.CancelLine ||
		o.ImageStates != nil || !reflect.DeepEqual(o.Job, labTask{}) || !slotJobID.MatchString(o.Tree.Job) ||
		len(o.Tree.Lists) == 0 || len(o.Tree.Lists) >= len(q.Params) || len(o.Members) > maxPCMembers ||
		revision < 33 && q.TreeEvents != nil {
		return false
	}
	if o.Tree.Sources != nil && (revision < 33 || len(o.Tree.Sources) != len(o.Tree.Lists)) {
		return false
	}
	hasFailure := false
	job := o.Tree.Job
	var reserved int64
	index, listed := 0, 0
	stopped := false
	for i, entries := range o.Tree.Lists {
		if stopped || pcTreeSourceJob(q.Params[i]) != job || len(entries) > maxPCMembers-listed {
			return false
		}
		parent := treeTarget(q, i)
		if !pcTreeTarget(parent, true) {
			return false
		}
		if failure := o.Tree.source(i); failure != "" {
			if entries != nil || treeRootMessage(failure, q.Params[i], parent, q) == "" ||
				failure == "destination" && (i != 0 || len(q.Params) <= 2) {
				return false
			}
			hasFailure = true
			stopped = failure == "destination" || failure == "offline"
			continue
		}
		fits := pcTreeFits(entries, reserved, q.Mode)
		if !fits && revision < 33 {
			return false
		}
		for j, e := range entries {
			listed++
			if !validTreeEntry(q.Params[i], parent, e) {
				return false
			}
			for _, prev := range entries[:j] {
				if treeCollision(e.Path, prev.Path) {
					return false
				}
			}
			event := treeEventAt(q.TreeEvents, listed)
			// An offline receipt contains the full final listing, but no
			// bodies or attempts after the interruption.
			if stopped || !fits {
				if event != "" {
					return false
				}
				continue
			}
			if index >= len(o.Members) {
				return false
			}
			m := o.Members[index]
			index++
			switch {
			case e.Size < 0:
				if event != "" || !reflect.DeepEqual(m, treeMarker(job, "skipped")) {
					return false
				}
			case reflect.DeepEqual(m, treeMarker(job, "kept")):
				if event != "" || strings.Contains(q.Mode, "-f") {
					return false
				}
			case m.State == "failed" || m.State == "offline":
				if revision < 33 || !validTreeFailure(m, job, event) {
					return false
				}
				stopped = m.State == "offline"
				if m.Text == "failed" || m.Text == "checksum" {
					reserved += e.Size
				}
			default:
				reserved += e.Size
				if event != "" || m.File == nil || m.File.Name != path.Base(e.Path) || int64(len(m.File.Data)) != e.Size || !validDownloadTrace(m) ||
					!reflect.DeepEqual(m, labTask{ID: job, State: "done", Task: "ZIP解包", Trace: m.Trace, File: m.File, ReceiverProcess: m.ReceiverProcess}) {
					return false
				}
				if directTreeOutput(parent+"/"+e.Path) && !wxbridge.EligibleRecordedOutput(wxbridge.Attachment{Name: m.File.Name, Data: m.File.Data}, false) {
					return false
				}
			}
		}
	}
	return (hasFailure || o.Tree.Sources == nil) && index == len(o.Members) && (stopped || len(o.Tree.Lists) == len(q.Params)-1) &&
		(len(q.TreeEvents) == 0 || q.TreeEvents[len(q.TreeEvents)-1].Index <= listed)
}

// Existing files count in the preflight. Only reserved transfers, including
// those that fail checksum verification, reduce the next source's allowance.
func pcTreeFits(entries []pcTreeEntry, transferred int64, mode string) bool {
	if strings.HasSuffix(mode, "-yes") {
		return true
	}
	for _, e := range entries {
		if e.Size > 0 {
			if e.Size > pcGetConfirmation-transferred {
				return false
			}
			transferred += e.Size
		}
	}
	return true
}

func validTreeEntry(src, parent string, e pcTreeEntry) bool {
	return e.Path != "" && pcTreeSourceJob(src+"/"+e.Path) != "" && validPCTreePath(parent+"/"+e.Path) &&
		(e.Size == -1 || e.Size > 0 && e.Size <= gate.LocalAttachmentLimit)
}

func treeDownload(ctx context.Context, s *localSlot, t *zoneTurn, src string, size int64) (labTask, error) {
	if left, ok := ctx.Value(stationResultBudget{}).(int64); ok && (size+2)/3*3 > left {
		return labTask{}, errHistoryCapacity
	}
	reply, err := s.readPCFolder(ctx, pcFolderRequest{"pc-get", t.stationJobID, t.id, src})
	if err != nil {
		return labTask{}, err
	}
	if reply == nil || reply.Member == nil || reply.Member.File == nil || int64(len(reply.Member.File.Data)) != size {
		return labTask{}, errNoTurn
	}
	return *reply.Member, nil
}

type treeTally struct {
	done, kept, skipped, failed int
	bytes                       int64
}

func (r treeTally) summary() string {
	s := fmt.Sprintf("共：取到 %d 个（%s）", r.done, pcSize(float64(r.bytes)))
	if r.skipped > 0 {
		s += fmt.Sprintf("，跳过 %d 个", r.skipped)
	}
	if r.kept > 0 {
		s += fmt.Sprintf("，本地已经有的没覆盖 %d 个（要覆盖加 -f）", r.kept)
	}
	if r.failed > 0 {
		s += fmt.Sprintf("，失败 %d 个", r.failed)
	}
	return s + "。"
}

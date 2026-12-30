package main

import (
	"context"
	"fmt"
	"path"
	"reflect"
	"strings"

	"wscompute/gate"
	"wscompute/station"
	"wscompute/wxbridge"
)

const pcOutDir = "data/transfer/out/"

func parsePCFileCommand(c pcCommand, args []string) (pcCommand, error) {
	bad := func() (pcCommand, error) { return pcCommand{}, errNoTurn }
	c.Op = "pc-" + args[0]
	get := c.Op == "pc-get"
	var rest []string
	flags := true
	for _, a := range args[1:] {
		if flags && a != "-" && strings.HasPrefix(a, "-") {
			switch {
			case a == "--":
				flags = false
			case !get && a == "--json":
				c.JSON = true
			case get && a == "--recursive":
				c.Recursive = true
			case get && a == "--force":
				c.Force = true
			case get && a == "--yes":
				c.Yes = true
			case get && strings.Trim(a[1:], "rfy") == "":
				c.Recursive = c.Recursive || strings.Contains(a, "r")
				c.Force = c.Force || strings.Contains(a, "f")
				c.Yes = c.Yes || strings.Contains(a, "y")
			default:
				return bad()
			}
			continue
		}
		rest = append(rest, a)
	}
	if c.Recursive {
		return parsePCTree(c, rest)
	}
	// A flat get never overwrites a previously selected file.
	c.Force = false
	if get && len(rest) > 2 {
		dir := rest[len(rest)-1]
		if dir != pcOutDir && dir != strings.TrimSuffix(pcOutDir, "/") {
			return bad()
		}
		c.Many = true
		for _, src := range rest[:len(rest)-1] {
			c.Params = append(c.Params, pcRemoteName(src))
		}
		if !validPCSources(c.Params) {
			return bad()
		}
		return c, nil
	}
	c.Yes = false
	if !get && len(rest) > 1 || get && len(rest) < 1 {
		return bad()
	}
	p := ""
	if len(rest) > 0 {
		p = rest[0]
	}
	p = pcRemoteName(p)
	rel, e := station.CleanRel(p)
	if e != nil {
		return bad()
	}
	c.Params = []string{p}
	if get {
		c.ExplicitOut = len(rest) == 2
		dest := path.Base(rel)
		if len(rest) == 2 && rest[1] != pcOutDir && rest[1] != strings.TrimSuffix(pcOutDir, "/") {
			if !strings.HasPrefix(rest[1], pcOutDir) {
				return bad()
			}
			dest = strings.TrimPrefix(rest[1], pcOutDir)
		}
		if p != rel || !validPCNames(rel, dest) {
			return bad()
		}
		c.Params = append(c.Params, dest)
	}
	return c, nil
}

func flatPCResult(rel string) bool { return path.Dir(rel) == "成果" }

func validPCNames(rel, dest string) bool {
	clean, e := station.CleanRel(rel)
	base := path.Base(rel)
	return e == nil && clean == rel && (flatPCResult(rel) || strings.HasPrefix(rel, "成果/unpacked-")) &&
		station.ValidSharedName(dest) && !station.InternalLeaf(dest) && wxbridge.VisibleOutputName(dest) && wxbridge.VisibleOutputName(base) &&
		path.Ext(base) != "" && strings.EqualFold(path.Ext(base), path.Ext(dest))
}

func validPCMember(q zoneInput, j labTask, legacy bool) bool {
	if len(q.Params) != 2 || !validPCNames(q.Params[0], q.Params[1]) || !slotJobID.MatchString(j.ID) ||
		!strings.HasPrefix(q.Params[0], "成果/unpacked-"+j.ID+"/") || j.File == nil || j.File.Name != path.Base(q.Params[0]) ||
		!reflect.DeepEqual(j, labTask{ID: j.ID, Task: "ZIP解包", State: "done", Trace: j.Trace, File: j.File, ReceiverProcess: j.ReceiverProcess}) ||
		!wxbridge.EligibleRecordedOutput(wxbridge.Attachment{Name: q.Params[1], Data: j.File.Data}, legacy) {
		return false
	}
	return validDownloadTrace(j)
}

func validDownloadTrace(j labTask) bool {
	if len(j.Trace) == 0 || j.Trace[0] != "get" {
		return false
	}
	size := int64(len(j.File.Data))
	if size <= station.InlineBytes {
		return len(j.Trace) == 1 && !j.ReceiverProcess
	}
	if size > gate.LocalAttachmentLimit {
		return false
	}
	n := 0
	for _, op := range j.Trace[1:] {
		if op != "xfer.pc" {
			break
		}
		n++
	}
	return n > 0 && n <= station.MaxConnections && validReceiveTrace(gate.DownloadGrant{Size: size, Lanes: n}, receiveResult{OK: true, Trace: j.Trace[1:]})
}

func (z *zoneSession) pcGet(ctx context.Context, q zoneInput) (row, error) {
	if q.Mode == deferredMode {
		return z.getDeferred(ctx, q)
	}
	if q.Mode != "" {
		return z.pcGetMany(ctx, q)
	}
	if !reflect.DeepEqual(q, zoneInput{Op: "pc-get", ID: q.ID, Slot: q.Slot, Params: q.Params}) || len(q.Params) != 2 || !validPCNames(q.Params[0], q.Params[1]) {
		return nil, errNoTurn
	}
	t, n, err := z.pcFolderOwner(q)
	if err != nil || t.stationSlot != n || t.stationTask != "ZIP解包" || t.stationJobID == "" || t.stationAnswer == "" || t.canCompute || t.job != nil ||
		!z.canSelectZIP(t, q.Params[:1], q.Params[1]) || !strings.HasPrefix(q.Params[0], "成果/unpacked-"+t.stationJobID+"/") {
		return nil, errNoTurn
	}
	var o *recordedJob
	if z.replaying {
		o, z.outcome = z.outcome, nil
	} else {
		v, e := z.slots[n].readPCFolder(ctx, pcFolderRequest{q.Op, t.stationJobID, t.id, q.Params[0]})
		if e != nil || v == nil || v.Member == nil {
			return nil, errNoTurn
		}
		o = &recordedJob{Job: *v.Member}
	}
	if !z.checkPCDownload(q, n, o) || o.Job.ID != t.stationJobID || ctx.Err() != nil {
		return nil, errNoTurn
	}
	f := labFile{Name: q.Params[1], Data: o.Job.File.Data}
	if t.output == nil {
		if err := z.publish(t, &f); err != nil {
			return nil, errNoTurn
		}
		t.zipSources = []string{q.Params[0]}
	} else if err := z.publishZIPSelection(ctx, t, []*labFile{&f}, q.Params[:1]); err != nil {
		return nil, err
	}
	z.commitPCDownload(t.work, n, o)
	text := fmt.Sprintf("已取到 %s（%s）", pcVisible(pcOutDir+f.Name), pcSize(float64(len(f.Data))))
	out := pcReply(q.Op, t.work, n, 0, text)
	out["path"], out["sha256"] = q.Params[0], digestFile(f.Data)
	out["id"], out["job"], out["name"], out["size"], out["requests"] = t.id, t.stationJobID, f.Name, len(f.Data), o.Job.Trace
	return out, nil
}

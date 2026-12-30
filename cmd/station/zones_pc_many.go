package main

import (
	"context"
	"fmt"
	"path"
	"reflect"
	"strings"
	"time"

	"wscompute/orca"
	"wscompute/wxbridge"
	"wscompute/xfer"
)

// One destination directory is represented by one reply and at most 64
// independently claimable files. Keep the original source order on replay.
const maxPCMembers = 64
const pcGetConfirmation int64 = 100_000_000

func validPCSources(paths []string) bool {
	if len(paths) < 2 || len(paths) > maxPCMembers {
		return false
	}
	for i, src := range paths {
		name := path.Base(src)
		if flatPCResult(src) || !validPCNames(src, name) {
			return false
		}
		for _, prev := range paths[:i] {
			if strings.EqualFold(name, path.Base(prev)) {
				return false
			}
		}
	}
	return true
}

func validPCManyRequest(q zoneInput) bool {
	return (q.Mode == "many" || q.Mode == "many-yes") &&
		reflect.DeepEqual(q, zoneInput{Op: "pc-get", ID: q.ID, Slot: q.Slot, Mode: q.Mode, Params: q.Params}) &&
		validPCSources(q.Params)
}

func missingPCMember(job string) labTask {
	return labTask{ID: job, Task: "ZIP解包", State: "missing"}
}

func validPCBatch(q zoneInput, o *recordedJob, legacy bool) bool {
	if o == nil || o.Failed || !reflect.DeepEqual(o.Job, labTask{}) || !validPCManyRequest(q) || len(q.Params) != len(o.Members) {
		return false
	}
	job := o.Members[0].ID
	if !slotJobID.MatchString(job) {
		return false
	}
	var sum int64
	for i, m := range o.Members {
		src := q.Params[i]
		if m.ID != job || !strings.HasPrefix(src, "成果/unpacked-"+job+"/") {
			return false
		}
		if reflect.DeepEqual(m, missingPCMember(job)) {
			continue
		}
		if !validPCMember(zoneInput{Params: []string{src, path.Base(src)}}, m, legacy) {
			return false
		}
		sum += int64(len(m.File.Data))
	}
	return q.Mode == "many-yes" || sum <= pcGetConfirmation
}

// A failed get is not proof that a file is absent. Only a complete, scoped
// parent listing can turn it into a recoverable per-file failure.
func (s *localSlot) missingPCSource(ctx context.Context, t *zoneTurn, src string) bool {
	for strings.HasPrefix(src, "成果/unpacked-"+t.stationJobID+"/") {
		dir, base := path.Dir(src), path.Base(src)
		v, e := s.readPCFolder(ctx, pcFolderRequest{"pc-ls", t.stationJobID, t.id, dir})
		if e != nil {
			src = dir
			continue
		}
		if v == nil || v.List == nil || !v.List.Dir || v.List.Truncated {
			return false
		}
		for _, entry := range v.List.Entries {
			if entry.Name == base {
				return false
			}
		}
		return true
	}
	return false
}

func (s *localSlot) collectPCMembers(ctx context.Context, t *zoneTurn, q zoneInput) (*recordedJob, error) {
	if s == nil {
		return nil, errNoTurn
	}
	o := &recordedJob{}
	left, limited := ctx.Value(stationResultBudget{}).(int64)
	for _, src := range q.Params {
		if ctx.Err() != nil {
			return nil, errNoTurn
		}
		itemCtx := ctx
		if limited {
			itemCtx = context.WithValue(ctx, stationResultBudget{}, left)
		}
		v, e := s.readPCFolder(itemCtx, pcFolderRequest{"pc-get", t.stationJobID, t.id, src})
		if e != nil {
			if !s.missingPCSource(ctx, t, src) {
				return nil, errNoTurn
			}
			o.Members = append(o.Members, missingPCMember(t.stationJobID))
			continue
		}
		if v == nil || v.Member == nil || v.Member.File == nil || v.Member.ID != t.stationJobID {
			return nil, errNoTurn
		}
		if limited {
			// Each file has its own base64 padding, including the last file.
			left -= int64((len(v.Member.File.Data) + 2) / 3 * 3)
			if left < 0 {
				return nil, errHistoryCapacity
			}
		}
		o.Members = append(o.Members, *v.Member)
	}
	return o, nil
}

func (z *zoneSession) pcGetMany(ctx context.Context, q zoneInput) (row, error) {
	if !validPCManyRequest(q) {
		return nil, errNoTurn
	}
	t, n, err := z.pcFolderOwner(q)
	if err != nil || t.stationSlot != n || t.member != "" || t.stationTask != "ZIP解包" || t.stationJobID == "" ||
		t.stationAnswer == "" || t.canCompute || t.job != nil || !z.canSelectZIP(t, q.Params, "") {
		return nil, errNoTurn
	}
	for _, src := range q.Params {
		if !strings.HasPrefix(src, "成果/unpacked-"+t.stationJobID+"/") {
			return nil, errNoTurn
		}
	}
	var o *recordedJob
	if z.replaying {
		o, z.outcome = z.outcome, nil
	} else {
		o, err = z.slots[n].collectPCMembers(ctx, t, q)
		if err != nil {
			return nil, err
		}
	}
	if !z.checkPCDownload(q, n, o) || o.Members[0].ID != t.stationJobID || ctx.Err() != nil {
		return nil, errNoTurn
	}
	code := 0
	var stdout []string
	var files []*labFile
	var results []row
	var sources []string
	for i, member := range o.Members {
		src := q.Params[i]
		f := member.File
		if f == nil {
			code = 1
			results = append(results, row{"exit_code": 1, "path": src, "name": path.Base(src), "reason": "not-found"})
			continue
		}
		files = append(files, f)
		sources = append(sources, src)
		stdout = append(stdout, fmt.Sprintf("已取到 %s（%s）", pcVisible(pcOutDir+f.Name), pcSize(float64(len(f.Data)))))
		results = append(results, row{"exit_code": 0, "path": src, "name": f.Name, "size": len(f.Data), "sha256": digestFile(f.Data), "requests": member.Trace})
	}
	if len(files) != 0 {
		if z.publishZIPSelection(ctx, t, files, sources) != nil {
			return nil, errNoTurn
		}
	}
	z.commitPCDownload(t.work, n, o)
	out := pcReply(q.Op, t.work, n, code, strings.Join(stdout, "\n"))
	out["id"], out["job"], out["files"] = t.id, t.stationJobID, results
	return out, nil
}

type pcMemberMeta struct {
	item   orca.FileMeta
	digest string
}

// A dedicated channel prevents a partial write from changing the existing
// turn or leaving an orphaned outbox file when an operation fails.
func (z *zoneSession) publishPCMembers(ctx context.Context, t *zoneTurn, files []*labFile) error {
	return z.publishPCSeries(ctx, t, files, nil)
}

func (z *zoneSession) publishPCSeries(ctx context.Context, t *zoneTurn, files []*labFile, prior []nativeResultFile) error {
	at := z.now
	c, err := z.newTurnFilesAt(t, func() time.Time { return at })
	if err != nil {
		return err
	}
	var members []pcMemberMeta
	var items []orca.FileMeta
	for i, f := range files {
		at = z.now
		if i < len(prior) {
			at = time.Unix(0, prior[i].MTimeNS).UTC()
		}
		if ctx.Err() != nil || c.server.Publish(f.Name, f.Data) != nil {
			c.server.Close()
			return errNoTurn
		}
		item := orca.FileMeta{Name: f.Name, Size: int64(len(f.Data)), ModifiedNS: at.UnixNano()}
		members = append(members, pcMemberMeta{item, digestFile(f.Data)})
		items = append(items, item)
	}
	if ctx.Err() != nil {
		c.server.Close()
		return errNoTurn
	}
	t.closeTransfer()
	if t.output != nil {
		// All files must be stable together, even if the previous group
		// has already been waiting longer than the scan interval.
		t.scanner.Scan(z.now, nil)
	}
	t.channel, t.members = c, members
	t.output = &labFile{Name: files[0].Name}
	t.scanner.Scan(z.now, items)
	return nil
}

// Check active names and capacity before publishing and again before
// presentation. A revoked channel or changed delivery policy can intervene.
func (z *zoneSession) pcMemberSpace(t *zoneTurn, files []*labFile) bool {
	offers := 0
	names := map[string]bool{}
	for _, c := range z.claims {
		if z.liveClaimSource(c) {
			names[c.name] = true
			offers++
		}
	}
	for _, a := range z.offers {
		if z.now.Sub(a.at) < 24*time.Hour {
			offers++
			names[a.file.Name] = true
		}
	}
	if z.outputs != nil {
		for name := range z.outputs.entries {
			names[name] = true
		}
	}
	for _, other := range z.turns {
		if other == t || other.output == nil {
			continue
		}
		names[other.output.Name] = true
		for _, m := range other.members {
			names[m.item.Name] = true
		}
	}
	for _, n := range z.dispatch.notes {
		if n.attachment != nil {
			names[n.attachment.Name] = true
		}
	}
	var staged int64
	for i, f := range files {
		for name := range names {
			if strings.EqualFold(name, f.Name) {
				return false
			}
		}
		switch z.outbound.PlanAutomatic(wxbridge.Attachment{Name: f.Name, Data: f.Data}) {
		case "offered":
			offers++
		case "queued":
			if i > 0 {
				staged += int64(len(f.Data))
			}
		default:
			return false
		}
	}
	return offers <= maxPCMembers && z.outputSpace(len(files)-1, staged)
}

// List order is not selection order. Authenticate every downloaded byte
// before adding the first item to the message or any offer to the ledger.
func (z *zoneSession) downloadPCMembers(ctx context.Context, t *zoneTurn, items []xfer.Item) (bool, error) {
	if len(items) != len(t.members) || len(items) == 0 {
		return false, errNoTurn
	}
	byName := map[string]xfer.Item{}
	for _, v := range items {
		byName[v.Name] = v
	}
	var meta []orca.FileMeta
	for _, m := range t.members {
		item, ok := byName[m.item.Name]
		if !ok || item.Size != m.item.Size || item.MTimeNS != m.item.ModifiedNS {
			return false, errNoTurn
		}
		meta = append(meta, m.item)
	}
	page := t.scanner.Scan(z.now, meta)
	if len(page) == 0 {
		return false, nil
	}
	var files []*labFile
	for _, m := range t.members {
		raw, err := t.channel.client.GetVerified(ctx, byName[m.item.Name], m.digest)
		if err != nil {
			return false, errNoTurn
		}
		files = append(files, &labFile{Name: m.item.Name, Data: raw})
	}
	if !z.pcMemberSpace(t, files) {
		return false, errNoTurn
	}
	// Each scan returns at most five stable files in directory order.
	// Consume pages only after verifying all bytes and capacity. Delivery
	// still follows the user's selection, independently of listing order.
	remaining := make(map[string]*labFile, len(files))
	for _, f := range files {
		remaining[f.Name] = f
	}
	for len(remaining) > 0 {
		if len(page) == 0 {
			return false, errNoTurn
		}
		for _, m := range page {
			f := remaining[m.Name]
			if f == nil {
				return false, errNoTurn
			}
			if fresh, e := t.scanner.Record(z.now, m, f.Data); e != nil || !fresh {
				return false, errNoTurn
			}
			delete(remaining, m.Name)
		}
		if len(remaining) > 0 {
			page = t.scanner.Scan(z.now, meta)
		}
	}
	z.expireOffers()
	t.output = files[0]
	// Keep the first digest after t.members is released. It still belongs
	// to the reply while later files are independent notices.
	t.digest = t.members[0].digest
	z.checkOutput(t)
	for _, f := range files[1:] {
		a := wxbridge.Attachment{Name: f.Name, Data: f.Data}
		d := z.outbound.Check(z.now, t.peer, "auto", a)
		if d.Status == "offered" {
			z.offers = append(z.offers, zoneOffer{work: t.work, peer: t.peer, file: a, at: z.now, multi: true})
			z.outputNote(t.id, d, offerText(d, z.legacyOutput), nil)
		} else if received, ok := z.outbound.Take(z.now, t.peer, d.ID); ok {
			z.outputNote(t.id, d, "", &labFile{Name: received.Name, Data: received.Data})
		}
	}
	t.members = nil
	return true, nil
}

// Native output trees and /取 use a basename. Batch members reserve it
// across all channels. Directory writes must also respect single-file
// turns, including restored answers and offers awaiting a private claim.
func (z *zoneSession) stationNameReserved(name string, includeSingles bool) bool {
	if z.zoneRoute == nil {
		return false
	}
	for _, c := range z.claims {
		if z.liveClaimSource(c) && c.retry.multi && strings.EqualFold(c.name, name) {
			return true
		}
	}
	for _, t := range z.turns {
		if t.output == nil {
			continue
		}
		if includeSingles && strings.EqualFold(t.output.Name, name) {
			return true
		}
		for _, m := range t.members {
			if strings.EqualFold(m.item.Name, name) {
				return true
			}
		}
	}
	for _, a := range z.offers {
		if (includeSingles || a.multi) && z.now.Sub(a.at) < 24*time.Hour && strings.EqualFold(a.file.Name, name) {
			return true
		}
	}
	return false
}

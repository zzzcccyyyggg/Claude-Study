package main

import (
	"context"
	"maps"
	"slices"
	"strings"
	"time"
	"wscompute/station"
	"wscompute/workspace"
	"wscompute/wxbridge"
	"wscompute/xfer"
)

// Original out/ paths describe the workspace. The extra index distinguishes
// one-use station offers from durable workspace publications, and binds the
// original owner set even when a later host has more contacts.
type nativeOutput struct {
	Name       string   `json:"name"`
	Owners     []string `json:"owners"`
	Candidates []string `json:"candidates,omitempty"`
	ModifiedNS int64    `json:"mtime_ns"`
	SHA256     string   `json:"sha256"`
	State      string   `json:"state"`
	Once       bool     `json:"once,omitempty"`
	Multi      bool     `json:"multi,omitempty"`
	Claim      string   `json:"claim,omitempty"`
}

// An unindexed workspace may supply only published outputs that its
// communication area has actually recorded. Reject unknown leftovers at
// the end of the host import.
func takeOutputFiles(target workspace.Record, route, rest wxbridge.BridgeTree) error {
	prefix := hostHome(target) + nativeOutputRoot
	names := map[string]bool{}
	if raw, ok := route["snapshot.json"]; ok {
		var index nativeIndex
		if station.DecodeStrict(raw, &index) != nil {
			return errHostTree
		}
		var results []nativeResult
		for _, links := range index.Tasks {
			if links.Result != nil {
				results = append(results, *links.Result)
			}
		}
		for _, f := range index.Finals {
			results = append(results, f.Result)
		}
		for _, r := range results {
			for _, f := range r.Files {
				if !station.ValidSharedName(f.Name) || names[f.Name] {
					return errHostTree
				}
				names[f.Name] = true
			}
		}
		for _, v := range index.Outputs {
			if !station.ValidSharedName(v.Name) || names[v.Name] {
				return errHostTree
			}
			names[v.Name] = true
		}
	} else if raw, ok := route[nativeRoot+"sent.json"]; ok {
		ledger, err := wxbridge.DecodeNativeSent(raw)
		if err != nil {
			return errHostTree
		}
		for _, item := range ledger {
			if data, exists := rest[prefix+item.Name]; exists && item.SHA256 != "" && item.SHA256 == digestFile(data) && item.Size == int64(len(data)) {
				names[item.Name] = true
			}
		}
	}
	for name := range names {
		data, ok := rest[prefix+name]
		if !ok {
			return errHostTree
		}
		route[nativeOutputRoot+name] = data
		delete(rest, prefix+name)
	}
	return nil
}

func (z *zoneSession) storeOutputDirectory(tree wxbridge.BridgeTree, meta *nativeIndex, standalone bool) error {
	if d := z.outputs; d != nil && len(d.entries) > 0 {
		if len(d.entries) > 64 {
			return errNative
		}
		remaining := int64(xfer.MaxFileSize)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		client := z.outputClient()
		for _, name := range slices.Sorted(maps.Keys(d.entries)) {
			if meta.reservedOutput(name) {
				return errNative
			}
			entry := d.entries[name]
			if entry.item.Size < 0 || entry.item.Size > remaining {
				return errNative
			}
			remaining -= entry.item.Size
			var data []byte
			if z.manager.AuthorizeFiles(z.comm, z.work) == nil {
				var e error
				data, e = client.GetVerified(ctx, entry.item, entry.digest)
				if e != nil {
					return errNative
				}
			} else {
				// A stopped allocation may retain a previously authorized
				// copy. Never open a live workspace client while suspended.
				for _, n := range z.dispatch.notes {
					if n.attachment != nil && n.attachment.Name == name && z.storedFiles(n.peer) && digestFile(n.attachment.Data) == entry.digest {
						data = slices.Clone(n.attachment.Data)
						break
					}
				}
				if data == nil || int64(len(data)) != entry.item.Size {
					return errNative
				}
			}
			v := nativeOutput{Name: name, ModifiedNS: entry.item.MTimeNS, SHA256: entry.digest, State: entry.state}
			// Only a standalone import reconstructs entries from this index.
			// Full backups replay the original roster and both stability polls.
			if standalone && !entry.fixed {
				v.Candidates = slices.Clone(entry.contacts)
			} else {
				v.Owners = slices.Clone(z.outputOwners(entry))
			}
			for _, c := range z.claims {
				if c.retry == nil && c.fileID == entry.fileID && c.name == name && z.now.Sub(c.at) < 24*time.Hour {
					v.Claim = c.id
				}
			}
			for _, owner := range slices.Concat(v.Owners, v.Candidates) {
				if !z.storedFiles(owner) {
					return errNative
				}
			}
			tree[nativeOutputRoot+name] = data
			meta.Outputs = append(meta.Outputs, v)
		}
	}
	for _, a := range z.offers {
		if z.now.Sub(a.at) >= 24*time.Hour {
			continue
		}
		if _, ok := tree[nativeOutputRoot+a.file.Name]; ok || meta.reservedOutput(a.file.Name) || a.work != z.work || !z.storedFiles(a.peer) {
			return errNative
		}
		v := nativeOutput{Name: a.file.Name, Owners: []string{a.peer}, ModifiedNS: a.at.UnixNano(), SHA256: digestFile(a.file.Data), State: "offered", Once: true, Multi: a.multi}
		tree[nativeOutputRoot+v.Name] = slices.Clone(a.file.Data)
		meta.Outputs = append(meta.Outputs, v)
	}
	if !meta.distinctClaimSources() {
		return errNative
	}
	return nil
}

// The ordinary ledger contains no recipients. Recover them only from a
// matching digest in a live peer's records or exact staged queue entries.
func (z *zoneSession) plainOutputs(tree wxbridge.BridgeTree, peers []wxbridge.PeerSlot, ledger []wxbridge.NativeSent) ([]nativeOutput, error) {
	var records []nativeOutput
	for _, key := range slices.Sorted(maps.Keys(tree)) {
		name, found := strings.CutPrefix(key, nativeOutputRoot)
		if !found {
			continue
		}
		data := tree[key]
		sum := digestFile(data)
		var v nativeOutput
		for _, r := range ledger {
			if r.Name == name && r.Size == int64(len(data)) && r.SHA256 == sum {
				v = nativeOutput{Name: name, SHA256: sum, State: "sent", ModifiedNS: r.MTimeNS}
			}
		}
		if v.Name == "" {
			return nil, errNative
		}
		for _, p := range peers {
			if p.Group {
				continue
			}
			for _, got := range z.outbound.NativeGot(p.Name) {
				if got.Name == name && got.SHA256 == sum {
					v.Owners = append(v.Owners, p.Name)
					break
				}
			}
		}
		for _, n := range z.dispatch.notes {
			if n.attachment != nil && n.attachment.Name == name && digestFile(n.attachment.Data) == sum {
				if !slices.Contains(v.Owners, n.peer) {
					v.Owners = append(v.Owners, n.peer)
				}
				v.State = "queued"
			}
		}
		if len(v.Owners) == 0 {
			return nil, errNative
		}
		records = append(records, v)
	}
	return records, nil
}

func (z *zoneSession) loadOutputDirectory(tree wxbridge.BridgeTree, meta *nativeIndex, peers []wxbridge.PeerSlot, sent []wxbridge.NativeSent, present bool) error {
	rows := meta.Outputs
	if meta.Version == 0 {
		var e error
		rows, e = z.plainOutputs(tree, peers, sent)
		if e != nil {
			return e
		}
	}
	if len(rows) > 128 || !meta.distinctClaimSources() {
		return errNative
	}
	consumed := map[string]bool{}
	for name := range meta.resultFiles {
		consumed[name] = true
	}
	var d *outputDirectory
	if present || slices.ContainsFunc(rows, func(v nativeOutput) bool { return !v.Once }) {
		d = &outputDirectory{entries: map[string]*outputEntry{}}
		if present && restoreLedger(d, sent) != nil {
			return errNative
		}
		server, e := z.newTransfer(func() time.Time { return d.clock })
		if e != nil {
			return errNative
		}
		d.server = server
		z.outputs = d
	}
	total := 0
	for _, v := range rows {
		data, ok := tree[nativeOutputRoot+v.Name]
		if !ok || v.Multi && !v.Once || consumed[v.Name] || !station.ValidSharedName(v.Name) || digestFile(data) != v.SHA256 || v.ModifiedNS < 0 {
			return errNative
		}
		consumed[v.Name] = true
		if v.Candidates != nil && (len(v.Candidates) == 0 || v.Owners != nil || v.State != "pending" && v.State != "baseline" || v.Once || v.Claim != "" || time.Unix(0, v.ModifiedNS).After(z.now)) {
			return errNative
		}
		contacts := v.Owners
		if v.Candidates != nil {
			contacts = v.Candidates
		}
		for i, peer := range contacts {
			if !z.storedFiles(peer) || slices.Contains(contacts[:i], peer) {
				return errNative
			}
		}
		at := time.Unix(0, v.ModifiedNS).UTC()
		if v.Once {
			if len(v.Owners) != 1 || v.State != "offered" || v.Claim != "" || at.After(z.now) || z.now.Sub(at) >= 24*time.Hour || len(z.offers) >= 64 {
				return errNative
			}
			f := wxbridge.Attachment{Name: v.Name, Data: slices.Clone(data)}
			classifier := wxbridge.NewOutbound(false)
			classifier.SetLegacyFiles(z.legacyFiles)
			decision := classifier.Check(z.now, v.Owners[0], "auto", f)
			if decision.Status != "offered" {
				return errNative
			}
			z.offers = append(z.offers, zoneOffer{work: z.work, peer: v.Owners[0], file: f, at: at, multi: v.Multi})
			continue
		}
		total += len(data)
		if total > xfer.MaxFileSize || len(d.entries) >= 64 {
			return errNative
		}
		switch v.State {
		case "baseline", "pending", "queued", "sent", "ambiguous", "unclaimed", "revoked", "waiting", "new", "retry", "duplicate", "failed", "unsure", "offered", "held":
		default:
			return errNative
		}
		d.clock = at
		if d.server.Publish(v.Name, data) != nil {
			return errNative
		}
		entry := &outputEntry{item: xfer.Item{Name: v.Name, Size: int64(len(data)), MTimeNS: v.ModifiedNS}, digest: v.SHA256,
			contacts: slices.Clone(v.Owners), owners: slices.Clone(v.Owners), fixed: true, state: v.State}
		if v.Candidates != nil {
			entry.contacts = slices.Clone(v.Candidates)
			entry.fixed = false
		} else if v.State == "pending" && len(v.Owners) == 1 {
			// Older indexes recorded a provisional owner only. Never widen
			// the grant, even if a different peer subsequently becomes active.
			entry.legacyPending = true
		}
		if v.Claim != "" {
			for _, c := range z.claims {
				if c.retry == nil && c.id == v.Claim && c.name == v.Name && slices.Contains(v.Owners, c.peer) {
					entry.fileID = c.fileID
				}
			}
			if entry.fileID == "" || v.State != "queued" {
				return errNative
			}
		} else if v.State == "queued" {
			for _, n := range z.dispatch.notes {
				if n.attachment != nil && n.attachment.Name == v.Name && digestFile(n.attachment.Data) == v.SHA256 {
					if !slices.Contains(v.Owners, n.peer) {
						return errNative
					}
					entry.fileID = n.file.ID
				}
			}
		}
		d.entries[v.Name] = entry
	}
	for k := range tree {
		if name, ok := strings.CutPrefix(k, nativeOutputRoot); ok && !consumed[name] {
			return errNative
		}
	}
	return nil
}

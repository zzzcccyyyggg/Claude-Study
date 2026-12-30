package main

import (
	"fmt"
	"path"
	"slices"
	"time"
	"wscompute/wxbridge"
)

// The extra binding preserves the original staging time and peer slot.
// Original sendq files without this index are read as a separate format.
type nativeStageBinding struct {
	Slot   string    `json:"slot"`
	Peer   string    `json:"peer"`
	At     time.Time `json:"at"`
	SHA256 string    `json:"sha256"`
}

func (z *zoneSession) storedFiles(peer string) bool {
	c, ok := z.manager.Get(z.comm)
	// The grant survives a file service shutdown. StoredPeer checks the
	// original allocation. Delivery still requires AuthorizeFiles.
	return ok && c.Xfer != nil && c.Xfer.Enabled && c.Xfer.Keyed && z.manager.StoredPeer(z.comm, z.work, peer, "")
}

func (z *zoneSession) stageReply(tree wxbridge.BridgeTree, meta *nativeIndex, p wxbridge.PeerSlot, n dispatchNote, used map[string]bool) (nativeReply, error) {
	if p.Name != n.peer || p.Group || !z.storedFiles(n.peer) || n.kind != "output" || n.text != "" || n.member != "" ||
		n.attachment == nil || n.file == nil || n.file.Status != "queued" || n.file.Name != n.attachment.Name ||
		n.file.Peer != p.Name || n.file.Size != len(n.attachment.Data) || n.file.Size > wxbridge.NativeStageLimit ||
		!hostTime(n.stagedAt) || n.stagedAt.After(z.now) {
		return nativeReply{}, errNative
	}
	comm, _ := z.manager.Get(z.comm)
	f := wxbridge.Attachment{Name: n.attachment.Name, Data: n.attachment.Data}
	sum := digestFile(f.Data)
	id, folder := n.nativeID, n.nativeFolder
	// Full backup verification regenerates the same paths. Never read or
	// write an absolute path supplied by a queue.
	if id == "" {
		for i := 0; ; i++ {
			id = digestFile([]byte(fmt.Sprintf("%s/%s/%s/%s/%d", comm.User, p.Slot, n.id, sum, i)))[:12]
			if !used[id] {
				break
			}
		}
		used[id] = true
	}
	if folder == "" {
		folder = digestFile([]byte("stage/" + id + "/" + sum))[:12]
	}
	logical, err := wxbridge.PutNativeStage(tree, comm.User, folder, n.file.Media, f)
	if err != nil {
		return nativeReply{}, errNative
	}
	if meta.Stages == nil {
		meta.Stages = map[string]nativeStageBinding{}
	}
	meta.Stages[id] = nativeStageBinding{Slot: p.Slot, Peer: p.Name, At: n.stagedAt, SHA256: sum}
	return nativeReply{ID: id, Kind: "file", Text: f.Name, To: n.peer, Path: logical, Media: n.file.Media}, nil
}

func (z *zoneSession) loadStage(tree wxbridge.BridgeTree, meta *nativeIndex, user string, item nativeReply, peers []wxbridge.PeerSlot) error {
	i := slices.IndexFunc(peers, func(p wxbridge.PeerSlot) bool { return !p.Group && p.Name == item.To })
	if i < 0 || item.Times != nil || item.Target != "" || !z.storedFiles(item.To) {
		return errNative
	}
	f, err := wxbridge.ReadRecordedStage(tree, user, item.Path, item.Text, item.Media, z.legacyFiles)
	if err != nil || !z.outputSpace(1, int64(len(f.Data))) {
		return errNative
	}
	at := z.now
	sum := digestFile(f.Data)
	if meta.Version != 0 {
		binding, ok := meta.Stages[item.ID]
		if !ok || binding.Peer != item.To || binding.Slot != peers[i].Slot || binding.SHA256 != sum || !hostTime(binding.At) || binding.At.After(z.now) {
			return errNative
		}
		at = binding.At
		delete(meta.Stages, item.ID)
	} else {
		// In the old directory layout got.json is the only recipient-specific
		// digest record. Never rebind a different peer's staged copy on import.
		matched, recorded := false, false
		// A retained sent ledger can expose corruption even when
		// the per-contact record has already rolled over.
		if raw, ok := tree[nativeRoot+"sent.json"]; ok {
			rows, err := wxbridge.DecodeNativeSent(raw)
			if err != nil {
				return errNative
			}
			seen, found := false, false
			for _, r := range rows {
				if r.Name != f.Name || r.SHA256 == "" {
					continue
				}
				seen = true
				if r.SHA256 == sum && r.Size == int64(len(f.Data)) {
					found = true
				}
			}
			if seen && !found {
				return errNative
			}
		}
		for _, p := range peers {
			raw, ok := tree[peerPath(p, "got.json")]
			if !ok {
				continue
			}
			got, err := wxbridge.DecodeNativeGot(raw)
			if err != nil {
				return errNative
			}
			for _, v := range got {
				if v.Name != f.Name {
					continue
				}
				recorded = true
				if v.SHA256 != sum {
					continue
				}
				if p.Name != item.To {
					continue
				}
				matched = true
				at = time.Unix(v.T, 0).UTC()
			}
		}
		if (recorded || len(peers) > 1) && !matched || at.After(z.now) {
			return errNative
		}
	}
	seq := z.dispatch.next()
	decision := wxbridge.FileDecision{Status: "queued", Name: f.Name, Size: len(f.Data), Media: item.Media, Peer: item.To, ID: "native-" + item.ID}
	n := dispatchNote{nativeID: item.ID, nativeFolder: path.Base(path.Dir(item.Path)), stagedAt: at, serial: seq,
		id: fmt.Sprintf("notice-file-%x-%s", z.allocation, digestFile([]byte(item.ID + "/" + sum + "/" + item.To))[:16]), kind: "output", to: item.To, peer: item.To, file: &decision,
		attachment: &labFile{Name: f.Name, Data: f.Data}}
	z.dispatch.notes = append(z.dispatch.notes, n)
	return nil
}

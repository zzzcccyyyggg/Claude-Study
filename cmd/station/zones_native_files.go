package main

import (
	"regexp"
	"strconv"
	"time"
	"wscompute/orca"
	"wscompute/wxbridge"
)

type nativeClaim struct {
	ID    string            `json:"id"`
	Peer  string            `json:"peer"`
	Name  string            `json:"name"`
	At    time.Time         `json:"at"`
	Retry *nativeClaimRetry `json:"retry,omitempty"`
}

var claimPattern = regexp.MustCompile("^claim-[0-9a-f]+-(file-([1-9][0-9]*))$")

func (z *zoneSession) storeNativeFiles(tree wxbridge.BridgeTree, meta *nativeIndex, standalone bool) error {
	meta.Sequence = z.outbound.Sequence()
	for _, p := range z.wechat.PeerSlots() {
		if j := z.fileJournals[p.Name]; j != nil {
			v, e := j.NativeFiles()
			if e != nil {
				return errNative
			}
			tree[peerPath(p, "files.json")] = v
		}
		if rows := z.outbound.NativeGot(p.Name); len(rows) > 0 {
			v, e := wxbridge.EncodeNativeGot(rows)
			if e != nil {
				return errNative
			}
			tree[peerPath(p, "got.json")] = v
		}
	}
	remainingRetry := wxbridge.ClaimSourceLimit
	for _, c := range z.claims {
		if z.now.Sub(c.at) >= 24*time.Hour {
			continue
		}
		if c.cursor.started || !z.storedFiles(c.peer) {
			return errNative
		}
		item := nativeClaim{ID: c.id, Peer: c.peer, Name: c.name, At: c.at}
		if standalone && c.retry != nil && z.now.Sub(c.retry.at) < 24*time.Hour {
			if err := z.storeClaimRetry(&item, c.retry, &remainingRetry); err != nil {
				return err
			}
		}
		meta.Claims = append(meta.Claims, item)
	}
	var sent []wxbridge.NativeSent
	if d := z.outputs; d != nil && d.started {
		for _, r := range d.poller.Ledger() {
			sent = append(sent, wxbridge.NativeSent{Name: r.Name, Size: r.Size, MTimeNS: r.ModifiedNS, SHA256: r.SHA256})
		}
	}
	// A missing baseline initializes the poller from the current directory.
	// Keep even an empty ledger so fresh results are still eligible.
	if len(meta.Finals) > 0 || z.outputs != nil && z.outputs.started {
		if d := z.outputs; d != nil && !d.started && len(d.entries) > 0 {
			return errNative
		}
		v, e := wxbridge.EncodeNativeSent(sent)
		if e != nil {
			return errNative
		}
		tree[nativeRoot+"sent.json"] = v
	}
	if e := z.storeOutputDirectory(tree, meta, standalone); e != nil {
		return e
	}
	return z.checkResultLedger(meta, sent)
}

func (z *zoneSession) loadNativeFiles(tree wxbridge.BridgeTree, peers []wxbridge.PeerSlot, meta *nativeIndex) error {
	if !z.outbound.RestoreSequence(meta.Sequence) {
		return errNative
	}
	for _, p := range peers {
		if v, ok := tree[peerPath(p, "files.json")]; ok {
			j := new(wxbridge.FileJournal)
			if j.LoadNativeFiles(v) != nil {
				return errNative
			}
			if z.fileJournals == nil {
				z.fileJournals = map[string]*wxbridge.FileJournal{}
			}
			z.fileJournals[p.Name] = j
		}
		if v, ok := tree[peerPath(p, "got.json")]; ok {
			rows, err := wxbridge.DecodeNativeGot(v)
			if err != nil || p.Group && len(rows) > 0 || z.outbound.LoadNativeGot(p.Name, rows) != nil {
				return errNative
			}
			for _, row := range rows {
				if row.T > z.now.Unix() {
					return errNative
				}
			}
		}
	}
	if len(meta.Claims) > 64 {
		return errNative
	}
	seen := map[string]bool{}
	for _, c := range meta.Claims {
		match := claimPattern.FindStringSubmatch(c.ID)
		if match == nil || seen[match[1]] || !z.storedFiles(c.Peer) || !wxbridge.VisibleOutputName(c.Name) ||
			!hostTime(c.At) || c.At.After(z.now) || z.now.Sub(c.At) >= 24*time.Hour {
			return errNative
		}
		seq, err := strconv.ParseUint(match[2], 10, 64)
		if err != nil || seq > meta.Sequence {
			return errNative
		}
		seen[match[1]] = true
		item := claimReceipt{id: c.ID, peer: c.Peer, name: c.Name, fileID: match[1], at: c.At}
		if c.Retry != nil {
			if !z.validClaimRetry(c) {
				return errNative
			}
			item.retry = &zoneOffer{work: z.work, peer: c.Peer, at: c.Retry.At, multi: c.Retry.Multi,
				file: wxbridge.Attachment{Name: c.Name, Data: c.Retry.Bytes}}
		}
		z.claims = append(z.claims, item)
	}
	var sent []wxbridge.NativeSent
	raw, present := tree[nativeRoot+"sent.json"]
	if !present && len(meta.Finals) != 0 {
		return errNative
	}
	if present {
		rows, err := wxbridge.DecodeNativeSent(raw)
		if err != nil || z.outbound.LoadNativeSent(rows) != nil {
			return errNative
		}
		sent = rows
	}
	if e := z.checkResultLedger(meta, sent); e != nil {
		return e
	}
	if e := z.loadOutputDirectory(tree, meta, peers, sent, present); e != nil {
		return e
	}
	return nil
}

func restoreLedger(d *outputDirectory, rows []wxbridge.NativeSent) error {
	var items []orca.SentOutput
	for _, r := range rows {
		items = append(items, orca.SentOutput{FileMeta: orca.FileMeta{Name: r.Name, Size: r.Size, ModifiedNS: r.MTimeNS}, SHA256: r.SHA256})
	}
	if err := d.poller.RestoreLedger(items); err != nil {
		return errNative
	}
	d.started = true
	return nil
}

package main

import (
	"bytes"
	"time"

	"wscompute/wxbridge"
	"wscompute/xfer"
)

// Only migrate files actually bound to a batch or a turn. A turn can
// retain a private copy after sweep has retired the inbox entry.
type nativeReceipt struct {
	Slot     string    `json:"slot"`
	Modified time.Time `json:"modified"`
	Detached bool      `json:"detached,omitempty"`
	Binding  string    `json:"binding"`
}

func (r nativeReceipt) binding(name string, data []byte) string {
	r.Binding = ""
	return digestFile(nativeJSON([]any{name, digestFile(data), r}))
}

func (z *zoneSession) saveReceipt(m *nativeIndex, slot, name string, data []byte, batch bool) error {
	if prior, ok := m.Receipts[name]; ok {
		if prior.Slot != slot || prior.Detached && batch || prior.Binding != prior.binding(name, data) {
			return errNative
		}
		return nil
	}
	r := nativeReceipt{Slot: slot, Detached: true}
	if batch {
		r.Detached, r.Modified = false, z.inboxTimes[name]
		if !hostTime(r.Modified) || r.Modified.After(m.At) {
			return errNative
		}
	} else if z.inbox != nil {
		raw, err := z.inbox.Input(name)
		switch err {
		case nil:
			r.Detached, r.Modified = false, z.inboxTimes[name]
			if !bytes.Equal(raw, data) || !hostTime(r.Modified) || r.Modified.After(m.At) {
				return errNative
			}
		case xfer.ErrNotFound:
		default:
			return errNative
		}
	}
	if m.Receipts == nil {
		m.Version = 2
		m.Receipts = map[string]nativeReceipt{}
	}
	r.Binding = r.binding(name, data)
	m.Receipts[name] = r
	return nil
}

func (z *zoneSession) restoreNativeInputs(tree wxbridge.BridgeTree, m *nativeIndex, staged map[string]string, p wxbridge.PeerSlot, names []string, batch bool) ([]wxbridge.Attachment, error) {
	if len(names) > 5 || len(names) != 0 && z.manager.AuthorizeFiles(z.comm, z.work) != nil {
		return nil, errNative
	}
	files := make([]wxbridge.Attachment, 0, len(names))
	for _, name := range names {
		file := wxbridge.Attachment{Name: name, Data: tree[nativeInput+name]}
		if len(file.Data) == 0 || len(file.Data) > 20<<20 {
			return nil, errNative
		}
		if owner := staged[name]; owner != "" && owner != p.Name {
			return nil, errNative
		}
		r := m.Receipts[name]
		if m.Version == 2 {
			if r.Slot != p.Slot || r.Binding == "" || r.Binding != r.binding(name, file.Data) ||
				r.Detached && (batch || !r.Modified.IsZero()) ||
				!r.Detached && (!hostTime(r.Modified) || r.Modified.After(m.At)) {
				return nil, errNative
			}
		}
		if staged[name] == "" {
			if !r.Detached && (zoneIntake{z, z.zoneRoute}).put(p.Name, file, r.Modified) != "" {
				return nil, errNative
			}
			staged[name] = p.Name
		}
		files = append(files, file)
	}
	return files, nil
}

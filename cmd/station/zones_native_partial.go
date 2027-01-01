package main

import (
	"strings"

	"wscompute/orca"
	"wscompute/wxbridge"
)

// Each native sendq row is an independent message. Keep the remaining
// segments tied to the same file grant across repeated cold imports. The
// marker in their IDs prevents stripping the offline index from turning
// them into unrestricted text. No confirmed body text is retained.
const partialPrefix = "filepart-v1-"

type nativePartial struct {
	Start   int    `json:"start"`
	Count   int    `json:"count"`
	Slot    string `json:"slot"`
	Name    string `json:"name"`
	SHA256  string `json:"sha256"`
	Binding string `json:"binding"`

	tail      string
	uncertain bool
}

// Resolve the attachment from the recorded file ledger. Never look up
// ownership by parsing a human-readable claim prompt.
func (z *zoneSession) partialBinding(tree wxbridge.BridgeTree, m *nativeIndex, p nativePartial, rows []nativeReply) (string, error) {
	if m.Version == 0 || p.Start < 0 || p.Count < 1 || p.Count > orca.ReplyParts || p.Start >= len(rows)-p.Count {
		return "", errNative
	}
	suffix := rows[p.Start : p.Start+p.Count+1]
	first, tail := suffix[0], suffix[p.Count]
	if first.To == "" || first.Target == "" || !z.storedFiles(first.To) || tail.To != first.To || tail.Target != "" || tail.Times != nil || !nativeID.MatchString(tail.ID) {
		return "", errNative
	}
	slot := ""
	for _, peer := range z.wechat.PeerSlots() {
		if !peer.Group && peer.Name == first.To {
			slot = peer.Slot
		}
	}
	if slot == "" || slot != p.Slot {
		return "", errNative
	}
	for i, r := range suffix[:p.Count] {
		if !strings.HasPrefix(r.ID, partialPrefix) || r.Kind != "answer" || r.To != first.To || r.Target != first.Target || i > 0 && r.Times != nil || r.Path != "" || r.Media != "" || strings.TrimSpace(r.Text) == "" {
			return "", errNative
		}
	}
	var file any
	switch tail.Kind {
	case "file":
		stage, ok := m.Stages[tail.ID]
		if !ok || stage.Peer != tail.To || stage.Slot != p.Slot || stage.SHA256 != p.SHA256 || tail.Text != p.Name {
			return "", errNative
		}
		file = stage
	case "output":
		raw, ok := tree[nativeOutputRoot+p.Name]
		if !ok || digestFile(raw) != p.SHA256 || tail.Path != "" || tail.Media != "" {
			return "", errNative
		}
		for _, v := range m.Outputs {
			if v.Name == p.Name && v.Once && v.State == "offered" && len(v.Owners) == 1 && v.Owners[0] == first.To && v.SHA256 == p.SHA256 {
				file = v
			}
		}
		d := wxbridge.FileDecision{Status: "offered", Name: p.Name, Size: len(raw), Reason: "manual"}
		regular := offerText(d, false)
		d.Reason = "confirmation"
		if file == nil || tail.Text != regular && tail.Text != offerText(d, false) && tail.Text != offerText(d, true) {
			return "", errNative
		}
	default:
		return "", errNative
	}
	p.Binding = ""
	return digestFile(nativeJSON([]any{"partial-v1", z.work, z.comm, p, suffix, file})), nil
}

// Recalculate positions after merging the two queues and after each
// confirmed notice. Keep the attachment ID stable even as the span shrinks.
func indexPartialRows(m *nativeIndex, rows []nativeReply, links map[string]*nativePartial) error {
	for i := 0; i < len(rows); i++ {
		p := links[rows[i].ID]
		if p == nil {
			continue
		}
		end := i
		for end < len(rows) && links[rows[end].ID] == p {
			end++
		}
		// Presentation can stage the file before the first text is sent.
		// The file or claim prompt follows the entire remaining text span.
		if end >= len(rows) || rows[end].ID != p.tail || end-i > orca.ReplyParts {
			return errNative
		}
		m.Partials = append(m.Partials, nativePartial{Start: i, Count: end - i, Slot: p.Slot, Name: p.Name, SHA256: p.SHA256})
		i = end
	}
	return nil
}

func (z *zoneSession) sealPartialRows(tree wxbridge.BridgeTree, m *nativeIndex) error {
	if len(m.Partials) == 0 {
		return nil
	}
	rows, err := nativeList[nativeReply](tree[nativeRoot+"sendq.json"], 256)
	if err != nil {
		return err
	}
	for i, p := range m.Partials {
		binding, e := z.partialBinding(tree, m, p, rows)
		if e != nil {
			return e
		}
		m.Partials[i].Binding = binding
	}
	return nil
}

func (z *zoneSession) readPartialRows(tree wxbridge.BridgeTree, m *nativeIndex, rows []nativeReply) (map[string]*nativePartial, error) {
	links := map[string]*nativePartial{}
	end := 0
	for i := range m.Partials {
		p := &m.Partials[i]
		binding, err := z.partialBinding(tree, m, *p, rows)
		if p.Start < end || err != nil || p.Binding != binding {
			return nil, errNative
		}
		end = p.Start + p.Count + 1
		p.tail = rows[end-1].ID
		for _, r := range rows[p.Start:end] {
			links[r.ID] = p
		}
	}
	for _, r := range rows {
		if strings.HasPrefix(r.ID, partialPrefix) && links[r.ID] == nil {
			return nil, errNative
		}
	}
	return links, nil
}

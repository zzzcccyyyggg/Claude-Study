package main

import (
	"bytes"
	"time"

	"wscompute/station"
	"wscompute/wxbridge"
)

// Additional offline metadata lives outside the native directories.
// Original queues refer to files indirectly through a prompt. Preserve the
// actual binding on our exports. Never parse a prompt as a list of paths.
type nativeIndex struct {
	resultFiles   map[string]nativeResultFile   // validated files reserved for a submitted or completed turn
	Version       int                           `json:"version"`
	At            time.Time                     `json:"at"`
	Hashes        map[string]string             `json:"sha256"`
	Tasks         map[string]nativeLinks        `json:"tasks,omitempty"`
	Finals        map[string]nativeFinal        `json:"finals,omitempty"`
	Sequence      uint64                        `json:"file_seq,omitempty"`
	Stages        map[string]nativeStageBinding `json:"stages,omitempty"`
	Outputs       []nativeOutput                `json:"outputs,omitempty"`
	Archives      []nativeArchive               `json:"archives,omitempty"`
	ArchiveSerial uint64                        `json:"archive_serial,omitempty"`
	Partials      []nativePartial               `json:"partial_replies,omitempty"`
	Groups        []groupReplyPart              `json:"group_parts,omitempty"`
	Claims        []nativeClaim                 `json:"claims,omitempty"`
}

type nativeLinks struct {
	Result     *nativeResult `json:"result,omitempty"`
	Slot       string        `json:"slot"`
	Thread     string        `json:"thread"`
	Names      []string      `json:"names,omitempty"`
	CanCompute bool          `json:"can_compute,omitempty"`
	Worktree   string        `json:"worktree,omitempty"`
	Engine     string        `json:"engine,omitempty"`
}

func (links *nativeLinks) storeInputs(z *zoneSession, t *zoneTurn, tree wxbridge.BridgeTree) error {
	if len(t.inputs) > 0 && z.manager.AuthorizeFiles(z.comm, z.work) != nil {
		return errNative
	}
	for _, f := range t.inputs {
		key := nativeInput + f.Name
		if v, ok := tree[key]; ok && !bytes.Equal(v, f.Data) {
			return errNative
		}
		tree[key] = bytes.Clone(f.Data)
		links.Names = append(links.Names, f.Name)
	}
	return nil
}

func newNativeIndex(now time.Time) *nativeIndex {
	return &nativeIndex{Version: 1, At: now, Hashes: map[string]string{}, Tasks: map[string]nativeLinks{}}
}

func (m *nativeIndex) seal(tree wxbridge.BridgeTree) {
	for k, v := range tree {
		m.Hashes[k] = digestFile(v)
	}
	tree["snapshot.json"] = nativeJSON(m)
}

// Checksums detect damage to copied test artifacts. They confer no
// permissions. Apply roster, content and channel checks independently.
func readNativeIndex(tree wxbridge.BridgeTree) (*nativeIndex, error) {
	raw, ok := tree["snapshot.json"]
	if !ok {
		return &nativeIndex{}, nil
	}
	var m nativeIndex
	if station.DecodeStrict(raw, &m) != nil || m.Version != 1 || m.At.IsZero() || m.At.Unix() < 0 || m.At.Year() > 9998 || len(m.Hashes) != len(tree)-1 {
		return nil, errNative
	}
	for k, v := range tree {
		if k != "snapshot.json" && m.Hashes[k] != digestFile(v) {
			return nil, errNative
		}
	}
	return &m, nil
}

func (z *zoneSession) restoreNativeInputs(tree wxbridge.BridgeTree, staged map[string]string, peer string, names []string) ([]wxbridge.Attachment, error) {
	if len(names) > 5 {
		return nil, errNative
	}
	files := make([]wxbridge.Attachment, 0, len(names))
	for _, name := range names {
		file := wxbridge.Attachment{Name: name, Data: tree[nativeInput+name]}
		if len(file.Data) == 0 {
			return nil, errNative
		}
		if owner := staged[name]; owner != "" && owner != peer {
			return nil, errNative
		}
		if staged[name] == "" {
			if (zoneIntake{z, z.zoneRoute}).PutInbound(peer, file) != "" {
				return nil, errNative
			}
			staged[name] = peer
		}
		files = append(files, file)
	}
	return files, nil
}

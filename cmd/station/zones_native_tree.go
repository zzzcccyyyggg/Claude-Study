package main

import (
	"encoding/base64"
	"maps"
	"slices"
	"strings"
)

// Logical workspace paths are data in a pending result's private index.
// They are never archive keys, filesystem arguments, or xfer publications.
// resultBinding covers the job, destinations, sources, bytes and recipient.
type nativePCTree struct {
	Job        string             `json:"job"`
	TopSources []string           `json:"top_sources,omitempty"`
	Files      []nativePCTreeFile `json:"files"`
}

type nativePCTreeFile struct {
	Path   string `json:"path"`
	Source string `json:"source"`
	Data   []byte `json:"bytes"`
}

func (r *nativeResult) storePCTree(t *zoneTurn) error {
	if len(t.treeFiles) == 0 {
		return nil
	}
	if !validPCTreeFiles(t) {
		return errNative
	}
	root := &nativePCTree{Job: t.stationJobID, TopSources: append([]string(nil), t.zipSources...)}
	// Bound the private bytes before encoding. The entire final index
	// still has to fit its ordinary limit, together with all other turns.
	room := 512 << 10
	for _, name := range slices.Sorted(maps.Keys(t.treeFiles)) {
		f := t.treeFiles[name]
		room -= base64.StdEncoding.EncodedLen(len(f.Data))
		if room < 0 {
			return errHistoryCapacity
		}
		root.Files = append(root.Files, nativePCTreeFile{name, f.Source, slices.Clone(f.Data)})
	}
	r.Tree = root
	return nil
}

// Only the pending handoff accepts a tree. The same ZIP member can be
// selected both for private use and delivery. Check its summary, contents
// and paths with validPCTreeFiles once both sets of files are available.
func (z *zoneSession) validHandoffSummary(r nativeResult) bool {
	tree := r.Tree
	if tree == nil {
		return r.validSummary()
	}
	if z.legacyV27 || !r.validHeader() || r.Task != "ZIP解包" || r.Source != "" || !slotJobID.MatchString(tree.Job) ||
		len(tree.Files) == 0 || len(tree.Files)+len(r.Files) > maxPCMembers || len(tree.TopSources) != len(r.Files) ||
		len(r.Files) == 0 && (r.Batch || tree.TopSources != nil) || len(r.Files) > 1 && !r.Batch {
		return false
	}
	// A private copy may share a source with a delivered file, but two
	// deliveries cannot be created from the same station selection.
	for i, src := range tree.TopSources {
		for _, prev := range tree.TopSources[:i] {
			if strings.EqualFold(src, prev) {
				return false
			}
		}
	}
	for i := 1; i < len(tree.Files); i++ {
		if tree.Files[i-1].Path >= tree.Files[i].Path {
			return false
		}
	}
	return true
}

// The station's job id is provenance only. A plain import has no running
// worker and cannot request another member, including after another restart.
func (tree *nativePCTree) restore(t *zoneTurn) bool {
	t.treeDetached = true
	t.stationJobID = tree.Job
	t.zipSources = slices.Clone(tree.TopSources)
	t.treeFiles = make(map[string]pcTreeFile, len(tree.Files))
	for _, f := range tree.Files {
		t.treeFiles[f.Path] = pcTreeFile{Source: f.Source, Data: slices.Clone(f.Data)}
	}
	return validPCTreeFiles(t)
}

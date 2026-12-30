package main

import (
	"context"
	"path"
	"strings"

	"wscompute/wxbridge"
)

// Selections are private to an unfinished ZIP extraction. Bind the full
// station path separately from the flat delivery name. The former can be
// reused by a different job, the latter is the only key available to /取.
func (z *zoneSession) canSelectZIP(t *zoneTurn, sources []string, alias string) bool {
	if t.decision != nil || t.presented || t.treeDetached || len(sources) == 0 || len(t.zipSources)+len(t.treeFiles)+len(sources) > maxPCMembers {
		return false
	}
	for _, src := range sources {
		name := path.Base(src)
		if alias != "" {
			name = alias
		}
		if pcTreeShadows(t.treeFiles, name) {
			return false
		}
	}
	if t.output == nil {
		return len(t.zipSources) == 0
	}
	if z.legacyV26 || t.member != "" || t.channel == nil || len(t.output.Data) != 0 ||
		len(t.zipSources) != max(1, len(t.members)) {
		return false
	}
	// A full history reconstructs these bindings from successful gets.
	// A plain import has no live station directory and cannot add files.
	for _, src := range sources {
		name := path.Base(src)
		if alias != "" {
			name = alias
		}
		for i, seen := range t.zipSources {
			prior := t.output.Name
			if t.members != nil {
				prior = t.members[i].item.Name
			}
			if strings.EqualFold(src, seen) || strings.EqualFold(name, prior) {
				return false
			}
		}
	}
	return true
}

// Keep the old channel intact until every byte in the new combined set
// has passed verification. Only new downloads are charged to this event
// and included in the station receipt. No old source is requested again.
func (z *zoneSession) publishZIPSelection(ctx context.Context, t *zoneTurn, added []*labFile, sources []string) error {
	if len(added) == 0 || len(added) != len(sources) || ctx.Err() != nil {
		return errNoTurn
	}
	if t.output == nil {
		if !z.pcMemberSpace(t, added) || z.publishPCMembers(ctx, t, added) != nil {
			return errNoTurn
		}
	} else {
		tree := wxbridge.BridgeTree{}
		prior := nativeResult{}
		if z.copyResultFiles(tree, t, &prior) != nil || len(prior.Files) != len(t.zipSources) {
			return errNoTurn
		}
		files := make([]*labFile, 0, len(prior.Files)+len(added))
		for _, p := range prior.Files {
			files = append(files, &labFile{Name: p.Name, Data: tree[nativeOutputRoot+p.Name]})
		}
		files = append(files, added...)
		if !z.pcMemberSpace(t, files) || z.publishPCSeries(ctx, t, files, prior.Files) != nil {
			return errNoTurn
		}
	}
	t.zipSources = append(t.zipSources, sources...)
	return nil
}

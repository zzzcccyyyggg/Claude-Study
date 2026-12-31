package main

import (
	"context"
	"errors"
	"path"
	"reflect"
	"strings"
	"unicode"
	"unicode/utf8"

	"wscompute/gate"
	"wscompute/station"
	"wscompute/wxbridge"
)

// The client walks directories breadth first. Count empty directories too,
// independently of the number of files that can be selected in a turn.
const maxPCTreeDirs = 2048

type pcTreeEntry struct {
	Path string `json:"path"`
	Size int64  `json:"size"` // -1 for a skipped special file or missing size
}

func pcTreeSegment(name string) bool {
	return station.ValidSharedName(name) && !station.InternalLeaf(name) &&
		strings.TrimSpace(name) == name && wxbridge.VisibleOutputName(name) &&
		!strings.ContainsAny(name, "%\ufffd") &&
		strings.IndexFunc(name, func(r rune) bool { return unicode.In(r, unicode.Cf, unicode.Co) }) < 0 &&
		!wxbridge.RedactSensitive(name)
}

// Destinations are logical paths within the assistant's isolated work area.
// Only the exact outbox subtree may be written below the reserved data root.
func pcTreeTarget(s string, dir bool) bool {
	if s == "" || s == "." || len(s) > 1024 || !utf8.ValidString(s) {
		return false
	}
	if dir {
		s = strings.TrimSuffix(s, "/")
	}
	root, _, _ := strings.Cut(s, "/")
	if strings.EqualFold(root, "data") && !strings.HasPrefix(s, pcOutDir) {
		return dir && s == strings.TrimSuffix(pcOutDir, "/")
	}
	if root == "~" || strings.Count(s, "/") >= 32 {
		return false
	}
	for part := range strings.SplitSeq(s, "/") {
		if !pcTreeSegment(part) {
			return false
		}
	}
	return !wxbridge.RedactSensitive(s)
}

// validPCTreePath checks a canonical destination file, not a directory.
// File contents and eligibility for delivery are checked separately.
func validPCTreePath(s string) bool {
	return pcTreeTarget(s, false)
}

func pcTreeSourceJob(s string) string {
	clean, err := station.CleanRel(s)
	if err != nil || clean != s {
		return ""
	}
	suffix, ok := strings.CutPrefix(s, "成果/unpacked-")
	job, sub, nested := strings.Cut(suffix, "/")
	if !ok || !slotJobID.MatchString(job) {
		return ""
	}
	if nested {
		for part := range strings.SplitSeq(sub, "/") {
			if !pcTreeSegment(part) {
				return ""
			}
		}
	}
	return job
}

// Preserve the final slash on a destination. It means "place the source
// directory inside this directory", as distinct from using it as the root.
func parsePCTree(c pcCommand, rest []string) (pcCommand, error) {
	if len(rest) == 0 || len(rest) > maxPCMembers+1 {
		return pcCommand{}, errNoTurn
	}
	dest := ""
	if len(rest) > 1 {
		dest = rest[len(rest)-1]
		if dest == "" {
			return pcCommand{}, errNoTurn
		}
		for strings.HasPrefix(dest, "./") {
			dest = dest[2:]
		}
		rest = rest[:len(rest)-1]
	}
	for _, src := range rest {
		c.Params = append(c.Params, strings.TrimRight(pcRemoteName(src), "/"))
	}
	c.Params = append(c.Params, dest)
	if !validPCTreeArgs(c.Params) {
		return pcCommand{}, errNoTurn
	}
	return c, nil
}

func validPCTreeArgs(params []string) bool {
	if len(params) < 2 || len(params) > maxPCMembers+1 {
		return false
	}
	n := len(params) - 1
	dest := params[n]
	if dest == "" && n != 1 || dest != "" && !pcTreeTarget(dest, true) {
		return false
	}
	var job string
	for i, src := range params[:n] {
		id := pcTreeSourceJob(src)
		if id == "" || i != 0 && id != job {
			return false
		}
		job = id
		for _, prior := range params[:i] {
			// Multiple sources always land inside one existing directory.
			if strings.EqualFold(path.Base(prior), path.Base(src)) || pcZIPKey(path.Base(prior)) == pcZIPKey(path.Base(src)) {
				return false
			}
		}
	}
	return true
}

func validPCTreeRequest(q zoneInput) bool {
	return pcTreeMode(q.Mode) && q.Slot >= 0 && q.Slot <= 3 && collectionLabel(q.ID) &&
		validTreeEvents(q.TreeEvents) &&
		reflect.DeepEqual(q, zoneInput{Op: "pc-get", ID: q.ID, Slot: q.Slot, Mode: q.Mode, Params: q.Params, TreeEvents: q.TreeEvents}) &&
		validPCTreeArgs(q.Params)
}

func (s *localSlot) readPCTreeFolder(ctx context.Context, f stationFolder, q pcFolderRequest) (*pcFolderReply, error) {
	if f.job == "" || f.job != q.Job || f.request != q.Request || f.imageBatch ||
		f.tree != "成果/unpacked-"+q.Job || pcTreeSourceJob(q.Path) != q.Job {
		return nil, errNoTurn
	}
	var page station.LsReply
	if err := s.nativeRequest(ctx, &labTask{}, "ls", station.PathReq{Path: q.Path}, &page); err != nil {
		if gate.IsLocalDisconnect(err) {
			return nil, err
		}
		return nil, errNoTurn
	}
	if !validPCTreePage(q.Path, &page) && !pcTreeRegularFile(q.Path, &page) {
		return nil, errNoTurn
	}
	return &pcFolderReply{List: &page}, nil
}

// Validate on the worker and again when a page crosses the relay. Never
// normalize a supplied name by joining it to another component first.
func validPCTreePage(dir string, page *station.LsReply) bool {
	if page == nil || !page.Dir || page.Truncated || page.Path != dir || page.Entries == nil ||
		len(page.Entries) > station.ListLimit {
		return false
	}
	upper, lower := make(map[string]bool), make(map[string]bool)
	for _, e := range page.Entries {
		if !pcTreeSegment(e.Name) || e.Size < 0 ||
			len(dir)+1+len(e.Name) > 1024 || strings.Count(dir, "/") >= 31 {
			return false
		}
		a, b := pcZIPKey(e.Name), strings.ToLower(e.Name)
		if upper[a] || lower[b] {
			return false
		}
		upper[a], lower[b] = true, true
	}
	return true
}

func (s *localSlot) walkPCTree(ctx context.Context, t *zoneTurn, src string) ([]pcTreeEntry, error) {
	if s == nil || t == nil || t.treeDetached || t.id == "" || t.stationTask != "ZIP解包" ||
		t.stationJobID == "" || pcTreeSourceJob(src) != t.stationJobID {
		return nil, errNoTurn
	}
	return walkPCPages(ctx, src, func(dir string) (*station.LsReply, error) {
		result, err := s.readPCFolder(ctx, pcFolderRequest{"pc-tree-ls", t.stationJobID, t.id, dir})
		if gate.IsLocalDisconnect(err) {
			return nil, err
		}
		if err != nil || result == nil {
			return nil, errNoTurn
		}
		return result.List, nil
	})
}

func walkPCPages(ctx context.Context, src string, list func(string) (*station.LsReply, error)) ([]pcTreeEntry, error) {
	dirs := []string{src}
	files := []pcTreeEntry{}
	for i := 0; i < len(dirs); i++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		dir := dirs[i]
		page, err := list(dir)
		if gate.IsLocalDisconnect(err) {
			return nil, err
		}
		if i == 0 && err == nil && pcTreeRegularFile(dir, page) {
			return nil, errTreeFile
		}
		if err != nil || !validPCTreePage(dir, page) || ctx.Err() != nil {
			return nil, errNoTurn
		}
		for _, e := range page.Entries {
			full := dir + "/" + e.Name
			if e.Dir && !e.Other {
				if len(dirs) >= maxPCTreeDirs {
					return nil, errNoTurn
				}
				dirs = append(dirs, full)
				continue
			}
			if len(files) >= maxPCMembers {
				return nil, errNoTurn
			}
			size := e.Size
			// Entry.Size uses omitempty. For a zero byte regular file the
			// original client observes an absent size and skips the entry.
			if e.Other || size == 0 {
				size = -1
			}
			files = append(files, pcTreeEntry{Path: full[len(src)+1:], Size: size})
		}
	}
	return files, nil
}

var errTreeFile = errors.New("file requested as directory")

func pcTreeRegularFile(dir string, p *station.LsReply) bool {
	if p == nil || p.Path != dir || p.Dir || p.Truncated || len(p.Entries) != 1 {
		return false
	}
	e := p.Entries[0]
	return e.Name == path.Base(dir) && !e.Dir && !e.Other && e.Size >= 0 && pcTreeSegment(e.Name)
}

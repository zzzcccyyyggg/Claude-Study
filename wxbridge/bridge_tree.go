package wxbridge

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

// BridgeTree is a bounded transfer directory. The caller supplies it
// explicitly. Never walk a login home or infer a path from an environment.
type BridgeTree map[string][]byte

const bridgeTreeLimit = 3 << 20
const controlFile = "control/contacts.json"

var peerFolder = regexp.MustCompile(`^g?[1-9][0-9]{0,19}$`)

func treeEntry(dir, leaf string, folder bool) bool {
	if !utf8.ValidString(leaf) || leaf == "." || leaf == ".." || !filepath.IsLocal(leaf) || strings.ContainsAny(leaf, "/\\:\x00") || len(leaf) > 255 || strings.TrimRight(leaf, " .") != leaf || storeDevice.MatchString(leaf) {
		return false
	}
	if folder {
		switch dir {
		case ".":
			return leaf == "control" || leaf == ".wxbridge" || leaf == "data"
		case "data":
			return leaf == "transfer"
		case "data/transfer":
			return leaf == "in"
		case ".wxbridge/peers":
			return peerFolder.MatchString(leaf)
		case ".wxbridge":
			return leaf == "peers" || leaf == "queue"
		default:
			return path.Dir(dir) == ".wxbridge/peers" && leaf == "queue"
		}
	}
	switch dir {
	case ".":
		return leaf == "snapshot.json"
	case "control":
		return leaf == "contacts.json"
	case "data/transfer/in":
		return !strings.HasPrefix(leaf, ".") && !strings.ContainsAny(leaf, "<>|\"?*")
	case ".wxbridge":
		switch leaf {
		case "config.json", "peers.json", "group-slots.json", "pause", "modeseq.json", "layout.json", "status.json", "sendq.json":
			return true
		}
	}
	if path.Base(dir) == "queue" {
		return leaf == "claude.json" || leaf == "codex.json"
	}
	if dir == ".wxbridge" || path.Dir(dir) == ".wxbridge/peers" {
		switch leaf {
		case "route.json", "bubbles.json", "batch.json", "pending.json", "inflight.json":
			return true
		}
	}
	return false
}

// ReadBridgeTree rejects unrecognized files, links and duplicate aliases.
// Only full regular files owned by the operator may supply state.
func ReadBridgeTree(dir string) (BridgeTree, error) {
	root, e := walkStoreDir(dir, false)
	if e != nil {
		return nil, ErrStoreUnsafe
	}
	defer root.Close()
	tree := BridgeTree{}
	left, count := int64(bridgeTreeLimit), 256
	var visit func(*os.Root, string) error
	visit = func(r *os.Root, rel string) error {
		d, e := r.Open(".")
		if e != nil {
			return e
		}
		defer d.Close()
		if err := storePrivateDir(d, false); err != nil {
			return err
		}
		names, e := d.Readdirnames(count + 1)
		if e != nil && e != io.EOF {
			return e
		}
		count -= len(names)
		if count < 0 {
			return ErrStoreLimit
		}
		for i, name := range names {
			for _, prev := range names[:i] {
				if strings.EqualFold(prev, name) {
					return ErrStoreUnsafe
				}
			}
			st, e := r.Lstat(name)
			if e != nil || storeLink(st) || !treeEntry(rel, name, st.IsDir()) {
				return ErrStoreUnsafe
			}
			key := path.Join(rel, name)
			if st.IsDir() {
				child, e := walkStoreStep(r, name, false)
				if e != nil {
					return e
				}
				e = visit(child, key)
				child.Close()
				if e != nil {
					return e
				}
				continue
			}
			limit := left
			if !strings.HasPrefix(key, "data/") {
				limit = min(limit, 512<<10)
			}
			contents, e := (&Store{root: r}).contents(name, limit)
			if e != nil {
				return e
			}
			tree[key] = contents
			left -= int64(len(contents))
		}
		return nil
	}
	if visit(root, ".") != nil || len(tree[controlFile]) == 0 {
		return nil, ErrStoreUnsafe
	}
	return tree, nil
}

// Require an existing parent. Mkdir reserves the destination without ever
// opening, deleting, or replacing an existing directory owned by the user.
func freshBridgeDir(dir string) (*os.Root, error) {
	if !utf8.ValidString(dir) || dir == "" || strings.HasPrefix(filepath.ToSlash(dir), "//") || filepath.VolumeName(dir) != "" && !filepath.IsAbs(dir) {
		return nil, ErrStoreUnsafe
	}
	for _, part := range strings.Split(filepath.ToSlash(dir), "/") {
		if part == ".." {
			return nil, ErrStoreUnsafe
		}
	}
	abs, e := filepath.Abs(dir)
	if e != nil {
		return nil, ErrStoreUnsafe
	}
	parent, leaf := filepath.Dir(abs), filepath.Base(abs)
	if !filepath.IsLocal(leaf) || strings.ContainsAny(leaf, ":/\\") || leaf == "." || leaf == ".." {
		return nil, ErrStoreUnsafe
	}
	root, e := walkStoreDir(parent, false)
	if e != nil {
		return nil, ErrStoreUnsafe
	}
	defer root.Close()
	if e = root.Mkdir(leaf, 0700); e != nil {
		return nil, ErrStoreUnsafe
	}
	return walkStoreStep(root, leaf, false)
}

// WriteNew writes the control file last. Until then this directory cannot
// be read as a complete transfer. The same filename is never overwritten.
func (tree BridgeTree) WriteNew(dir string) error {
	if len(tree[controlFile]) == 0 || len(tree) > 200 {
		return ErrStoreUnsafe
	}
	left := bridgeTreeLimit
	keys := []string{}
	for key, raw := range tree {
		if !fs.ValidPath(key) || !treeEntry(path.Dir(key), path.Base(key), false) {
			return ErrStoreUnsafe
		}
		for p := path.Dir(key); p != "."; p = path.Dir(p) {
			if !treeEntry(path.Dir(p), path.Base(p), true) {
				return ErrStoreUnsafe
			}
		}
		for _, old := range keys {
			if strings.EqualFold(key, old) {
				return ErrStoreUnsafe
			}
		}
		left -= len(raw)
		if left < 0 || !strings.HasPrefix(key, "data/") && len(raw) > 512<<10 {
			return ErrStoreLimit
		}
		if key != controlFile {
			keys = append(keys, key)
		}
	}
	slices.Sort(keys)
	root, e := freshBridgeDir(dir)
	if e != nil {
		return e
	}
	defer root.Close()
	write := func(key string) error {
		r := root
		for _, folder := range strings.Split(path.Dir(key), "/") {
			child, e := stepStoreDir(r, folder)
			if e != nil {
				return e
			}
			defer child.Close()
			r = child
		}
		if err := (&Store{root: r}).create(path.Base(key), tree[key]); err != nil {
			return err
		}
		return storeSyncDir(r)
	}
	for _, key := range append(keys, controlFile) {
		if e = write(key); e != nil {
			return ErrStoreUnsafe
		}
	}
	return storeSyncDir(root)
}

// OpenTransferStore keeps the existing writer lock rules. Exports require
// the marker of an existing store, imports always create a fresh directory.
func OpenTransferStore(dir string, fresh bool) (*Store, error) {
	var root *os.Root
	var e error
	if fresh {
		root, e = freshBridgeDir(dir)
	} else {
		root, e = walkStoreDir(dir, false)
	}
	if e != nil {
		return nil, ErrStoreUnsafe
	}
	s := &Store{root: root}
	if !fresh {
		if info, err := root.Lstat(storeMarker); err != nil || storeLink(info) || !info.Mode().IsRegular() {
			s.Close()
			return nil, ErrStoreUnsafe
		}
	}
	if e = s.prepare(); e != nil || s.Created() != fresh {
		s.Close()
		if errors.Is(e, ErrStoreBusy) {
			return nil, ErrStoreBusy
		}
		return nil, ErrStoreUnsafe
	}
	return s, nil
}

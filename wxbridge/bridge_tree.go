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

	"wscompute/orca"
)

// BridgeTree is a bounded transfer directory. The caller supplies it
// explicitly. Never walk a login home or infer a path from an environment.
type BridgeTree map[string][]byte

const bridgeTreeLimit = 3 << 20
const controlFile = "control/contacts.json"

var peerFolder = regexp.MustCompile(`^g?[1-9][0-9]{0,19}$`)

// Full replies belong to the peer's own outbox. Never treat the
// redaction or failed-delivery directories as ordinary transferable data.
var replyFileName = regexp.MustCompile(`^[0-9]{8}-[0-9]{6}-(?:[a-zA-Z0-9_.-]{1,64}-)?[A-Za-z0-9]{1,16}\.txt$`)

func IsReplyArchive(key string) bool {
	dir := path.Dir(key)
	base := path.Dir(dir)
	return key == path.Clean(key) && path.Base(dir) == "outbox" &&
		(base == ".wxbridge" || path.Dir(base) == ".wxbridge/peers" && peerFolder.MatchString(path.Base(base))) &&
		replyFileName.MatchString(path.Base(key))
}

func treeEntry(dir, leaf string, folder bool) bool {
	if !validTreeLeaf(leaf) {
		return false
	}
	if folder {
		switch dir {
		case ".":
			return leaf == "control" || leaf == ".wxbridge" || leaf == "data"
		case "data":
			return leaf == "transfer"
		case "data/transfer":
			return leaf == "in" || leaf == "out"
		case ".wxbridge/peers":
			return peerFolder.MatchString(leaf)
		case ".wxbridge":
			return leaf == "peers" || leaf == "queue" || leaf == "xfer" || leaf == "outbox"
		case ".wxbridge/xfer":
			return leaf == "out"
		case ".wxbridge/xfer/out":
			return stageFolder.MatchString(leaf)
		default:
			return path.Dir(dir) == ".wxbridge/peers" && (leaf == "queue" || leaf == "outbox")
		}
	}
	switch dir {
	case ".":
		return leaf == "snapshot.json"
	case "control":
		return leaf == "contacts.json"
	case "data/transfer/in", "data/transfer/out":
		return !strings.HasPrefix(leaf, ".") && !strings.ContainsAny(leaf, "<>|\"?*")
	case ".wxbridge":
		switch leaf {
		case "config.json", "peers.json", "group-slots.json", "pause", "modeseq.json", "layout.json", "status.json", "sendq.json", "sent.json":
			return true
		}
	}
	if path.Base(dir) == "outbox" {
		return IsReplyArchive(path.Join(dir, leaf))
	}
	if path.Dir(dir) == ".wxbridge/xfer/out" {
		return stageFolder.MatchString(path.Base(dir)) && nativeSafeName(leaf)
	}
	if path.Base(dir) == "queue" {
		if dir == ".wxbridge/queue" {
			// Only the original private slot can have a custom target
			// table. The importer also checks the exact configured keys.
			name, ok := strings.CutSuffix(leaf, ".json")
			return ok && orca.ValidChatName(name)
		}
		return leaf == "claude.json" || leaf == "codex.json"
	}
	if dir == ".wxbridge" || path.Dir(dir) == ".wxbridge/peers" {
		switch leaf {
		case "route.json", "bubbles.json", "batch.json", "pending.json", "inflight.json", "got.json", "files.json", "turns.json", "agents.json":
			return true
		}
	}
	return false
}

// ReadBridgeTree rejects unrecognized files, links and duplicate aliases.
// Only full regular files owned by the operator may supply state.
func ReadBridgeTree(dir string) (BridgeTree, error) {
	return bridgeLayout.read(dir)
}

func validTreeLeaf(leaf string) bool {
	return utf8.ValidString(leaf) && leaf != "." && leaf != ".." && filepath.IsLocal(leaf) && !strings.ContainsAny(leaf, "/\\:\x00") && len(leaf) <= 255 && strings.TrimRight(leaf, " .") == leaf && !storeDevice.MatchString(leaf)
}

type treeLayout struct {
	marker                string
	total, files, entries int
	accept                func(dir, leaf string, folder bool) bool
	limit                 func(string) int
}

var bridgeLayout = treeLayout{controlFile, bridgeTreeLimit, 200, 256, treeEntry, func(key string) int {
	if key == "snapshot.json" {
		return bridgeIndexLimit
	}
	if strings.HasPrefix(key, "data/") || strings.HasPrefix(key, nativeStagePrefix) {
		return bridgeTreeLimit
	}
	return 512 << 10
}}

func (layout treeLayout) read(dir string) (BridgeTree, error) {
	root, e := walkStoreDir(dir, false)
	if e != nil {
		return nil, ErrStoreUnsafe
	}
	defer root.Close()
	tree := BridgeTree{}
	budget, count := layout.budget(), layout.entries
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
			if e != nil || storeLink(st) || !layout.accept(rel, name, st.IsDir()) {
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
			contents, e := (&Store{root: r}).contents(name, int64(budget.readLimit(key)))
			if e != nil {
				return e
			}
			if !budget.add(key, len(contents)) {
				return ErrStoreLimit
			}
			tree[key] = contents
		}
		return nil
	}
	if visit(root, ".") != nil || layout.validate(tree) != nil {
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
	return bridgeLayout.write(dir, tree)
}

func (layout treeLayout) validate(tree BridgeTree) error {
	return layout.validateRecorded(tree, false)
}

func (layout treeLayout) validateRecorded(tree BridgeTree, legacy bool) error {
	if len(tree[layout.marker]) == 0 || len(tree) > layout.files {
		return ErrStoreUnsafe
	}
	budget := layout.budget()
	dirs := map[string]bool{}
	keys := []string{}
	for key, raw := range tree {
		if len(key) > 512 || !fs.ValidPath(key) || !layout.accept(path.Dir(key), path.Base(key), false) {
			return ErrStoreUnsafe
		}
		for p := path.Dir(key); p != "."; p = path.Dir(p) {
			dirs[p] = true
			if !layout.accept(path.Dir(p), path.Base(p), true) {
				return ErrStoreUnsafe
			}
		}
		for _, old := range keys {
			if strings.EqualFold(key, old) {
				return ErrStoreUnsafe
			}
		}
		if !budget.add(key, len(raw)) || len(dirs)+len(tree) > layout.entries {
			return ErrStoreLimit
		}
		if key != layout.marker {
			keys = append(keys, key)
		}
	}
	return validateOutfileTrees(tree, layout.marker == HostStateFile, legacy)
}

func (layout treeLayout) write(dir string, tree BridgeTree) error {
	if e := layout.validate(tree); e != nil {
		return e
	}
	keys := make([]string, 0, len(tree)-1)
	for key := range tree {
		if key != layout.marker {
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
	for _, key := range append(keys, layout.marker) {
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

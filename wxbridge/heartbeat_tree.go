package wxbridge

import (
	"encoding/json"
	"os"
)

// HeartbeatTree is launcher-owned. Readers may attach to an existing
// synthetic home tree. Publication always reserves a fresh directory, never
// a set of real accounts or a directory imported from an earlier session.
type HeartbeatTree struct {
	root     *os.Root
	dir      string
	writable bool
}

func OpenHeartbeatTree(dir string, publish bool) (*HeartbeatTree, error) {
	var root *os.Root
	var err error
	if publish {
		root, err = freshBridgeDir(dir)
	} else {
		root, err = walkStoreDir(dir, false)
	}
	if err != nil {
		return nil, ErrStoreUnsafe
	}
	return &HeartbeatTree{root: root, dir: dir, writable: publish}, nil
}

func (t *HeartbeatTree) Close() error { return t.root.Close() }

// Check the identity of the launch directory on each observation. The
// actual reader also walks the path without following any symlinks.
func (t *HeartbeatTree) Current() bool {
	root, err := walkStoreDir(t.dir, false)
	if err != nil {
		return false
	}
	defer root.Close()
	a, ea := root.Stat(".")
	b, eb := t.root.Stat(".")
	return ea == nil && eb == nil && os.SameFile(a, b)
}

// Publish receives only the anonymous status envelope produced by the
// loop. The two fixed leaves are intentionally independent of the event
// recorder and of any user-supplied display names.
func (t *HeartbeatTree) Publish(user string, raw json.RawMessage) error {
	if !t.writable || !homeFolder.MatchString(user) || !validStoreKey(user) ||
		len(raw) > 4096 || !json.Valid(raw) || !t.Current() {
		return ErrStoreUnsafe
	}
	home, err := stepStoreDir(t.root, user)
	if err != nil {
		return ErrStoreUnsafe
	}
	defer home.Close()
	area, err := stepStoreDir(home, ".wxbridge")
	if err != nil {
		return ErrStoreUnsafe
	}
	defer area.Close()
	s := Store{root: area, tmp: ".status.json.tmp"}
	if err = s.replace("status.json", raw); err != nil {
		return ErrStoreUnsafe
	}
	return nil
}

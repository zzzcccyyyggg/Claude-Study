package wxbridge

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"sync"

	"wscompute/workspace"
)

// ModeTree owns one new offline deployment root. Only the management request
// lives under etc. The bridge owns the pause marker, receipt and heartbeat in
// the selected communication user's home. All four leaves have fixed names.
type ModeTree struct {
	mu    sync.Mutex
	root  *os.Root
	homes *HeartbeatTree
}

func OpenModeTree(dir string) (*ModeTree, error) {
	root, err := freshBridgeDir(dir)
	if err != nil {
		return nil, ErrStoreUnsafe
	}
	home, err := stepStoreDir(root, "home")
	if err != nil {
		root.Close()
		return nil, ErrStoreUnsafe
	}
	t := &ModeTree{root: root, homes: &HeartbeatTree{root: home, dir: filepath.Join(dir, "home"), writable: true}}
	if !t.current() {
		t.Close()
		return nil, ErrStoreUnsafe
	}
	return t, nil
}

func (t *ModeTree) Close() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.root == nil {
		return nil
	}
	err := errors.Join(t.homes.Close(), t.root.Close())
	t.root = nil
	return err
}

func (t *ModeTree) Current() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.current()
}

func (t *ModeTree) current() bool {
	if t.root == nil || !t.homes.Current() {
		return false
	}
	// The pinned deployment root must still parent the original home tree.
	a, ea := t.root.Lstat("home")
	b, eb := t.homes.root.Stat(".")
	return ea == nil && eb == nil && a.IsDir() && !storeLink(a) && os.SameFile(a, b)
}

// Walk one segment at a time, with each child handle validated before use.
// A query never creates missing directories.
func modeDirectory(root *os.Root, create bool, parts ...string) (*os.Root, error) {
	dir := root
	for _, name := range parts {
		next, err := walkStoreStep(dir, name, create)
		if dir != root {
			dir.Close()
		}
		if err != nil {
			if !create && errors.Is(err, os.ErrNotExist) {
				return nil, os.ErrNotExist
			}
			return nil, ErrStoreUnsafe
		}
		dir = next
	}
	return dir, nil
}

func (t *ModeTree) control(id string, create bool) (*os.Root, error) {
	if !workspaceFolder.MatchString(id) || !t.current() {
		return nil, ErrStoreUnsafe
	}
	return modeDirectory(t.root, create, "etc", "workspace-mgr", "wxbridge", id)
}

func (t *ModeTree) bridgeArea(user string, create bool) (*os.Root, error) {
	if !validStoreKey(user) || !workspace.ValidHomeName(user) || !t.current() {
		return nil, ErrStoreUnsafe
	}
	return modeDirectory(t.homes.root, create, user, ".wxbridge")
}

func (t *ModeTree) Request(id, mode string, seq int64) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	raw, err := workspace.NativeMode(mode, seq)
	if err != nil {
		return ErrStoreUnsafe
	}
	dir, err := t.control(id, true)
	if err != nil {
		return err
	}
	defer dir.Close()
	return (&Store{root: dir, tmp: ".mode.json.tmp"}).replace("mode.json", raw)
}

// Decode exact member names. Booleans, floats and quoted numbers are not
// sequence numbers. A missing or malformed receipt leaves the request pending.
func readModeDocument(dir *os.Root, leaf string) (map[string]json.RawMessage, int64, bool) {
	raw, err := (&Store{root: dir}).contents(leaf, workspace.BridgeStatusLimit)
	if err != nil {
		return nil, 0, false
	}
	fields := workspace.DecodeHomeObject(raw)
	var seq *int64
	if json.Unmarshal(fields["seq"], &seq) != nil || seq == nil || *seq < 0 {
		return nil, 0, false
	}
	return fields, *seq, true
}

func (t *ModeTree) ReadRequest(id string) (mode string, seq int64, ok bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	dir, err := t.control(id, false)
	if err != nil {
		return "", 0, false
	}
	defer dir.Close()
	return readModeRequest(dir)
}

func readModeRequest(dir *os.Root) (mode string, seq int64, ok bool) {
	fields, seq, ok := readModeDocument(dir, "mode.json")
	if !ok || json.Unmarshal(fields["mode"], &mode) != nil || mode != "manual" && mode != "auto" {
		return "", 0, false
	}
	return mode, seq, true
}

// Check before unlinking. Even a private tree may contain an unexpected
// link, directory, pipe or file shared with another area.
func modePresent(dir *os.Root, name string, flags int) (bool, error) {
	f, err := (&Store{root: dir}).regular(name, flags)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, ErrStoreUnsafe
	}
	return true, f.Close()
}

// Pause distinguishes an absent flag from a failed observation. Callers
// changing a live mode can preserve their previous value on error.
func (t *ModeTree) Pause(user string) (bool, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	dir, err := t.bridgeArea(user, false)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer dir.Close()
	return modePresent(dir, "pause", os.O_RDONLY)
}

func (t *ModeTree) SetPause(user string, manual bool) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	dir, err := t.bridgeArea(user, true)
	if err != nil {
		return err
	}
	defer dir.Close()
	flags := os.O_RDONLY
	if manual {
		flags = os.O_WRONLY
	}
	present, err := modePresent(dir, "pause", flags)
	if err != nil || present == manual {
		return err
	}
	if manual {
		// The original touch preserves existing contents. Create exclusively
		// so a competing writer cannot be truncated.
		err = (&Store{root: dir}).create("pause", nil)
	} else {
		err = dir.Remove("pause")
	}
	if err != nil {
		return err
	}
	return storeSyncDir(dir)
}

func (t *ModeTree) SaveSequence(user string, seq int64) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if seq < 0 {
		return ErrStoreUnsafe
	}
	dir, err := t.bridgeArea(user, true)
	if err != nil {
		return err
	}
	defer dir.Close()
	return (&Store{root: dir, tmp: ".modeseq.json.tmp"}).replace("modeseq.json", modeReceipt(seq))
}

func modeReceipt(seq int64) []byte {
	// Store.save uses a one-space indent and no trailing line break.
	return []byte("{\n \"seq\": " + strconv.FormatInt(seq, 10) + "\n}")
}

func (t *ModeTree) State(user string) (manual bool, seq int64, have bool, err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	dir, err := t.bridgeArea(user, false)
	if errors.Is(err, os.ErrNotExist) {
		return false, 0, false, nil
	}
	if err != nil {
		return false, 0, false, err
	}
	defer dir.Close()
	// A failed receipt must not undo a successful pause. Treat individual
	// unreadable leaves as absent; the corresponding write reports failure.
	manual, _ = modePresent(dir, "pause", os.O_RDONLY)
	_, seq, have = readModeDocument(dir, "modeseq.json")
	return manual, seq, have, nil
}

func (t *ModeTree) Publish(user string, raw json.RawMessage) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.current() || !workspace.ValidHomeName(user) {
		return ErrStoreUnsafe
	}
	return t.homes.Publish(user, raw)
}

// ClearRequest retires the control grant while retaining a kept home.
// It must not depend on the availability or contents of the user's files.
func (t *ModeTree) ClearRequest(id string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	dir, err := t.control(id, false)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer dir.Close()
	present, err := modePresent(dir, "mode.json", os.O_RDONLY)
	if err != nil || !present {
		return err
	}
	if err := dir.Remove("mode.json"); err != nil {
		return err
	}
	return storeSyncDir(dir)
}

// Reset removes only the four files owned by one retired allocation. Validate
// every existing leaf before deleting any of them, preserving unrelated files.
func (t *ModeTree) Reset(id, user string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	control, err := t.control(id, false)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if control != nil {
		defer control.Close()
	}
	home, err := t.bridgeArea(user, false)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if home != nil {
		defer home.Close()
	}
	type leaf struct {
		dir  *os.Root
		name string
	}
	var existing []leaf
	for _, f := range []leaf{{control, "mode.json"}, {home, "pause"}, {home, "modeseq.json"}, {home, "status.json"}} {
		if f.dir == nil {
			continue
		}
		have, err := modePresent(f.dir, f.name, os.O_RDONLY)
		if err != nil {
			return err
		}
		if have {
			existing = append(existing, f)
		}
	}
	for _, f := range existing {
		if err := f.dir.Remove(f.name); err != nil {
			return err
		}
		if err := storeSyncDir(f.dir); err != nil {
			return err
		}
	}
	return nil
}

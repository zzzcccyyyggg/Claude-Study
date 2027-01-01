package vmagent

import (
	"archive/tar"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"runtime"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Record names in one archive, including ordinary files, so that an existing
// file on disk cannot supply a missing TAR target. ZIP uses just the name
// checks and never queues links.
type toolArchiveLinks struct {
	members map[string]byte
	implied int               // directories without their own header
	pending map[string]string // targets relative to the stripped staging root
	order   []toolArchiveLink // retain original relative symlink text here
}

const toolImplicitDir = 0xff

func toolArchivePathText(name string) bool {
	return name != "" && utf8.ValidString(name) &&
		!strings.ContainsAny(name, "\\:") && strings.IndexFunc(name, unicode.IsControl) < 0
}

// Preserve leading ./ and ../ in the symlink text, but do not let path.Join
// erase a component such as "other-link/.." that the kernel would traverse.
func toolSymlinkTarget(name, text string) (string, bool) {
	if len(text) > 4095 || !toolArchivePathText(text) {
		return "", false
	}
	suffix := text
	for strings.HasPrefix(suffix, "./") || strings.HasPrefix(suffix, "../") {
		_, suffix, _ = strings.Cut(suffix, "/")
	}
	if suffix == "." || !fs.ValidPath(suffix) {
		return "", false
	}
	target := path.Join(path.Dir(name), text)
	return target, target != name && target != "." && fs.ValidPath(target)
}

func (a *toolArchiveLinks) add(h *tar.Header, rel, wantRoot string) error {
	if h == nil || !toolArchivePathText(h.Name) || !toolArchivePathText(wantRoot) ||
		!fs.ValidPath(wantRoot) || wantRoot == "." || strings.Contains(wantRoot, "/") {
		return errors.New("invalid tool archive member name")
	}
	name, ok := archiveMember(h.Name, wantRoot)
	if !ok || name != rel || h.Typeflag != tar.TypeDir && (name == "" || strings.HasSuffix(h.Name, "/")) {
		return errors.New("invalid tool archive member path")
	}
	if a.members == nil {
		a.members = make(map[string]byte)
	}
	kind, exists := a.members[name]
	if exists && !(kind == toolImplicitDir && h.Typeflag == tar.TypeDir) {
		return fmt.Errorf("duplicate or conflicting tool archive member %q", name)
	}
	var target string
	link := toolArchiveLink{name: name, target: h.Linkname}
	switch h.Typeflag {
	case tar.TypeDir, tar.TypeReg:
		if h.Linkname != "" || h.Size < 0 || h.Typeflag == tar.TypeDir && h.Size != 0 {
			return errors.New("invalid ordinary tool archive member")
		}
	case tar.TypeLink, tar.TypeSymlink:
		if runtime.GOOS != "linux" {
			return fmt.Errorf("unsupported tar member type %d", h.Typeflag)
		}
		if h.Size != 0 || !toolArchivePathText(h.Linkname) || strings.HasSuffix(h.Linkname, "/") {
			return errors.New("invalid tool archive link")
		}
		if h.Typeflag == tar.TypeLink {
			// TAR hardlink names include the full pinned archive root.
			target, ok = archiveMember(h.Linkname, wantRoot)
			link.target = target
		} else {
			target, ok = toolSymlinkTarget(name, h.Linkname)
		}
		if !ok || target == "" || target == name {
			return errors.New("invalid tool archive link target")
		}
	default:
		return fmt.Errorf("unsupported tar member type %d", h.Typeflag)
	}
	// Track implied directories as well as explicit headers. Both orders of
	// "link" and "link/child" must fail before either can become a link.
	for dir := path.Dir(name); dir != "."; dir = path.Dir(dir) {
		if kind, found := a.members[dir]; found {
			if kind != tar.TypeDir && kind != toolImplicitDir {
				return errors.New("tool archive member has a non-directory parent")
			}
			break
		}
		// The reader counts headers. Bound the additional directories that
		// nested names can introduce without consuming any headers.
		if a.implied >= toolEntryLimit {
			return errors.New("too many implicit tool archive directories")
		}
		a.members[dir] = toolImplicitDir
		a.implied++
	}
	if kind == toolImplicitDir {
		a.implied--
	}
	a.members[name] = h.Typeflag
	if target != "" {
		if a.pending == nil {
			a.pending = make(map[string]string)
		}
		a.pending[name] = target
		a.order = append(a.order, link)
	}
	return nil
}

// Hardlinks must identify an ordinary file directly. Symlinks may name a
// hardlink or another symlink, but the chain must end at an archived file.
func (a *toolArchiveLinks) regularTarget(name string) (string, error) {
	for depth := 0; depth < 40; depth++ {
		target := a.pending[name]
		if a.members[target] == tar.TypeReg {
			return target, nil
		}
		if a.members[name] == tar.TypeLink || a.pending[target] == "" {
			break
		}
		name = target
	}
	return "", errors.New("invalid or cyclic tool archive link target")
}

func toolLinkStage(root *os.Root, base string) (*os.Root, error) {
	if runtime.GOOS != "linux" || !toolArchivePathText(base) || base == "." || !fs.ValidPath(base) {
		return nil, errors.New("tool links require a private Linux staging directory")
	}
	if err := validateToolRoot(root); err != nil {
		return nil, err
	}
	parent, leaf, err := copyParent(root, base, false)
	if err != nil {
		return nil, err
	}
	defer parent.Close()
	info, err := parent.Lstat(leaf)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 || !toolOwner(info) {
		return nil, errors.New("invalid tool link staging directory")
	}
	stage, err := parent.OpenRoot(leaf)
	if err != nil {
		return nil, err
	}
	if current, err := stage.Lstat("."); err != nil || !os.SameFile(info, current) ||
		current.Mode().Perm()&0077 != 0 || !toolOwner(current) {
		stage.Close()
		return nil, errors.New("tool link staging directory changed")
	}
	return stage, nil
}

func (a *toolArchiveLinks) finish(root *os.Root, base string) (err error) {
	if len(a.order) == 0 {
		return nil
	}
	stage, err := toolLinkStage(root, base)
	if err != nil {
		return err
	}
	defer stage.Close()
	// Validate every source and destination before the first link. In
	// particular, toolFileOwner checks the original link count on Linux.
	expected := make([]os.FileInfo, len(a.order))
	for i, link := range a.order {
		target, err := a.regularTarget(link.name)
		if err != nil {
			return err
		}
		parent, leaf, err := copyParent(stage, target, false)
		if err != nil {
			return err
		}
		info, err := parent.Lstat(leaf)
		parent.Close()
		if err != nil || !info.Mode().IsRegular() || !toolFileOwner(info) {
			return errors.New("invalid tool link source")
		}
		expected[i] = info
		parent, leaf, err = copyParent(stage, link.name, true)
		if err != nil {
			return err
		}
		_, err = parent.Lstat(leaf)
		parent.Close()
		if !os.IsNotExist(err) {
			return errors.New("tool link destination is occupied or inaccessible")
		}
	}
	created := make([]string, 0, len(a.order))
	defer func() {
		if err != nil {
			for i := len(created) - 1; i >= 0; i-- {
				err = errors.Join(err, stage.Remove(created[i]))
			}
		}
	}()
	for _, kind := range []byte{tar.TypeLink, tar.TypeSymlink} {
		for _, link := range a.order {
			if a.members[link.name] != kind {
				continue
			}
			if kind == tar.TypeLink {
				err = stage.Link(link.target, link.name)
			} else {
				err = stage.Symlink(link.target, link.name)
			}
			if err != nil {
				return err
			}
			created = append(created, link.name)
		}
	}
	for i, link := range a.order {
		got, err := stage.Stat(link.name)
		if err != nil || !got.Mode().IsRegular() || !os.SameFile(got, expected[i]) {
			return errors.New("tool archive link did not resolve to its expected file")
		}
	}
	return nil
}

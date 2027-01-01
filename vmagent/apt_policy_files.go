package vmagent

import (
	"errors"
	"math/rand/v2"
	"os"
	"path"
	"runtime"
	"strconv"
	"sync"
)

// PrepareAPTPolicy creates one policy below a caller-owned scratch directory
// representing APTPolicyRuntimeDir. Only the returned strings use guest paths.
// Keep root open and private until cleanup returns. Cleanup is idempotent.
// No command is run and no process environment is modified.
func PrepareAPTPolicy(root *os.Root) (APTPolicy, func() error, error) {
	return prepareAPTPolicy(root, writeAPTPolicy)
}

func prepareAPTPolicy(root *os.Root, write func(*os.Root, APTPolicy) error) (APTPolicy, func() error, error) {
	if err := validateToolRoot(root); err != nil {
		return APTPolicy{}, nil, err
	}
	parent, err := root.Stat(".")
	if err != nil {
		return APTPolicy{}, nil, err
	}
	if runtime.GOOS != "windows" && parent.Mode().Perm()&0022 != 0 {
		return APTPolicy{}, nil, errors.New("APT policy parent is writable by other accounts")
	}
	name, err := newAPTPolicyDirectory(root)
	if err != nil {
		return APTPolicy{}, nil, err
	}
	created, err := root.Lstat(name)
	if err != nil {
		return APTPolicy{}, nil, errors.Join(err, root.Remove(name))
	}
	if !created.IsDir() {
		return APTPolicy{}, nil, errors.New("APT policy directory replaced during creation")
	}
	cleanup := sync.OnceValue(func() error {
		current, err := root.Lstat(name)
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if !os.SameFile(created, current) {
			return errors.New("APT policy directory changed before cleanup")
		}
		return root.RemoveAll(name)
	})
	p, err := RenderAPTPolicy(path.Join(APTPolicyRuntimeDir, name))
	if err != nil {
		return APTPolicy{}, nil, errors.Join(err, cleanup())
	}
	dir, err := root.OpenRoot(name)
	if err != nil {
		return APTPolicy{}, nil, errors.Join(err, cleanup())
	}
	if err := errors.Join(write(dir, p), dir.Close()); err != nil {
		return APTPolicy{}, nil, errors.Join(err, cleanup())
	}
	return p, cleanup, nil
}

// Match MkdirTemp's decimal suffix and exclusive creation without
// reopening the supplied directory via a host-wide path.
func newAPTPolicyDirectory(root *os.Root) (string, error) {
	for range 10000 {
		name := aptPolicyPrefix + strconv.FormatUint(uint64(rand.Uint32()), 10)
		if err := root.Mkdir(name, 0700); !os.IsExist(err) {
			return name, err
		}
	}
	return "", os.ErrExist
}

func writeAPTPolicy(dir *os.Root, p APTPolicy) error {
	if err := dir.Mkdir("empty", 0755); err != nil {
		return err
	}
	for _, file := range []struct{ name, body string }{
		{"debian.sources", p.Sources},
		{"apt.conf", p.Config},
	} {
		f, err := dir.OpenFile(file.name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
		if err != nil {
			return err
		}
		_, err = f.WriteString(file.body)
		if err = errors.Join(err, f.Close()); err != nil {
			return err
		}
	}
	// Restore the guest modes even under a restrictive umask. Publish the
	// containing directory only once both files and the empty directory exist.
	for _, item := range []struct {
		name string
		mode os.FileMode
	}{{"debian.sources", 0644}, {"apt.conf", 0644}, {"empty", 0755}, {".", 0755}} {
		if err := dir.Chmod(item.name, item.mode); err != nil {
			return err
		}
	}
	return nil
}

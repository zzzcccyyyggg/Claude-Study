package vmagent

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"wscompute/vmproto"
)

const (
	maxTracked      = 32768
	maxTrackedBytes = 2 << 20
	maxManifest     = 32 << 20
	maxReport       = 128
	maxReportBytes  = 24 << 10
	trackingBudget  = 2 * time.Second
)

func manifestPath(project string) string {
	return filepath.Join(stateDir, fmt.Sprintf("manifest-%x.json", sha256.Sum256([]byte(project))))
}
func versionAt(root *os.Root, name string) (projectVersion, error) {
	info, err := root.Lstat(name)
	if os.IsNotExist(err) {
		return projectVersion{}, nil
	}
	if err != nil {
		return projectVersion{}, err
	}
	return fileVersion(info), nil
}
func (tx *projectTransaction) trackedVersion(root *os.Root, path string) (projectVersion, error) {
	local, err := filepath.Localize(path)
	if err != nil {
		return projectVersion{}, err
	}
	base := tx.dir()
	dir := filepath.Dir(local)
	for {
		st, e := root.Lstat(filepath.Join(base, dir))
		if os.IsNotExist(e) {
			return projectVersion{}, nil
		}
		if e != nil {
			return projectVersion{}, e
		}
		if !st.IsDir() {
			return projectVersion{}, errors.New("项目父路径已改变")
		}
		if dir == "." {
			break
		}
		dir = filepath.Dir(dir)
	}
	return versionAt(root, filepath.Join(base, local))
}
func (d *DiskProjects) openTrackedManifest(project string) (*os.File, projectVersion, error) {
	name := manifestPath(project)
	info, err := d.root.Lstat(name)
	if err != nil {
		return nil, projectVersion{}, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxManifest {
		return nil, projectVersion{}, errors.New("清单类型或大小不支持")
	}
	f, err := d.root.Open(name)
	if err != nil {
		return nil, projectVersion{}, err
	}
	st, err := f.Stat()
	if err != nil || !os.SameFile(st, info) {
		f.Close()
		return nil, projectVersion{}, errors.New("清单已变化")
	}
	return f, fileVersion(st), nil
}

// Snapshot only entries tracked by sync. A failure to inspect a path is
// reported to the caller without preventing a job from finishing.
func (d *DiskProjects) snapshotProject(dir string) *trackedProject {
	name, ok := strings.CutPrefix(dir, "/home/dev/项目/")
	if !ok || !vmproto.ValidSyncProject(name) {
		return nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	p := &trackedProject{project: name}
	f, ver, err := d.openTrackedManifest(name)
	if err != nil {
		p.incomplete = !os.IsNotExist(err)
		return p
	}
	defer f.Close()
	p.manifest = ver
	end := d.now().Add(trackingBudget)
	dec := json.NewDecoder(io.LimitReader(f, maxManifest))
	tok, err := dec.Token()
	if err != nil || tok != json.Delim('{') {
		p.incomplete = true
		return p
	}
	total := 0
	seen := map[string]bool{}
	tx := projectTransaction{project: name}
	for dec.More() {
		if len(p.files) >= maxTracked || total >= maxTrackedBytes || d.now().After(end) {
			p.incomplete = true
			return p
		}
		key, e := dec.Token()
		var item entry
		if e != nil || dec.Decode(&item) != nil || key != item.Path || item.Validate() != nil || seen[item.Path] {
			p.incomplete = true
			return p
		}
		seen[item.Path] = true
		if item.Kind == "dir" {
			continue
		}
		v, e := tx.trackedVersion(d.root, item.Path)
		if e != nil {
			p.incomplete = true
			continue
		}
		p.files = append(p.files, trackedFile{path: item.Path, before: v})
		total += len(item.Path)
	}
	if tok, e := dec.Token(); e != nil || tok != json.Delim('}') || dec.Decode(new(any)) != io.EOF {
		p.incomplete = true
	}
	return p
}

func (d *DiskProjects) projectChanges(p *trackedProject) *vmproto.TrackedChanges {
	if p == nil {
		return nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	out := &vmproto.TrackedChanges{Incomplete: p.incomplete}
	current := func() bool {
		version, err := versionAt(d.root, manifestPath(p.project))
		return err == nil && version == p.manifest
	}
	if !current() {
		out.Incomplete = true
		return out
	}
	end := d.now().Add(trackingBudget)
	tx := projectTransaction{project: p.project}
	total := 0
	for _, item := range p.files {
		if d.now().After(end) {
			out.Incomplete = true
			break
		}
		version, err := tx.trackedVersion(d.root, item.path)
		if err != nil {
			out.Incomplete = true
			continue
		}
		if version == item.before {
			continue
		}
		if len(out.Paths) >= maxReport || total+len(item.path) > maxReportBytes {
			out.Incomplete = true
			break
		}
		out.Paths = append(out.Paths, item.path)
		total += len(item.path)
	}
	if !current() {
		out.Incomplete = true
		out.Paths = nil
	}
	slices.Sort(out.Paths)
	return out
}

// The in-memory backend and disk_projects.go share manifest planning and pagination.
package vmagent

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"path"
	"slices"
	"sync"
	"wscompute/vmproto"
)

type entry = vmproto.ProjectSyncEntry
type request = vmproto.ProjectSyncRequest
type result = vmproto.ProjectSyncResult
type manifest = map[string]entry

func (tx *projectTransaction) appendManifest(q request) error {
	if tx.planned || q.Offset != int64(len(tx.entries)) {
		return errors.New("清单偏移无效")
	}
	// Check the complete page before accepting any of it.
	seen := map[string]bool{}
	total := tx.total
	for _, e := range q.Entries {
		_, ok := tx.entries[e.Path]
		if ok || seen[e.Path] {
			return fmt.Errorf("清单路径重复 %q", e.Path)
		}
		seen[e.Path] = true
		total += e.Size
		if total > vmproto.MaxSyncTotal {
			return errors.New("同步总量超过 10 GiB")
		}
	}
	for _, e := range q.Entries {
		tx.entries[e.Path] = e
	}
	tx.total = total
	return nil
}

func (tx *projectTransaction) plan() error {
	if tx.planned {
		return nil
	}
	sizes := map[string]int64{}
	paths := maps.Clone(tx.old)
	for p, e := range tx.entries {
		if parent := path.Dir(p); parent != "." && tx.entries[parent].Kind != "dir" {
			return fmt.Errorf("清单缺少目录 %q", parent)
		}
		if e.Kind == "link" {
			if err := tx.checkLink(e, tx.entries); err != nil {
				return err
			}
		}
		if e.Kind == "file" {
			if n, ok := sizes[e.Hash]; ok && e.Size != n {
				return fmt.Errorf("相同哈希的长度不符 %q", p)
			}
			sizes[e.Hash] = e.Size
		}
		paths[p] = e
	}
	tx.needs = map[string]int64{}
	available := map[string]int64{}
	add := func(kind, value string) {
		tx.items = append(tx.items, vmproto.ProjectSyncItem{Kind: kind, Value: value})
	}
	for _, p := range slices.Sorted(maps.Keys(paths)) {
		want, keep := tx.entries[p]
		have, present := tx.observed[p]
		old, tracked := tx.old[p]
		if present && have.Kind == "file" {
			available[have.Hash] = have.Size
		}
		if have == want {
			continue
		}
		if keep {
			tx.writes = append(tx.writes, p)
		} else if tracked && present {
			tx.removes = append(tx.removes, p)
			add("delete", p)
		}
		if present && have.Kind != "dir" && (!tracked || have != old) {
			add("backup", p)
		}
	}
	for _, h := range slices.Sorted(maps.Keys(sizes)) {
		if n, ok := available[h]; ok && n == sizes[h] {
			continue
		}
		add("need", h)
		tx.needs[h] = sizes[h]
	}
	tx.planned = true
	return nil
}

func (tx *projectTransaction) page(offset int64) (result, error) {
	if err := tx.plan(); err != nil {
		return result{}, err
	}
	if offset < 0 || offset > int64(len(tx.items)) {
		return result{}, errors.New("清单偏移无效")
	}
	end := min(offset+vmproto.MaxSyncPage, int64(len(tx.items)))
	return result{Items: slices.Clone(tx.items[offset:end]), Next: end, Done: end == int64(len(tx.items))}, nil
}

// MemoryProjects is the offline file backend, separate from the ELF field layouts.
// The zero value starts with no projects. Only a single transaction may be active.
type MemoryProjects struct {
	mu       sync.Mutex
	current  *projectTransaction
	projects map[string]manifest
	files    map[string][]byte
	staged   map[string][]byte
}

var ErrExpired = errors.New("同步会话已过期")

const memoryLimit = 64 << 20

func (m *MemoryProjects) blob(q request) error {
	tx := m.current
	size, ok := tx.needs[q.Hash]
	part := m.staged[q.Hash]
	if !tx.planned || !ok || q.Offset != int64(len(part)) || q.Offset+int64(len(q.Data)) > size {
		return errors.New("内容块偏移不符")
	}
	buf := append(part, q.Data...)
	// Additional conservative check in this replay backend. Data stays in RAM.
	if bytes.Contains(buf, []byte("-----BEGIN ")) && bytes.Contains(buf, []byte("PRIVATE KEY-----")) {
		delete(m.staged, q.Hash)
		return errors.New("拒绝同步私钥")
	}
	if q.Final {
		if int64(len(buf)) != size || fmt.Sprintf("%x", sha256.Sum256(buf)) != q.Hash {
			delete(m.staged, q.Hash)
			return errors.New("文件长度或 SHA-256 不符")
		}
		delete(tx.needs, q.Hash)
	}
	m.staged[q.Hash] = buf
	return nil
}

func (m *MemoryProjects) commit() error {
	tx := m.current
	if !tx.planned || len(tx.needs) != 0 {
		return errors.New("尚未收齐同步内容")
	}
	// Publish a complete snapshot only after every referenced object is available.
	next := maps.Clone(m.projects)
	next[tx.project] = tx.entries
	files := map[string][]byte{}
	for _, tree := range next {
		for _, e := range tree {
			if e.Kind != "file" {
				continue
			}
			b, ok := m.staged[e.Hash]
			if !ok {
				b, ok = m.files[e.Hash]
			}
			if !ok || int64(len(b)) != e.Size {
				return errors.New("缺少已验证内容")
			}
			files[e.Hash] = b
		}
	}
	m.projects = next
	m.files = files
	m.current = nil
	m.staged = nil
	return nil
}

// proceed checks a validated request under the backend lock. Missing abort
// and a repeated begin for this exact transaction are empty successes. Both
// return before mutating the staged files or refreshing the last-use time.
// DiskProjects has already retired expired and disconnected sessions here.
func (tx *projectTransaction) proceed(q request) (bool, error) {
	if tx == nil {
		switch q.Op {
		case "begin":
			return true, nil
		case "abort":
			return false, nil
		default:
			return false, ErrExpired
		}
	}
	same := q.ID == tx.id && q.Project == tx.project
	if q.Op == "begin" {
		if same {
			return false, nil
		}
		return false, &vmproto.Error{Code: "busy", Msg: "另一项项目同步正在进行"}
	}
	if !same {
		return false, ErrExpired
	}
	return true, nil
}

func (m *MemoryProjects) Apply(q request) (result, error) {
	if err := q.Validate(); err != nil {
		return result{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	tx := m.current
	if ok, err := tx.proceed(q); !ok {
		return result{}, err
	}
	if q.Op == "begin" {
		if m.projects == nil {
			m.projects = map[string]manifest{}
		}
		old := m.projects[q.Project]
		if old == nil {
			old = manifest{}
		}
		m.current = &projectTransaction{project: q.Project, id: q.ID, entries: manifest{}, old: old, observed: maps.Clone(old)}
		m.staged = map[string][]byte{}
		return result{}, nil
	}
	switch q.Op {
	case "manifest":
		return result{}, tx.appendManifest(q)
	case "plan":
		return tx.page(q.Offset)
	case "want":
		n, ok := tx.needs[q.Hash]
		if !tx.planned || !ok {
			return result{}, errors.New("未请求此内容")
		}
		return result{Size: n}, nil
	case "blob":
		size := len(q.Data)
		for _, objects := range []map[string][]byte{m.files, m.staged} {
			for _, b := range objects {
				size += len(b)
			}
		}
		if size > memoryLimit {
			return result{}, errors.New("离线验收内存上限为 64 MiB")
		}
		return result{}, m.blob(q)
	case "commit":
		return result{}, m.commit()
	case "abort":
		m.current = nil
		m.staged = nil
		return result{}, nil
	}
	return result{}, errors.New("不支持此同步操作")
}

func (m *MemoryProjects) Read(project, name string) ([]byte, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.projects[project][name]
	if !ok || e.Kind != "file" {
		return nil, false
	}
	return bytes.Clone(m.files[e.Hash]), true
}

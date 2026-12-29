package workspace

import (
	"errors"
	"regexp"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"
)

const ManagedReadLimit = 1 << 20

var (
	ErrManagedIO   = errors.New("合成记录读写失败")
	ErrManagedSync = errors.New("替换已生效，持久化状态未确认")
	managedName    = regexp.MustCompile(`^[a-zA-Z0-9_.@-]{1,255}$`)
)

// Each entry is a supplied observation, never a host path. A link is an
// opaque kind with no target. Names have one or two logical components.
type ManagedEntry struct {
	Name       string `json:"name"`
	Kind       string `json:"kind"`
	Data       []byte `json:"data,omitempty"`
	Owner      int    `json:"owner,omitempty"`
	Group      int    `json:"group,omitempty"`
	Mode       uint32 `json:"mode,omitempty"`
	Unreadable bool   `json:"unreadable,omitempty"`
	Blocked    bool   `json:"blocked,omitempty"`
}

type ManagedFiles struct {
	mu      sync.RWMutex
	entries map[string]ManagedEntry
}

func validManagedName(name string) bool {
	parts := strings.SplitN(name, "/", 3)
	if len(parts) > 2 {
		return false
	}
	for _, part := range parts {
		if part == "." || part == ".." || !managedName.MatchString(part) {
			return false
		}
	}
	return true
}

func NewManagedFiles(rows []ManagedEntry) (*ManagedFiles, error) {
	m := &ManagedFiles{entries: make(map[string]ManagedEntry)}
	for _, row := range rows {
		if !validManagedName(row.Name) || row.Owner < 0 || row.Group < 0 || row.Mode > 0777 || m.entries[row.Name].Name != "" {
			return nil, ErrInvalid
		}
		switch row.Kind {
		case "file":
		case "dir", "link":
			if len(row.Data) != 0 {
				return nil, ErrInvalid
			}
		default:
			return nil, ErrInvalid
		}
		row.Data = slices.Clone(row.Data)
		m.entries[row.Name] = row
	}
	for key := range m.entries {
		if parent, _, ok := strings.Cut(key, "/"); ok && m.entries[parent].Kind != "dir" {
			return nil, ErrInvalid
		}
	}
	return m, nil
}

func (m *ManagedFiles) Entry(name string) (ManagedEntry, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	e, ok := m.entries[name]
	e.Data = slices.Clone(e.Data)
	return e, ok
}

// A truncated multibyte sequence becomes one replacement character.
// Standalone invalid bytes each produce their own replacement.
func managedText(b []byte) string {
	if utf8.Valid(b) {
		return string(b)
	}
	var out strings.Builder
	for len(b) > 0 {
		c, n := utf8.DecodeRune(b)
		if c == utf8.RuneError && n == 1 {
			for n < len(b) && !utf8.FullRune(b[:n]) {
				if utf8.FullRune(b[:n+1]) {
					break
				}
				n++
			}
		}
		out.WriteRune(c)
		b = b[n:]
	}
	return out.String()
}

func (m *ManagedFiles) ReadText(name string, limit int) (string, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	e := m.entries[name]
	if e.Kind != "file" || e.Unreadable {
		return "", false
	}
	return managedText(e.Data[:max(0, min(limit, ManagedReadLimit, len(e.Data)))]), true
}

func (m *ManagedFiles) ReadOwned(name string, owner, limit int) ([]byte, error) {
	if !validManagedName(name) || owner < 0 || limit < 0 {
		return nil, ErrInvalid
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	e, ok := m.entries[name]
	if !ok {
		return nil, ErrNotFound
	}
	if e.Kind != "file" || e.Owner != owner || len(e.Data) > limit {
		return nil, ErrDenied
	}
	if e.Unreadable {
		return nil, ErrManagedIO
	}
	return slices.Clone(e.Data), nil
}

func (e ManagedEntry) managed() bool {
	return e.Kind == "file" && !e.Unreadable &&
		managedHeader(managedText(e.Data[:min(len(e.Data), ManagedReadLimit)]), trimManaged)
}

func (m *ManagedFiles) IsManaged(name string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.entries[name].managed()
}

// Failure stages surround the single in-memory publication point. A final
// directory sync error cannot be reported as a rollback of the replacement.
type ManagedWrite struct {
	Text          string `json:"text"`
	Mode          uint32 `json:"mode"`
	StageFailed   bool   `json:"stageFailed"`
	ReplaceFailed bool   `json:"replaceFailed"`
	SyncFailed    bool   `json:"syncFailed"`
}

func (m *ManagedFiles) WriteManaged(name string, q ManagedWrite) error {
	if !validManagedName(name) || q.Mode > 0777 || !utf8.ValidString(q.Text) {
		return ErrInvalid
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if parent, _, ok := strings.Cut(name, "/"); ok && m.entries[parent].Kind != "dir" {
		return ErrManagedIO
	}
	if old, ok := m.entries[name]; ok {
		if !old.managed() {
			return ErrUnitConflict
		}
		if old.Blocked {
			return ErrManagedIO
		}
	}
	if q.StageFailed || q.ReplaceFailed {
		return ErrManagedIO
	}
	if m.entries == nil {
		m.entries = make(map[string]ManagedEntry)
	}
	m.entries[name] = ManagedEntry{Kind: "file", Name: name, Data: []byte(q.Text), Mode: q.Mode}
	if q.SyncFailed {
		return ErrManagedSync
	}
	return nil
}

func (m *ManagedFiles) RemoveManaged(name string) error {
	if !validManagedName(name) {
		return ErrInvalid
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.entries[name]
	if !ok {
		return nil
	}
	if !e.managed() {
		return ErrUnitConflict
	}
	if e.Blocked {
		return ErrManagedIO
	}
	delete(m.entries, name)
	return nil
}

// ProcessObservation has no command, arguments, process ID or handle.
type ProcessObservation struct {
	ReturnCode  int    `json:"returncode"`
	Stdout      string `json:"stdout"`
	Stderr      string `json:"stderr"`
	TimedOut    bool   `json:"timedOut"`
	StartFailed bool   `json:"startFailed"`
	Stream      bool   `json:"stream"`
}

type ProcessResult struct {
	ReturnCode int    `json:"returncode"`
	Stdout     string `json:"stdout"`
	Stderr     string `json:"stderr"`
}

func (r ProcessResult) OK() bool { return r.ReturnCode == 0 }

func (o ProcessObservation) Result() ProcessResult {
	switch {
	case o.TimedOut:
		return ProcessResult{ReturnCode: 124}
	case o.StartFailed:
		return ProcessResult{ReturnCode: 127}
	case o.Stream:
		return ProcessResult{ReturnCode: o.ReturnCode}
	}
	normalize := func(s string) string {
		return strings.ReplaceAll(strings.ReplaceAll(managedText([]byte(s)), "\r\n", "\n"), "\r", "\n")
	}
	return ProcessResult{o.ReturnCode, normalize(o.Stdout), normalize(o.Stderr)}
}

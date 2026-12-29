package workspace

import (
	"slices"
	"strings"
	"sync"
)

// HomeFiles is test scaffolding for producers of small synthetic files.
// Its revision protocol is local to the simulator. It exposes no panel
// endpoint, host path, account access or remote file transport.
type HomeFiles struct {
	mu       sync.Mutex
	manager  *Manager
	sequence uint64
	areas    map[string]homeArea
}
type homeArea struct {
	generation uint64
	docs       map[string]HomeDocument
}
type HomeDocument struct {
	Revision uint64
	Data     []byte
}

func NewHomeFiles(m *Manager) *HomeFiles {
	return &HomeFiles{manager: m, areas: map[string]homeArea{}}
}

func homeDataKey(u *unit, parts []string) (string, error) {
	if u == nil || u.retired() {
		return "", ErrNotFound
	}
	if !ValidHomeName(u.User) || len(parts) < 2 || len(parts) > 8 || !validHomeParts(parts) {
		return "", ErrInvalid
	}
	key := strings.Join(parts, "/")
	if key == ".wxbridge/status.json" {
		if u.Role != Comm {
			return "", ErrDenied
		}
	} else if parts[0] != "data" {
		return "", ErrDenied
	}
	return key, nil
}

// Write requires revision zero for a new file or the current revision
// for a replacement. A stale revision never overwrites a new allocation.
func (h *HomeFiles) Write(id string, parts []string, expected uint64, data []byte) (uint64, error) {
	if h == nil || h.manager == nil || len(data) > BridgeStatusLimit {
		return 0, ErrInvalid
	}
	h.manager.mu.RLock()
	defer h.manager.mu.RUnlock()
	u := h.manager.records[id]
	key, err := homeDataKey(u, parts)
	if err != nil {
		return 0, err
	}
	if u.State == "allocating" {
		return 0, ErrState
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	area := h.areas[id]
	if area.generation != u.generation {
		area = homeArea{generation: u.generation, docs: map[string]HomeDocument{}}
	}
	if area.docs[key].Revision != expected {
		return 0, ErrHomeConflict
	}
	for existing := range area.docs {
		if strings.HasPrefix(existing, key+"/") || strings.HasPrefix(key, existing+"/") {
			return 0, ErrHomeConflict
		}
	}
	if expected == 0 && len(area.docs) >= 64 || h.sequence == ^uint64(0) {
		return 0, ErrCapacity
	}
	h.sequence++
	area.docs[key] = HomeDocument{Revision: h.sequence, Data: append([]byte{}, data...)}
	h.areas[id] = area
	return h.sequence, nil
}

func (h *HomeFiles) Read(id string, parts []string, maxBytes int) (HomeDocument, error) {
	if h == nil || h.manager == nil || maxBytes < 0 {
		return HomeDocument{}, ErrInvalid
	}
	h.manager.mu.RLock()
	defer h.manager.mu.RUnlock()
	u := h.manager.records[id]
	key, err := homeDataKey(u, parts)
	if err != nil {
		return HomeDocument{}, err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	area := h.areas[id]
	doc, ok := area.docs[key]
	if !ok || area.generation != u.generation {
		return HomeDocument{}, ErrHomeMissing
	}
	if len(doc.Data) > maxBytes {
		return HomeDocument{}, ErrHomeNotOurs
	}
	doc.Data = slices.Clone(doc.Data)
	return doc, nil
}

func (h *HomeFiles) WXBridgeStatus(id string, now int64) (BridgeStatus, error) {
	if h == nil || h.manager == nil {
		return BridgeStatus{}, ErrInvalid
	}
	h.manager.mu.RLock()
	defer h.manager.mu.RUnlock()
	u := h.manager.records[id]
	if u == nil || u.retired() {
		return BridgeStatus{}, ErrNotFound
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	area := h.areas[id]
	var raw []byte
	if area.generation == u.generation {
		raw = area.docs[".wxbridge/status.json"].Data
	}
	return checkedBridgeStatus(u, raw, now)
}

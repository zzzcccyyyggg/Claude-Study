package orca

import (
	"crypto/sha256"
	"sort"
	"strings"
	"sync"
	"time"
)

// A FileScanner belongs to one isolated outbox. It accepts ordinary
// metadata and supplied bytes only. It never opens a path from a message.
type FileMeta struct {
	Name             string
	Size, ModifiedNS int64
}
type observation struct {
	meta         FileMeta
	first        time.Time
	observations int
}
type deliveredFile struct {
	meta   FileMeta
	digest [sha256.Size]byte
}
type FileScanner struct {
	mu        sync.Mutex
	seen      map[string]observation
	delivered []deliveredFile
}

func validFile(f FileMeta) bool {
	return label(f.Name) && !strings.ContainsAny(f.Name, "/\\:") && f.Name != "." && f.Name != ".." && f.Size >= 0
}
func (s *FileScanner) known(f FileMeta) bool {
	for _, old := range s.delivered {
		if old.meta == f {
			return true
		}
	}
	return false
}

// Scan takes a full listing. A file must be seen unchanged at least twice
// over three seconds. Missing names lose their observation history.
func (s *FileScanner) Scan(now time.Time, files []FileMeta) []FileMeta {
	s.mu.Lock()
	defer s.mu.Unlock()
	counts := map[string]int{}
	for _, f := range files {
		counts[f.Name]++
	}
	current := make(map[string]observation)
	var ready []FileMeta
	for _, f := range files {
		if !validFile(f) || counts[f.Name] != 1 || s.known(f) {
			continue
		}
		prev, ok := s.seen[f.Name]
		if !ok || prev.meta != f || now.Before(prev.first) {
			prev = observation{meta: f, first: now}
		}
		prev.observations++
		current[f.Name] = prev
		if prev.observations >= 2 && now.Sub(prev.first) >= 3*time.Second {
			ready = append(ready, f)
		}
	}
	s.seen = current
	sort.Slice(ready, func(i, j int) bool {
		if ready[i].ModifiedNS != ready[j].ModifiedNS {
			return ready[i].ModifiedNS < ready[j].ModifiedNS
		}
		return ready[i].Name < ready[j].Name
	})
	return ready[:min(5, len(ready))]
}

// Record marks a verified observation as processed and indicates whether
// its content was new for that name. A metadata-only touch is a duplicate.
func (s *FileScanner) Record(now time.Time, f FileMeta, content []byte) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	o, ok := s.seen[f.Name]
	if !ok || o.meta != f || o.observations < 2 || now.Sub(o.first) < 3*time.Second {
		return false, ErrNotReady
	}
	if int64(len(content)) != f.Size {
		return false, ErrInvalid
	}
	hash := sha256.Sum256(content)
	fresh := true
	for _, v := range s.delivered {
		if v.meta.Name == f.Name && v.digest == hash {
			fresh = false
			break
		}
	}
	s.delivered = append(s.delivered, deliveredFile{f, hash})
	if len(s.delivered) > historyLimit {
		s.delivered = s.delivered[1:]
	}
	delete(s.seen, f.Name)
	return fresh, nil
}

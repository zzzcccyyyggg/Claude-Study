package workspace

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"regexp"
	"slices"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

// SourceCatalog is a synthetic directory. It never receives a real endpoint,
// credentials, service configuration, or a program to execute. The zero value
// is an empty catalog; operations are serialized with reference updates.
type SourceCatalog struct {
	mu       sync.Mutex
	revision uint64
	seq      int
	sources  []*catalogSource
	primary  *CatalogRef
	wasSet   bool
	refs     map[string]CatalogReference
}

type CatalogRef struct {
	Source string `json:"source"`
	Name   string `json:"name"`
}
type CatalogReference struct {
	Mode      string      `json:"mode"`
	Pick      *CatalogRef `json:"pick"`
	Effective *CatalogRef `json:"effective"`
	Reason    string      `json:"reason,omitempty"`
}
type catalogSource struct {
	id, name, kind                    string
	created, updated, lastTry, lastOK int64
	generation                        uint64
	nodes                             []catalogNode
	groups                            []catalogGroup
	interval                          int
	info                              map[string]int64
	revoked, viaWithdrawn             bool
	via                               *CatalogRef
	withdrawn, lastError              string
	imported                          int64
}
type catalogNode struct {
	Name      string `json:"name"`
	Version   int    `json:"version"`
	Available bool   `json:"available"`
}
type catalogGroup struct {
	Name    string   `json:"name"`
	Members []string `json:"members"`
}
type catalogRequest struct {
	id, name, kind, source, check, failure string
	dry, clear, block                      bool
	interval, version, delay               int
	available                              bool
	nodes                                  []catalogNode
	groups                                 []catalogGroup
	via                                    *CatalogRef
	info                                   map[string]int64
	has                                    map[string]bool
}

var (
	catalogID         = regexp.MustCompile("^s[0-9]{1,6}$")
	catalogCheck      = regexp.MustCompile("^[a-f0-9]{64}$")
	catalogRestricted = regexp.MustCompile("(?i)(password|passwd|token|credential|secret|private.?key|api.?key|access.?key|bearer|^sk-|^gh[pousr]_|^AKIA|[A-Za-z0-9_-]{32,})")
)

func catalogLabel(s string) bool {
	if len(s) == 0 || utf8.RuneCountInString(s) > 128 || strings.TrimSpace(s) != s || catalogRestricted.MatchString(s) {
		return false
	}
	for _, r := range s {
		if !unicode.IsLetter(r) && !unicode.IsNumber(r) && !strings.ContainsRune(" _-()（）", r) {
			return false
		}
	}
	return !slices.Contains([]string{"DIRECT", "REJECT", "REJECT-DROP", "PASS", "COMPATIBLE", "GLOBAL", "WS-SELECTED"}, strings.ToUpper(s))
}
func catalogDigest(a any) string {
	raw, _ := json.Marshal(a)
	h := sha256.Sum256(raw)
	return hex.EncodeToString(h[:])
}

func catalogDecode(action string, raw []byte) (catalogRequest, error) {
	q := catalogRequest{available: true, interval: 24, delay: -1}
	if action == "list" && len(bytes.TrimSpace(raw)) == 0 {
		return q, nil
	}
	if len(raw) > 12<<20 || !utf8.Valid(raw) {
		return q, ErrInvalid
	}
	var nodes, groups []json.RawMessage
	var via json.RawMessage
	fields := map[string]any{"id": &q.id, "name": &q.name, "source": &q.source, "kind": &q.kind, "interval": &q.interval, "via": &via, "dryRun": &q.dry, "check": &q.check, "block": &q.block, "clear": &q.clear, "nodes": &nodes, "groups": &groups, "info": &q.info, "error": &q.failure, "version": &q.version, "available": &q.available, "delay": &q.delay}
	allowed := strings.Fields(map[string]string{
		"add":     "kind name dryRun check via interval nodes groups info version available",
		"update":  "id name dryRun check via interval nodes groups info version available",
		"refresh": "id dryRun check nodes groups info error",
		"remove":  "id dryRun check block",
		"default": "name source dryRun check clear",
		"test":    "name source delay error",
	}[action])
	q.has = map[string]bool{}
	d := json.NewDecoder(bytes.NewReader(raw))
	if t, e := d.Token(); e != nil || t != json.Delim('{') {
		return q, ErrInvalid
	}
	for d.More() {
		k, e := d.Token()
		key, ok := k.(string)
		var v json.RawMessage
		if e != nil || !ok || q.has[key] || !slices.Contains(allowed, key) || d.Decode(&v) != nil {
			return q, ErrInvalid
		}
		q.has[key] = true
		if string(v) == "null" {
			if key == "via" || key == "interval" {
				continue
			}
			return q, ErrInvalid
		}
		if json.Unmarshal(v, fields[key]) != nil {
			return q, ErrInvalid
		}
		if key == "info" {
			var up, down, total, expire int64
			if _, e := requestFields(v, map[string]any{"upload": &up, "download": &down, "total": &total, "expire": &expire}); e != nil {
				return q, ErrInvalid
			}
			for _, n := range q.info {
				if n < 0 || n > 9_999_999_999_999_999 {
					return q, ErrInvalid
				}
			}
		}
	}
	if t, e := d.Token(); e != nil || t != json.Delim('}') {
		return q, ErrInvalid
	}
	if _, e := d.Token(); e != io.EOF {
		return q, ErrInvalid
	}
	if len(via) > 0 {
		q.via = &CatalogRef{}
		if _, e := requestFields(via, map[string]any{"source": &q.via.Source, "name": &q.via.Name}); e != nil {
			return q, e
		}
	}
	if q.has["check"] && !catalogCheck.MatchString(q.check) || q.has["name"] && !catalogLabel(q.name) || q.has["id"] && !catalogID.MatchString(q.id) || q.interval < 0 || q.interval > 168 || q.version < 0 || len(nodes) > 2000 || len(groups) > 256 || q.has["groups"] && !q.has["nodes"] || q.has["nodes"] && len(nodes) == 0 {
		return q, ErrInvalid
	}
	if q.has["error"] && (catalogFailures[q.failure] == "" || q.has["info"] || q.has["nodes"] || q.has["delay"]) {
		return q, ErrInvalid
	}
	if q.has["nodes"] {
		seen := map[string]bool{}
		q.nodes = []catalogNode{}
		q.groups = []catalogGroup{}
		for _, v := range nodes {
			n := catalogNode{Available: true}
			if _, err := requestFields(v, map[string]any{"name": &n.Name, "version": &n.Version, "available": &n.Available}); err != nil || !catalogLabel(n.Name) || n.Version < 0 || seen[n.Name] {
				return q, ErrInvalid
			}
			q.nodes = append(q.nodes, n)
			seen[n.Name] = true
		}
		for _, v := range groups {
			var g catalogGroup
			if _, err := requestFields(v, map[string]any{"name": &g.Name, "members": &g.Members}); err != nil || !catalogLabel(g.Name) || len(g.Members) == 0 || seen[g.Name] {
				return q, ErrInvalid
			}
			q.groups = append(q.groups, g)
			seen[g.Name] = true
		}
		if !catalogValidGraph(q.groups, seen) {
			return q, ErrInvalid
		}
	}
	return q, nil
}

func catalogValidGraph(groups []catalogGroup, known map[string]bool) bool {
	graph := map[string][]string{}
	for _, g := range groups {
		graph[g.Name] = g.Members
	}
	active, done := map[string]bool{}, map[string]bool{}
	var visit func(string) bool
	visit = func(n string) bool {
		if !known[n] || active[n] {
			return false
		}
		if done[n] {
			return true
		}
		active[n] = true
		for _, m := range graph[n] {
			if !visit(m) {
				return false
			}
		}
		delete(active, n)
		done[n] = true
		return true
	}
	for n := range graph {
		if !visit(n) {
			return false
		}
	}
	return true
}

func (c *SourceCatalog) Revision() uint64 { c.mu.Lock(); defer c.mu.Unlock(); return c.revision }
func (c *SourceCatalog) find(id string) *catalogSource {
	for _, s := range c.sources {
		if s.id == id {
			return s
		}
	}
	return nil
}
func (s *catalogSource) expired(now int64) bool {
	return s.info["expire"] > 0 && s.info["expire"] <= now
}

func copyCatalogRef(p *CatalogRef) *CatalogRef {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}
func (c *SourceCatalog) checkRef(p *CatalogRef, now int64) error {
	if p == nil || !catalogID.MatchString(p.Source) || !catalogLabel(p.Name) {
		return ErrInvalid
	}
	src := c.find(p.Source)
	if src == nil {
		return ErrNotFound
	}
	if src.revoked || src.expired(now) {
		return ErrState
	}
	n, _ := src.count(p.Name)
	if n == 0 {
		return ErrNotFound
	}
	if n > 512 {
		return ErrState
	}
	return nil
}

// SetReference records a workspace's explicit choice. An empty mode removes
// its association, e.g. when the workspace is destroyed and its ID reused.
func (c *SourceCatalog) SetReference(id, mode string, pick *CatalogRef, now int64) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !commandID(id) || now < 0 || !slices.Contains([]string{"", "follow", "pinned", "blocked"}, mode) || (mode == "pinned") != (pick != nil) {
		return ErrInvalid
	}
	if pick != nil {
		if e := c.checkRef(pick, now); e != nil {
			return e
		}
	}
	old := c.refs[id]
	if old.Mode == mode && (pick == nil || old.Pick != nil && *old.Pick == *pick) {
		return nil
	}
	if c.refs == nil {
		c.refs = map[string]CatalogReference{}
	}
	if mode == "" {
		delete(c.refs, id)
	} else {
		c.refs[id] = CatalogReference{Mode: mode, Pick: copyCatalogRef(pick)}
	}
	c.revision++
	return nil
}
func (c *SourceCatalog) Reference(id string, now int64) CatalogReference {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.reference(id, now)
}
func (c *SourceCatalog) reference(id string, now int64) CatalogReference {
	r := c.refs[id]
	r.Pick = copyCatalogRef(r.Pick)
	p := r.Pick
	switch r.Mode {
	case "":
		return r
	case "blocked":
		r.Reason = "disabled"
		return r
	case "follow":
		p = c.primary
		if p == nil {
			r.Reason = "no-default"
			return r
		}
	}
	if p == nil {
		r.Reason = "pick-missing"
		return r
	}
	s := c.find(p.Source)
	switch {
	case s == nil:
		r.Reason = "source-missing"
	case s.revoked:
		r.Reason = "revoked"
	case r.Mode == "follow" && s.withdrawn == p.Name:
		r.Reason = "pick-missing"
	case s.expired(now):
		r.Reason = "expired"
	default:
		if n, _ := s.count(p.Name); n == 0 {
			r.Reason = "pick-missing"
		} else {
			r.Effective = copyCatalogRef(p)
		}
	}
	return r
}

func (c *SourceCatalog) CheckRef(p *CatalogRef, now int64) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.checkRef(p, now)
}

package workspace

import (
	"encoding/json"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode"
)

// OrcaRuntime consumes synthetic observations only. Its zero value has
// no observed package, cached release or running job.
type OrcaRuntime struct {
	mu            sync.Mutex
	revision      uint64
	installed     string
	source        orcaRelease
	cache         *orcaCache
	job           *orcaJob
	phase, result string
	lines         []string
	units         map[string]orcaProcess
	trace         []OrcaRuntimeStep
	scriptMissing bool
}

type OrcaRuntimeInput struct {
	Now              int64                          `json:"now"`
	Installed        *string                        `json:"installed,omitempty"`
	Latest           *string                        `json:"latest,omitempty"`
	SHA256           string                         `json:"sha256,omitempty"`
	Running          []string                       `json:"running,omitempty"`
	Units            map[string]OrcaUnitObservation `json:"units,omitempty"`
	Job              json.RawMessage                `json:"job,omitempty"`
	ActiveState      string                         `json:"activeState,omitempty"`
	Result           string                         `json:"result,omitempty"`
	Lines            []string                       `json:"lines,omitempty"`
	ScriptMissing    *bool                          `json:"scriptMissing,omitempty"`
	LookupFailed     bool                           `json:"lookupFailed,omitempty"`
	CacheWriteFailed bool                           `json:"cacheWriteFailed,omitempty"`
	JobWriteFailed   bool                           `json:"jobWriteFailed,omitempty"`
	TemplateMissing  bool                           `json:"templateMissing,omitempty"`
	UnitConflict     bool                           `json:"unitConflict,omitempty"`
	UnitWriteFailed  bool                           `json:"unitWriteFailed,omitempty"`
	ReloadFailed     bool                           `json:"reloadFailed,omitempty"`
	StartFailed      bool                           `json:"startFailed,omitempty"`
	FetchFailed      bool                           `json:"fetchFailed,omitempty"`
	InstallFailed    bool                           `json:"installFailed,omitempty"`
}

// Path is a fixture string containing just the PATH value. None of the
// fields name files to open, environment variables to consult or commands.
type OrcaUnitObservation struct {
	MainPID             int     `json:"mainPid,omitempty"`
	Exe                 string  `json:"exe,omitempty"`
	Path                *string `json:"path,omitempty"`
	Template            *string `json:"template,omitempty"`
	Current             *string `json:"current,omitempty"`
	Busy                bool    `json:"busy,omitempty"`
	WriteFailed         bool    `json:"writeFailed,omitempty"`
	ProxyStopFailed     bool    `json:"proxyStopFailed,omitempty"`
	PauseFailed         bool    `json:"pauseFailed,omitempty"`
	ProxyStartFailed    bool    `json:"proxyStartFailed,omitempty"`
	EntryFailed         bool    `json:"entryFailed,omitempty"`
	ResumeFailed        bool    `json:"resumeFailed,omitempty"`
	StoppedBeforeResume bool    `json:"stoppedBeforeResume,omitempty"`
}

type OrcaRuntimeStatus struct {
	Installed *string         `json:"installed"`
	Latest    *string         `json:"latest"`
	CheckedAt *int64          `json:"checkedAt"`
	Newer     bool            `json:"newer"`
	Running   []string        `json:"running"`
	Stale     []string        `json:"stale"`
	Job       *OrcaRuntimeJob `json:"job"`
	Ready     bool            `json:"ready"`
}
type OrcaRuntimeJob struct {
	State     string   `json:"state"`
	From      *string  `json:"from"`
	To        string   `json:"to"`
	StartedAt int64    `json:"startedAt"`
	Restart   []string `json:"restart"`
	Lines     []string `json:"lines"`
}
type OrcaRuntimeUpdate struct {
	Started bool     `json:"started"`
	From    *string  `json:"from"`
	To      string   `json:"to"`
	Restart []string `json:"restart"`
}
type OrcaRuntimeRun struct {
	OK        bool     `json:"ok"`
	Installed *string  `json:"installed"`
	Restarted []string `json:"restarted"`
}
type OrcaRuntimeRestart struct {
	Restarted []string `json:"restarted"`
	Rewritten []string `json:"rewritten"`
}
type OrcaRuntimeStep struct {
	ID     string `json:"id,omitempty"`
	Action string `json:"action"`
	OK     bool   `json:"ok"`
}
type orcaProcess struct {
	pid                     int
	replaced                bool
	path, template, current *string
	down, proxyOnly         bool
}
type orcaRelease struct{ version, sha string }
type orcaCache struct {
	orcaRelease
	at int64
}
type orcaJob struct {
	orcaRelease
	from    string
	started int64
	restart []string
}

var (
	orcaPrefix   = regexp.MustCompile(`^[0-9]{1,6}(?:\.[0-9]{1,6}){0,3}`)
	orcaVersion  = regexp.MustCompile(`^[0-9]{1,6}(?:\.[0-9]{1,6}){1,3}$`)
	orcaPackage  = regexp.MustCompile(`^[0-9A-Za-z.+:~-]{1,60}$`)
	orcaDigest   = regexp.MustCompile(`^[0-9a-f]{64}$`)
	orcaUnitPath = regexp.MustCompile(`(?m)^Environment=PATH=(\S+)$`)
)

// OrcaNewer uses up to four leading numeric components and zero padding.
func OrcaNewer(a, b string) bool {
	left, right := orcaPrefix.FindString(a), orcaPrefix.FindString(b)
	if left == "" || right == "" {
		return false
	}
	for left != "" || right != "" {
		var x, y string
		x, left, _ = strings.Cut(left, ".")
		y, right, _ = strings.Cut(right, ".")
		n, _ := strconv.Atoi(x)
		m, _ := strconv.Atoi(y)
		if n != m {
			return n > m
		}
	}
	return false
}
func orcaText(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
func cloneOrcaText(s *string) *string {
	if s == nil {
		return nil
	}
	v := *s
	return &v
}
func orcaPackageName(s string) string {
	if !orcaPackage.MatchString(s) {
		return ""
	}
	return s
}
func (v orcaRelease) valid() bool {
	return orcaVersion.MatchString(v.version) && orcaDigest.MatchString(v.sha)
}
func orcaActive(s string) bool {
	switch s {
	case "active", "activating", "reloading", "deactivating":
		return true
	}
	return false
}

func parseOrcaJob(raw []byte) *orcaJob {
	var doc map[string]json.RawMessage
	if len(raw) > 4096 || json.Unmarshal(raw, &doc) != nil {
		return nil
	}
	var v orcaRelease
	var started *int64
	if json.Unmarshal(doc["to"], &v.version) != nil || json.Unmarshal(doc["sha256"], &v.sha) != nil || !v.valid() || json.Unmarshal(doc["startedAt"], &started) != nil || started == nil {
		return nil
	}
	var from string
	var ids []any
	_ = json.Unmarshal(doc["from"], &from)
	_ = json.Unmarshal(doc["restart"], &ids)
	job := &orcaJob{v, orcaPackageName(from), *started, []string{}}
	for _, item := range ids {
		if id, ok := item.(string); ok && commandID(id) {
			job.restart = append(job.restart, id)
		}
	}
	return job
}
func orcaLines(lines []string) []string {
	out := []string{}
	for _, raw := range lines {
		for _, line := range inventoryLines(raw) {
			cleaned := make([]rune, 0, min(len(line), 300))
			for _, ch := range line {
				if unicode.IsPrint(ch) {
					cleaned = append(cleaned, ch)
				}
				if len(cleaned) == 300 {
					break
				}
			}
			text := string(cleaned)
			if strings.HasPrefix(text, "[orca-update] ") || strings.HasPrefix(text, "[orca-runtime] ") {
				out = append(out, text)
			}
		}
	}
	return slices.Clone(out[max(0, len(out)-12):])
}
func (r *OrcaRuntime) Revision() uint64 { r.mu.Lock(); defer r.mu.Unlock(); return r.revision }
func (r *OrcaRuntime) Down(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.units[id].down
}
func (r *OrcaRuntime) Trace() []OrcaRuntimeStep {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.trace)
}
func (r *OrcaRuntime) Forget(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.units[id]; ok {
		delete(r.units, id)
		r.revision++
	}
}

func (r *OrcaRuntime) observe(q OrcaRuntimeInput) bool {
	if q.Installed != nil {
		r.installed = orcaPackageName(strings.TrimSpace(*q.Installed))
	}
	if q.Latest != nil {
		r.source = orcaRelease{*q.Latest, q.SHA256}
	}
	if q.Job != nil {
		r.job = parseOrcaJob(q.Job)
	}
	if q.ScriptMissing != nil {
		r.scriptMissing = *q.ScriptMissing
	}
	if q.ActiveState != "" {
		r.phase, r.result = q.ActiveState, q.Result
	}
	if q.Lines != nil {
		r.lines = orcaLines(q.Lines)
	}
	if len(q.Units) > 0 && r.units == nil {
		r.units = map[string]orcaProcess{}
	}
	for id, u := range q.Units {
		p := r.units[id]
		if u.MainPID != 0 || u.Exe != "" {
			p.pid = u.MainPID
			p.replaced = strings.HasPrefix(u.Exe, "/opt/Orca/") && strings.HasSuffix(u.Exe, " (deleted)")
			p.down, p.proxyOnly = false, false
		}
		if u.Path != nil {
			p.path = cloneOrcaText(u.Path)
		}
		if u.Template != nil {
			p.template = cloneOrcaText(u.Template)
		}
		if u.Current != nil {
			p.current = cloneOrcaText(u.Current)
		}
		r.units[id] = p
	}
	observed := q.Installed != nil || q.Latest != nil || q.Job != nil || q.ScriptMissing != nil || q.ActiveState != "" || q.Lines != nil || len(q.Units) > 0
	if observed {
		r.revision++
	}
	return observed || q.LookupFailed || q.Running != nil
}

func (r *OrcaRuntime) latest(q OrcaRuntimeInput, force bool) orcaCache {
	if c := r.cache; c != nil && !force {
		ttl := uint64(300)
		if c.valid() {
			ttl = 1800
		}
		if q.Now >= c.at && uint64(q.Now)-uint64(c.at) < ttl {
			return *c
		}
	}
	next := orcaCache{at: q.Now}
	if !q.LookupFailed && r.source.valid() {
		next.orcaRelease = r.source
	}
	if !q.CacheWriteFailed {
		if r.cache == nil || *r.cache != next {
			r.revision++
		}
		r.cache = &next
	}
	return next
}
func (r *OrcaRuntime) status(q OrcaRuntimeInput, byID map[string]Record, live []string, observe bool) OrcaRuntimeStatus {
	out := OrcaRuntimeStatus{Installed: orcaText(r.installed), Ready: !r.scriptMissing, Running: append([]string{}, live...), Stale: []string{}}
	if job := r.job; job != nil {
		state := "failed"
		if orcaActive(r.phase) {
			state = "running"
		} else if r.phase == "inactive" && r.result == "success" {
			state = "done"
		}
		out.Job = &OrcaRuntimeJob{state, orcaText(job.from), job.version, job.started, slices.Clone(job.restart), append([]string{}, r.lines...)}
	}
	cached := r.cache
	if out.Job == nil || out.Job.State != "running" {
		if observe {
			v := r.latest(q, false)
			cached = &v
		}
		for _, id := range live {
			if r.units[id].stale(byID[id].State, true) != "" {
				out.Stale = append(out.Stale, id)
			}
		}
	}
	if cached != nil {
		at := cached.at
		out.CheckedAt = &at
		out.Latest = orcaText(cached.version)
		out.Newer = out.Latest != nil && (r.installed == "" || OrcaNewer(cached.version, r.installed))
	}
	return out
}

// Apply accepts only a synthetic operation. Empty status reads show the
// last observation without changing the clock, release cache or revision.
func (r *OrcaRuntime) Apply(action string, q OrcaRuntimeInput, records []Record) (any, error) {
	if action != "status" && action != "update" && action != "run" && action != "restart-stale" {
		return nil, &SetupError{2, "参数校验", "参数不合法"}
	}
	for id := range q.Units {
		if !commandID(id) {
			return nil, &SetupError{2, "参数校验", "参数不合法"}
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	observed := r.observe(q)
	byID := map[string]Record{}
	live := map[string]bool{}
	for _, u := range records {
		if commandID(u.ID) {
			byID[u.ID] = u
			p := r.units[u.ID]
			if q.Running == nil && u.State == "running" && (!p.down || p.proxyOnly) {
				live[u.ID] = true
			}
		}
	}
	for _, id := range q.Running {
		if commandID(id) {
			live[id] = true
		}
	}
	ids := slices.Sorted(maps.Keys(live))
	switch action {
	case "status":
		return r.status(q, byID, ids, observed), nil
	case "update":
		return r.update(q, ids)
	case "run":
		return r.run(q, byID, ids)
	default:
		return r.restart(q, byID, ids)
	}
}

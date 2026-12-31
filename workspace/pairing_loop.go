package workspace

import (
	"encoding/base64"
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

// PairingJournal is an in-memory synthetic observation. Recent represents
// the already limited 300-line query. Current belongs to InvocationID alone.
// No field may be copied into JSON events, snapshots or replies.
type PairingJournal struct {
	Recent, InvocationID, Current                 string `json:"-"`
	RecentFailed, InvocationFailed, CurrentFailed bool   `json:"-"`
}

var pairingInvocation = regexp.MustCompile("^[0-9a-f]{32}$")

// ObservePairingJournal follows the startup lookup's three possible reads.
// A failed first query is final. A successful one without a browser entry
// may fall back to the service's current run, never to an older run.
func ObservePairingJournal(port int, sample PairingJournal) (AccessView, error) {
	if port < 1 || port > 65535 {
		return AccessView{}, ErrInvalid
	}
	if sample.RecentFailed {
		return AccessView{}, &SetupError{6, "读取链接", "读取链接失败"}
	}
	v, err := ObserveStartupLinks(port, sample.Recent, "")
	if err == nil || err == ErrInvalid || sample.InvocationFailed {
		return v, err
	}
	id := strings.TrimFunc(sample.InvocationID, func(r rune) bool {
		return unicode.IsSpace(r) || r >= 0x1c && r <= 0x1f
	})
	if !pairingInvocation.MatchString(id) || sample.CurrentFailed {
		return v, err
	}
	if len(sample.Current) > 1<<20 {
		return AccessView{}, ErrInvalid
	}
	// The fallback query filters by the two service labels but has no
	// 300-line cutoff. Filtering a full synthetic run is intentional.
	var entries strings.Builder
	for line := range strings.SplitSeq(sample.Current, "\n") {
		if !strings.HasPrefix(line, "Web client URL: ") && !strings.HasPrefix(line, "Pairing URL: ") {
			continue
		}
		if entries.Len() != 0 {
			entries.WriteByte('\n')
		}
		entries.WriteString(line)
	}
	return ObserveStartupLinks(port, "", entries.String())
}

const sampleInvocation = "0123456789abcdef0123456789abcdef"

func sampleInvitation(port int, wrongPort bool) string {
	if wrongPort {
		port++
	}
	const marker = "offline-fixture"
	body, _ := json.Marshal(map[string]any{"v": 2, "endpoint": "ws://127.0.0.1:" + strconv.Itoa(port), "deviceToken": marker, "publicKeyB64": marker})
	return pairPrefix + base64.RawURLEncoding.EncodeToString(body)
}

func sampleEntries(port int, offer string) string {
	return "Web client URL: http://127.0.0.1:" + strconv.Itoa(port) + "/\nPairing URL: " + offer
}

// ValidPairingSample lists the synthetic startup outcomes a timer can
// consume. Neither raw journal content nor an invocation ID is accepted.
func ValidPairingSample(kind string) bool {
	switch kind {
	case "ok", "missing", "browser-only", "wrong-port", "rotated", "recent-failed",
		"invocation-failed", "invocation-invalid", "current-failed", "unrelated", "split":
		return true
	}
	return false
}

// PairingSample observes only the specified allocation. A positive
// observation alone does not change either the chat or the file grant.
func (m *Manager) PairingSample(id, kind string) (AccessView, error) {
	if !ValidPairingSample(kind) {
		return AccessView{}, ErrInvalid
	}
	rec, ok := m.Get(id)
	if !ok || rec.State == "destroyed" {
		return AccessView{}, setupUnknown()
	}
	return pairingSample(rec, kind)
}

func pairingSample(rec Record, kind string) (AccessView, error) {
	switch kind {
	case "ok", "missing", "browser-only", "wrong-port", "rotated":
		return accessForRecord(rec, false, AccessFixture{Missing: kind == "missing", BrowserOnly: kind == "browser-only",
			WrongPort: kind == "wrong-port", Rotated: kind == "rotated"})
	}
	offer := sampleInvitation(rec.Port, false)
	q := PairingJournal{InvocationID: sampleInvocation, Current: sampleEntries(rec.Port, offer)}
	switch kind {
	case "recent-failed":
		q.RecentFailed = true
	case "invocation-failed":
		q.InvocationFailed = true
	case "invocation-invalid":
		q.InvocationID = "invalid"
	case "current-failed":
		q.CurrentFailed = true
	case "unrelated":
		q.Current = sampleEntries(rec.Port, "") + "\nother: " + offer
	case "split":
		q.Recent = offer
		q.Current = sampleEntries(rec.Port, "")
	}
	return ObservePairingJournal(rec.Port, q)
}

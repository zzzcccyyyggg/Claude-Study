package workspace

import (
	"encoding/base64"
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const pairPrefix = "orca://pair?code="

var (
	pairDevice   = regexp.MustCompile("^[a-zA-Z0-9_-]{1,128}$")
	installation = regexp.MustCompile("^[a-f0-9]{8}-[a-f0-9]{4}-4[a-f0-9]{3}-[89ab][a-f0-9]{3}-[a-f0-9]{12}$")
	bindingChars = regexp.MustCompile("^[a-zA-Z0-9_-]{43}$")
)

func opaqueField(s string) bool {
	if len(s) == 0 || len(s) > 1500 || strings.Contains(s, "://") {
		return false
	}
	for _, c := range s {
		if c < '!' || c > '~' {
			return false
		}
	}
	return true
}

// ValidPairing validates the transport envelope only. It never contacts an
// endpoint, verifies identity or returns any fields of the invitation.
func ValidPairing(line string, port int) bool {
	code, ok := strings.CutPrefix(line, pairPrefix)
	if !ok || port < 1 || port > 65535 || len(code) == 0 || len(code) > 1900 || strings.ContainsAny(code, "\r\n") {
		return false
	}
	text, e := base64.RawURLEncoding.DecodeString(code)
	if e != nil || len(text) > 1500 || !utf8.Valid(text) || !json.Valid(text) {
		return false
	}
	members, e := panelObject(text)
	if e != nil || string(members["v"]) != "2" {
		return false
	}
	for key := range members {
		switch key {
		case "v", "endpoint", "deviceToken", "publicKeyB64", "pairedDeviceId", "scope", "hostDescriptor":
		default:
			return false
		}
	}
	read := func(k string) string {
		var s string
		if json.Unmarshal(members[k], &s) != nil {
			return ""
		}
		return s
	}
	if read("endpoint") != "ws://127.0.0.1:"+strconv.Itoa(port) || !opaqueField(read("deviceToken")) || !opaqueField(read("publicKeyB64")) {
		return false
	}
	if _, ok := members["pairedDeviceId"]; ok && !pairDevice.MatchString(read("pairedDeviceId")) {
		return false
	}
	if _, ok := members["scope"]; ok {
		if s := read("scope"); s != "mobile" && s != "runtime" {
			return false
		}
	}
	if raw, ok := members["hostDescriptor"]; ok {
		fields, err := panelObject(raw)
		if err != nil {
			return false
		}
		var id, binding string
		for key := range fields {
			if key != "installationId" && key != "machineBinding" {
				return false
			}
		}
		if json.Unmarshal(fields["installationId"], &id) != nil || !installation.MatchString(id) {
			return false
		}
		if data, ok := fields["machineBinding"]; ok && string(data) != "null" {
			if json.Unmarshal(data, &binding) != nil || !bindingChars.MatchString(binding) {
				return false
			}
		}
	}
	return true
}

// AccessView contains only a result and origin. Returning journal
// text, query parameters or device material would expose them to history.
type AccessView struct {
	Port    int    `json:"port"`
	Browser bool   `json:"browser"`
	Pairing bool   `json:"pairing"`
	Source  string `json:"source"`
}

func linkEnd(c rune) bool { return unicode.IsSpace(c) || strings.ContainsRune("\"'<>", c) }

// ObserveStartupLinks accepts only synthetic snapshots. The second
// snapshot must be scoped to this invocation by the caller.
func ObserveStartupLinks(port int, recent, current string) (AccessView, error) {
	if port < 1 || port > 65535 || len(recent) > 1<<20 || len(current) > 1<<20 {
		return AccessView{}, ErrInvalid
	}
	prefix := "http://127.0.0.1:" + strconv.Itoa(port)
	hasBrowser := func(text string) bool {
		for {
			_, tail, ok := strings.Cut(text, prefix)
			if !ok {
				return false
			}
			c, _ := utf8.DecodeRuneInString(tail)
			if tail == "" || tail[0] == '/' || linkEnd(c) {
				return true
			}
			text = tail
		}
	}
	text, source := recent, "recent"
	if !hasBrowser(text) {
		text, source = current, "invocation"
		if !hasBrowser(text) {
			return AccessView{}, &SetupError{6, "读取链接", "读取链接失败"}
		}
	}
	v := AccessView{Port: port, Source: source, Browser: true}
	// Consume the entire candidate before looking for the next one. A
	// nested marker in another invitation's query is not a second offer.
	const invitation = "orca://pair?"
	for {
		_, tail, ok := strings.Cut(text, invitation)
		if !ok {
			break
		}
		n := strings.IndexFunc(tail, linkEnd)
		if n < 0 {
			n = len(tail)
		}
		if n <= 1900+len("code=") && ValidPairing(invitation+tail[:n], port) {
			v.Pairing = true
		}
		text = tail[n:]
	}
	return v, nil
}

// ObserveNewOffer models the one-shot command. The status for an old
// installation is distinct so the operator can request the startup view.
func ObserveNewOffer(rec Record, success bool, exit int, output string) (AccessView, error) {
	const step = "Orca 配对码"
	if !commandID(rec.ID) || rec.State == "destroyed" {
		return AccessView{}, setupUnknown()
	}
	if rec.State != "running" {
		return AccessView{}, &SetupError{3, step, "这一套没有在运行"}
	}
	if !success || exit != 0 {
		msg := "Orca 没有给出配对链接，稍后再试"
		switch exit {
		case 3:
			msg = "这一套里还没有 orca 命令行，等 Orca 启动好再试"
		case 4:
			return AccessView{}, &SetupError{3, "Orca 版本", "这台服务器上的 Orca 版本不能现做配对码，先在管理页面更新 Orca"}
		case 5:
			msg += "；还不行就把这一套停止再启动"
		}
		return AccessView{}, &SetupError{6, step, msg}
	}
	line := strings.TrimSuffix(output, "\n")
	if len(output) > 8192 || !ValidPairing(line, rec.Port) {
		return AccessView{}, &SetupError{6, step, "Orca 给的配对链接不是这一套自己的，已拒绝"}
	}
	return AccessView{Port: rec.Port, Pairing: true, Source: "fresh"}, nil
}

// AccessFixture intentionally has no fields for URLs, tokens or logs.
// Its constants are inert test markers and cannot authenticate a device.
type AccessFixture struct {
	Rotated     bool `json:"rotated,omitempty"`
	BrowserOnly bool `json:"browserOnly,omitempty"`
	Missing     bool `json:"missing,omitempty"`
	WrongPort   bool `json:"wrongPort,omitempty"`
	Exit        int  `json:"exit,omitempty"`
}

func (m *Manager) Access(id string, fresh bool, q AccessFixture) (AccessView, error) {
	rec, ok := m.Get(id)
	if !ok || rec.State == "destroyed" {
		return AccessView{}, setupUnknown()
	}
	return accessForRecord(rec, fresh, q)
}

// accessForRecord accepts an allocation snapshot so the link operation can
// examine the current target without releasing the manager lock.
func accessForRecord(rec Record, fresh bool, q AccessFixture) (AccessView, error) {
	if fresh && (q.Rotated || q.BrowserOnly) || !fresh && q.Exit != 0 || q.Exit < 0 || q.Exit > 255 {
		return AccessView{}, ErrInvalid
	}
	candidate := sampleInvitation(rec.Port, q.WrongPort)
	if q.Missing || q.BrowserOnly {
		candidate = ""
	}
	if fresh {
		return ObserveNewOffer(rec, q.Exit == 0, q.Exit, candidate)
	}
	var sample PairingJournal
	if !q.Missing {
		sample.Recent = sampleEntries(rec.Port, candidate)
	}
	if q.Rotated {
		sample.InvocationID, sample.Current, sample.Recent = sampleInvocation, sample.Recent, ""
	}
	return ObservePairingJournal(rec.Port, sample)
}

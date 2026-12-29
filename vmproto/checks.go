package vmproto

import (
	"errors"
	"net/url"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const MaxRead = 256 << 10

var jobID = regexp.MustCompile("^[A-Za-z0-9_-]{1,40}$")
var toolID = regexp.MustCompile("^(java|node|python|go|maven|gradle)@[0-9]{1,4}([.][0-9]{1,4}){0,2}$")

func (e *Error) Error() string {
	if e.Msg == "" {
		return e.Code
	}
	return e.Code + ": " + e.Msg
}
func (q ExecRead) Validate() error {
	if !jobID.MatchString(q.ID) {
		return bad("id")
	}
	if q.Offset < 0 || q.Max < 0 || q.Max > MaxRead || q.WaitMs < 0 || q.WaitMs > 30000 {
		return bad("range")
	}
	return nil
}
func (q ExecSignal) Validate() error {
	if !jobID.MatchString(q.ID) {
		return bad("id")
	}
	if q.Signal != "term" && q.Signal != "kill" {
		return bad("signal")
	}
	return nil
}
func (q Hello) Validate() error {
	if q.Role != "agent" && q.Role != "station" {
		return bad("role")
	}
	if len(q.Nonce) != 32 {
		return bad("nonce")
	}
	if q.Version <= 0 {
		return bad("version")
	}
	return nil
}

func (q DesktopOpen) Validate() error {
	invalid := errors.New("只可打开虚拟机的 http(s) 回环地址")
	if len(q.URL) == 0 || len(q.URL) >= 4096 || !utf8.ValidString(q.URL) || strings.Contains(q.URL, "\\") ||
		strings.IndexFunc(q.URL, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) }) >= 0 {
		return invalid
	}
	u, err := url.Parse(q.URL)
	if err != nil || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return invalid
	}
	host := u.Hostname()
	switch host {
	case "::1":
		host = "[::1]"
	case "127.0.0.1", "localhost":
	default:
		return invalid
	}
	if port := u.Port(); port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n <= 0 || n > 65535 || strconv.Itoa(n) != port {
			return invalid
		}
		host += ":" + port
	}
	if host != u.Host {
		return invalid
	}
	return nil
}

func (q ToolchainRequest) IsOwnerRemove() bool {
	return q.Op == "owner-apt-remove" && q.Tool == "" && q.SHA256 == "" && len(q.Packages) == 1 && ValidAptPackage(q.Packages[0])
}
func (q ToolchainRequest) Validate() error {
	switch q.Op {
	case "list":
		if q.Tool == "" && q.SHA256 == "" && len(q.Packages) == 0 {
			return nil
		}
	case "rm":
		if toolID.MatchString(q.Tool) && q.SHA256 == "" && len(q.Packages) == 0 {
			return nil
		}
	case "add":
		pins, err := Catalog(runtime.GOARCH)
		if err != nil {
			return err
		}
		for _, p := range pins {
			if p.ID == q.Tool && p.SHA256 == q.SHA256 && len(q.Packages) == 0 {
				return nil
			}
		}
	case "apt":
		if q.Tool == "" && q.SHA256 == "" && len(q.Packages) > 0 && len(q.Packages) <= 32 {
			seen := map[string]bool{}
			for _, name := range q.Packages {
				if !ValidAptPackage(name) || seen[name] {
					return errors.New("invalid or repeated Debian package name")
				}
				seen[name] = true
			}
			return nil
		}
	}
	return errors.New("invalid toolchain request")
}

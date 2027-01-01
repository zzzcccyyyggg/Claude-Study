package gate

// SSH authentication parsing recovered from the deployed compute-gate.  The
// helpers only parse already supplied text.  They do not read SSH files,
// inspect the current user, open sockets, or grant a session.

import (
	"encoding/base64"
	"errors"
	"regexp"
	"strings"

	"wscompute/pcagent"
)

var authPairIDPattern = regexp.MustCompile(`^[0-9a-f]{16}$`)

var ErrComputeAuth = errors.New("invalid compute-gate SSH authorization")

// ComputeAuthorization is the result of matching one SSH ed25519 key against
// the root-owned compute authorized_keys text. Mode is station or pair. PairID
// is set only for a one-time pair key. Node preserves the verified station
// suffix used by the deployed cedar/pine gateway.
type ComputeAuthorization struct {
	Mode   string
	PairID string
	Node   string
}

// AuthenticateComputeKey matches SSH_USER_AUTH-style text against an
// authorized_keys file. It preserves the original forced-command comments
// compute-station, compute-station:pine, compute-station:cedar,
// compute-station-2, compute-station-3 and compute-pair-<16 hex>.
//
// A matching key with an unknown comment is rejected. A missing match,
// ambiguous authentication text, malformed ed25519 key, or empty input is
// rejected as well.
func AuthenticateComputeKey(authText, authorizedKeys string) (ComputeAuthorization, error) {
	key, err := authenticatedEd25519Key(authText)
	if err != nil {
		return ComputeAuthorization{}, err
	}
	for _, raw := range strings.Split(authorizedKeys, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		kind, rest := authField(line)
		if kind != pcagent.SSHEd25519 {
			// authorized_keys permits one leading options field. The lexer
			// keeps spaces inside command quotes together.
			kind, rest = authField(rest)
		}
		token, rest := authField(rest)
		comment, _ := authField(rest)
		if kind != pcagent.SSHEd25519 || token != key {
			continue
		}
		return authorizationComment(comment)
	}
	return ComputeAuthorization{}, ErrComputeAuth
}

func authenticatedEd25519Key(text string) (string, error) {
	var key string
	for _, raw := range strings.Split(text, "\n") {
		fields := strings.Fields(raw)
		if len(fields) < 3 || fields[0] != "publickey" || fields[1] != pcagent.SSHEd25519 {
			continue
		}
		candidate := fields[2]
		if _, err := pcagent.Ed25519PublicKeyFingerprint(pcagent.SSHEd25519 + " " + candidate); err != nil {
			return "", ErrComputeAuth
		}
		if key != "" && key != candidate {
			return "", ErrComputeAuth
		}
		key = candidate
	}
	if key == "" {
		return "", ErrComputeAuth
	}
	// Keep the raw token for byte-for-byte matching while ensuring the value
	// really is a canonical ed25519 key blob.
	blob, err := base64.StdEncoding.DecodeString(key)
	if err != nil || len(blob) == 0 {
		return "", ErrComputeAuth
	}
	return key, nil
}

func authorizationComment(comment string) (ComputeAuthorization, error) {
	switch comment {
	case "compute-station", "compute-station-2", "compute-station-3":
		return ComputeAuthorization{Mode: "station"}, nil
	case "compute-station:pine":
		return ComputeAuthorization{Mode: "station", Node: "pine"}, nil
	case "compute-station:cedar":
		return ComputeAuthorization{Mode: "station", Node: "cedar"}, nil
	}
	const prefix = "compute-pair-"
	if strings.HasPrefix(comment, prefix) {
		id := strings.TrimPrefix(comment, prefix)
		if authPairIDPattern.MatchString(id) {
			return ComputeAuthorization{Mode: "pair", PairID: id}, nil
		}
	}
	return ComputeAuthorization{}, ErrComputeAuth
}

// authField splits one authorized_keys field while preserving spaces inside a
// quoted options field. It mirrors the original gateway's small lexer and
// intentionally does not unescape or interpret options.
func authField(s string) (string, string) {
	quoted := false
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			if quoted && i+1 < len(s) {
				i++
			}
		case '"':
			quoted = !quoted
		case ' ', '\t':
			if !quoted {
				return s[:i], strings.TrimSpace(s[i:])
			}
		}
	}
	return s, ""
}

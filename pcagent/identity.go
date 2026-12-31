package pcagent

// Deployment identity is a local preflight record for an installed gate.
//
// The original deployment hands the computer an SSH private key and keeps the
// pending pair record on the host.  The replay project does not have a real
// SSH transport, so it cannot prove that a remote station owns that key.  This
// record deliberately stays local.  It binds an explicit gate route to the
// pair id, public-key fingerprint and a digest of the token supplied by the
// installer.  It is checked before opening the Unix socket when the caller
// opts into --identity-file.  It never dials a network address or changes the
// stream.pc wire format.

import (
	"bytes"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const (
	DeploymentIdentityVersion = 1
	identityMaxBytes          = 16 << 10
)

var (
	identityPairIDRE = regexp.MustCompile(`^[0-9a-f]{16}$`)
	identityDigestRE = regexp.MustCompile(`^[0-9a-f]{64}$`)
	identityOpaqueRE = regexp.MustCompile(`^[\x21-\x7e]{8,200}$`)
)

// DeploymentIdentity is intentionally made up of public metadata and a token
// digest.  The clear-text token is never persisted by this package.
type DeploymentIdentity struct {
	Version        int    `json:"v"`
	Socket         string `json:"socket"`
	PairID         string `json:"pairId"`
	KeyFingerprint string `json:"keyFingerprint"`
	TokenSHA256    string `json:"tokenSha256"`
	ExpiresAt      string `json:"expiresAt,omitempty"`
}

// LoadDeploymentIdentity reads an explicitly supplied local file.  The path,
// file type, size, permissions and JSON fields are checked before any value is
// returned.  Errors are intentionally generic and never echo token material.
func LoadDeploymentIdentity(path string) (DeploymentIdentity, error) {
	var out DeploymentIdentity
	if path == "" || !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return out, ErrRefused
	}
	st, err := os.Lstat(path)
	if err != nil {
		return out, err
	}
	if err := validateIdentityFile(st); err != nil {
		return out, err
	}
	f, err := os.Open(path)
	if err != nil {
		return out, err
	}
	defer f.Close()
	// Lstat and Open are separate operations.  Re-check the opened inode so a
	// concurrent rename or symlink replacement cannot turn the preflight into a
	// read of a different file.
	opened, err := f.Stat()
	if err != nil || !os.SameFile(st, opened) {
		return out, ErrRefused
	}
	if err := validateIdentityFile(opened); err != nil {
		return out, err
	}
	raw, err := io.ReadAll(io.LimitReader(f, identityMaxBytes+1))
	if err != nil || len(raw) > identityMaxBytes {
		return out, ErrRefused
	}
	if err := decodeIdentity(raw, &out); err != nil {
		return out, err
	}
	if err := out.validateShape(); err != nil {
		return DeploymentIdentity{}, err
	}
	return out, nil
}

// decodeIdentity rejects unknown and duplicate object keys.  encoding/json's
// default duplicate-key behavior is unsuitable for a credential preflight
// because a later duplicate silently replaces the first value.
func decodeIdentity(raw []byte, out *DeploymentIdentity) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	tok, err := dec.Token()
	if err != nil || tok != json.Delim('{') {
		return ErrRefused
	}
	fields := make(map[string]json.RawMessage, 6)
	for dec.More() {
		key, ok := mustStringToken(dec)
		if !ok || fields[key] != nil {
			return ErrRefused
		}
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			return ErrRefused
		}
		fields[key] = value
	}
	tok, err = dec.Token()
	if err != nil || tok != json.Delim('}') {
		return ErrRefused
	}
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return ErrRefused
	}
	allowed := map[string]bool{
		"v": true, "socket": true, "pairId": true,
		"keyFingerprint": true, "tokenSha256": true, "expiresAt": true,
	}
	for key := range fields {
		if !allowed[key] {
			return ErrRefused
		}
	}
	canonical, err := json.Marshal(fields)
	if err != nil || json.Unmarshal(canonical, out) != nil {
		return ErrRefused
	}
	return nil
}

func mustStringToken(dec *json.Decoder) (string, bool) {
	tok, err := dec.Token()
	value, ok := tok.(string)
	return value, err == nil && ok
}

func (d DeploymentIdentity) validateShape() error {
	if d.Version != DeploymentIdentityVersion || !ValidGateSocketRoute(d.Socket) ||
		!identityPairIDRE.MatchString(d.PairID) || !identityOpaqueRE.MatchString(d.KeyFingerprint) ||
		!identityDigestRE.MatchString(d.TokenSHA256) {
		return ErrRefused
	}
	if d.ExpiresAt != "" {
		if _, err := time.Parse(time.RFC3339, d.ExpiresAt); err != nil {
			return ErrRefused
		}
	}
	return nil
}

// ValidateForSocket binds the manifest to the exact route the caller is about
// to open.  It also checks expiry using now.  No network or socket operation
// happens here.
func (d DeploymentIdentity) ValidateForSocket(socket string, now time.Time) error {
	if err := d.validateShape(); err != nil || socket == "" || socket != d.Socket {
		return ErrRefused
	}
	if d.ExpiresAt != "" {
		expires, _ := time.Parse(time.RFC3339, d.ExpiresAt)
		if now.IsZero() {
			now = time.Now()
		}
		if !now.Before(expires) {
			return ErrRefused
		}
	}
	return nil
}

// VerifyToken compares a caller-provided token to the stored digest.  The
// token is only held by the caller and is never included in an error.
func (d DeploymentIdentity) VerifyToken(token []byte) bool {
	if d.validateShape() != nil || len(token) == 0 {
		return false
	}
	sum := sha256.Sum256(token)
	got := hex.EncodeToString(sum[:])
	return subtle.ConstantTimeCompare([]byte(got), []byte(strings.ToLower(d.TokenSHA256))) == 1
}

// MarshalIdentity is used by offline deployment tooling to create a manifest
// without ever writing a clear-text token.  It performs the same validation as
// the loader and produces deterministic JSON for audit fixtures.
func MarshalIdentity(d DeploymentIdentity) ([]byte, error) {
	if err := d.validateShape(); err != nil {
		return nil, err
	}
	b, err := json.Marshal(d)
	if err != nil {
		return nil, fmt.Errorf("identity: %w", err)
	}
	return append(b, '\n'), nil
}

package workspace

import (
	"io"
	"regexp"
	"strings"
	"time"
	"wscompute/pcagent"
)

// PairFileRequest contains the already-issued one-time pairing id and the
// endpoint metadata that the computer installer needs.  BuildPairFile is a
// pure in-memory constructor.  It does not write a key file, update the
// workspace registry, invoke ssh, or contact the endpoint.
type PairFileRequest struct {
	PairID string
	User   string
	Host   string
	Port   int
	Socket string
	Token  []byte
	Expiry *time.Time
	Random io.Reader
	// HostKey and HostFingerprint are optional offline metadata. When present,
	// they pin the station's ed25519 SSH host key for the live installer. The
	// default empty values preserve the offline-only package boundary.
	HostKey         string
	HostFingerprint string
}

// PairFile is the recovered pair-file payload.  Key is an OpenSSH private-key
// PEM block.  AuthorizedKey is the one-time root-owned authorized_keys line.
// Identity contains only public route metadata and a SHA-256 token digest.
type PairFile struct {
	V               int                        `json:"v"`
	User            string                     `json:"user"`
	Host            string                     `json:"host"`
	Port            int                        `json:"port"`
	Socket          string                     `json:"socket"`
	PairID          string                     `json:"pairId"`
	Expires         string                     `json:"expires"`
	Key             string                     `json:"key"`
	PublicKey       string                     `json:"publicKey"`
	Fingerprint     string                     `json:"fingerprint"`
	AuthorizedKey   string                     `json:"authorizedKey"`
	Identity        pcagent.DeploymentIdentity `json:"identity"`
	HostKey         string                     `json:"hostKey,omitempty"`
	HostFingerprint string                     `json:"hostFingerprint,omitempty"`
}

var (
	pairFileUserRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,31}$`)
	pairFileHostRE = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9.:-]{0,251}[A-Za-z0-9])?$`)
)

// BuildPairFile reconstructs the original pair-file material while keeping
// the offline boundary explicit.  A nil expiry means the original forever
// sentinel, 9999-12-31T23:59:59Z.  A zero expiry is invalid.
func BuildPairFile(q PairFileRequest) (PairFile, error) {
	if !pairFileUserRE.MatchString(q.User) || q.Host == "" || strings.ContainsAny(q.Host, "\r\n\x00") || !pairFileHostRE.MatchString(q.Host) {
		return PairFile{}, ErrInvalid
	}
	if q.Port == 0 {
		q.Port = 22
	}
	if q.Port < 1 || q.Port > 65535 || q.Socket == "" || len(q.Token) == 0 {
		return PairFile{}, ErrInvalid
	}
	if (q.HostKey == "") != (q.HostFingerprint == "") {
		return PairFile{}, ErrInvalid
	}
	if q.HostKey != "" {
		fp, err := pcagent.Ed25519PublicKeyFingerprint(q.HostKey)
		if err != nil || fp != q.HostFingerprint {
			return PairFile{}, ErrInvalid
		}
	}
	expires := q.Expiry
	if expires != nil && expires.IsZero() {
		return PairFile{}, ErrInvalid
	}
	bundle, err := pcagent.BuildPairingBundle(q.PairID, q.Socket, q.Token, expires, q.Random)
	if err != nil {
		return PairFile{}, ErrInvalid
	}
	expiresText := "9999-12-31T23:59:59Z"
	if expires != nil {
		expiresText = expires.UTC().Format(time.RFC3339)
	}
	return PairFile{
		V:               1,
		User:            q.User,
		Host:            q.Host,
		Port:            q.Port,
		Socket:          q.Socket,
		PairID:          q.PairID,
		Expires:         expiresText,
		Key:             string(bundle.Material.PrivateKey),
		PublicKey:       bundle.Material.PublicKey,
		Fingerprint:     bundle.Material.Fingerprint,
		AuthorizedKey:   bundle.AuthorizedKey,
		Identity:        bundle.Identity,
		HostKey:         q.HostKey,
		HostFingerprint: q.HostFingerprint,
	}, nil
}

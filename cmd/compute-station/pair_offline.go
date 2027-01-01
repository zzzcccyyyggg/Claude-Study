package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"wscompute/pcagent"
)

// offlinePairFile is the server-side pair-file payload produced by
// workspace.BuildPairFile.  The dry-run path validates the material without
// writing a key, changing station state, or opening SSH.
type offlinePairFile struct {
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
	HostKey         string                     `json:"hostKey"`
	HostFingerprint string                     `json:"hostFingerprint"`
}

var (
	offlinePairUser = regexp.MustCompile(`^ws0[1-8]c$`)
	offlinePairHost = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9.:-]{0,251}[A-Za-z0-9])?$`)
	offlinePairID   = regexp.MustCompile(`^[0-9a-f]{16}$`)
	offlinePairFP   = regexp.MustCompile(`^SHA256:[A-Za-z0-9_-]{20,64}$`)
)

// dryRunPair validates the recovered pair-file shape and prints only public
// metadata. It deliberately has no filesystem output besides reading the
// caller-supplied input and never invokes an SSH client.
func dryRunPair(args []string) error {
	if len(args) != 2 || args[0] != "--pair-file" {
		return errors.New("usage: compute-station pair --dry-run --pair-file <file>")
	}
	path := args[1]
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || strings.ContainsAny(path, "\x00\r\n") {
		return errors.New("pair file path must be an absolute clean path")
	}
	if err := rejectSymlinkAncestors(path); err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return errors.New("invalid or unreadable pair file")
	}
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Size() > 256<<10 {
		return errors.New("invalid or unreadable pair file")
	}
	raw, err := os.ReadFile(path)
	if err != nil || !json.Valid(raw) {
		return errors.New("invalid or unreadable pair file")
	}
	var doc offlinePairFile
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&doc); err != nil {
		return errors.New("invalid or unreadable pair file")
	}
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return errors.New("invalid or unreadable pair file")
	}
	if err := validateOfflinePairFile(doc); err != nil {
		return err
	}
	// Keep the output useful for an operator while avoiding private material.
	fmt.Printf("offline pair file valid: user=%s host=%s port=%d pairId=%s expires=%s\n", doc.User, doc.Host, doc.Port, doc.PairID, doc.Expires)
	return nil
}

func validateOfflinePairFile(doc offlinePairFile) error {
	if doc.V != 1 || !offlinePairUser.MatchString(doc.User) || !offlinePairHost.MatchString(doc.Host) ||
		doc.Port < 1 || doc.Port > 65535 || !pcagent.ValidGateSocketRoute(doc.Socket) ||
		!offlinePairID.MatchString(doc.PairID) || !offlinePairFP.MatchString(doc.Fingerprint) ||
		!strings.HasPrefix(doc.PublicKey, pcagent.SSHEd25519+" ") || doc.Key == "" || doc.AuthorizedKey == "" {
		return errors.New("invalid offline pair-file metadata")
	}
	block, rest := pem.Decode([]byte(doc.Key))
	if block == nil || block.Type != "OPENSSH PRIVATE KEY" || len(rest) != 0 {
		return errors.New("invalid offline private key")
	}
	if err := pcagent.ValidatePairAuthorizedKeyLine(doc.AuthorizedKey, doc.PairID, time.Now()); err != nil {
		return errors.New("invalid offline authorized key")
	}
	entry, err := pcagent.ParseComputeAuthorizedKey(doc.AuthorizedKey)
	if err != nil {
		return errors.New("invalid offline authorized key")
	}
	publicFields := strings.Fields(doc.PublicKey)
	if len(publicFields) != 2 || publicFields[0] != pcagent.SSHEd25519 || publicFields[1] != entry.Blob {
		return errors.New("offline public key does not match authorized key")
	}
	publicBlob, err := base64.StdEncoding.DecodeString(publicFields[1])
	if err != nil || len(publicBlob) < 4 {
		return errors.New("invalid offline public key")
	}
	sum := sha256.Sum256(publicBlob)
	if got := "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:]); got != doc.Fingerprint {
		return errors.New("offline public key fingerprint mismatch")
	}
	if err := doc.Identity.ValidateForSocket(doc.Socket, time.Now()); err != nil || doc.Identity.PairID != doc.PairID {
		return errors.New("invalid offline deployment identity")
	}
	if doc.Expires == "" {
		return errors.New("invalid offline expiry")
	}
	if _, err := time.Parse(time.RFC3339, doc.Expires); err != nil {
		return errors.New("invalid offline expiry")
	}
	if (doc.HostKey == "") != (doc.HostFingerprint == "") {
		return errors.New("invalid offline host key pin")
	}
	if doc.HostKey != "" {
		fp, err := pcagent.Ed25519PublicKeyFingerprint(doc.HostKey)
		if err != nil || fp != doc.HostFingerprint {
			return errors.New("invalid offline host key pin")
		}
	}
	return nil
}

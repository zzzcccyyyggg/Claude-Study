package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"io"
	"sync"
	"wscompute/proto"
)

// Only the transfer cleanup shape can outlive authorization. No command
// path, data, offsets, or commit fields are permitted on this exception.
func folderRelease(m proto.Msg) bool {
	if m.T != "fixture.folder" || len(m.Body) > 256 {
		return false
	}
	d := json.NewDecoder(bytes.NewReader(m.Body))
	if v, e := d.Token(); e != nil || v != json.Delim('{') {
		return false
	}
	var op, token string
	fields := map[string]*string{"op": &op, "xfer": &token}
	for d.More() {
		k, e := d.Token()
		if e != nil {
			return false
		}
		key, ok := k.(string)
		if !ok || fields[key] == nil || d.Decode(fields[key]) != nil {
			return false
		}
		delete(fields, key)
	}
	if t, e := d.Token(); e != nil || t != json.Delim('}') || op != "release" || len(token) != 32 {
		return false
	}
	if _, e := d.Token(); e != io.EOF {
		return false
	}
	_, err := hex.DecodeString(token)
	return err == nil
}
func folderChanged(m, reply proto.Msg) bool {
	if reply.T != "reply" {
		return false
	}
	if m.T == "put" || m.T == "rm" {
		return true
	}
	var q struct {
		Op string `json:"op"`
	}
	return m.T == "fixture.folder" && m.Decode(&q) == nil && q.Op == "commit"
}

type folderRequest struct {
	ctx context.Context
	msg proto.Msg
}

// Queued requests keep the context from their original permission epoch.
// Revocation cancels both the queue and a worker waiting on the file lane.
// Re-enabling a tier cannot revive a request from a previous epoch.
type fileAuthority struct {
	mu          sync.Mutex
	session     context.Context
	allowed     grants
	nativeReady bool
	active      context.Context
	cancel      context.CancelFunc
}

func (a *fileAuthority) refreshLocked() {
	if a.allowed.task || a.allowed.native && a.nativeReady {
		if a.active == nil {
			a.active, a.cancel = context.WithCancel(a.session)
		}
	} else if a.active != nil {
		a.cancel()
		a.active, a.cancel = nil, nil
	}
}
func (a *fileAuthority) setPolicy(g grants) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.allowed = g
	a.refreshLocked()
}
func (a *fileAuthority) setNative(ready bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.nativeReady = ready
	a.refreshLocked()
}
func (a *fileAuthority) request(m proto.Msg) (folderRequest, bool) {
	if folderRelease(m) {
		return folderRequest{a.session, m}, true
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.active == nil {
		return folderRequest{}, false
	}
	return folderRequest{a.active, m}, true
}

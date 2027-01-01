package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"slices"
	"time"

	"wscompute/station"
)

// Only the transient operatorPanel holds a pending observation. The nonce
// separates two test sessions at the same epoch. It is not a login token,
// a station protocol field or part of any saved workspace.
type operatorReconnect struct {
	Epoch uint64 `json:"epoch"`
	Nonce string `json:"nonce"`
}

// Both a successful pairing and a disconnection invalidate an old replay.
// Only an explicit reconnect on the initial synthetic station can start one.
func (p *operatorPanel) replayTransition(q operatorRequest, r station.VMUIReply) {
	p.reconnect = nil
	if q.Path != "/api/connection" || r.Status != 200 || p.view.Status.Account != "" {
		return
	}
	var edge struct {
		Disconnected *bool `json:"disconnected"`
	}
	if json.Unmarshal(q.Body, &edge) == nil && edge.Disconnected != nil && !*edge.Disconnected {
		p.reconnect = &operatorReconnect{Epoch: p.view.ConnectionEpoch()}
	}
}

// Reject aliases, duplicate keys (including the body) and even empty
// binary/sample fields for these two local events. Other envelopes retain
// their existing parsing and compatibility rules.
func validConnectionEnvelope(raw []byte, path string) bool {
	if path != "connection.request" && path != "connection.confirm" {
		return true
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || fields["method"] == nil || fields["path"] == nil ||
		!nativeUnique(json.NewDecoder(bytes.NewReader(raw)), 0, true) {
		return false
	}
	if path == "connection.request" {
		return len(fields) == 2
	}
	return len(fields) == 3 && fields["body"] != nil
}

func (p *operatorPanel) connectionFixture(ctx context.Context, now time.Time, q operatorRequest) operatorReply {
	bad := operatorReply{Status: 400, Body: "无效的模拟连接事件"}
	stale := operatorReply{Status: 409, Body: "没有相符的待确认模拟连接"}
	if q.Method != "FIXTURE" || q.Binary != nil || q.ContentType != "" || q.Sample != "" {
		return bad
	}
	var epoch *uint64
	var nonce string
	var allowed []string
	if q.Path == "connection.confirm" {
		var fields map[string]json.RawMessage
		if json.Unmarshal(q.Body, &fields) != nil || len(fields) != 3 ||
			json.Unmarshal(fields["epoch"], &epoch) != nil || epoch == nil ||
			json.Unmarshal(fields["nonce"], &nonce) != nil || nonce == "" ||
			json.Unmarshal(fields["allowed"], &allowed) != nil || allowed == nil {
			return bad
		}
		for i, tier := range allowed {
			if (tier != "task" && tier != "native") || !slices.Contains(p.view.Supported, tier) || slices.Contains(allowed[:i], tier) {
				return bad
			}
		}
	} else if q.Path != "connection.request" || q.Body != nil {
		return bad
	}
	pending, s := p.reconnect, p.view.Status
	if pending == nil || pending.Epoch != p.view.ConnectionEpoch() || !s.Paired || s.Account != "" ||
		s.Online || len(s.Allowed) != 0 || len(s.Effective) != 0 {
		p.reconnect = nil
		return stale
	}
	if q.Path == "connection.request" {
		if pending.Nonce == "" {
			pending.Nonce = rand.Text()
		}
		return operatorReply{Status: 200, Body: *pending}
	}
	if pending.Nonce != nonce || pending.Epoch != *epoch {
		return stale
	}
	if r := p.view.ConfirmConnectionContext(ctx, now, *epoch, allowed); r.Status != 200 {
		return operatorReply{Status: r.Status, Body: string(r.Body)}
	}
	p.reconnect = nil
	// The next ordinary GET /api/state renders the fully decorated home.
	return operatorReply{Status: 200, Body: map[string]bool{"ok": true}}
}

package main

import (
	"encoding/base64"
	"slices"
	"strings"
	"time"

	"wscompute/station"
	"wscompute/wxbridge"
)

// A private station result awaiting a delivery receipt is neither a new
// workspace publication nor an outgoing message. Keep it inside its claim
// in the optional offline index. A full history backup recreates it by replay.
type nativeClaimRetry struct {
	Slot    string    `json:"slot"`
	At      time.Time `json:"offered_at"`
	Multi   bool      `json:"multi,omitempty"`
	Bytes   []byte    `json:"bytes"`
	SHA256  string    `json:"sha256"`
	Binding string    `json:"binding"`
}

// The station reserves these basenames until the receipt is settled. Do
// not allow an import to create a second grant by changing only the case.
func (m *nativeIndex) distinctClaimSources() bool {
	for i, c := range m.Claims {
		if c.Retry == nil {
			continue
		}
		for _, prev := range m.Claims[:i] {
			if prev.Retry != nil && strings.EqualFold(prev.Name, c.Name) {
				return false
			}
		}
		for _, out := range m.Outputs {
			if strings.EqualFold(out.Name, c.Name) {
				return false
			}
		}
	}
	return true
}

// Extra space is reserved only for the actual encoded claim bytes. JSON
// padding, unrelated fields and ordinary bridge files get no such allowance.
func validBridgeJSONSize(key string, v []byte) bool {
	if len(v) <= 512<<10 {
		return true
	}
	var index nativeIndex
	if key != "snapshot.json" || station.DecodeStrict(v, &index) != nil || len(index.Claims) > 64 {
		return false
	}
	size, raw := len(v), 0
	for _, c := range index.Claims {
		if c.Retry != nil {
			n := len(c.Retry.Bytes)
			raw += n
			size -= base64.StdEncoding.EncodedLen(n)
		}
	}
	return raw <= wxbridge.ClaimSourceLimit && size <= 512<<10
}

func (z *zoneSession) claimRetrySlot(peer string) string {
	for _, p := range z.wechat.PeerSlots() {
		if !p.Group && p.Name == peer {
			return p.Slot
		}
	}
	return ""
}

func (z *zoneSession) claimRetryBinding(c nativeClaim) string {
	r := c.Retry
	return digestFile(nativeJSON([]any{z.work, c.ID, c.Peer, c.Name, c.At, r.Slot, r.At, r.Multi, len(r.Bytes), r.SHA256}))
}

func (z *zoneSession) storeClaimRetry(c *nativeClaim, a *zoneOffer, remaining *int) error {
	if a.work != z.work || a.peer != c.Peer || a.file.Name != c.Name {
		return errNative
	}
	// Bound the combined raw size before marshaling.
	cost := len(a.file.Data)
	if cost > *remaining {
		return errHistoryCapacity
	}
	*remaining -= cost
	c.Retry = &nativeClaimRetry{Slot: z.claimRetrySlot(c.Peer), At: a.at, Multi: a.multi,
		Bytes: slices.Clone(a.file.Data), SHA256: digestFile(a.file.Data)}
	c.Retry.Binding = z.claimRetryBinding(*c)
	if !z.validClaimRetry(*c) {
		return errNative
	}
	return nil
}

func (z *zoneSession) validClaimRetry(c nativeClaim) bool {
	r := c.Retry
	if z.legacyV24 || r == nil || r.Slot == "" || r.Slot != z.claimRetrySlot(c.Peer) || !z.storedFiles(c.Peer) ||
		!hostTime(r.At) || r.At.After(c.At) || z.now.Sub(r.At) >= 24*time.Hour ||
		!station.ValidSharedName(c.Name) || digestFile(r.Bytes) != r.SHA256 || r.Binding != z.claimRetryBinding(c) ||
		restrictedWorkspaceOutput(c.Name, r.Bytes) || wxbridge.CheckOutbound(wxbridge.Attachment{Name: c.Name, Data: r.Bytes}).Reason != "" {
		return false
	}
	// Cross-check the recipient's own got.json. Never infer ownership merely
	// because another result or a directory file shares its basename.
	return slices.ContainsFunc(z.outbound.NativeGot(c.Peer), func(row wxbridge.NativeGot) bool {
		return row.Name == c.Name && row.SHA256 == r.SHA256 && row.T == c.At.Unix()
	})
}

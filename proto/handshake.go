package proto

import "fmt"

// Negotiated is the observed (version, peer, capabilities) value. The original
// exported result type name was not present in the recovered type table.
type Negotiated struct {
	Version int
	Peer    Hello
	Caps    []string
}

// Negotiate is pure. It does not open a connection or authenticate a peer.
func Negotiate(local, peer Hello) (Negotiated, error) {
	if local.Role == peer.Role {
		return Negotiated{}, fmt.Errorf("same role %q", peer.Role)
	}
	hi, lo := min(local.Max, peer.Max), max(local.Min, peer.Min)
	if lo > hi || hi <= 0 {
		return Negotiated{}, fmt.Errorf("no common version (local %d..%d, peer %d..%d)", local.Min, local.Max, peer.Min, peer.Max)
	}
	allowed := make(map[string]bool, len(local.Caps))
	for _, c := range local.Caps {
		allowed[c] = true
	}
	n := Negotiated{Version: hi, Peer: peer}
	for _, c := range peer.Caps {
		if allowed[c] {
			n.Caps = append(n.Caps, c)
			delete(allowed, c)
		}
	}
	return n, nil
}

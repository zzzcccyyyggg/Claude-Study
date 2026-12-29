package gate

import (
	"slices"
	"sync"
	"wscompute/proto"
)

// Only the offline -policy adapter tracks the last successful write.
// The original pcStatus reads the file directly. There is no policy ACK.
type policyDelivery struct {
	mu   sync.Mutex
	sent proto.Policy
}

func (d *policyDelivery) restrict(next proto.Policy) {
	if d == nil {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.sent.Allowed = intersect(d.sent.Allowed, next.Allowed)
	if next.Region == nil {
		d.sent.Region = nil
	}
}
func (d *policyDelivery) published(p proto.Policy) {
	if d == nil {
		return
	}
	d.mu.Lock()
	d.sent = p
	d.mu.Unlock()
}
func (d *policyDelivery) snapshot() proto.Policy {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.sent
}
func (d *policyDelivery) canStream() bool {
	if d == nil {
		return true
	}
	p := d.snapshot()
	return p.Region != nil && slices.Contains(p.Allowed, "native")
}
func (c *control) ready(st proto.PcStatus) proto.PcStatus {
	if c == nil || c.delivery == nil {
		return st
	}
	st.Effective = intersect(st.Effective, c.delivery.snapshot().Allowed)
	return st
}

package gate

import (
	"context"
	"errors"
	"slices"
	"time"

	"wscompute/proto"
	"wscompute/station"
)

// LocalPreferenceCapability and LocalPreferenceMessage are private fixture
// controls. The ordinary replay dispatcher never forwards this message.
const (
	LocalPreferenceCapability = "fixture-local-preferences"
	LocalPreferenceMessage    = "fixture.owner.settings"
)

func (r *Replay) localPreferences() bool {
	return r.peer != nil && r.control == nil && r.State.Paired && r.localCapacity != nil &&
		slices.Contains(r.peer.sess.Caps, LocalPreferenceCapability) &&
		slices.Contains(r.peer.sess.Caps, "workspace-region") &&
		!slices.Contains(r.peer.sess.Caps, "vm-exec")
}

// Server policy must remain independent of the owner's current checkbox
// state. Only the observed station's initial hardware offer is authoritative
// here. Status and each operation still require the live intersection.
func (r *Replay) localServerSelection(st proto.PcStatus) []string {
	if r.localPreferences() {
		return intersect(intersect(st.Server, st.Set), r.localCapacity)
	}
	return st.Effective
}

// ApplyLocalPreferences sends an owner-only control event to a disposable
// observed worker. Serialized with other local calls by the slot owner.
// The worker publishes its new status before acknowledging this request.
func (r *Replay) ApplyLocalPreferences(s station.Settings) error {
	if !r.localPreferences() {
		return errors.New("local owner controls unavailable")
	}
	body, e := s.PreferenceJSON()
	if e != nil {
		return e
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	reply, e := r.peer.forwardContext(ctx, proto.Msg{T: LocalPreferenceMessage, Body: body})
	if e != nil {
		return e
	}
	var v struct {
		Applied bool `json:"applied"`
	}
	if reply.T != "reply" || station.DecodeStrict(reply.Body, &v) != nil || !v.Applied {
		return errors.New("local owner settings were not acknowledged")
	}
	return nil
}

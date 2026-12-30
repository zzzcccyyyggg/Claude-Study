package gate

import (
	"errors"
	"slices"
	"wscompute/proto"
	"wscompute/vmagent"
)

// PublishLocalVMFileRegion keeps the fixed-job and guest-file grants on
// an explicitly paired local slot. It cannot enable a missing tier or
// grant any additional capability during a region change.
func (r *Replay) PublishLocalVMFileRegion(region proto.WorkspaceRegion) error {
	if r.peer == nil || !vmagent.ValidGuestRegion(region) || !slices.Contains(r.peer.sess.Caps, "workspace-region") {
		return errors.New("local VM file policy unavailable")
	}
	st := r.status()
	if !st.Online || !st.VMFilesSupported || !slices.Contains(st.Effective, "task") || !slices.Contains(st.Effective, "native") {
		return errors.New("local VM file policy denied")
	}
	msg, err := proto.NewMsg("policy", 0, proto.Policy{Allowed: []string{"task", "native"}, Region: &region})
	if err != nil {
		return err
	}
	return r.peer.sess.Send(msg)
}

// SetLocalVMFileTiers mirrors the manager's explicit selection to a paired
// file adapter. A revocation must reach the worker even if the locale is
// unchanged. The dispatcher serializes these updates with local requests.
func (r *Replay) SetLocalVMFileTiers(tiers []string) error {
	st := r.status()
	allowed := intersect(intersect(st.Server, st.Station), []string{"task", "native"})
	if r.peer == nil || !st.Online || !st.VMFilesSupported ||
		!slices.Equal(tiers, intersect(allowed, tiers)) || len(tiers) > 0 && tiers[0] != "task" {
		return errors.New("local VM file policy denied")
	}
	if slices.Equal(r.State.Policy.Set, tiers) {
		return nil
	}
	msg, err := proto.NewMsg("policy", 0, proto.Policy{Allowed: tiers})
	if err != nil {
		return err
	}
	if err = r.peer.sess.Send(msg); err != nil {
		return err
	}
	r.State.Policy.Set = slices.Clone(tiers)
	return nil
}

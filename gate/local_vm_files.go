package gate

import (
	"errors"
	"slices"
	"strings"
	"time"
	"wscompute/proto"
	"wscompute/station"
	"wscompute/vmagent"
)

// EnableLocalScripts advertises a literal-only station adapter, not a VM
// interpreter. A separate manager selection is required to grant the tier.
func (r *Replay) EnableLocalScripts() {
	if r.peer != nil || r.control != nil || !r.State.Paired ||
		!slices.Contains(r.State.Caps, "vm-files") || !slices.Contains(r.State.Caps, "workspace-region") ||
		slices.Contains(r.State.Caps, "vm-exec") {
		return
	}
	r.localScripts = true
	if !slices.Contains(r.State.Caps, station.LiteralScriptCap) {
		r.State.Caps = append(slices.Clone(r.State.Caps), station.LiteralScriptCap)
	}
	r.State.Policy.Server = clean(append(slices.Clone(r.State.Policy.Server), "script"))
}

func (r *Replay) localScriptChannel() bool {
	return r.localScripts && r.control == nil && r.peer != nil && r.State.Paired &&
		slices.Contains(r.peer.sess.Caps, station.LiteralScriptCap) &&
		slices.Contains(r.peer.sess.Caps, "vm-files") && !slices.Contains(r.peer.sess.Caps, "vm-exec")
}

// EnableLocalToolReceipts opts the disposable local VM into synthetic
// toolchain records before AttachLocal. Neither a received capability nor a
// policy message can enable this exception to the real stream requirement.
func (r *Replay) EnableLocalToolReceipts() {
	if r.peer == nil && r.control == nil && r.State.Paired {
		r.localToolReceipts = true
	}
}

func (r *Replay) localToolChannel(st proto.PcStatus) bool {
	return r.localToolReceipts && r.control == nil && r.peer != nil && r.State.Paired &&
		st.StreamSupported && st.VMFilesSupported && !st.VMExecSupported &&
		slices.Contains(r.peer.sess.Caps, "vm-toolchain")
}

func localReceiptID(id string) bool {
	key, guest := strings.CutPrefix(id, "vm-")
	return guest && validJob.MatchString(key)
}

// PublishLocalVMFileRegion keeps the fixed-job and guest-file grants on
// an explicitly paired local slot. It cannot enable a missing tier or
// grant any additional capability during a region change.
func (r *Replay) PublishLocalVMFileRegion(region proto.WorkspaceRegion) error {
	if r.peer == nil || !vmagent.ValidGuestRegion(region) || !slices.Contains(r.peer.sess.Caps, "workspace-region") {
		return errors.New("local VM file policy unavailable")
	}
	st := r.status()
	selected := r.localServerSelection(st)
	if !st.Online || !st.VMFilesSupported || !slices.Contains(selected, "task") || !slices.Contains(selected, "native") {
		return errors.New("local VM file policy denied")
	}
	tiers := []string{"task", "native"}
	if r.localScriptChannel() && slices.Contains(selected, "script") {
		tiers = []string{"task", "script", "native"}
	}
	msg, err := proto.NewMsg("policy", 0, proto.Policy{Allowed: tiers, Region: &region})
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
	supported := []string{"task", "native"}
	if r.localScriptChannel() {
		supported = []string{"task", "script", "native"}
	}
	capacity := st.Station
	if r.localPreferences() {
		capacity = r.localCapacity
	}
	allowed := intersect(intersect(st.Server, capacity), supported)
	if r.peer == nil || !st.Online || !st.VMFilesSupported ||
		!slices.Equal(tiers, intersect(allowed, tiers)) || len(tiers) > 0 && tiers[0] != "task" {
		return errors.New("local VM file policy denied")
	}
	r.peer.mu.Lock()
	unchanged := slices.Equal(r.State.Policy.Set, tiers)
	r.peer.mu.Unlock()
	if unchanged {
		return nil
	}
	msg, err := proto.NewMsg("policy", 0, proto.Policy{Allowed: tiers})
	if err != nil {
		return err
	}
	if err = r.peer.sess.Send(msg); err != nil {
		return err
	}
	r.peer.mu.Lock()
	r.State.Policy.Set = slices.Clone(tiers)
	withdrawn := !slices.Contains(tiers, "native")
	if withdrawn && r.peer.localPortLocked() != nil {
		r.peer.revokeStreamLocked()
	}
	r.peer.mu.Unlock()
	// Restore access only from a current VM state. Without this barrier a
	// fast re-grant can read the old "running" report and skip the next boot.
	if withdrawn && r.localPreferences() && r.localStatusChanged != nil {
		timer := time.NewTimer(5 * time.Second)
		defer timer.Stop()
		for r.LocalStatus().VMState != "off" {
			select {
			case <-r.localStatusChanged:
			case <-r.peer.sess.Done():
				return errors.New("local station closed before guest stopped")
			case <-timer.C:
				return errors.New("local guest shutdown was not observed")
			}
		}
	}
	return nil
}

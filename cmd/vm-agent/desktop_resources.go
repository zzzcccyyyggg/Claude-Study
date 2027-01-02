package main

import (
	"context"
	"slices"

	"wscompute/station"
	"wscompute/vmagent"
)

func (d *desktop) supports(tier string) bool {
	return !d.initial.Paused && slices.Contains(d.initial.Tiers, tier)
}

// The direct replay can start with a guest already running. Charge its
// actual allocation before accepting any task, including when the fixture
// omits the optional workload projection. Recorded rows remain read-only.
func (d *desktop) attachFixed(folder *vmagent.FolderService) error {
	limits := d.power.ResourceLimits()
	// A replay has no pre-existing process. Reject a stale running flag
	// before the first status can attach a guest or block the task queue.
	if d.power.State() == "running" && (!d.supports("native") ||
		d.power.View(station.GuestActivity{}).RunningMemoryMB < station.MinGuestMB ||
		d.power.ReservedMB() > limits.MemoryMB) {
		if _, err := d.power.StopContext(context.Background(), station.GuestActivity{}); err != nil {
			return err
		}
	}
	q := vmagent.NewFixedJobs(folder, limits.MaxJobs)
	q.SetLocalSettings(limits, d.supports("task"), d.supports("script"))
	if mb := d.power.ReservedMB(); mb != 0 {
		if err := q.ReserveVM(mb); err != nil {
			q.Close()
			return err
		}
	}
	d.fixed = q
	if !d.supports("native") {
		d.nativeAccess(false)
		d.jobs.SetNativeAllowed(false)
	}
	return nil
}

// A server withdrawal cancels native work first. No later request from a
// now-disabled tier should be needed to free the fixed task queue.
func (d *desktop) stopRevoked(ctx context.Context) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.power == nil || d.power.State() == "off" {
		return nil
	}
	states, err := d.power.StopContext(ctx, station.GuestActivity{})
	if err != nil {
		return err
	}
	for _, state := range states {
		if err := d.publishLocked(state); err != nil {
			return err
		}
	}
	return nil
}

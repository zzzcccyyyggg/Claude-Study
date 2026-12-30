package main

import "wscompute/workspace"

// Refresh all allocated communication routes even when the requested
// operation failed part way through. Neither authorization nor a pending
// delivery should depend on which route happened to be selected.
func (z *zoneSession) observeLifecycle(id, action string, raw []byte) (workspace.LifecycleView, error) {
	var v workspace.LifecycleView
	var err error
	if action == "start" {
		if err = z.egress.CheckStart(id, z.manager); err != nil {
			return v, err
		}
		v, err = z.manager.StartObserved(id, raw)
	} else {
		v, err = z.manager.StopObserved(id, raw)
	}
	if v.Changed {
		if action == "stop" {
			z.closeVMPorts(id)
		}
		z.refreshBindings()
	}
	return v, err
}

func (z *zoneSession) addLifecycle(item row, id string) {
	if z.legacyWorkflow {
		return
	}
	if v, e := z.manager.LifecycleStatus(id); e == nil {
		item["derivedState"] = v.DerivedState
		item["serviceLive"] = v.ServiceLive
		item["lifecycle"] = v.Lifecycle
	}
}

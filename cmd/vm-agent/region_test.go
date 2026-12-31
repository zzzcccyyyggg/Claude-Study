package main

import (
	"testing"
	"time"
	"wscompute/proto"
	"wscompute/station"
)

func TestPolicyRegionLifecycle(t *testing.T) {
	d, peer := localDesktop(t)
	t.Cleanup(d.jobs.Close)
	policy := func(r proto.WorkspaceRegion) proto.Msg {
		m, e := proto.NewMsg("policy", 0, proto.Policy{Allowed: []string{"native"}, Region: &r})
		if e != nil {
			t.Fatal(e)
		}
		return m
	}
	dormant := proto.WorkspaceRegion{Timezone: "Asia/Shanghai", Locale: "zh_CN.UTF-8"}
	if e := d.applyPolicy(policy(dormant)); e != nil || d.region != dormant || d.power.State() != "off" || d.guest != nil {
		t.Fatal(e, d.region, d.power.State())
	}
	if _, e := d.power.Ensure(time.Now()); e != nil {
		t.Fatal(e)
	}
	if e := d.configureGuestLocked("running"); e != nil {
		t.Fatal(e)
	}
	g := d.guest
	old, ready := g.CurrentSetup()
	if !ready || old.TZ != dormant.Timezone || old.Lang != dormant.Locale {
		t.Fatal(old)
	}
	// Consume the two status messages from net.Pipe. A policy must never reply.
	updated := proto.WorkspaceRegion{Timezone: "Europe/Paris", Locale: "fr_FR.UTF-8"}
	done := make(chan error, 1)
	update := policy(updated)
	go func() { done <- d.applyPolicy(update) }()
	for _, want := range []string{"configuring", "running"} {
		msg, e := proto.ReadMsg(peer)
		var state proto.StationStatus
		if e != nil || msg.ID != 0 || msg.T != "station.status" || msg.Decode(&state) != nil || state.VMState != want {
			t.Fatal(e, msg, state)
		}
	}
	if e := <-done; e != nil {
		t.Fatal(e)
	}
	got, ready := g.CurrentSetup()
	if !ready || d.guest != g || d.region != updated || got.TZ != updated.Timezone || got.Lang != updated.Locale || got.CPUs != old.CPUs || got.MemMB != old.MemMB {
		t.Fatal(got, old)
	}
	// Neither repeated policy nor invalid regions may generate a new setup.
	for _, r := range []proto.WorkspaceRegion{updated, {Timezone: "../bad", Locale: "zh_CN"}, {Timezone: "NoSuch/Zone", Locale: "en_US"}, {Timezone: "UTC", Locale: "x!x"}} {
		if e := d.applyPolicy(policy(r)); e != nil {
			t.Fatal(e)
		}
		current, ok := g.CurrentSetup()
		if !ok || current != got || d.region != updated || d.power.State() != "running" {
			t.Fatal(current, d.region, d.power.State())
		}
	}
	if states, e := d.power.Stop(station.GuestActivity{}); e != nil || len(states) != 2 {
		t.Fatal(states, e)
	}
	if e := d.configureGuestLocked("off"); e != nil || d.guest != nil {
		t.Fatal(e)
	}
	if _, ok := g.CurrentSetup(); ok {
		t.Fatal("detached session reported ready")
	}
}

func TestUpdateRegionRejectsInvalidInput(t *testing.T) {
	d, peer := localDesktop(t)
	defer peer.Close()
	original := d.region
	if err := d.updateRegion(proto.WorkspaceRegion{Timezone: "../bad", Locale: "en_US"}); err == nil {
		t.Fatal("invalid region accepted")
	}
	if d.region != original || d.power.profile.Region != original || d.power.State() != "off" {
		t.Fatal("invalid region mutated guest state")
	}
}

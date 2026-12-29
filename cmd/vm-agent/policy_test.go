package main

import (
	"testing"
	"wscompute/proto"
	"wscompute/vmagent"
	"wscompute/vmproto"
)

func TestOneWayNativePolicy(t *testing.T) {
	d, e := vmagent.OpenDiskProjects(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer d.Close()
	h, e := vmagent.NewOutputHistory(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer h.Close()
	j := vmagent.NewLocalJobs(d, h)
	defer j.Close()
	desktop := &desktop{jobs: j}
	tool, _ := vmproto.NewMsg("toolchain", 9, vmproto.ToolchainRequest{Op: "list"})
	check := func(want string) {
		t.Helper()
		reply, e := j.StationRequest(t.Context(), tool, nil)
		var body vmproto.ErrorBody
		if e != nil || reply.T != want || reply.ID != 9 || want == "error" && (reply.Decode(&body) != nil || body.Code != "disabled") {
			t.Fatal(reply, e)
		}
	}
	for _, allowed := range [][]string{{"task"}, {"native", "task"}, nil, {"native"}} {
		p, _ := proto.NewMsg("policy", 0, proto.Policy{Allowed: allowed})
		if e = desktop.applyPolicy(p); e != nil {
			t.Fatal(e)
		}
		if len(allowed) > 0 && allowed[0] == "native" {
			check("reply")
		} else {
			check("error")
		}
	}
	invalid := proto.WorkspaceRegion{Timezone: "NoSuch/City", Locale: "en_US"}
	for _, allowed := range [][]string{nil, {"native"}} {
		m, _ := proto.NewMsg("policy", 0, proto.Policy{Allowed: allowed, Region: &invalid})
		if e = desktop.applyPolicy(m); e != nil {
			t.Fatal(e)
		}
		check("error")
	}
	grant, _ := proto.NewMsg("policy", 0, proto.Policy{Allowed: []string{"native"}})
	if e = desktop.applyPolicy(grant); e != nil {
		t.Fatal(e)
	}
	check("reply")
	bad, _ := proto.NewMsg("policy", 12, proto.Policy{Allowed: []string{"native"}})
	if e = desktop.applyPolicy(bad); e == nil {
		t.Fatal("request ID accepted")
	}
	check("error")
}

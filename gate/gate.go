package gate

import (
	"encoding/json"
	"os"
	"slices"
	"time"
	"wscompute/proto"
)

func clean(in []string) []string {
	var out []string
	for _, tier := range []string{"task", "script", "native"} {
		if slices.Contains(in, tier) {
			out = append(out, tier)
		}
	}
	return out
}

func intersect(a, b []string) []string {
	var out []string
	for _, tier := range clean(a) {
		if slices.Contains(b, tier) {
			out = append(out, tier)
		}
	}
	return out
}

func readPolicy(name string) PolicyFile {
	data, err := os.ReadFile(name)
	var p PolicyFile
	if err != nil || json.Unmarshal(data, &p) != nil {
		return PolicyFile{}
	}
	return p
}

// Snapshot contains only the state needed to reproduce a status reply.
// It is an offline adapter, not a connection or pairing implementation.
type Snapshot struct {
	Policy       PolicyFile
	Station      *proto.StationStatus
	Caps         []string
	Paired       bool
	StreamActive bool
	Since        time.Time
	RTT          time.Duration
	LastXfer     *proto.XferStat
}

func (snap Snapshot) Status() proto.PcStatus {
	p := snap.Policy
	st := proto.PcStatus{Online: true, Server: clean(p.Server), Set: clean(p.Set), LastXfer: snap.LastXfer}
	if snap.RTT > 0 {
		st.RTTms = max(1, snap.RTT.Milliseconds())
	}
	if !snap.Since.IsZero() {
		st.Since = snap.Since.UTC().Format(time.RFC3339)
	}
	capOK := func(name string) bool { return snap.Paired && slices.Contains(snap.Caps, name) }
	st.StreamSupported = capOK("stream") && capOK("workspace-region")
	st.VMDesktopOpenSupported = capOK("vm-desktop-open")
	st.VMFilesSupported = capOK("vm-files")
	st.VMExecSupported = capOK("vm-exec")
	st.VMPortSupported = st.StreamSupported && capOK("vm-port")
	st.VMSyncSupported = st.StreamSupported && capOK("vm-project-sync")
	st.VMToolchainSupported = st.StreamSupported && st.VMExecSupported && capOK("vm-toolchain")
	s := snap.Station
	if s == nil {
		st.Reason = "算力站刚连上，还没报状态"
		return st
	}
	st.VMDesktopConnected = s.VMDesktopConnected
	st.VMWebSharing = s.VMWebSharing
	switch s.UpdateTarget {
	case "windows-amd64", "windows-arm64", "darwin-amd64", "darwin-arm64":
		st.UpdateTarget = s.UpdateTarget
	}
	switch s.VMState {
	case "off", "starting", "configuring", "running", "stopping", "error":
		st.VMState = s.VMState
	}
	st.Workload = cleanWorkload(s.Workload)
	st.Version, st.Paused, st.Queue = s.Version, s.Paused, s.Queue
	st.UsedMB, st.LimitMB = s.UsedMB, s.LimitMB
	st.Station = clean(s.Tiers)
	st.Effective = intersect(intersect(st.Server, st.Set), st.Station)
	switch {
	case s.Paused:
		st.Effective = nil
		st.Reason = "电脑主人暂停了本地算力站"
	case len(st.Server) == 0:
		st.Reason = "这台服务器安装时没开本地算力站的任何一档"
	case len(st.Set) == 0:
		st.Reason = "这一套没开本地算力站"
	case len(st.Effective) == 0:
		st.Reason = "电脑上没同意（或已暂停）"
	}
	st.StreamConnected = snap.StreamActive && slices.Contains(st.Effective, "native")
	return st
}

func (g *Gate) pcStatus() proto.PcStatus {
	policy := readPolicy(g.cfg.PolicyPath)
	g.mu.Lock()
	defer g.mu.Unlock()
	snap := Snapshot{Policy: policy, Station: g.status, Paired: g.cfg.StationKeyID != "", Since: g.since, LastXfer: g.lastXfer}
	if g.sess != nil {
		snap.Caps = g.sess.Caps
		snap.RTT = g.sess.RTT()
	}
	snap.StreamActive = g.stream != nil && g.stream.active && g.stream.ctx != nil && g.stream.ctx.Err() == nil
	return snap.Status()
}

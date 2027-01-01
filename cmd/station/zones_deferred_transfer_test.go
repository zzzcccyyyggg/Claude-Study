package main

import (
	"encoding/json"
	"maps"
	"math/rand/v2"
	"reflect"
	"strconv"
	"testing"

	"wscompute/proto"
	"wscompute/station"
	"wscompute/workspace"
)

func checkDownloadObservation(f *collectionFlow, sent row, slot int, want proto.XferStat) {
	f.t.Helper()
	count := len(f.z.history.Events)
	output := assistantStationOutput(f, sent, "pc-status", slot, 0, "--站", strconv.Itoa(slot), "status", "--json")
	var st proto.PcStatus
	if json.Unmarshal([]byte(output), &st) != nil || !reflect.DeepEqual(st.LastXfer, &want) {
		f.t.Fatal("assistant and gateway disagree", output, want)
	}
	admin, err := f.z.stationReport("ws01", nil)
	if err != nil {
		f.t.Fatal(err)
	}
	seen := workspace.ReadTelemetrySeen(f.z.stationSeen("ws01", slot))
	if !reflect.DeepEqual(admin.Stations[slot-1].LastXfer, &want) || !reflect.DeepEqual(seen.LastXfer, &want) {
		f.t.Fatal("station history disagrees", admin, seen)
	}
	panel := f.panel("GET", "/ws01/compute", "", 200)["data"].(row)
	if slot == 1 {
		if !reflect.DeepEqual(admin.LastXfer, &want) || panel["lastXfer"] != want {
			f.t.Fatal("first station transfer missing", panel)
		}
	} else if panel["lastXfer"] != nil || admin.LastXfer != nil {
		f.t.Fatal("second station changed first station", panel)
	}
	if _, present := panel["stations"].([]row)[slot-1]["lastXfer"]; present || len(f.z.history.Events) != count {
		f.t.Fatal("unexpected panel fields or status query was recorded")
	}
}

func TestPCTransferDeferredGet(t *testing.T) {
	for _, kind := range []string{"inline", "blocks"} {
		t.Run(kind, func(t *testing.T) {
			f := deferredFlow(t)
			data := []byte("abc")
			if kind == "blocks" {
				data = make([]byte, 520<<10)
				rng := rand.New(rand.NewPCG(37, 29))
				for i := range data {
					data[i] = 'a' + byte(rng.Uint32N(26))
				}
			}
			d := deferredZIP(f, "codex", "样本.txt", string(data))
			if (d.size > station.InlineBytes) != (kind == "blocks") {
				t.Fatal("unexpected download size", d.size)
			}
			before := f.z.slots[2].lastStatus()
			if !validPCTransfer(before.LastXfer, "put", int64(len(data))) {
				t.Fatal("wait retrieved the result early")
			}
			f.reject(pcObservation(d.sent, "--站", "1", "get", d.source, pcOutDir))
			checkDownloadObservation(f, d.sent, 2, *before.LastXfer)
			start := len(f.z.history.Events)
			checkPackedResult(t, d.download(f, "完成.zip"), data)
			now := f.z.slots[2].lastStatus()
			if !validPCTransfer(now.LastXfer, "get", d.size) || len(f.z.history.Events) != start+1 {
				t.Fatal("missing observation or extra event")
			}
			rec := f.z.history.Events[start]
			if !rec.validOutcome() || !reflect.DeepEqual(rec.Outcome.Job.Status, &proto.PcStatus{Online: true, LastXfer: now.LastXfer}) {
				t.Fatal("did not retain exactly the transfer measurement")
			}
			checkDownloadObservation(f, d.sent, 2, *now.LastXfer)
			f.restart()
			checkDownloadObservation(f, d.sent, 2, *now.LastXfer)
			if len(f.z.slots) != 0 || len(f.z.history.Events) != start+1 {
				t.Fatal("replay opened the worker or repeated the download")
			}
			tree, err := f.z.hostFiles(false)
			if err != nil || !reflect.DeepEqual(workspace.ReadTelemetrySeen(tree[stationSeenPath("ws01", 2)]).LastXfer, now.LastXfer) {
				t.Fatal("second station transfer lost in host projection", err)
			}
		})
	}
}

func TestPCTransferMemberGet(t *testing.T) {
	for _, kind := range []string{"single", "batch"} {
		t.Run(kind, func(t *testing.T) {
			f := collectionStart(t, false)
			nativeConnection(f, `{"outAuto":false}`, "")
			const content = "last file"
			sent, paths := multiGetSource(f, "claude", []string{"a.txt", "sub/b.txt"}, []string{"first", content})
			missing := []string{paths[0] + "x.txt", paths[1] + "x.txt"}
			old := f.z.stationSeen("ws01", 1)
			get := pcObservation(sent, "get", paths[1], pcOutDir)
			if kind == "batch" {
				lost := f.send(multiGetInput(sent, missing...), "pc-get")
				rows := f.z.history.Events
				if lost["exit_code"] != 1 || rows[len(rows)-1].Outcome.Job.Status != nil || !reflect.DeepEqual(old, f.z.stationSeen("ws01", 1)) {
					t.Fatal("missing files changed transfer history")
				}
				get = multiGetInput(sent, paths[0], paths[1], missing[0])
			}
			n := len(f.z.history.Events)
			r := f.send(get, "pc-get")
			if (r["exit_code"] == 1) != (kind == "batch") {
				t.Fatal("unexpected partial result", r)
			}
			gateway := f.z.slots[1].lastStatus()
			if !validPCTransfer(gateway.LastXfer, "get", int64(len(content))) || len(f.z.history.Events) != n+1 {
				t.Fatal("not the final successful download")
			}
			checkDownloadObservation(f, sent, 1, *gateway.LastXfer)
			f.restart()
			f.reject(get)
			checkDownloadObservation(f, sent, 1, *gateway.LastXfer)
			if len(f.z.slots) != 0 {
				t.Fatal("replay reconnected a station")
			}
		})
	}
}

func TestPCTransferHistory(t *testing.T) {
	f := deferredFlow(t)
	d := deferredZIP(f, "claude", "样本.txt", "local input")
	upload := *f.z.slots[2].lastStatus().LastXfer
	d.download(f, "")
	events := f.z.history.Events
	get := &events[len(events)-1]
	raw, err := json.Marshal(f.z.history)
	if err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*labTask){
		func(j *labTask) { j.Status = nil },
		func(j *labTask) { j.Status.Online = false },
		func(j *labTask) { j.Status.Version = "extra" },
		func(j *labTask) { j.Status.Effective = []string{"task"} },
		func(j *labTask) { j.Status.LastXfer = nil },
		func(j *labTask) { j.Status.LastXfer.Kind = "put" },
		func(j *labTask) { j.Status.LastXfer.Bytes++ },
		func(j *labTask) { j.Status.LastXfer.Ms = 0 },
		func(j *labTask) { j.Status.LastXfer.At = "not a measurement" },
		func(j *labTask) { j.Status.LastXfer.At = "2026-01-01T01:02:03+01:00" },
	} {
		var h zoneHistory
		if err := json.Unmarshal(raw, &h); err != nil {
			t.Fatal(err)
		}
		change(&h.Events[len(h.Events)-1].Outcome.Job)
		cp, err := h.checkpoint()
		if err != nil {
			t.Fatal(err)
		}
		if z, err := restoreZones(t.Context(), cp["snapshot"].([]byte)); err == nil {
			z.close()
			t.Fatal("accepted inconsistent transfer status")
		}
	}
	// The v20 outcome had exactly the same returned bytes and response,
	// but no download status. Replay must leave the preceding upload alone.
	for i := range events {
		events[i].Revision = 20
		if o := events[i].Outcome; o != nil && o.Job.WaitInfo != nil {
			// v20 only recorded the sequence of states, with no step text.
			// Convert the current wait and its visible row to the legacy shape.
			w := o.Job.WaitInfo
			for _, p := range w.Progress {
				for range p.Repeat + 1 {
					w.States = append(w.States, p.State)
				}
			}
			w.Progress = nil
			old := maps.Clone(d.wait)
			old["stdout"] = w.stdout(o.Job)
			events[i].Result = rowHash(old)
		}
	}
	if get.validOutcome() {
		t.Fatal("accepted a new field in a legacy outcome")
	}
	get.Outcome.Job.Status = nil
	f.restart()
	checkDownloadObservation(f, d.sent, 2, upload)
	f.send(zoneInput{Op: "advance", Seconds: 1}, "flushed")
	f.restart()
	if f.z.legacyV20 || len(f.z.slots) != 0 || len(f.z.history.Events) != len(events)+1 {
		t.Fatal("failed to enter current revision")
	}
	checkDownloadObservation(f, d.sent, 2, upload)
}

func TestPCTransferOfflineObservation(t *testing.T) {
	f := collectionStart(t, false)
	telemetryAdmin(f, `{"slots":[{"slot":1,"unavailable":true},{"slot":2,"body":{"online":true,"version":"0.41.1","paused":true,"rtt_ms":7}}]}`)
	x := &proto.XferStat{Kind: "get", Bytes: 7, Ms: 2, At: "2023-11-14T22:13:00Z"}
	f.z.capturePCTransfer("ws01", 1, x)
	before := f.z.stationSeen("ws01", 1)
	f.z.capturePCTransfer("ws01", 2, x)
	status := telemetryAdmin(f, "")
	second := status.Stations[1]
	if status.Online || len(status.Effective) != 0 || !reflect.DeepEqual(status.LastXfer, x) ||
		!reflect.DeepEqual(f.z.stationSeen("ws01", 1), before) || !second.Paused || second.Version != "0.41.1" ||
		second.RTTms == nil || *second.RTTms != 7 || !reflect.DeepEqual(second.LastXfer, x) || len(second.Effective) != 0 {
		t.Fatal("history changed station policy or another slot", status)
	}
}

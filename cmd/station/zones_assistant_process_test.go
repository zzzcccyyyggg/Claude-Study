package main

import (
	"context"
	"os"
	"slices"
	"testing"
	"time"

	"wscompute/orca"
)

func TestAssistantProcessRecovery(t *testing.T) {
	for _, mode := range []string{"disconnect", "checkpoint"} {
		t.Run(mode, func(t *testing.T) {
			f := collectionStart(t, false)
			f.z.processes = true
			id := f.send(assistMessage("first", "请核对这份备注"), "forward")["id"].(string)
			started := f.send(assistCommand(id, ""), "assistant")
			host := f.z.assistantHost
			if host == nil || !host.worker.connected() || host.worker.proc.Pid == os.Getpid() || host.stats != (orca.TerminalStats{Calls: 5, Sends: 1}) || len(host.receipts) != 1 {
				t.Fatal("expected one submission in a separate process")
			}
			status := zoneInput{Op: "runtime-status"}
			switch mode {
			case "disconnect":
				if err := host.worker.proc.Kill(); err != nil {
					t.Fatal(err)
				}
				select {
				case <-host.worker.done:
				case <-time.After(10 * time.Second):
					t.Fatal("child did not stop")
				}
				view := f.send(status, status.Op)["assistant"].(row)
				if view["connected"] != false || view["active"] != 1 || len(view) != 3 {
					t.Fatal(view)
				}
			case "checkpoint":
				blob := f.send(zoneInput{Op: "checkpoint"}, "checkpoint")["snapshot"].([]byte)
				f.z.close()
				ctx := context.WithValue(t.Context(), stationProcesses{}, true)
				z, err := restoreZones(ctx, blob)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(z.close)
				f.z = z
				if _, ok := f.send(status, status.Op)["assistant"]; ok {
					t.Fatal("restore started a worker")
				}
			}
			completed := f.send(assistCommand(id, "已核对"), "assistant")
			h := f.z.assistantHost
			if h == nil || h == host || h.stats != (orca.TerminalStats{Calls: 2, Recovered: 1}) || len(h.receipts) != 0 ||
				completed["next"] != "completed" || completed["handle"] != started["handle"] || !slices.Equal(completed["steps"].([]string), []string{"wait", "after"}) {
				t.Fatal(completed)
			}
			f.reject(assistCommand(id, "重复答复"))
			reply := f.send(zoneInput{Op: "dispatch-peek"}, "outbox")
			if reply["request"] != id {
				t.Fatal(reply)
			}
			f.confirm(reply)
			next := f.send(assistMessage("second", "请继续"), "forward")["id"].(string)
			o := f.send(assistCommand(next, "收到"), "assistant")
			if h.stats.Sends != 1 || h.stats.Recovered != 1 || o["handle"] != started["handle"] || len(h.receipts) != 0 {
				t.Fatal(o, h.stats)
			}
		})
	}
}

func TestAssistantProcessIndependentSessions(t *testing.T) {
	f := collectionStart(t, false)
	f.z.processes = true
	first := f.send(assistMessage("one", "第一条"), "forward")["id"].(string)
	second := f.send(assistMessage("two", "同一联系人"), "forward")["id"].(string)
	group := f.send(inflightGroupInput(), "forward")["id"].(string)
	all := f.send(assistCommand("", ""), "assistant")["items"].([]row)
	h := f.z.assistantHost
	if len(all) != 2 || h.stats.Sends != 2 || len(h.receipts) != 2 {
		t.Fatal(all)
	}
	f.reject(assistCommand(second, "不能插队"))
	f.send(assistCommand(group, "组内答复"), "assistant")
	if len(h.receipts) != 1 {
		t.Fatal("lost other submission")
	}
	f.send(assistCommand(first, "私聊答复"), "assistant")
	f.send(assistCommand(second, "第二个答复"), "assistant")
	if h.stats.Sends != 3 || len(h.receipts) != 0 {
		t.Fatal(h.stats)
	}
}

package main

import (
	"bytes"
	"encoding/json"
	"reflect"
	"testing"
)

func TestSeenSnapshotActivation(t *testing.T) {
	f := collectionStart(t, false)
	seen := &seenInput{Title: "主控"}
	export := zoneInput{Op: "seen-export", Seen: seen}
	if out := f.send(export, "seen-export"); out["known"] != false || string(out["bubbles"].(json.RawMessage)) != "null" {
		t.Fatal(out)
	}
	load := zoneInput{Op: "seen-load", Seen: &seenInput{Title: "主控", Bubbles: json.RawMessage(`[{"side":"L","text":"历史消息","id":"ignored"},{"side":"R","text":"答复"},null]`)}}
	if out := f.send(load, "seen-load"); out["count"] != 2 || out["known"] != true {
		t.Fatal(out)
	}
	f.reject(load)
	f.reject(zoneInput{Op: "seen-export", Seen: load.Seen})
	f.reject(zoneInput{Op: "seen-export", Seen: &seenInput{Title: "主控", Group: true}})
	f.reject(zoneInput{Op: "seen-load", Seen: &seenInput{Title: "项目组", Group: true, Bubbles: json.RawMessage("[]")}})
	group := zoneInput{Op: "seen-load", Seen: &seenInput{Title: "项目组(3)", Group: true, Bubbles: json.RawMessage("[]")}}
	f.send(group, "seen-load")
	f.reject(group)
	n := len(f.z.history.Events)
	snap := f.send(export, "seen-export")
	if snap["known"] != true || bytes.Contains(snap["bubbles"].(json.RawMessage), []byte("ignored")) || len(f.z.history.Events) != n {
		t.Fatal(snap)
	}
	f.status("ws01", "ws02", 0, true)
	f.restart()
	if !reflect.DeepEqual(f.send(export, "seen-export"), snap) {
		t.Fatal("history lost")
	}
	f.reject(load)
	f.send(controlRoster("其他人"), "roster")
	f.reject(export)
	f.send(controlRoster("主控"), "roster")
	if v := f.send(export, "seen-export"); v["known"] != false {
		t.Fatal("revoked baseline restored", v)
	}
	f.restart()
}

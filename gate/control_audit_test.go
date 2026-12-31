package gate

import (
	"encoding/json"
	"strings"
	"testing"
	"wscompute/proto"
)

func TestSummarizeRedactsUnknownOperation(t *testing.T) {
	secret := "sk-live-command-argument-that-must-not-enter-audit"
	m := proto.Msg{T: "sync.project", ID: 17, Body: []byte(`{"op":"` + secret + `","project":"private","id":"secret-path"}`)}
	reply := proto.Msg{T: "reply", Body: []byte(`{"items":[]}`)}
	got := summarize(m, reply)
	if got.Op != "unknown" {
		t.Fatalf("unknown operation was retained: %#v", got)
	}
	wire, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(wire), secret) || strings.Contains(string(wire), "secret-path") {
		t.Fatalf("audit metadata leaked request content: %s", wire)
	}
}

func TestSummarizeKeepsKnownOperation(t *testing.T) {
	for kind, op := range map[string]string{
		"sync.project": "manifest",
		"port":         "open",
		"toolchain":    "owner-apt-remove",
	} {
		got := summarize(proto.Msg{T: kind, Body: []byte(`{"op":"` + op + `"}`)}, proto.Msg{T: "reply"})
		if got.Op != op {
			t.Fatalf("%s operation %q became %q", kind, op, got.Op)
		}
	}
}

package gate

import "testing"

func TestEmitTrafficAssignsMonotonicSequence(t *testing.T) {
	c := &control{}
	var got []Traffic
	c.emit = func(event Traffic) { got = append(got, event) }

	c.emitTraffic(Traffic{Request: "sync.project", Response: "reply", Op: "manifest", ID: 7, Seq: 99})
	c.emitTraffic(Traffic{Request: "sync.project", Response: "reply", Op: "manifest", ID: 7})
	c.emitTraffic(Traffic{Request: "/private/path", Response: "reply?token=secret", Op: "/private/key", ID: 7})

	if len(got) != 3 {
		t.Fatalf("got %d events, want 3", len(got))
	}
	for i, event := range got {
		if event.Seq != uint64(i+1) {
			t.Fatalf("event %d has sequence %d, want %d", i, event.Seq, i+1)
		}
		if event.ID != 7 {
			t.Fatalf("event %d changed request id: %#v", i, event)
		}
	}
	if got[2].Request != "unknown" || got[2].Response != "unknown" || got[2].Op != "unknown" {
		t.Fatalf("unsafe event was retained: %#v", got[2])
	}
}

func TestSanitizeTrafficCoversManualEvents(t *testing.T) {
	off := int64(-4)
	got := sanitizeTraffic(Traffic{
		Request:  "/tmp/secret-command",
		Response: "reply?token=secret",
		Op:       "/home/private/key",
		Entries:  -1,
		Items:    -2,
		Bytes:    -3,
		Offset:   &off,
		Seq:      99,
	})
	if got.Request != "unknown" || got.Response != "unknown" || got.Op != "unknown" || got.Entries != 0 || got.Items != 0 || got.Bytes != 0 || got.Offset != nil || got.Seq != 0 {
		t.Fatalf("unsafe traffic was retained: %#v", got)
	}
}

func TestSanitizeTrafficKeepsFixedTransferMetadata(t *testing.T) {
	for _, tc := range []struct {
		request, response, op string
	}{
		{"xfer.pc", "attached", "put"},
		{"xfer.pc", "attached", "get"},
		{"chunk", "ok", "zlib"},
		{"sync.project", "reply", "xfer.blob"},
	} {
		got := sanitizeTraffic(Traffic{Request: tc.request, Response: tc.response, Op: tc.op})
		if got.Request != tc.request || got.Response != tc.response || got.Op != tc.op {
			t.Fatalf("fixed traffic changed: want %#v, got %#v", tc, got)
		}
	}
}

package gate

import "testing"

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
	})
	if got.Request != "unknown" || got.Response != "unknown" || got.Op != "unknown" || got.Entries != 0 || got.Items != 0 || got.Bytes != 0 || got.Offset != nil {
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

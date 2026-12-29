package main

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"testing"
)

// A new stdin session always uses a new replay root. A malformed envelope
// cannot change settings or terminate the reader for the next request.
func TestOperatorSessionBoundaries(t *testing.T) {
	in := strings.Join([]string{
		`{"method":"GET","path":"/api/state"}`,
		`{"method":"POST","path":"/api/vm/start","body":{},"extra":true}`,
		`{"method":"POST","path":"/api/vm/start","body":{}}`,
		`{"method":"POST","path":"/api/vm/config","body":{"memory_mb":3072}}`,
		`{"method":"POST","path":"/api/vm/restart","body":{"confirm":true}}`,
		`{"method":"GET","path":"/api/settings"}`,
		`{"method":"POST","path":"/api/pair","body":{}}`,
		`{"method":"GET","path":"/api/state"}`,
	}, "\n")
	for n := 0; n < 2; n++ {
		var buf bytes.Buffer
		if e := operatorSession(t.Context(), strings.NewReader(in), &buf); e != nil {
			t.Fatal(e)
		}
		dec := json.NewDecoder(&buf)
		for i, code := range []int{200, 400, 200, 200, 200, 405, 415, 200} {
			var reply operatorReply
			if e := dec.Decode(&reply); e != nil || reply.Status != code {
				t.Fatal(n, i, reply, e)
			}
			if i == 0 && reply.Body.(map[string]any)["vm_state"] != "off" {
				t.Fatal("state leaked")
			}
			if i == 7 && reply.Body.(map[string]any)["vm_memory_mb"] != float64(3072) {
				t.Fatal("restart")
			}
		}
		var extra any
		if dec.Decode(&extra) != io.EOF {
			t.Fatal("unexpected response")
		}
	}
}

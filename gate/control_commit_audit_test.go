package gate

import (
	"encoding/json"
	"strings"
	"testing"

	"wscompute/proto"
)

func TestCommitAuditFields(t *testing.T) {
	q := proto.Msg{T: "sync.project", ID: 10, Body: []byte(`{"op":"commit"}`)}
	for _, tc := range []struct{ raw, want string }{
		{`{}`, "empty"},
		{`{"backup_dir":"/home/dev/.pc/sync/盖掉之前/private-entry"}`, "backup_dir"},
		{`{"done":true}`, "done"},
		{`{"done":true,"backup_dir":"/home/dev/.pc/sync/盖掉之前/private-entry"}`, "done+backup_dir"},
		{`{"other":"private-entry"}`, ""},
		{`{"done":true,"done":true}`, ""},
		{`{"done":false}`, ""},
		{`null`, ""},
		{"", ""},
	} {
		reply := proto.Msg{T: "reply", ID: q.ID, Body: []byte(tc.raw)}
		got := sanitizeTraffic(summarize(q, reply))
		raw, err := json.Marshal(got)
		if err != nil || got.CommitFields != tc.want || strings.Contains(string(raw), "private-entry") {
			t.Fatalf("commit audit: %s %v", raw, err)
		}
		reply.ID++
		if summarize(q, reply).CommitFields != "" {
			t.Fatal("observed uncorrelated receipt")
		}
	}
	for _, event := range []Traffic{
		{Request: "sync.project", Op: "commit", Response: "reply", CommitFields: "private-entry"},
		{Request: "sync.project", Op: "commit", Response: "error", CommitFields: "backup_dir"},
		{Request: "sync.project", Op: "plan", Response: "reply", CommitFields: "empty"},
		{Request: "put", Op: "commit", Response: "reply", CommitFields: "done"},
	} {
		if sanitizeTraffic(event).CommitFields != "" {
			t.Fatal("leaked unrelated audit fields")
		}
	}
}

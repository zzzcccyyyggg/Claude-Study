package main

import (
	"encoding/json"
	"testing"
	"wscompute/proto"
	"wscompute/station"
)

func TestTransferGrantWireBoundaries(t *testing.T) {
	for _, tc := range []struct {
		kind, body string
		ok         bool
	}{
		{"put", `{"same":true}`, true},
		{"put", `{"done":true,"from":"素材/file"}`, true},
		{"put", `{"same":true,"xfer":"wrong","conns":1}`, false},
		{"put", `{"done":true,"done":false}`, false},
		{"put", `{"xfer":"ok","chunk":8388608,"conns":1,"have":[[0,1]]}`, true},
		{"put", `{"xfer":"bad","chunk":8388608,"conns":1,"have":[[0]]}`, false},
		{"put", `{"xfer":"bad","chunk":8388608,"conns":1,"have":[[0,1,2]]}`, false},
		{"put", `{"xfer":"bad","chunk":8388608,"conns":1,"have":[[null,1]]}`, false},
		{"get", `{"size":0,"data":""}`, true},
		{"get", `{"size":0}`, false},
		{"get", `{"size":0,"size":0,"data":""}`, false},
		{"get", `{"size":0,"data":null}`, false},
		{"get", `{"data":""}`, false},
		{"get", `{"size":9,"data":"","xfer":"bad","conns":1}`, false},
		{"get", `{"size":9,"xfer":"ok","conns":1,"chunk":8}`, true},
	} {
		c := serveOne(t, func(q proto.Msg) proto.Msg {
			return proto.Msg{T: "reply", ID: q.ID, Body: json.RawMessage(tc.body)}
		})
		var err error
		if tc.kind == "put" {
			_, err = c.registerUpload(proto.PutReq{Size: 2 * station.ChunkSize})
		} else {
			_, err = c.registerDownload(proto.GetReq{})
		}
		c.close()
		if (err == nil) != tc.ok {
			t.Errorf("%s %s err=%v", tc.kind, tc.body, err)
		}
	}
}

func TestTransferExplicitRanges(t *testing.T) {
	for _, s := range []string{`[[]]`, `[[0]]`, `[[1,2,3]]`, `[null]`, `[[0,null]]`, `[[0,0.1]]`, `[[0,1],[2,2]]`, `null`} {
		if explicitTransferRanges(json.RawMessage(s), 1) {
			t.Errorf("accepted %s", s)
		}
	}
	for _, s := range []string{"", `[]`, `[[0,4]]`} {
		if !explicitTransferRanges(json.RawMessage(s), 1) {
			t.Fatal(s)
		}
	}
}

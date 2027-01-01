package main

import (
	"bytes"
	"encoding/json"
	"errors"

	"wscompute/proto"
	"wscompute/station"
)

// A JSON array decoded directly into [2]int would pad a one-element range
// with zero and silently discard a third endpoint.
func explicitTransferRanges(raw json.RawMessage, limit int) bool {
	if len(raw) == 0 {
		return true
	}
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return false
	}
	var pairs [][]*int
	if json.Unmarshal(raw, &pairs) != nil || len(pairs) > limit {
		return false
	}
	for _, pair := range pairs {
		if len(pair) != 2 || pair[0] == nil || pair[1] == nil {
			return false
		}
	}
	return true
}

func (c *client) registerUpload(q proto.PutReq) (proto.PutReply, error) {
	var raw json.RawMessage
	var resp proto.PutReply
	if err := c.call("put", q, &raw); err != nil {
		return resp, err
	}
	fields, clean := exactPCFields(raw, "same", "done", "from", "xfer", "conns", "chunk", "have", "z")
	err := json.Unmarshal(raw, &resp)
	final := resp.Done || resp.Same
	if err != nil || !clean || !explicitTransferRanges(fields["have"], maxTransferBlocks) ||
		(resp.From != "" && !resp.Done) || (resp.Same && resp.Done) ||
		(final && (resp.Xfer != "" || resp.Conns != 0 || resp.Chunk != 0 || len(resp.Have) > 0)) ||
		(!final && (q.Size <= station.InlineBytes || resp.Xfer == "" || len(resp.Xfer) > 256)) {
		c.abandonTransfer(resp.Xfer, resp.Conns)
		return proto.PutReply{}, errors.New("上传登记回复无效")
	}
	return resp, nil
}

type downloadGrant struct {
	proto.GetReply
	Size *int64 `json:"size"`
}

func (c *client) registerDownload(q proto.GetReq) (downloadGrant, error) {
	var raw json.RawMessage
	var resp downloadGrant
	if err := c.call("get", q, &raw); err != nil {
		return resp, err
	}
	fields, clean := exactPCFields(raw, "size", "mtime", "sha256", "data", "xfer", "conns", "chunk", "z")
	err := json.Unmarshal(raw, &resp)
	if err != nil || !clean || resp.Size == nil || *resp.Size < 0 || *resp.Size > pcMaxFile ||
		(resp.Xfer == "" && resp.Data == nil) || (resp.Xfer != "" && (len(resp.Xfer) > 256 || fields["data"] != nil)) {
		c.abandonTransfer(resp.Xfer, resp.Conns)
		return downloadGrant{}, errors.New("下载登记回复无效")
	}
	resp.GetReply.Size = *resp.Size
	return resp, nil
}

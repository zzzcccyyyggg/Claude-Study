package main

import (
	"bytes"
	"encoding/json"
	"reflect"
	"wscompute/wxbridge"
)

// Explicit local compatibility with the per-conversation bubbles.json
// record. A baseline is input data, not a replay of the messages inside it.
type seenInput struct {
	Title   string          `json:"title"`
	Group   bool            `json:"group,omitempty"`
	Bubbles json.RawMessage `json:"bubbles,omitempty"`
}

func (z *zoneSession) seenEvent(q zoneInput) (row, error) {
	in := q.Seen
	if z.legacyStorage || z.wechat == nil || in == nil || !z.ingressReady() ||
		!reflect.DeepEqual(q, zoneInput{Op: q.Op, Seen: in}) || len(in.Title) > 1024 || len(in.Bubbles) > 256<<10 {
		return nil, errNoTurn
	}
	prior, ok := z.wechat.ExportSeen(in.Title, in.Group)
	if !ok {
		return nil, errNoTurn
	}
	known := !bytes.Equal(prior, []byte("null"))
	out := row{"action": q.Op, "comm": z.comm, "group": in.Group}
	switch q.Op {
	case "seen-export":
		if in.Bubbles != nil {
			return nil, errNoTurn
		}
		out["bubbles"] = json.RawMessage(prior)
		out["known"] = known
	case "seen-load":
		// A restore may initialize a new peer, never rewind a committed screen.
		if known || len(in.Bubbles) == 0 || restrictedJSON(in.Bubbles) {
			return nil, errNoTurn
		}
		items := wxbridge.DecodeSeen(in.Bubbles)
		if len(items) > 512 {
			return nil, errNoTurn
		}
		if !z.wechat.LoadSeen(in.Title, in.Group, in.Bubbles) {
			return nil, errNoTurn
		}
		out["known"], out["count"] = items != nil, len(items)
	default:
		return nil, errNoTurn
	}
	return out, nil
}

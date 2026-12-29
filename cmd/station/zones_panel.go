package main

import (
	"bytes"
	"errors"
	"fmt"
	"image/png"
	"wscompute/wxbridge"
)

// Images and OCR evidence come from the caller. No window enumeration,
// clipboard access or desktop automation is performed.
type panelInput struct {
	PNG      []byte             `json:"png"`
	Title    string             `json:"title,omitempty"`
	Header   []wxbridge.OCRLine `json:"header,omitempty"`
	Lines    []wxbridge.OCRLine `json:"lines"`
	Group    bool               `json:"group,omitempty"`
	Evidence []panelEvidence    `json:"evidence,omitempty"`
}
type panelEvidence struct {
	Index    int    `json:"index"`
	Copied   string `json:"copied,omitempty"`
	Notified string `json:"notified,omitempty"`
}

func (z *zoneSession) receive(r wxbridge.Result, id string) row {
	if r.Action != "drop" {
		z.dispatch.lastIn = z.now
	}
	prior := []row{}
	for _, v := range r.Before {
		prior = append(prior, z.accept(v, ""))
	}
	out := z.accept(r, id)
	if len(prior) > 0 {
		out["before"] = prior
	}
	return out
}

func (z *zoneSession) panel(id string, p *panelInput) (row, error) {
	invalid := errors.New("无效的聊天区域或文字证据")
	if p == nil || id == "" || len(id) > 80 || (len(p.Header) == 0) == (p.Title == "") {
		return nil, invalid
	}
	cfg, e := png.DecodeConfig(bytes.NewReader(p.PNG))
	if e != nil || cfg.Width > 8192 || cfg.Height > 8192 || int64(cfg.Width)*int64(cfg.Height) > 8000000 {
		return nil, invalid
	}
	img, e := png.Decode(bytes.NewReader(p.PNG))
	if e != nil {
		return nil, invalid
	}
	var items []wxbridge.Bubble
	title := p.Title
	if len(p.Header) > 0 {
		title, items, e = wxbridge.ReadChat(img, wxbridge.DefaultLayout(), p.Header, p.Lines, p.Group)
	} else {
		items, e = wxbridge.ReadBubbles(img, p.Lines, p.Group)
	}
	if e != nil || title == "" {
		return nil, invalid
	}
	events := make([]wxbridge.Event, len(items))
	for i, item := range items {
		events[i] = item.Event(title)
		events[i].ID = fmt.Sprintf("capture-%s-%d", id, i)
	}
	used := map[int]bool{}
	for _, v := range p.Evidence {
		if v.Index < 0 || v.Index >= len(items) || used[v.Index] || events[v.Index].Side != "L" {
			return nil, invalid
		}
		used[v.Index] = true
		events[v.Index].Copied = v.Copied
		events[v.Index].Notified = v.Notified
	}
	aligned, results := z.wechat.ObserveSelected(z.now, title, events, p.Group)
	out := []row{}
	for i, r := range results {
		out = append(out, z.receive(r, fmt.Sprintf("screen-%s-%d", id, i)))
	}
	return row{"action": "observed", "alignment": aligned, "bubbles": len(events), "items": out}, nil
}

package main

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/png"
	"time"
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
	Fetch     *wxbridge.FetchInput `json:"fetch,omitempty"`
	Index     int                  `json:"index"`
	Copied    string               `json:"copied,omitempty"`
	RetryCopy *string              `json:"retry_copy,omitempty"`
	Retried   bool                 `json:"retried,omitempty"`
	Notified  string               `json:"notified,omitempty"`
}

// A valid incoming bubble can be read without generating a reply or a
// request. Never count a bad capture, an unknown chat or a replayed ID.
func observedDrop(r wxbridge.Result) bool {
	if r.Peer == "" || r.Action != "drop" {
		return false
	}
	switch r.Reason {
	case "paused", "no-text", "empty", "no-at", "rate", "group-media", "group-ocr-no-admin", "not-member", "no-sender":
		return true
	}
	return false
}

func (z *zoneSession) receive(r wxbridge.Result, id string) row {
	z.connectionMessage(&r)
	if r.Reason == "lost-alignment" && !z.legacyV40 {
		// Bridge.process committed the whole private frame, but never
		// entered the incoming-message handler for this warning.
		z.noteProblem(r.Reason)
	} else if r.Action != "drop" || !z.legacyV41 && observedDrop(r) {
		if r.Reason == "lost-alignment" {
			// Replay the original output, outbox and last-in timestamp.
			r.Reply = "会话记录未能对齐，缺少回复时请重新发送。"
		}
		z.dispatch.lastIn = z.now
	}
	prior := []row{}
	for _, v := range r.Before {
		prior = append(prior, z.accept(v, ""))
	}
	out := z.accept(r, id)
	z.queueDirectReply(r, out)
	if len(prior) > 0 {
		out["before"] = prior
	}
	return out
}

func (z *zoneSession) panel(id string, p *panelInput) (row, error) {
	return z.panelPrefix(id, p, nil)
}
func (z *zoneSession) panelPrefix(id string, p *panelInput, interrupted *interruptedInput) (row, error) {
	f, err := z.decodePanel(id, p)
	if err != nil {
		return nil, err
	}
	// The direct frame entry has no outer tick. Observe the runtime files
	// once, after validating the frame and before marking any bubbles.
	if z.hasModeTree() || z.modeRead != nil {
		z.pollControlMode("")
	}
	return z.observeFrame(f, nil, time.Time{}, interrupted)
}

type chatFrame struct {
	freshMention bool
	id, title    string
	group        bool
	panel        *panelInput
	events       []wxbridge.Event
	snap         *wxbridge.ChatSnapshot
}

func decodeChatPNG(data []byte) (image.Image, error) {
	invalid := errNoTurn
	cfg, e := png.DecodeConfig(bytes.NewReader(data))
	if e != nil || cfg.Width > 8192 || cfg.Height > 8192 || int64(cfg.Width)*int64(cfg.Height) > 8000000 {
		return nil, invalid
	}
	img, e := png.Decode(bytes.NewReader(data))
	if e != nil {
		return nil, invalid
	}

	return img, nil
}

func (z *zoneSession) decodePanel(id string, p *panelInput) (*chatFrame, error) {
	invalid := errors.New("无效的聊天区域或文字证据")
	if p == nil || id == "" || len(id) > 80 || (len(p.Header) == 0) == (p.Title == "") {
		return nil, invalid
	}
	img, e := decodeChatPNG(p.PNG)
	if e != nil {
		return nil, invalid
	}
	var items []wxbridge.Bubble
	title := p.Title
	if len(p.Header) > 0 {
		layout := wxbridge.DefaultLayout()
		if saved := z.activeCalibration(); saved != nil {
			layout = saved.Layout()
			if sz := img.Bounds().Size(); sz != layout.Size {
				_, err := saved.Prepare(wxbridge.CalibrationWindow{W: sz.X, H: sz.Y})
				return nil, err
			}
		}
		title, items, e = wxbridge.ReadChat(img, layout, p.Header, p.Lines, p.Group)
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
		if v.Fetch != nil && (v.Copied != "" || v.Notified != "" || v.RetryCopy != nil ||
			v.Retried && (z.legacyV25 || p.Group || !events[v.Index].Media)) {
			return nil, invalid
		}
		used[v.Index] = true
		events[v.Index].Fetch = v.Fetch
		events[v.Index].Copied = v.Copied
		events[v.Index].Notified = v.Notified
		events[v.Index].Retried = v.Retried
		events[v.Index].RetryCopy = v.RetryCopy
		if !events[v.Index].ValidTextEvidence() {
			return nil, invalid
		}
	}

	snap, _ := wxbridge.NewChatSnapshot(img)
	return &chatFrame{id: id, title: title, group: p.Group, panel: p, events: events, snap: snap}, nil
}

func (z *zoneSession) observeFrame(f *chatFrame, tick *bridgeTickInput, at time.Time, interrupted *interruptedInput) (row, error) {
	id, title, events := f.id, f.title, f.events
	p := f.panel
	if tick != nil {
		p = nil
	}
	stop := -1
	var before func(int) error
	if interrupted != nil {
		stop = interrupted.Bubble
		if stop < 0 || stop >= len(events) || events[stop].ID != interrupted.ID {
			return nil, errRestore
		}
		mark, ok := z.wechat.MarkInflight(z.now, events[stop])
		if !ok || mark != interrupted.Mark {
			return nil, errRestore
		}
	} else if z.store != nil && !z.replaying {
		// Prepare before taking the screen lock. The callback may only
		// write the store, never re-enter the bridge.
		marks := map[int]wxbridge.InflightMark{}
		for i, event := range events {
			if mark, ok := z.wechat.MarkInflight(z.now, event); ok {
				marks[i] = mark
			}
		}
		before = func(i int) error {
			mark, ok := marks[i]
			if !ok {
				return nil
			}
			return z.saveInput(&interruptedInput{Mark: mark, ID: events[i].ID, Panel: p, Tick: tick, Capture: id, Bubble: i})
		}
	}
	z.bindIntake()
	frame, err := z.wechat.ObserveGuardedFrame(z.now, at, title, events, f.group, before, stop, z.legacyStorage && interrupted != nil)
	if err != nil {
		z.fenced = true
		return nil, err
	}
	f.freshMention = frame.FreshMention
	if interrupted != nil && !frame.Stopped {
		return nil, errRestore
	}
	if !z.legacyV41 && frame.FilteredGroup {
		// Bridge.handle_group takes this sample before consulting members.
		z.dispatch.lastIn = z.now
	}
	out := []row{}
	for i, r := range frame.Items {
		// After recovering a prefix the ordinal in results starts at zero
		// again. Bind the request to its position in the original capture.
		index := i
		if !z.legacyDelivery {
			index = r.BubbleIndex
		}
		if tick != nil && z.loop.connection == nil && r.Reason == "not-ready" && r.Reply != "" {
			z.loop.told[r.Peer] = r.Sender
		}
		out = append(out, z.receive(r, fmt.Sprintf("screen-%s-%d", id, index)))
	}
	return row{"action": "observed", "alignment": frame.Alignment, "bubbles": len(events), "items": out}, nil
}

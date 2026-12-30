package main

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"
	"wscompute/wxbridge"
)

// One tick consumes only supplied evidence. A switch is a request for
// the next sample, never authority to read a chat under a different name.
type bridgeTickInput struct {
	Connection *bridgeConnectionInput `json:"connection,omitempty"`
	Collect    []bridgeCollection     `json:"collect,omitempty"`
	Dispatch   bool                   `json:"dispatch,omitempty"`
	ElapsedMS  int                    `json:"elapsed_ms,omitempty"`
	Screen     *bridgeView            `json:"screen,omitempty"`
	Panel      *panelInput            `json:"panel,omitempty"`
	List       *bridgeList            `json:"list,omitempty"`
	Unread     []string               `json:"unread,omitempty"`
	Mentions   []string               `json:"mentions,omitempty"`
	Failed     []string               `json:"failed,omitempty"`
	Receipt    *bridgeReceipt         `json:"receipt,omitempty"`
	Window     string                 `json:"window,omitempty"`
	Moved      bool                   `json:"moved,omitempty"`
	Moving     bool                   `json:"moving,omitempty"`
	Fault      string                 `json:"fault,omitempty"`
	FreeMB     *int64                 `json:"free_mb,omitempty"`
}
type bridgeView struct {
	Title string           `json:"title"`
	Group bool             `json:"group,omitempty"`
	Rows  []wxbridge.Event `json:"rows"`
}
type bridgeList struct {
	PNG   []byte             `json:"png"`
	Lines []wxbridge.OCRLine `json:"lines"`
}
type bridgeReceipt struct {
	ID       string                `json:"id"`
	Index    int                   `json:"index"`
	Evidence wxbridge.ChatEvidence `json:"evidence"`
}

type bridgeLoop struct {
	monitor          bridgeMonitor
	connection       *bridgeConnectionState
	cycle            wxbridge.Cycle
	visits           wxbridge.Visits
	house            wxbridge.Housekeeper
	serial           uint64
	current, roster  string
	screen, list     [32]byte
	snapshot         *wxbridge.ChatSnapshot
	told             map[string]string
	retryAt          time.Time
	blocked, restart bool
	status           row
}

func (z *zoneSession) loopEvent(ctx context.Context, q zoneInput) (row, error) {
	if !reflect.DeepEqual(q, zoneInput{Op: q.Op, Tick: q.Tick}) || z.legacyDelivery {
		return nil, errNoTurn
	}
	if q.Op == "bridge-status-file" && q.Tick == nil {
		out := z.bridgeStatusFile()
		out["action"] = "bridge-status-file"
		return out, nil
	}
	if q.Op == "bridge-status" && q.Tick == nil {
		if z.wechat == nil {
			return row{"action": "bridge-status", "state": "off", "updated_at": int64(0)}, nil
		}
		if z.loop.status != nil {
			return z.loop.status, nil
		}
		return z.loopStatus("starting", time.Time{}), nil
	}
	if q.Tick == nil || q.Op != "bridge-tick" || z.wechat == nil {
		return nil, errNoTurn
	}
	return z.bridgeTick(ctx, q.Tick, nil)
}

func listFrame(q zoneInput) bool {
	return q.Op == "bridge-tick" && q.Tick != nil && q.Tick.List != nil
}

type cycleSample struct {
	collect          map[string]*bridgeCollection
	frame            *chatFrame
	who              string
	digest, list     [32]byte
	unread, mentions []string
}

func (z *zoneSession) sample(t *bridgeTickInput) (cycleSample, error) {
	var s cycleSample
	if t == nil || !z.validConnection(t.Connection) || t.ElapsedMS < 0 || t.ElapsedMS > 3600000 || t.Screen != nil && t.Panel != nil ||
		t.List != nil && (t.Unread != nil || t.Mentions != nil) || t.FreeMB != nil && *t.FreeMB < 0 ||
		t.Receipt != nil && (t.Receipt.ID == "" || t.Receipt.Index < 0) ||
		!slices.Contains([]string{"", "ok", "wrong-chat", "no-window", "logged-out", "needs-calibration"}, t.Window) ||
		!slices.Contains([]string{"", "loop", "snapshot"}, t.Fault) {
		return s, errNoTurn
	}
	collect, err := t.collections()
	if err != nil || z.legacyPair && collect != nil {
		return s, errNoTurn
	}
	s.collect = collect
	id := fmt.Sprintf("loop-%x-%x", z.allocation, z.loop.serial+1)
	if t.Panel != nil {
		f, e := z.decodePanel(id, t.Panel)
		if e != nil || f.snap == nil {
			return s, errNoTurn
		}
		s.frame = f
	} else if v := t.Screen; v != nil {
		if strings.TrimSpace(v.Title) == "" || len(v.Title) > 1024 || len(v.Rows) > 512 {
			return s, errNoTurn
		}
		events := slices.Clone(v.Rows)
		for i, r := range events {
			if r.Title != "" || r.ID != "" || r.Side != "L" && r.Side != "R" || !r.ValidTextEvidence() || len(r.Sender) > 1024 {
				return s, errNoTurn
			}
			events[i].Title = v.Title
			events[i].ID = fmt.Sprintf("capture-%s-%d", id, i)
		}
		s.frame = &chatFrame{id: id, title: v.Title, group: v.Group, events: events}
	}
	if f := s.frame; f != nil {
		s.who = z.wechat.ExactPeer(f.title, f.group)
		var lines []wxbridge.OCRLine
		if t.Panel != nil {
			lines = t.Panel.Lines
		}
		s.digest = rowHash(row{"title": f.title, "group": f.group, "view": t.Screen, "lines": lines})
	}
	s.unread, s.mentions = t.Unread, t.Mentions
	if l := t.List; l != nil {
		img, e := decodeChatPNG(l.PNG)
		if e != nil {
			return s, e
		}
		read := z.wechat.UnreadChats
		if z.legacyListNames {
			read = z.wechat.UnreadChatsLegacy
		}
		names, e := read(img, l.Lines)
		if e != nil {
			return s, e
		}
		for _, name := range names {
			for _, p := range z.wechat.ChatState() {
				if name == p.Name {
					if p.Group {
						s.mentions = append(s.mentions, name)
					} else {
						s.unread = append(s.unread, name)
					}
					break
				}
			}
		}
	}
	s.list = rowHash(row{"unread": s.unread, "mentions": s.mentions, "list": t.List})
	return s, nil
}

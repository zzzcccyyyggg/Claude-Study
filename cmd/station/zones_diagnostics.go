package main

import (
	"wscompute/wxbridge"
)

type diagRequest struct {
	Group         *wxbridge.GroupDiagRequest `json:"group,omitempty"`
	Redact        *wxbridge.RedactRequest    `json:"redact,omitempty"`
	Notify        *wxbridge.NotifyFixture    `json:"notify,omitempty"`
	Files         *wxbridge.FileDiagRequest  `json:"files,omitempty"`
	TextSamples   string                     `json:"text_samples,omitempty"`
	Steps         string                     `json:"steps,omitempty"`
	Width         int                        `json:"width,omitempty"`
	Lines         []string                   `json:"lines,omitempty"`
	Mention       string                     `json:"mention,omitempty"`
	Self          string                     `json:"self,omitempty"`
	Memory        *wxbridge.MemoryFixture    `json:"memory,omitempty"`
	Notifications []wxbridge.NotifyEvent     `json:"notifications,omitempty"`
	Samples       []string                   `json:"samples,omitempty"`
}

// A read-only check. The result deliberately excludes conversation text,
// process arguments, notification bodies and titles.
func diagnose(d *diagRequest) (row, error) {
	if d == nil || d.Notifications != nil && d.Notify != nil {
		return nil, errNoTurn
	}
	out := row{"action": "diagnostic"}
	if d.Group != nil {
		report, e := wxbridge.DiagnoseGroup(*d.Group)
		if e != nil {
			return nil, e
		}
		out["group"] = report
	}
	if d.Redact != nil {
		report, e := wxbridge.DiagnoseRedact(*d.Redact)
		if e != nil {
			return nil, e
		}
		out["redact"] = report
	}
	if d.Notify != nil {
		report, e := wxbridge.DiagnoseNotifications(*d.Notify, d.Samples)
		if e != nil {
			return nil, e
		}
		out["notify"] = report
	}
	if d.Files != nil {
		report, e := wxbridge.DiagnoseFiles(*d.Files)
		if e != nil {
			return nil, e
		}
		out["files"] = report
	}
	if d.TextSamples != "" {
		ids := d.TextSamples
		if ids == "all" {
			ids = ""
		}
		out["textSamples"] = wxbridge.TextSamples(ids)
	}
	if d.Steps != "" {
		plan, e := wxbridge.DiagnosticSteps(d.Steps)
		if e != nil {
			return nil, e
		}
		out["plan"] = plan
	}
	if d.Width != 0 || d.Lines != nil {
		if d.Width <= 0 || len(d.Lines) > 512 {
			return nil, errNoTurn
		}
		out["window"] = wxbridge.WindowState(d.Lines, d.Width)
	}
	if d.Memory != nil {
		summary, e := wxbridge.SummarizeMemory(*d.Memory)
		if e != nil {
			return nil, e
		}
		out["memory"] = summary
	}
	if d.Notifications != nil {
		summary, e := wxbridge.SummarizeNotifications(d.Notifications, d.Samples)
		if e != nil {
			return nil, e
		}
		out["notifications"] = summary
	}
	if d.Self != "" || d.Mention != "" {
		out["copyForm"] = wxbridge.InspectMention(d.Mention, d.Self)
		out["shape"] = wxbridge.MentionShape(d.Mention)
	}
	if len(out) == 1 {
		return nil, errNoTurn
	}
	return out, nil
}

// Verify all displayed text segments and, if present, the attachment.
// A reply may be retired only as a whole. No retries are sent on "unsure".
func (z *zoneSession) confirmDelivery(q zoneInput, t *zoneTurn, text string) (row, error) {
	parts, _ := z.splitReply(text, t)
	if t.decision != nil && t.decision.Status == "offered" {
		parts = append(parts, t.offerText())
	}
	return z.confirmParts(q, t.peer, parts, t.output != nil)
}
func (z *zoneSession) confirmParts(q zoneInput, peer string, parts []string, file bool) (row, error) {
	count := len(parts)
	if file {
		count++
	}
	if len(q.Delivery) != count || count == 0 {
		return nil, errNoTurn
	}
	for i, evidence := range q.Delivery {
		media := i == len(parts)
		part := ""
		if !media {
			part = parts[i]
		}
		state, err := z.wechat.CheckDelivery(peer, part, media, evidence)
		if err != nil {
			return nil, errNoTurn
		}
		if state.Status != "sent" {
			return row{"action": "unconfirmed", "id": q.ID, "index": i, "state": state}, nil
		}
	}
	return nil, nil
}

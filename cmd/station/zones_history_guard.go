package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"unicode/utf8"

	"wscompute/orca"
	"wscompute/station"
	"wscompute/workspace"
	"wscompute/wxbridge"
)

var (
	errHistoryCapacity  = errors.New("会话容量不足，未执行本次操作")
	errHistorySensitive = errors.New("此输入不能写入持久会话")
)

// Check the actual serialized fields, including raw nested envelopes and
// ignored fields. Walk tokens instead of maps so duplicate keys cannot hide
// an earlier value. Do not log the matched field or its contents.
func restrictedField(d *json.Decoder, key string, depth int) bool {
	if depth > 64 {
		return true
	}
	tok, err := d.Token()
	if err != nil {
		return true
	}
	switch v := tok.(type) {
	case json.Delim:
		if v != '{' && v != '[' {
			return true
		}
		for d.More() {
			label := key
			if v == '{' {
				k, err := d.Token()
				if err != nil {
					return true
				}
				var ok bool
				label, ok = k.(string)
				if !ok || orca.ScreenSensitive(label) {
					return true
				}
			}
			if restrictedField(d, label, depth+1) {
				return true
			}
		}
		_, err = d.Token()
		return err != nil
	case string:
		if orca.ScreenSensitive(v) || key != "" && orca.ScreenSensitive(key+"="+v) {
			return true
		}
		// A message or command argument can itself contain a JSON object.
		text := strings.TrimSpace(v)
		if len(text) > 0 && (text[0] == '{' || text[0] == '[') && json.Valid([]byte(text)) {
			nested := json.NewDecoder(strings.NewReader(text))
			nested.UseNumber()
			return restrictedField(nested, "", depth+1)
		}
	case json.Number:
		return orca.ScreenSensitive(key + "=" + v.String())
	}
	return false
}

func restrictedJSON(raw []byte) bool {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	return restrictedField(d, "", 0)
}

func restrictedContent(data []byte) bool {
	if len(data) == 0 {
		return false
	}
	if !utf8.Valid(data) {
		decoded, ok := wxbridge.DecodeAttachmentText(data)
		if !ok {
			return false
		}
		data = decoded
	}
	return wxbridge.RedactSensitive(string(data)) || json.Valid(data) && restrictedJSON(data)
}

// The bridge can reject a malformed attachment with a normal reply. Its
// original bytes would still be part of the recorded event. Require a
// complete decode for every text extension accepted by the file guard.
func restrictedAttachment(name string, data []byte) bool {
	if dot := strings.LastIndexByte(name, '.'); dot >= 0 {
		if wxbridge.TextAttachmentExtension(name[dot+1:]) {
			text, ok := wxbridge.DecodeAttachmentText(data)
			return !ok || restrictedContent(text)
		}
	}
	return restrictedContent(data)
}

// Directory files can reach xfer's size limit. Even if the bridge will
// hold one for size, inspect its complete text before adding it to a seed.
func restrictedWorkspaceOutput(name string, data []byte) bool {
	if len(data) <= outputStageLimit {
		return restrictedAttachment(name, data)
	}
	if len(data) > outputPayloadLimit {
		return true
	}
	text, ok := wxbridge.DecodeWorkspaceText(data)
	if ok {
		return restrictedContent(text)
	}
	dot := strings.LastIndexByte(name, '.')
	if dot >= 0 && wxbridge.TextAttachmentExtension(name[dot+1:]) {
		return true
	}
	return restrictedContent(data)
}

// Inspect raw snapshots (including rejected and mixed evidence), then
// screen only their metadata in the serialized event. Never mutate input.
func screenFetch(in **wxbridge.FetchInput) bool {
	if *in == nil {
		return false
	}
	f := **in
	if len(f.Data) != 0 && restrictedAttachment(f.Name, f.Data) {
		return true
	}
	f.Data = nil
	*in = &f
	return false
}

func screenBubble(e *wxbridge.Event) bool {
	if screenFetch(&e.Fetch) {
		return true
	}
	if e.Attachment != nil {
		a := *e.Attachment
		if restrictedAttachment(a.Name, a.Data) {
			return true
		}
		a.Data = nil
		e.Attachment = &a
	}
	return false
}

func screenPanel(in **panelInput) bool {
	if *in == nil {
		return false
	}
	p := **in
	p.PNG = nil
	p.Evidence = append([]panelEvidence(nil), p.Evidence...)
	for i := range p.Evidence {
		if screenFetch(&p.Evidence[i].Fetch) {
			return true
		}
	}
	*in = &p
	return false
}

func sensitiveEvent(q zoneInput) bool {
	if q.Backend != nil {
		v := orca.DecodeEnvelope("read", q.Backend.Envelope)
		if orca.ScreenSensitive(strings.Join(v.Lines, "\n")) {
			return true
		}
	}
	// Encoded binary fields are screened as text when applicable. Never
	// mutate the event owned by the caller when dropping encoded copies.
	if q.Output != nil {
		v := *q.Output
		if restrictedWorkspaceOutput(v.Name, v.Data) {
			return true
		}
		v.Data = nil
		q.Output = &v
	}
	if q.Message != nil {
		m := *q.Message
		if screenBubble(&m) {
			return true
		}
		q.Message = &m
	}
	if q.Interrupted != nil && q.Interrupted.Tick != nil {
		if q.Tick != nil {
			return true
		}
		v := *q.Interrupted
		q.Tick = v.Tick
		v.Tick = nil
		q.Interrupted = &v
	}
	if q.Tick != nil {
		tick := *q.Tick
		if screenPanel(&tick.Panel) {
			return true
		}
		if tick.List != nil {
			p := *tick.List
			p.PNG = nil
			tick.List = &p
		}
		if tick.Screen != nil {
			f := *tick.Screen
			f.Rows = append([]wxbridge.Event(nil), f.Rows...)
			for i := range f.Rows {
				if screenBubble(&f.Rows[i]) {
					return true
				}
			}
			tick.Screen = &f
		}
		q.Tick = &tick
	}
	if q.Interrupted != nil && q.Interrupted.Panel != nil {
		if q.Panel != nil {
			return true
		}
		v := *q.Interrupted
		q.Panel = v.Panel
		v.Panel = nil
		q.Interrupted = &v
	}
	if screenPanel(&q.Panel) {
		return true
	}
	q.Snapshot = nil
	raw, err := json.Marshal(q)
	return err != nil || restrictedJSON(raw)
}

func registrationEvent(q zoneInput) bool {
	return q.Admin != nil && len(q.Admin.Argv) >= 2 && q.Admin.Argv[0] == "compute" && q.Admin.Argv[1] == "register-key"
}

func invalidRegistrationEvent(q zoneInput) bool {
	return registrationEvent(q) && !reflect.DeepEqual(q, zoneInput{Op: "admin", Admin: q.Admin})
}

func sensitiveRecord(rec zoneRecord) bool {
	// register-key is a fixture-only service event. Neither an old revision
	// nor a manually supplied transcript may smuggle an opaque key payload.
	if a := rec.Request.Admin; registrationEvent(rec.Request) {
		if rec.Revision < 32 || invalidRegistrationEvent(rec.Request) ||
			len(a.Argv) != 3 || workspace.ValidateStationRegistration(a.Payload) != nil {
			return true
		}
	}
	if sensitiveEvent(rec.Request) {
		return true
	}
	if rec.Outcome == nil {
		return false
	}
	if rec.Outcome.Tree != nil {
		raw, err := json.Marshal(rec.Outcome.Tree)
		if err != nil || restrictedJSON(raw) {
			return true
		}
	}
	for _, job := range rec.Outcome.Members {
		if sensitiveJob(job) {
			return true
		}
	}
	return sensitiveJob(rec.Outcome.Job)
}

func sensitiveJob(job labTask) bool {
	if job.File != nil {
		f := *job.File
		if restrictedAttachment(f.Name, f.Data) {
			return true
		}
		f.Data = nil
		job.File = &f
	}
	raw, err := json.Marshal(job)
	return err != nil || restrictedJSON(raw)
}

func readOnlyZoneEvent(q zoneInput) bool {
	if q.Op == "host-features" || q.Op == "mode-status" || q.Op == "bridge-pause" && isPauseStatus(q.Params) {
		return true
	}
	if q.Op == "archive-list" || q.Op == "archive-read" || q.Op == "pair-status" {
		return true
	}
	if q.Op == "seen-export" || q.Op == "runtime-status" || q.Op == "calibration" || q.Op == "jobs" || q.Op == "assistant-status" || q.Op == "bridge-status" || q.Op == "bridge-describe" || q.Op == "bridge-status-file" || q.Op == "unsent" || q.Op == "delivery-status" {
		return true
	}
	if q.Op == "workspace-output" && q.Output != nil && q.Output.Action == "list" {
		return true
	}
	if q.Op == "admin" && q.Admin != nil && len(q.Admin.Argv) > 0 {
		switch q.Admin.Argv[0] {
		case "host-clean":
			return len(q.Admin.Argv) == 2 && q.Admin.Argv[1] == "scan" && len(q.Admin.Payload) == 0
		case "orca-runtime":
			return len(q.Admin.Argv) == 2 && q.Admin.Argv[1] == "status" && len(q.Admin.Payload) == 0
		case "mihomo":
			return len(q.Admin.Argv) >= 2 && (q.Admin.Argv[1] == "list" || q.Admin.Argv[1] == "test" || q.Admin.Argv[1] == "verify" || q.Admin.Argv[1] == "ready")
		case "fw-compat":
			return pollIsReadOnly(q.Admin)
		case "rdp-password", "test-egress", "open-ports-list", "link", "pair-offer", "files-list", "files-info", "host-status", "host-packages", "comm-packages", "status", "wxbridge-status":
			return true
		}
	}
	if q.Op == "panel-api" && q.API != nil && q.API.Method == "POST" && (strings.HasSuffix(q.API.Path, "/pairing") || strings.HasSuffix(q.API.Path, "/rdp-password") || strings.HasSuffix(q.API.Path, "/egress/test") || q.API.Path == "/api/mihomo/test") {
		return true
	}
	return q.Op == "status" || q.Op == "zone-status" || q.Op == "diagnose" || q.Op == "panel-api" && q.API != nil && q.API.Method == "GET"
}

func failedWithoutChanges(q zoneInput, result row) bool {
	if q.Op == "wait" && result["action"] == "interrupted" {
		return true
	}
	if q.Op == "drain" && (result["status"] == "pending" || result["status"] == "wait") {
		return true
	}
	return q.Op == "verify-delivery" && result["action"] == "unconfirmed" || result["changed"] != true && result["ok"] == false && (q.Op == "admin" || q.Op == "panel-api" && result["completed"] == 0)
}

// A wait gets its own request budget after accounting for other jobs.
type stationResultBudget struct{}

// Bound the new record before changing the queue. Preserve room for a
// wait, an optional assistant reply and the final peek/ack on each active
// station request. Unrelated operations must not consume those slots.
func (z *zoneSession) eventBudget(q zoneInput) (int64, bool) {
	return z.eventMemberBudget(q, 0)
}

func (z *zoneSession) eventMemberBudget(q zoneInput, members int) (int64, bool) {
	h := z.history
	if h == nil || h.full {
		return 0, false
	}
	rec := zoneRecord{Dispatch: true, Revision: zoneRevision, PairRestart: z.pairs.recordRestart, Request: q}
	rec.GatewayPoll = q.Op == "admin" && q.Admin != nil && len(q.Admin.Argv) == 1 && q.Admin.Argv[0] == "fw-compat"
	rec.ListNames = listFrame(q)
	rec.AllSlots = q.Op == "admin" || q.Op == "panel-api"
	rec.DispatchDetail = q.Op == "backend" || q.Op == "assistant" || q.Op == "bridge-tick"
	rec.UnicodeEcho = q.observedEcho()
	rec.PausedOutputs = q.outputClock() && z.zoneRoute != nil && z.outputs != nil
	rec.RecoveryFailure = q.hasDrainReceipt()
	rec.ReturnedNames = rec.DispatchDetail || q.Op == "act"
	rec.MissingChannel = rec.ReturnedNames && z.missingChannel.fresh[z.comm] != ""
	for i := range rec.Result {
		rec.Result[i] = 255
	}
	cost, _, ok := h.recordCost(rec)
	if !ok {
		return 0, false
	}
	size, events := cost, 1
	if z.hasModeTree() && (q.Op == "message" || q.Op == "observe" || q.Op == "bridge-tick" || q.Op == "mode-poll" || q.Op == "bridge-pause") {
		size += 256 // bounded initial state, request and write outcome
	}
	// A clock change can age a queued attachment past its startup deadline.
	// Keep one recovery slot across all allocations.
	if z.reserveStageRecovery(q) {
		size += 512
		events++
	}
	const observation = 64 << 10
	const encodedInline = ((station.InlineBytes + 2) / 3) * 4
	const reply = encodedInline + observation + 4096
	reserveResult := func(assistant bool) {
		size += reply
		events += 2 // peek, ack
		if assistant {
			events++
			size += 1024
		}
	}
	for _, r := range z.routes {
		for _, t := range r.turns {
			if u := t.upload; u != nil {
				// A pending upload needs a new explicit request, then the same
				// cancellation, collection and delivery budget as a background job.
				// Its own retry is charged below, never twice.
				if r != z.zoneRoute || q.ID != t.id || q.Op != u.op || q.Task != u.task {
					args, _ := json.Marshal(u.params)
					size += len(args) + 3*(observation+1024)
					events += 3
					if tableTask(u.task) {
						size += 3 * station.InlineBytes // submit, cancel and wait previews
					}
					reserveResult(u.op == "compute")
				}
				continue
			}
			if t.job == nil {
				continue
			}
			if t.images != nil {
				n := len(t.images.pending)
				if r == z.zoneRoute && q.Op == "wait" && t.images.pending[q.ID] {
					n--
				}
				size += n * 8192
				events += n * 3
			} else if r != z.zoneRoute || q.Op != "wait" || q.ID != t.stationJobID {
				events++ // wait is still outstanding
			}
			if tableTask(t.job.task) {
				size += station.InlineBytes
			}
			reserveResult(t.job.viaBackend)
		}
	}
	switch {
	case (q.Op == "act" || q.Op == "compute") && q.Task != "":
		if tableTask(q.Task) {
			size += station.InlineBytes
			if q.Mode != "" {
				size += 2 * station.InlineBytes
			}
		}
		if q.Mode == "interrupt-upload" {
			events++ // reserve a retry before stopping deliberately
			size += cost - 1 + observation + 1024
		}
		if q.Mode == "background" || q.Mode == "interrupt-upload" {
			// Include one cancellation receipt and a separate collection.
			events += 2
			size += 2 * (observation + 1024)
		}
		reserveResult(q.Op == "compute")
	case q.Op == "pc-image-batch":
		_, paths, err := splitPCImageArgs(q.Task, q.Params)
		if err != nil {
			return 0, false
		}
		reserveResult(true)
		events += 2 * (len(paths) - 1)
		size += len(paths) * 8192
		if q.Mode == "background" {
			events += 2 * len(paths)
			size += len(paths) * 8192
		}
	case q.Op == "pc-get":
		reserveResult(true)
		if z.zoneRoute != nil {
			if t := z.turns[q.ID]; t != nil {
				// Reserve delivery of earlier selections as well. Repeated
				// gets retain their original bodies in the existing records.
				events += 2 * len(t.zipSources)
				size += 4096 * len(t.zipSources)
			}
		}
		if pcTreeMode(q.Mode) {
			// Recalculate after each complete listing, before touching its files.
			events += 2 * max(0, members-1)
			size += members * 8192
		} else if q.Mode != "" && q.Mode != deferredMode {
			// One durable outcome contains the whole batch. Reserve enough
			// room for each transfer trace and the following notices.
			events += 2 * (len(q.Params) - 1)
			size += (len(q.Params) - 1) * 4096
		}
	case q.Op == "cancel":
		size += observation + 1024
		// A completed table can supply a preview here and again on wait.
		if z.zoneRoute != nil {
			if t := z.findStationJob(q.ID); t != nil && tableTask(t.job.task) {
				size += station.InlineBytes
			}
		}
	}
	free := historyLimit - 256 - h.used - size
	if len(h.Events)+events > historyCount || free < 0 {
		return 0, false
	}
	// A foreground task or wait replaces one inline reservation. Larger
	// files may use only the remaining whole base64 groups, never another
	// job's reservation or its recovery space.
	return int64((encodedInline + free) / 4 * 3), true
}

func (z *zoneSession) reserveStageRecovery(q zoneInput) bool {
	if z.hasStaleStage() {
		return true
	}
	switch q.Op {
	case "advance", "bridge-tick", "message", "observe":
		for _, r := range z.routes {
			for _, n := range r.dispatch.notes {
				if n.attachment != nil {
					return true
				}
			}
			for _, t := range r.turns {
				if t.presented && t.output != nil {
					return true
				}
			}
		}
	}
	return false
}

// Manual logs need the same protection while they carry a station receipt.
func (z *zoneSession) tracksStationJobs() bool {
	for _, r := range z.routes {
		if r.hasPendingJob() {
			return true
		}
		for _, t := range r.turns {
			if t.upload != nil {
				return true
			}
		}
	}
	return false
}

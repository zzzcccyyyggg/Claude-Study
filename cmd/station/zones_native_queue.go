package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"wscompute/orca"
	"wscompute/workspace"
	"wscompute/wxbridge"
)

type nativeRequest struct {
	ID     string            `json:"id"`
	Text   string            `json:"text"`
	At     json.Number       `json:"at"`
	State  string            `json:"state"`
	Seen   json.Number       `json:"seen,omitempty"`
	Sender string            `json:"sender,omitempty"`
	Acked  bool              `json:"acked,omitempty"`
	Before *orca.SavedScreen `json:"before,omitempty"`
	Retry  *string           `json:"retry,omitempty"`
	SentAt json.Number       `json:"sentAt,omitempty"`
}

type nativeTimes struct {
	Seen    json.Number `json:"seen,omitempty"`
	Queued  json.Number `json:"queued,omitempty"`
	Started json.Number `json:"started,omitempty"`
	Early   bool        `json:"early,omitempty"`
}
type nativeReply struct {
	ID     string       `json:"id"`
	Text   string       `json:"text"`
	To     string       `json:"to,omitempty"`
	Kind   string       `json:"kind,omitempty"`
	Target string       `json:"target,omitempty"`
	Times  *nativeTimes `json:"times,omitempty"`
	Path   string       `json:"path,omitempty"`
	Media  string       `json:"media,omitempty"`
}

// A native full-queue warning is plain text with no target, kind or request.
// Preserve the offline subtype separately. A matching message alone never
// identifies a warning or grants permission to deliver it.
type nativeQueueFull struct {
	Slot   string `json:"slot"`
	Peer   string `json:"peer"`
	Member string `json:"member,omitempty"`
	Target string `json:"target"`
}

// A private model hint is ordinary target text in sendq.json. The separate
// index preserves its preview label without inferring it from user text.
type nativeModelHint struct {
	Peer   string `json:"peer"`
	Slot   string `json:"slot"`
	Target string `json:"target"`
}

func (h nativeModelHint) matches(item nativeReply, peer wxbridge.PeerSlot) bool {
	return h.Peer != "" && h.Peer == item.To && h.Peer == peer.Name && !peer.Group && h.Slot == peer.Slot &&
		h.Target != "" && h.Target == item.Target && item.Kind == "" && item.Times == nil && item.Path == "" && item.Media == "" &&
		strings.HasPrefix(item.Text, "["+h.Target+"] 智能体说模型「")
}

var nativeID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,120}$`)

func nativeMarks(m wxbridge.TimingMarks) *nativeTimes {
	if m.Queued.IsZero() {
		return nil
	}
	return &nativeTimes{wxbridge.NativeStamp(m.Seen), wxbridge.NativeStamp(m.Queued), wxbridge.NativeStamp(m.Started), m.Early}
}

func (z *zoneSession) exportNativeQueues(tree wxbridge.BridgeTree, meta *nativeIndex, includeFiles, backup, includeTargets bool) error {
	// Imported IDs are stable but may overlap the new session's counters.
	// Reserve those first across both queues and all attachment bindings.
	used := map[string]bool{}
	for _, t := range z.turns {
		if !backup && z.unverifiedGroup(t) {
			// A bare directory would lose the old interpretation of the
			// mismatched entry. Only its original history can replay it.
			return errNative
		}
		used[t.nativeID] = true
		for _, id := range t.finalIDs {
			used[id] = true
		}
	}
	for _, n := range z.dispatch.notes {
		if !backup && n.kind == "mention-off-screen" && (n.reply == nil || n.reply.GroupNotice == "") {
			// Earlier history can replay this warning, but the original
			// message did not contain a separately verified group.
			return errNative
		}
		if !backup && !z.legacyV35 && n.unverifiedGroupSender {
			return errNative
		}
		used[n.nativeID] = true
	}
	allocate := func(preferred string) string {
		id := preferred
		for i := 1; used[id]; i++ {
			id = fmt.Sprintf("%s-copy-%d", preferred, i)
		}
		used[id] = true
		return id
	}
	peers := map[string]wxbridge.PeerSlot{}
	queues := map[string][]nativeRequest{}
	agents := map[string]map[string]nativeAgent{}
	submitted := map[string]string{}
	for _, p := range z.wechat.PeerSlots() {
		peers[p.Name] = p
		for _, t := range z.wechat.DispatchTargets(p.Name) {
			queues[peerPath(p, "queue/"+t.Agent+".json")] = []nativeRequest{}
		}
	}
	for _, r := range z.queue.Pending() {
		t := z.turns[r.ID]
		state, ok := z.queue.Progress(r.ID)
		if !ok || t == nil || !z.chatRoutes().StoredPeer(z.comm, t.work, t.peer, t.member) || t.job != nil || t.upload != nil || t.deferred != nil || (!includeFiles || backup) && (t.stationAnswer != "" || t.output != nil) || !backup && t.guest != nil || state.Failures != 0 || !state.Next.IsZero() {
			return errNative
		}
		if !backup && !z.legacyV42 && t.member != "" {
			// A pending request is reconstructed from the installed roster.
			// Don't recreate a withdrawn admin or model binding on import.
			current, ok := z.wechat.ModelFor(t.peer, t.agent)
			if !ok || (t.choice.Model != "" || current.Model != "") &&
				(t.groupHint == nil || !z.groupHintCurrent(t.groupHint)) {
				return errNative
			}
		}
		marks := t.dispatch.marks
		item := nativeRequest{ID: t.nativeID, Text: r.Text, At: wxbridge.NativeStamp(marks.Queued), Seen: wxbridge.NativeStamp(marks.Seen), Sender: t.member, Acked: t.dispatch.early, State: state.Phase}
		if item.ID == "" {
			item.ID = allocate(r.ID)
		}
		var selector, engine, retryBinding string
		if state.RetryID != "" || t.retryAgent != nil {
			pin, valid := z.nativeRetryReady(t, state.RetryID)
			if !valid || !includeTargets || item.State != "sending" || t.canCompute || r.Position != 1 {
				return errNative
			}
			item.Retry = &state.RetryID
			key := peerPath(peers[t.peer], "agents.json")
			if agents[key] == nil {
				agents[key] = map[string]nativeAgent{}
			}
			agents[key][t.agent] = *t.retryAgent
			selector, engine = pin.selector, pin.engine
			retryBinding = nativeRetryBinding(t, item, pin, t.retryAgent.Handle)
		} else if x := z.loop.connection; includeTargets && item.State == "sent" && x != nil && x.applied.configured() {
			pin, err := z.nativeTerminal(t)
			if err != nil || z.terminalTrees[t.session] != pin {
				return errNative
			}
			selector = pin.selector
			// Built-in names already identify their engines. For aliases
			// the selector alone cannot pin a submitted assistant.
			if pin.agent != pin.engine {
				engine = pin.engine
			}
		}
		if len(t.inputs) > 0 || t.canCompute || selector != "" {
			links := nativeLinks{Slot: peers[t.peer].Slot, Thread: t.thread, CanCompute: t.canCompute, Worktree: selector, Engine: engine, Retry: retryBinding}
			if err := links.storeInputs(z, t, tree); err != nil {
				return err
			}
			if !backup && includeFiles {
				for _, f := range t.inputs {
					if err := z.saveReceipt(meta, links.Slot, f.Name, f.Data, false); err != nil {
						return err
					}
				}
			}
			meta.Tasks[item.ID] = links
		}
		if item.State == "sent" {
			before, ok := t.terminal.SavedScreen()
			if !ok || !t.synthetic || t.dispatch.sent.IsZero() {
				return errNative
			}
			item.Before = &before
			item.SentAt = wxbridge.NativeStamp(t.dispatch.sent)
			submitted[t.id] = item.ID
		}
		if t.stationAnswer != "" || t.output != nil || len(t.treeFiles) != 0 {
			links := meta.Tasks[item.ID]
			links.Slot, links.Thread = peers[t.peer].Slot, t.thread
			if err := z.storeResult(tree, meta, t, item, &links); err != nil {
				return err
			}
			meta.Tasks[item.ID] = links
		}
		if item.At == "" {
			return errNative
		}
		key := peerPath(peers[t.peer], "queue/"+t.agent+".json")
		if _, ok := queues[key]; !ok {
			return errNative
		}
		queues[key] = append(queues[key], item)
	}
	for k, q := range queues {
		tree[k] = nativeJSON(q)
	}
	for key, entries := range agents {
		tree[key] = nativeJSON(entries)
	}
	type envelope struct {
		serial uint64
		reply  nativeReply
	}
	pending := []envelope{}
	unscannedTurns := map[string]*zoneTurn{}
	linked := map[string]*nativePartial{}
	for _, n := range z.dispatch.notes {
		if n.partial != nil {
			if !includeFiles || n.partial.uncertain || z.deliveryDelay() > 0 || n.nativeID == "" || !z.storedFiles(n.peer) {
				return errNative
			}
			if n.kind == "answer" {
				if !n.needsFiles || n.file != nil || n.attachment != nil {
					return errNative
				}
				linked[n.nativeID] = n.partial
			} else if n.kind != "output" || n.nativeID != n.partial.tail {
				return errNative
			}
		}
		if n.cursor.started {
			return errNative
		}
		if !backup && n.privateNotice == nil && (n.kind == "disk-low" || n.kind == "delivery-issue") {
			// An ordinary export cannot carry an unsent/ source. A generic
			// alert about it must stay with the full history.
			return errNative
		}
		if !backup && !z.legacyV42 && n.kind == "model-hint" && n.to != n.peer {
			item, err := z.nativeHint(meta, peers, n, allocate)
			if err != nil {
				return err
			}
			pending = append(pending, envelope{n.serial, item})
			continue
		}
		if !backup && !z.legacyV38 && (n.kind == "waiting" || n.kind == "blocked" && n.blockedPrompt != "") && n.to != n.peer {
			item, err := z.nativeWaiting(meta, peers, n, submitted[n.request], allocate)
			if err != nil {
				return err
			}
			pending = append(pending, envelope{n.serial, item})
			continue
		}
		confirmation := !z.legacyV23 && isConfirmation(n.kind)
		if n.to != n.peer && !confirmation {
			return errNative
		}
		missing := !backup && !z.legacyV41 && n.missingOutput()
		// Old full backups compare their original projection. Reuse a
		// previously imported native binding when making a new backup.
		private := n.privateNotice != nil && (!backup || privateNoticeID(n.nativeID))
		connection := n.connectionText != nil && (!backup || connectionTextID(n.nativeID))
		if (missing || private && n.needsFiles) && !includeFiles {
			return errNative
		}
		if n.reply != nil || missing || private || connection {
			id := n.nativeID
			if id == "" {
				preferred := n.id
				if connection {
					preferred = z.connectionTextPrefix(n.to, peers[n.to].Slot, n.agent, n.text, n.connectionText) + digestFile([]byte(preferred))[:32]
				} else if private {
					preferred = z.privateNoticePrefix(n.to, peers[n.to].Slot, n.agent, n.text, n.privateNotice) + digestFile([]byte(preferred))[:32]
				} else if missing {
					preferred = z.missingOutputPrefix(n.peer, peers[n.peer].Slot, n.file.Name) + preferred
				} else if n.reply.GroupNotice != "" {
					preferred = z.groupNoticePrefix(n.to, peers[n.to].Slot, peers[n.reply.Subject].Slot, n.reply.GroupNotice, n.text) + digestFile([]byte(preferred))[:32]
				}
				id = allocate(preferred)
			}
			item, err := z.nativeTextReply(meta, peers, n, id)
			if err != nil {
				return err
			}
			pending = append(pending, envelope{n.serial, item})
			continue
		}
		if includeFiles && n.attachment != nil {
			file, err := z.stageReply(tree, meta, peers[n.peer], n, used)
			if err != nil {
				return err
			}
			pending = append(pending, envelope{n.serial, file})
			continue
		}
		if (n.needsFiles || n.file != nil) && (!includeFiles || n.kind != "output" && linked[n.nativeID] == nil) || n.attachment != nil || n.text == "" {
			return errNative
		}
		id := n.nativeID
		if id == "" {
			id = allocate(n.id)
		}
		item := nativeReply{ID: id, Text: n.text, To: n.to, Kind: n.kind, Target: n.agent, Times: nativeMarks(n.marks)}
		// Keep the missing kind across cold imports. Older full backups
		// compare a normalized projection against their original history.
		if n.nativePlainText && !z.legacyV36 && (!backup || z.history != nil && z.history.SeedRevision >= 37) {
			item.Kind = ""
		}
		if !backup && !z.legacyV37 && n.kind == "model-hint" {
			item.Kind = ""
			peer := peers[n.peer]
			hint := nativeModelHint{Peer: n.peer, Slot: peer.Slot, Target: n.agent}
			if n.member != "" || n.partial != nil || n.needsFiles || n.file != nil || !hint.matches(item, peer) {
				return errNative
			}
			if meta.ModelHints == nil {
				meta.ModelHints = make(map[string]nativeModelHint)
			}
			meta.ModelHints[id] = hint
		} else if confirmation {
			if n.request != "" || n.partial != nil || item.Times != nil {
				return errNative
			}
			item.Kind, item.Target = "", ""
			c := nativeConfirmation{
				Kind: n.kind, To: n.to, ToSlot: peers[n.to].Slot, Peer: n.peer, Slot: peers[n.peer].Slot,
				Member: n.member, Agent: n.agent,
			}
			if !z.validConfirmation(c, item, peers[n.to], peers[n.peer]) {
				return errNative
			}
			if meta.Confirmations == nil {
				meta.Confirmations = make(map[string]nativeConfirmation)
			}
			meta.Confirmations[id] = c
		} else if n.kind == "queue-full" {
			_, target := queues[peerPath(peers[n.peer], "queue/"+n.agent+".json")]
			if !target || n.request != "" || item.Times != nil || n.text != queueFullText(n.agent, n.member) ||
				!z.chatRoutes().StoredPeer(z.comm, z.work, n.peer, n.member) {
				return errNative
			}
			if meta.QueueFull == nil {
				meta.QueueFull = make(map[string]nativeQueueFull)
			}
			meta.QueueFull[id] = nativeQueueFull{Slot: peers[n.peer].Slot, Peer: n.peer, Member: n.member, Target: n.agent}
			item.Kind, item.Target = "", ""
		}
		pending = append(pending, envelope{n.serial, item})
	}
	for _, t := range z.turns {
		if t.dispatch.completed == 0 {
			continue
		}
		r, ok := z.queue.PendingReply(t.id)
		withFile := t.output != nil || t.decision != nil
		unscanned := includeFiles && !backup && !t.presented && t.output != nil && t.decision == nil && t.member == ""
		if withFile && !unscanned && (!includeFiles || !t.presented || t.decision == nil || t.member != "" ||
			(t.decision.Status != "offered" && t.decision.Status != "queued")) {
			return errNative
		}
		archived := !backup && t.outboxName != "" && meta.hasReply(t, r.ID)
		if !ok || t.withheld || t.outboxName != "" && !archived {
			return errNative
		}
		parts, truncated := z.splitReply(r.Text, t)
		if truncated && !archived || len(parts) == 0 {
			return errNative
		}
		// sendq.json contains one record per unsent segment. Format the whole
		// answer before slicing to keep its original part labels and IDs.
		// A full backup keeps its replay-only route and original cursor.
		c := t.dispatch.cursor
		if c.started {
			if backup || c.unconfirmed || c.failures != 0 || c.index <= 0 || z.deliveryDelay() > 0 {
				return errNative
			}
			if withFile {
				// All remaining segments must carry the original file grant.
				if unscanned || c.index > len(parts) || !z.pendingFileTail(t, peers[t.peer]) {
					return errNative
				}
			} else if c.index >= len(parts) {
				return errNative
			}
		}
		var link *nativePartial
		if withFile && !backup && !unscanned && !t.spentOffer && c.index < len(parts) {
			if !c.started && !z.pendingFileTail(t, peers[t.peer]) {
				return errNative
			}
			link = &nativePartial{Slot: peers[t.peer].Slot, Name: t.decision.Name, SHA256: t.digest}
		}
		for i, part := range parts {
			if i < c.index {
				continue
			}
			reply := nativeReply{Text: part, To: t.peer, Target: t.agent, Kind: "answer"}
			if link != nil {
				reply.ID = allocate(fmt.Sprintf("%s%s-%d", partialPrefix, r.ID, i))
				linked[reply.ID] = link
			} else if unscanned && len(t.finalIDs) == len(parts) {
				reply.ID = t.finalIDs[i]
			} else {
				reply.ID = allocate(fmt.Sprintf("%s-%d", r.ID, i))
			}
			if unscanned {
				reply.Kind = ""
				if i == 0 {
					unscannedTurns[reply.ID] = t
				}
			}
			if i == 0 {
				reply.Times = nativeMarks(t.dispatch.carried)
			}
			pending = append(pending, envelope{t.dispatch.completed, reply})
		}
		if withFile && !unscanned && !t.spentOffer {
			if t.decision.Status == "offered" {
				pending = append(pending, envelope{t.dispatch.completed, nativeReply{ID: allocate(r.ID + "-offer"), Kind: "output", To: t.peer, Text: t.offerText()}})
			} else {
				n := dispatchNote{id: r.ID, kind: "output", file: t.decision, attachment: t.output, peer: t.peer, to: t.peer, stagedAt: t.stagedAt}
				file, err := z.stageReply(tree, meta, peers[t.peer], n, used)
				if err != nil {
					return err
				}
				pending = append(pending, envelope{t.dispatch.completed, file})
			}
			if link != nil {
				link.tail = pending[len(pending)-1].reply.ID
			}
		}
	}
	slices.SortStableFunc(pending, func(a, b envelope) int { return int(a.serial) - int(b.serial) })
	replies := make([]nativeReply, len(pending))
	for i, v := range pending {
		replies[i] = v.reply
	}
	for i, item := range replies {
		if !backup && !z.legacyV42 && groupHintID(item.ID) {
			if _, ok := meta.GroupHints[item.ID]; !ok {
				return errNative
			}
		}
		if groupNoticeID(item.ID) != (meta.Replies[item.ID].Route.GroupNotice != "") {
			return errNative
		}
		if privateNoticeID(item.ID) != (meta.Replies[item.ID].Notice != nil) ||
			connectionTextID(item.ID) != (meta.Replies[item.ID].Connection != nil) {
			return errNative
		}
		if !backup && !z.legacyV41 && missingOutputID(item.ID) != (meta.Replies[item.ID].Missing != "") {
			return errNative
		}
		if !backup && !z.legacyV38 && groupWaitingID(item.ID) {
			if _, ok := meta.GroupWaiting[item.ID]; !ok {
				return errNative
			}
		}
		if t := unscannedTurns[item.ID]; t != nil {
			if err := z.storeFinal(tree, meta, t, peers[t.peer], replies, i); err != nil {
				return err
			}
		}
	}
	if !backup {
		_, parts, err := z.groupReplyParts(replies, z.wechat.PeerSlots())
		if err != nil {
			return err
		}
		meta.Groups = parts
	}
	if err := indexPartialRows(meta, replies, linked); err != nil {
		return err
	}
	tree[nativeRoot+"sendq.json"] = nativeJSON(replies)
	return nil
}

func nativeList[T any](raw []byte, limit int) ([]T, error) {
	if raw == nil {
		return nil, nil
	}
	var items []T
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&items) != nil || items == nil || len(items) > limit {
		return nil, errNative
	}
	return items, nil
}

// Old multi-peer seeds assumed the first contact was the recipient. Keep
// that assumption only while replaying their recorded actions. Leave serial
// numbers intact so a stale receipt cannot acknowledge the following note.
func (z *zoneSession) discardLegacyUnaddressed() {
	for _, route := range z.routes {
		route.dispatch.notes = slices.DeleteFunc(route.dispatch.notes, func(n dispatchNote) bool {
			return n.unaddressed
		})
	}
}

// The host can temporarily hide an entire channel while retaining its
// roster. A missing live route alone is not evidence of removal.
func (z *zoneSession) retiredNativeRecipient(name string) bool {
	record, ok := z.manager.Get(z.comm)
	if name == "" || !ok {
		return false
	}
	for _, c := range record.Contacts {
		if c.Name == name {
			return false
		}
	}
	for _, g := range record.Groups {
		if g.Name == name {
			return false
		}
	}
	return true
}

// Both direct and OCR-confirmed group submissions carry the exact member
// prefix in bridge.py. The queue sender also controls the reply label. Never
// let another authorized member inherit that message during a restart.
func (z *zoneSession) nativeGroupSender(peer, agent, sender, text string) bool {
	body, named := strings.CutPrefix(text, sender+"：")
	if !named || strings.TrimSpace(body) == "" {
		return false
	}
	record, ok := z.chatRoutes().Get(z.comm)
	return ok && slices.ContainsFunc(record.Groups, func(g workspace.Group) bool {
		return g.Name == peer && g.Agent == agent && g.Self != sender && slices.Contains(g.Members, sender)
	})
}

func (z *zoneSession) loadNativeQueues(tree wxbridge.BridgeTree, peers []wxbridge.PeerSlot, meta *nativeIndex, staged map[string]string, user string) error {
	agents, err := z.readNativeAgents(tree, peers)
	if err != nil {
		return err
	}
	seenIDs := map[string]bool{}
	known := map[string]string{}
	expected := map[string]bool{}
	heads := map[string]*zoneTurn{}
	var uncertain []*zoneTurn
	for _, p := range peers {
		known[p.Name] = p.Slot
		turns, haveTurns := tree[peerPath(p, "turns.json")]
		var waiting []string
		for _, target := range z.wechat.DispatchTargets(p.Name) {
			key := peerPath(p, "queue/"+target.Agent+".json")
			expected[key] = true
			items, e := nativeList[nativeRequest](tree[key], orca.QueueLimit)
			if e != nil {
				return e
			}
			for i, item := range items {
				retry := item.Retry != nil
				if !nativeID.MatchString(item.ID) || seenIDs[item.ID] || p.Group != (item.Sender != "") ||
					retry && (z.legacyV35 || i != 0 || item.State != "sending") || strings.TrimSpace(item.Text) == "" {
					return errNative
				}
				unverified := p.Group && !z.nativeGroupSender(p.Name, target.Agent, item.Sender, item.Text)
				if unverified && !z.legacyV35 {
					return errNative
				}
				seenIDs[item.ID] = true
				at, ok := wxbridge.NativeTime(item.At)
				if !ok || at.IsZero() {
					return errNative
				}
				observed, ok := wxbridge.NativeTime(item.Seen)
				if !ok {
					return errNative
				}
				sel, ok := z.wechat.ModelFor(p.Name, target.Agent)
				if !ok {
					return errNative
				}
				r := wxbridge.Result{Action: "forward", Peer: p.Name, Sender: item.Sender, Thread: target.Thread, Agent: target.Agent, Model: sel.Model, Effort: sel.Effort, Body: item.Text, SeenAt: observed}
				links, bound := meta.Tasks[item.ID]
				if bound {
					if links.Slot != p.Slot || links.Thread != target.Thread || (links.Result != nil || links.CanCompute) && item.State != "sent" ||
						(links.Worktree != "" || links.Engine != "") && item.State != "sent" && !retry ||
						(links.Retry != "") != retry || p.Group && len(links.Names) > 0 || len(links.Names) > 5 {
						return errNative
					}
					for j, name := range links.Names {
						if slices.Contains(links.Names[:j], name) {
							return errNative
						}
					}
					files, err := z.restoreNativeInputs(tree, meta, staged, p, links.Names, false)
					if err != nil {
						return err
					}
					r.Attachments = files
					for range files {
						r.Staged = append(r.Staged, true)
					}
					delete(meta.Tasks, item.ID)
				}
				// A stopped allocation can retain its queued text. This path
				// records the request only. Live actions still use Resolve.
				if !z.chatRoutes().StoredPeer(z.comm, z.work, r.Peer, r.Sender) {
					return errNative
				}
				turn := &zoneTurn{work: z.work, peer: r.Peer, member: r.Sender, thread: r.Thread, agent: r.Agent, unverifiedGroupSender: unverified}
				if meta.Version == 2 && len(r.Attachments) > 0 {
					// The original task has already consumed these verified
					// bytes, including any whose inbox copy has expired.
					if _, err := z.transport(turn); err != nil {
						return errNative
					}
					for _, file := range r.Attachments {
						turn.inputs = append(turn.inputs, labFile{Name: file.Name, Data: bytes.Clone(file.Data)})
					}
					r.Attachments, r.Staged = nil, nil
				}
				out := z.recordForward(turn, r, "", row{"action": "forward"})
				id, ok := out["id"].(string)
				if !ok || out["action"] != "forward" {
					return errNative
				}
				t := z.turns[id]
				if i == 0 {
					heads[target.Thread] = t
				}
				t.nativeID = item.ID
				t.dispatch.early = item.Acked
				t.dispatch.marks = wxbridge.TimingMarks{Seen: observed, Queued: at, Early: item.Acked}
				if item.State != "sent" && (item.SentAt != "" || item.Before != nil) {
					return errNative
				}
				switch item.State {
				case "queued":
				case "sending":
					if retry {
						if err := z.restoreNativeRetry(t, item, links, meta.Version != 0, agents[target.Thread], at, observed); err != nil {
							return err
						}
						break
					}
					if i != 0 || !z.queue.Begin(id) {
						return errNative
					}
					uncertain = append(uncertain, t)
				case "sent":
					sent, ok := wxbridge.NativeTime(item.SentAt)
					if !ok || sent.IsZero() || sent.Before(at) || sent.After(z.now) || i != 0 || item.Before == nil {
						return errNative
					}
					// A captured screen cannot contradict a peer's registered
					// handle or claim a pane belonging to a different thread.
					for thread, agent := range agents {
						if (thread == target.Thread) != (agent.Handle == item.Before.Handle) {
							return errNative
						}
					}
					pin, err := z.nativeTerminal(t)
					x := z.loop.connection
					if err != nil || links.Worktree != "" && links.Worktree != pin.selector ||
						links.Engine != "" && links.Engine != pin.engine ||
						meta.Version != 0 && pin.agent != pin.engine && links.Engine == "" ||
						meta.Version != 0 && x != nil && x.applied.configured() && links.Worktree == "" {
						return errNative
					}
					z.backend.SetLegacySubmittedText(z.legacyV34)
					if t.terminal.SetChatEngine(pin.engine) != nil ||
						z.backend.RestoreAccepted(z.queue, &z.fixture, id, &t.terminal, *item.Before, sent) != nil {
						return errNative
					}
					z.pinNativePane(t, pin)
					t.canCompute = links.CanCompute
					if links.Result != nil {
						if err := z.restoreResult(tree, meta, t, item, links); err != nil {
							return err
						}
					}
					t.dispatch.started, t.dispatch.sent = sent, sent
					t.dispatch.marks = t.dispatch.marks.Submitted(sent)
					if haveTurns {
						waiting = append(waiting, t.thread)
					} else {
						// Older snapshots kept only the sent queue head.
						z.activity.Start(p.Name, t.thread, sent)
					}
				default:
					return errNative
				}
			}
		}
		if haveTurns && z.activity.ImportTurns(p.Name, turns, z.turnTargets(p.Name), waiting, z.now) != nil {
			return errNative
		}
	}
	if len(meta.Tasks) != 0 {
		return errNative
	}
	for k := range tree {
		if strings.HasPrefix(k, nativeRoot) && strings.Contains(k, "/queue/") && !expected[k] {
			return errNative
		}
	}
	// Rehydrating a queue must not enqueue a second early acknowledgement.
	z.dispatch.notes = nil
	z.dispatch.sequence = 0
	replies, e := nativeList[nativeReply](tree[nativeRoot+"sendq.json"], 256)
	if e != nil {
		return e
	}
	linked, err := z.readPartialRows(tree, meta, replies)
	if err != nil {
		return err
	}
	owners, err := z.checkedReplyOwners(replies, peers, meta)
	if err != nil {
		return err
	}
	if z.legacyV21 && meta.QueueFull != nil || z.legacyV23 && meta.Confirmations != nil || z.legacyV24 && meta.Replies != nil ||
		z.legacyV37 && meta.ModelHints != nil || z.legacyV38 && meta.GroupWaiting != nil ||
		z.legacyV42 && meta.GroupHints != nil {
		return errNative
	}
	slots := map[string]wxbridge.PeerSlot{}
	for _, p := range peers {
		slots[p.Name] = p
	}
	var recipients []struct {
		To *string `json:"to"`
	}
	end, restored := 0, 0
	for i, item := range replies {
		if !nativeID.MatchString(item.ID) || seenIDs[item.ID] || strings.TrimSpace(item.Text) == "" || len(item.Text) > 64<<10 {
			return errNative
		}
		seenIDs[item.ID] = true
		if groupNoticeID(item.ID) != (meta.Replies[item.ID].Route.GroupNotice != "") {
			return errNative
		}
		if privateNoticeID(item.ID) != (meta.Replies[item.ID].Notice != nil) ||
			connectionTextID(item.ID) != (meta.Replies[item.ID].Connection != nil) {
			return errNative
		}
		if !z.legacyV41 && missingOutputID(item.ID) != (meta.Replies[item.ID].Missing != "") {
			return errNative
		}
		q, full := meta.QueueFull[item.ID]
		hint, modelHint := meta.ModelHints[item.ID]
		if !z.legacyV42 {
			h, groupHint := meta.GroupHints[item.ID]
			if groupHint != groupHintID(item.ID) {
				return errNative
			}
			if groupHint {
				_, final := meta.Finals[item.ID]
				_, confirm := meta.Confirmations[item.ID]
				_, reply := meta.Replies[item.ID]
				_, waiting := meta.GroupWaiting[item.ID]
				if full || final || confirm || reply || waiting || modelHint || i < end || linked[item.ID] != nil ||
					owners[item.ID] != "" || z.restoreGroupHint(h, item, slots) != nil {
					return errNative
				}
				delete(meta.GroupHints, item.ID)
				continue
			}
		}
		if !z.legacyV38 {
			w, waiting := meta.GroupWaiting[item.ID]
			if waiting != groupWaitingID(item.ID) {
				return errNative
			}
			if waiting {
				_, final := meta.Finals[item.ID]
				_, confirm := meta.Confirmations[item.ID]
				_, reply := meta.Replies[item.ID]
				if full || final || confirm || reply || modelHint || i < end || linked[item.ID] != nil || owners[item.ID] != "" ||
					z.restoreWaiting(w, item, slots, heads) != nil {
					return errNative
				}
				delete(meta.GroupWaiting, item.ID)
				continue
			}
		}
		if modelHint {
			_, final := meta.Finals[item.ID]
			_, confirmation := meta.Confirmations[item.ID]
			_, reply := meta.Replies[item.ID]
			if full || final || confirmation || reply || i < end || linked[item.ID] != nil ||
				owners[item.ID] != "" || !hint.matches(item, slots[item.To]) {
				return errNative
			}
			delete(meta.ModelHints, item.ID)
		}
		if c, ok := meta.Replies[item.ID]; ok {
			_, final := meta.Finals[item.ID]
			_, confirmation := meta.Confirmations[item.ID]
			if full || final || confirmation || i < end || linked[item.ID] != nil ||
				c.Member != owners[item.ID] || !z.validTextReply(c, item, slots) {
				return errNative
			}
			kind := "reply"
			if c.Connection != nil {
				kind = c.Connection.Kind
			} else if c.Notice != nil {
				kind = c.Notice.kind()
			} else if c.Route.GroupNotice != "" {
				kind = "mention-off-screen"
				if item.Kind == "notice" {
					kind = "restarted"
				}
			} else if c.Missing != "" {
				kind = "output"
			}
			n := z.bridgeNotice(kind, item.Text, item.To, item.To, c.Member, c.Agent, c.Route.Files)
			if n == nil {
				return errNative
			}
			n.nativeID = item.ID
			if c.Connection != nil {
				n.connectionText = c.Connection
			} else if c.Notice != nil {
				n.privateNotice = c.Notice
			} else if c.Missing != "" {
				n.file = &wxbridge.FileDecision{Peer: c.To, Name: c.Missing, Status: "drop", Reason: "not-found"}
			} else {
				n.reply = &c.Route
			}
			delete(meta.Replies, item.ID)
			continue
		}
		if c, ok := meta.Confirmations[item.ID]; ok {
			_, final := meta.Finals[item.ID]
			if full || final || i < end || linked[item.ID] != nil ||
				!z.validConfirmation(c, item, slots[c.To], slots[c.Peer]) {
				return errNative
			}
			z.bridgeNotice(c.Kind, item.Text, item.To, c.Peer, c.Member, c.Agent, false)
			z.dispatch.notes[len(z.dispatch.notes)-1].nativeID = item.ID
			delete(meta.Confirmations, item.ID)
			continue
		}
		if full {
			if item.To == "" || q.Peer != item.To || q.Slot != known[item.To] ||
				q.Member != owners[item.ID] || q.Target == "" || item.Target != "" || item.Kind != "" ||
				item.Times != nil || item.Text != queueFullText(q.Target, q.Member) || i < end {
				return errNative
			}
			if _, final := meta.Finals[item.ID]; final {
				return errNative
			}
			// The normal roster, target and sender checks still apply below.
			item.Target = q.Target
		}
		problem := wxbridge.RecipientProblem(peers, item.To)
		unaddressed := problem == "no-recipient"
		skip := unaddressed && !z.legacyV22
		if item.To == "" && !z.legacyV22 {
			// Our indexed exports always name the recipient. Only old,
			// unindexed queues may omit it. An empty string is not null.
			if meta.Version != 0 {
				return errNative
			}
			if recipients == nil && json.Unmarshal(tree[nativeRoot+"sendq.json"], &recipients) != nil {
				return errNative
			}
			if recipients[i].To != nil {
				return errNative
			}
		}
		if item.To == "" && !skip {
			item.To = z.wechat.PrimaryContact()
		}
		// A raw sendq row names no slot. Don't let a new contact inherit
		// a removed group's messages (or vice versa) under the same label.
		if !z.legacyV35 && meta.Version == 0 && !skip && !z.wechat.UniquePeerSlot(item.To) {
			return errNative
		}
		if _, ok := known[item.To]; !ok && !skip {
			if z.legacyV35 || meta.Version != 0 || problem != "not-listed" || !z.retiredNativeRecipient(item.To) {
				return errNative
			}
			skip = true
		}
		if f, found := meta.Finals[item.ID]; found {
			if i < end || z.restoreFinal(tree, meta, peers, f, replies, i) != nil {
				return errNative
			}
			end = i + f.Count
			restored++
			continue
		}
		if i < end {
			continue
		}
		if item.Kind == "file" {
			if unaddressed || skip {
				return errNative
			}
			if e = z.loadStage(tree, meta, user, item, peers); e != nil {
				return e
			}
			z.dispatch.notes[len(z.dispatch.notes)-1].partial = linked[item.ID]
			continue
		}
		if item.Media != "" || item.Path != "" {
			return errNative
		}
		member := owners[item.ID]
		plain := item.Kind == "" && !full
		switch item.Kind {
		case "":
			item.Kind = "notice"
			if modelHint {
				item.Kind, plain = "model-hint", false
			} else if full {
				item.Kind = "queue-full"
				delete(meta.QueueFull, item.ID)
			} else if member != "" && !strings.HasPrefix(item.Text, member+"：") || archiveNoticeName(item.Text, item.Target, member) != "" {
				item.Kind = "answer"
			}
		case "ack", "notice", "queued", "answer", "waiting", "blocked", "reconnected", "restarted", "warning", "reply", "retry":
		case "output":
			if skip || member != "" || item.Target != "" || item.Times != nil {
				return errNative
			}
		default:
			return errNative
		}
		marks, err := item.Times.marks()
		if err != nil {
			return err
		}
		if skip {
			// bridge.py drops text with no unambiguous live recipient
			// before switching chats or consuming a pacing slot.
			if item.Target != "" && !orca.ValidChatName(item.Target) {
				return errNative
			}
			if !z.legacyV35 {
				drop, err := z.delivery.pacer.Step(z.now, "text", problem, 0)
				if err != nil || !drop.Done || drop.Status != "dropped" {
					return errNative
				}
				z.noteProblem(drop.Note)
			}
			continue
		}
		thread := ""
		for _, t := range z.wechat.DispatchTargets(item.To) {
			if item.Target == t.Agent {
				thread = t.Thread
			}
		}
		if item.Target != "" && thread == "" {
			return errNative
		}
		if !z.chatRoutes().StoredPeer(z.comm, z.work, item.To, member) {
			return errNative
		}
		z.bridgeNotice(item.Kind, item.Text, item.To, item.To, member, item.Target, item.Kind == "output" || linked[item.ID] != nil)
		n := &z.dispatch.notes[len(z.dispatch.notes)-1]
		n.nativeID, n.thread, n.partial = item.ID, thread, linked[item.ID]
		n.marks, n.unaddressed = marks, unaddressed
		n.nativePlainText = plain
		// An answer can belong to an earlier, now completed request.
		if head := heads[thread]; item.Kind == "ack" && head != nil && head.member == member {
			n.request = head.id
			n.unverifiedGroupSender = head.unverifiedGroupSender
		}
	}
	if restored != len(meta.Finals) || len(meta.Stages) != 0 || len(meta.QueueFull) != 0 || len(meta.Confirmations) != 0 || len(meta.Replies) != 0 || len(meta.ModelHints) != 0 || len(meta.GroupWaiting) != 0 || len(meta.GroupHints) != 0 {
		return errNative
	}
	// Only the receiver knows whether a sending entry actually landed.
	// Recover it once as an explanation, never as another submission.
	for _, t := range uncertain {
		var gist string
		for _, req := range z.queue.Pending() {
			if req.ID == t.id {
				gist = wxbridge.InflightGist(req.Text)
				break
			}
		}
		message := "重启前这条不确定发出去没有，为了不让智能体收两遍，没有重发：「" + gist + "」。需要的话再发一次"
		if z.queue.Complete(t.id, message) != nil {
			return errNative
		}
		z.completed(t, false)
		t.closeTransfer()
		t.inputs = nil
		z.wechat.SetBusy(t.thread, z.hasReady(t.thread))
	}
	return nil
}

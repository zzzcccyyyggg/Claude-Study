// Package wxbridge models routing of already selected, synthetic conversations.
// It has no transport, executable commands, client bindings or filesystem state.
package wxbridge

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

type Contact struct {
	Name    string   `json:"name"`
	Targets []string `json:"targets,omitempty"`
	Default string   `json:"default,omitempty"`
	Model   string   `json:"model,omitempty"`
	Effort  string   `json:"effort,omitempty"`
}
type Group struct {
	Name    string   `json:"name"`
	Self    string   `json:"self"`
	Members []string `json:"members"`
	Target  string   `json:"target"`
	Model   string   `json:"model,omitempty"`
	Effort  string   `json:"effort,omitempty"`
}
type Config struct {
	Contacts     []Contact `json:"contacts"`
	Groups       []Group   `json:"groups,omitempty"`
	Mode         string    `json:"mode,omitempty"`
	InlineQuotes bool      `json:"inline_quotes,omitempty"`
}

// Text is a convenience for a synthetic event with matching copy and OCR.
// Leave Text empty to exercise the individual evidence channels.
type Event struct {
	ID         string      `json:"id,omitempty"`
	Title      string      `json:"title"`
	Side       string      `json:"side"`
	Sender     string      `json:"sender,omitempty"`
	Text       string      `json:"text,omitempty"`
	OCR        string      `json:"ocr,omitempty"`
	Copied     string      `json:"copied,omitempty"`
	Notified   string      `json:"notified,omitempty"`
	RetryCopy  *string     `json:"retry_copy,omitempty"`
	Retried    bool        `json:"retried,omitempty"`
	Media      bool        `json:"media,omitempty"`
	Fetch      *FetchInput `json:"fetch,omitempty"`
	Attachment *Attachment `json:"attachment,omitempty"`
	// Set only by the panel reader. The visible fingerprint is retained
	// for alignment but cannot corroborate text copied from this block.
	pixelOnly bool
	// The screen reader supplies the stable observation time. Neither
	// this value nor the original arrival time comes from chat text.
	readAt time.Time
}

// Only forward contains work for an agent. ReplyTo can differ from Peer
// when a group needs confirmation by the first private contact.
type Result struct {
	Staged       []bool       `json:"-"`
	Inbound      *Receipt     `json:"inbound,omitempty"`
	ModelChanged bool         `json:"-"`
	BubbleIndex  int          `json:"-"`
	SeenAt       time.Time    `json:"-"`
	Action       string       `json:"action"`
	Mode         string       `json:"mode"`
	Peer         string       `json:"peer,omitempty"`
	Sender       string       `json:"sender,omitempty"`
	Thread       string       `json:"thread,omitempty"`
	Agent        string       `json:"agent,omitempty"`
	Model        string       `json:"model,omitempty"`
	Effort       string       `json:"effort,omitempty"`
	Body         string       `json:"body,omitempty"`
	Reply        string       `json:"reply,omitempty"`
	ReplyTo      string       `json:"reply_to,omitempty"`
	Reason       string       `json:"reason,omitempty"`
	Command      string       `json:"command,omitempty"`
	Arg          string       `json:"arg,omitempty"`
	Attachments  []Attachment `json:"attachments,omitempty"`
	Before       []Result     `json:"before,omitempty"`
}

type preference struct{ model, effort string }
type route struct {
	name, title, suffix, current, self string
	targets                            []string
	members                            map[string]string
	engines                            map[string]string
	primary                            string
	defaults, prefs                    map[string]preference
	pending                            *confirmation
	seen                               []string
	screen                             []bubble
	batch                              *batch
	limits                             map[string]*rate
}

func (p *route) engine(key string) string {
	if family := p.engines[key]; family != "" {
		return family
	}
	return key
}

func (p *route) group() bool                { return p.members != nil }
func (p *route) thread(agent string) string { return "ext-" + agent + p.suffix }

type confirmation struct {
	peer                 *route
	target, text, sender string
	until                time.Time
}
type rate struct {
	times     []time.Time
	toldUntil time.Time
}

type Bridge struct {
	intake                   Intake
	mediaRetry               *mediaCopyRetry
	legacyMediaRetry         bool
	legacyMediaArrival       bool
	legacyCopyEvidence       bool
	legacyScreenClock        bool
	legacyModel              bool
	legacyMessages           bool
	legacyConnection         bool
	legacyFiles              bool
	mu                       sync.Mutex
	routes                   []*route
	admin                    *route
	mode                     string
	modeSeq                  uint64
	haveSeq, inline, blocked bool
	connectionBlocked        bool
	holdPrivate, holdGroups  bool
	busy                     map[string]bool
	names                    map[string][32]byte
	serial                   uint64
	notices                  map[string]time.Time
	privateSlots, groupSlots labelSlots
	comparison               comparisonMode
}

var targetName = regexp.MustCompile("^[a-zA-Z0-9_][a-zA-Z0-9_-]{0,63}$")

func New(cfg Config) (*Bridge, error) {
	if cfg.Mode == "" {
		cfg.Mode = "auto"
	}
	if cfg.Mode != "auto" && cfg.Mode != "manual" {
		return nil, errors.New("invalid bridge mode")
	}
	b := &Bridge{mode: cfg.Mode, inline: cfg.InlineQuotes, busy: make(map[string]bool), names: make(map[string][32]byte), notices: make(map[string]time.Time)}
	labels, threads := map[string]bool{}, map[string]bool{}
	add := func(name, suffix string, targets []string, agent, model, effort string) (*route, error) {
		title := core(name)
		if title == "" || !validLabel(name) || labels[title] || groupTitle.MatchString(name) {
			return nil, errors.New("ambiguous or invalid peer")
		}
		labels[title] = true
		if len(targets) == 0 {
			targets = []string{"claude", "codex"}
		}
		if agent == "" {
			agent = targets[0]
		}
		p := &route{name: name, title: title, suffix: suffix, targets: slices.Clone(targets), prefs: map[string]preference{}, defaults: map[string]preference{}}
		for _, t := range targets {
			thread := strings.ToLower(p.thread(t))
			if !targetName.MatchString(t) || threads[thread] {
				return nil, errors.New("invalid or overlapping agent threads")
			}
			threads[thread] = true
			if strings.EqualFold(t, agent) {
				p.current = t
			}
		}
		if p.current == "" || !validModel(p.current, model, effort) {
			return nil, errors.New("invalid default agent or preferences")
		}
		pref := preference{strings.ToLower(model), strings.ToLower(effort)}
		p.defaults[p.current], p.prefs[p.current] = pref, pref
		b.routes = append(b.routes, p)
		return p, nil
	}
	for _, c := range cfg.Contacts {
		suffix := b.privateSlots.assign(c.Name, false)
		p, err := add(c.Name, suffix, c.Targets, c.Default, c.Model, c.Effort)
		if err != nil {
			return nil, err
		}
		if b.admin == nil {
			b.admin = p
		}
	}
	for _, g := range cfg.Groups {
		agent := g.Target
		if agent == "" {
			agent = "claude"
		}
		p, err := add(g.Name, b.groupSlots.assign(g.Name, true), []string{agent}, agent, g.Model, g.Effort)
		if err != nil {
			return nil, err
		}
		if !validLabel(g.Self) || len(g.Members) == 0 {
			return nil, errors.New("group requires a self name and members")
		}
		p.self, p.members, p.limits = g.Self, map[string]string{}, map[string]*rate{}
		for _, member := range g.Members {
			key := fold(member)
			if !validLabel(member) || key == "" || p.members[key] != "" {
				return nil, errors.New("invalid or repeated group member")
			}
			p.members[key] = member
		}
	}
	return b, nil
}

// ControlReader preserves literal group nicknames only for pre-v35
// snapshots. The usual reader follows parse_groups, including on reload.
type ControlReader struct {
	LiteralGroupNames bool
}

// NewFromControl reads the contact and group arrays emitted by workspace.ControlJSON.
// The selected agent is the private chat default. An explicit @ can switch it.
func NewFromControl(raw []byte) (*Bridge, error) {
	return ControlReader{}.New(raw)
}

func (reader ControlReader) New(raw []byte) (*Bridge, error) {
	type entry struct {
		Name    string   `json:"name"`
		Agent   string   `json:"agent"`
		Model   string   `json:"model"`
		Effort  string   `json:"effort"`
		Self    string   `json:"self"`
		Members []string `json:"members"`
	}
	var src struct {
		Contacts []entry `json:"contacts"`
		Groups   []entry `json:"groups"`
		Private  *bool   `json:"private"`
		Group    *bool   `json:"group"`
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if !utf8.Valid(raw) || d.Decode(&src) != nil || d.Decode(new(any)) != io.EOF || src.Contacts == nil {
		return nil, errors.New("invalid bridge control data")
	}
	if len(src.Contacts) > 5 || len(src.Groups) > 5 {
		return nil, errors.New("control roster too large")
	}
	var cfg Config
	if src.Private == nil || *src.Private {
		for _, c := range src.Contacts {
			cfg.Contacts = append(cfg.Contacts, Contact{Name: c.Name, Default: c.Agent, Model: c.Model, Effort: c.Effort})
		}
	}
	if src.Group == nil || *src.Group {
		for _, g := range src.Groups {
			if len(g.Members) > 10 || (g.Agent != "" && g.Agent != "claude" && g.Agent != "codex") {
				return nil, errors.New("invalid group control data")
			}
			if !reader.LiteralGroupNames {
				g.Self = mentionName(g.Self)
				for i, member := range g.Members {
					g.Members[i] = mentionName(member)
				}
			}
			cfg.Groups = append(cfg.Groups, Group{Name: g.Name, Target: g.Agent, Self: g.Self, Members: g.Members, Model: g.Model, Effort: g.Effort})
		}
	}
	return New(cfg)
}

func (b *Bridge) Mode() string { b.mu.Lock(); defer b.mu.Unlock(); return b.mode }

// SetMode rejects a repeated or older administrative event. Chat commands
// never reset the sequence, so an old control message cannot undo /resume.
func (b *Bridge) SetMode(mode string, seq uint64) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if (mode != "manual" && mode != "auto") || b.haveSeq && seq <= b.modeSeq {
		return false
	}
	b.setChatMode(mode)
	b.modeSeq, b.haveSeq = seq, true
	return true
}

// SetConnection separates the sampled workspace connection from temporary
// holds and link changes. A grant alone cannot clear a failed probe.
func (b *Bridge) SetConnection(c Connection) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.connectionBlocked, b.inline = !c.Ready, c.Quote == "inline"
	if !c.Ready {
		b.mediaRetry = nil
		return
	}
	// Only private slot 1 inherits the explicit target table. Do not
	// overwrite the roster preference or carry a model to another agent.
	for _, p := range b.routes {
		if p.group() || p.suffix != "" {
			continue
		}
		prev := p.savedDefault()
		p.targets = c.Targets.PrimaryNames()
		p.primary = c.Targets.Default()
		engines := make(map[string]string)
		for _, name := range p.targets {
			spec, _ := c.Targets.Chat(name)
			engines[name] = spec.Engine
			if p.engine(name) != spec.Engine {
				delete(p.prefs, name)
			}
		}
		p.engines = engines
		if !b.legacyConnection && prev != p.savedDefault() || !slices.Contains(p.targets, p.current) {
			p.current = p.savedDefault()
		}
		if p.pending != nil && p.pending.peer == p && !slices.Contains(p.targets, p.pending.target) {
			p.pending = nil
		}
	}
}

func (b *Bridge) SetReady(ready bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.blocked = !ready
	if !ready {
		b.mediaRetry = nil
	}
}
func (b *Bridge) SetBusy(thread string, busy bool) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, p := range b.routes {
		for _, target := range p.targets {
			if p.thread(target) == thread {
				b.busy[thread] = busy
				return true
			}
		}
	}
	return false
}
func (b *Bridge) result(p *route, agent, action string) Result {
	r := Result{Action: action, Mode: b.mode}
	if p != nil {
		if agent == "" {
			agent = p.current
		}
		pref := p.prefs[agent]
		r.Peer, r.Agent, r.Thread, r.Model, r.Effort = p.name, agent, p.thread(agent), pref.model, pref.effort
	}
	return r
}
func (r Result) drop(reason string) Result { r.Action, r.Reason = "drop", reason; return r }
func (r Result) reply(to, text string) Result {
	r.Action, r.ReplyTo, r.Reply = "reply", to, text
	return r
}

func (b *Bridge) Handle(now time.Time, e Event) Result {
	b.mu.Lock()
	defer b.mu.Unlock()
	p := b.ocrCandidate(e.Title)
	e.Sender = p.ocrSender(e.Sender)
	return b.handle(now, now, p, e, -1)
}

// HandleSelected is the stricter entry point for a caller that already
// has a selected chat. OCR suggestions must not authorize a different
// contact after a removal, even if only one near match remains.
func (b *Bridge) HandleSelected(now time.Time, e Event) Result {
	b.mu.Lock()
	defer b.mu.Unlock()
	p := b.selected(e.Title)
	if p != nil && p.group() && p.members[fold(e.Sender)] != e.Sender {
		p = nil
	}
	return b.handle(now, now, p, e, -1)
}

func (b *Bridge) selected(title string) *route {
	p := b.selectRoute(title)
	title = strings.TrimSpace(title)
	if p != nil && p.group() {
		match := groupTitle.FindStringSubmatch(title)
		if match == nil {
			p = nil
		} else {
			title = strings.TrimSpace(match[1])
		}
	}
	if p != nil && title != p.name {
		p = nil
	}
	return p
}

func (b *Bridge) handle(now, captionAt time.Time, p *route, e Event, screenIndex int) Result {
	if p != nil && b.channelHeld(p) {
		return b.result(nil, "", "drop").drop("unavailable")
	}
	b.selectMediaPeer(p)
	r := b.result(p, "", "drop")
	if p == nil {
		return r.drop("unknown-peer")
	}
	if e.Side != "L" {
		return r.drop("own")
	}
	// IDs are retained for replay protection and may be handed to the
	// interrupted-input journal. Keep the live path on the same label and
	// control/sensitive-text policy as that journal. Empty IDs remain valid for
	// desktop samples that cannot expose a stable message identifier.
	if e.ID != "" && !validInflightID(e.ID) || len(e.Sender) > 1024 || !e.ValidTextEvidence() ||
		e.RetryCopy != nil && (b.legacyMessages || b.legacyCopyEvidence && e.Copied == "") {
		return r.drop("invalid-event")
	}
	if e.ID != "" && slices.Contains(p.seen, e.ID) {
		return r.drop("duplicate")
	}
	out := b.process(now, captionAt, p, e, r, screenIndex)
	if e.ID != "" && out.Action != "retry" {
		if len(p.seen) == 50 {
			p.seen = p.seen[1:]
		}
		p.seen = append(p.seen, e.ID)
	}
	return out
}

func (b *Bridge) process(now, captionAt time.Time, p *route, e Event, r Result, screenIndex int) Result {
	previous := b.mediaRetry
	b.mediaRetry = nil
	if e.mixedFetch() {
		return r.drop("mixed-input")
	}
	if e.Text != "" {
		if e.OCR != "" || e.Copied != "" || e.Notified != "" || e.Attachment != nil {
			return r.drop("mixed-input")
		}
		e.OCR, e.Copied = e.Text, e.Text
	}
	if p.group() {
		r.Sender = p.members[fold(e.Sender)]
		if r.Sender == "" {
			return r.drop("not-member")
		}
		if e.hasFile() || e.pixelOnly && !b.legacyCopyEvidence || e.Media && e.Copied == "" && e.RetryCopy == nil {
			return r.drop("group-media")
		}
		if !strings.ContainsAny(e.OCR, "@＠") {
			return r.drop("no-at")
		}
		if b.mode == "manual" {
			return r.drop("paused")
		}
		e.Notified = ""
	}
	if b.connectionBlocked && b.mode != "manual" {
		return r.drop("not-ready")
	}
	if b.blocked && b.mode != "manual" {
		return b.notice(now, r, "not-ready", "工作区尚未连接，请稍后重发。")
	}
	if b.mode == "manual" {
		// In manual mode only the visible text may resume processing.
		e.Copied, e.Notified = "", ""
	} else if !p.group() && !b.legacyMediaRetry && !b.legacyMessages {
		if result, handled := b.copyMedia(now, captionAt, p, e, r, screenIndex, previous); handled {
			return result
		}
	}
	if e.hasFile() {
		if b.mode == "manual" {
			return r.drop("paused")
		}
		return b.receiveFile(now, p, r, e)
	}
	if b.mode != "manual" && e.Copied == "" && e.RetryCopy != nil && (!e.Media || p.group()) {
		// The panel owner supplies the copy from the same incoming bubble
		// after finding it again on the scrolled screen. The source check
		// still compares it with the original OCR, including in groups.
		if b.intake != nil {
			if sampled := b.intake.WaitForFile(1000); sampled.After(now) {
				now = sampled
			}
		}
		e.Copied, e.RetryCopy = *e.RetryCopy, nil
	}
	if e.Media && e.Copied == "" {
		if p.group() {
			return r.drop("group-media")
		}
		if b.mode == "manual" {
			return r.drop("paused")
		}
		if b.legacyMessages {
			return r.reply(p.name, "未取得附件内容，请重新发送。")
		}
		return r.reply(p.name, "这个图片或文件没取到，没有转过去，请重发")
	}
	return b.processText(now, captionAt, p, e, r)
}

func (b *Bridge) processText(now, captionAt time.Time, p *route, e Event, r Result) Result {
	if e.pixelOnly && !b.legacyMessages && !b.legacyCopyEvidence {
		// An image fingerprint is not OCR. Keep the copy as a single
		// source, as for a direct event with an empty OCR field.
		e.OCR = ""
	}
	text, auto, retry := b.incomingText(e)
	if retry {
		r.Action = "retry"
		return r
	}
	if text == "" {
		if p.group() || b.mode == "manual" {
			return r.drop("no-text")
		}
		if b.legacyMessages {
			return b.notice(now, r, "no-text", "没有读到文字，请重新发送。")
		}
		// Bridge.apply samples the clock after the private read, not when
		// the screen starts moving. Older records leave readAt unset.
		return b.notice(b.screenTime(now, e.readAt), r, "no-text", "收到一条认不出内容的消息（表情、语音、名片之类），没有转给智能体。要转的话请发文字、图片或文件")
	}
	cleaned := cleanMessage(text, b.inline && !p.group(), b.legacyMessages)
	body := cleaned.Text
	if cleaned.Status == "unsupported" {
		if p.group() {
			return r.drop("group-media")
		}
		if b.mode == "manual" {
			return r.drop("paused")
		}
		if b.legacyMessages {
			return r.reply(p.name, "此消息类型无法作为文字处理。")
		}
		return r.reply(p.name, "暂不支持图片、文件、语音这类消息，只收文字")
	}
	if body == "" {
		return r.drop("empty")
	}
	if p.group() {
		return b.groupMessage(now, e.readAt, p, r, body, auto)
	}
	// Do not move the first visible time of a caption, batch or request.
	pendingAt := now
	if p.pending != nil || !auto {
		pendingAt = b.screenTime(now, e.readAt)
	}
	return b.privateMessage(now, captionAt, pendingAt, p, r, body, auto)
}

func (b *Bridge) notice(now time.Time, r Result, reason, text string) Result {
	k := reason + "|" + r.Peer
	if reason == "no-text" && !b.legacyMessages {
		k = reason
	}
	if now.Before(b.notices[k]) {
		return r.drop(reason)
	}
	b.notices[k] = now.Add(time.Minute)
	r.Reason = reason
	return r.reply(r.Peer, text)
}

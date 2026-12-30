package wxbridge

import (
	"crypto/sha256"
	"time"
)

// Intake is scoped to one synthetic communication/work pair. Methods run
// under the bridge lock, so implementations must never call back into it.
type Intake interface {
	Configured() bool
	// A zero interval returns the current synthetic time without advancing it.
	WaitForFile(elapsedMS int) time.Time
	PutInbound(peer string, file Attachment) string
}

// Receipt exposes transfer status without the original name or bytes.
type Receipt struct {
	Copies     int    `json:"copies,omitempty"`
	CopyWaitMS int    `json:"copy_wait_ms,omitempty"`
	Name       string `json:"name,omitempty"`
	Kind       string `json:"kind,omitempty"`
	Polls      int    `json:"polls"`
	ElapsedMS  int    `json:"elapsed_ms"`
	Attempts   int    `json:"attempts"`
	Prepared   bool   `json:"prepared,omitempty"`
}

// SetIntake enables immediate upload. Without an intake, the standalone
// bridge accepts only plain Attachment snapshots for local batching.
func (b *Bridge) SetIntake(s Intake) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.intake = s
}

func (e Event) hasFile() bool { return e.Fetch != nil || e.Attachment != nil }
func (e Event) mixedFetch() bool {
	return e.Fetch != nil && (e.Attachment != nil || e.Copied != "" || e.Notified != "" || e.Text != "")
}

func (b *Bridge) receiveFile(at time.Time, p *route, r Result, e Event) Result {
	if b.intake == nil && e.Fetch == nil {
		return b.receive(at, p, r, *e.Attachment)
	}
	info := new(Receipt)
	r.Inbound = info
	reject := func(reason string) Result {
		r.Reason = reason
		return r.reply(p.name, InboundError(reason))
	}
	var in FetchInput
	if e.Fetch != nil {
		in = *e.Fetch
	} else {
		in = FetchInput{Kind: "file", Name: e.Attachment.Name, Data: e.Attachment.Data}
		if in.Name == "" {
			in.Kind = "image"
		}
		if in.Data == nil {
			in.Data = []byte{}
		}
	}
	got, err := Fetch(in, b.intake != nil && b.intake.Configured())
	if err != nil {
		return r.drop("invalid-event")
	}
	info.Polls, info.ElapsedMS = got.Polls, got.ElapsedMS
	if b.intake == nil {
		r.Reason = "not-configured"
		return r.reply(p.name, "收到了图片或文件，但这个微信桥没有接上文件通道，没有转过去")
	}
	now := b.intake.WaitForFile(got.ElapsedMS)
	if got.Reason != "" {
		return reject(got.Reason)
	}
	b.serial++
	check := CheckInbound(now, b.serial, got.Attachment)
	if check.Reason != "" {
		return reject(check.Reason)
	}
	data := got.Attachment.Data
	if check.Kind == "image" {
		if b.legacyFiles && check.Ext == "webp" {
			data, info.Prepared = pictureWebP(data)
		} else {
			data, info.Prepared = PreparePicture(data, check.Ext)
		}
		if data == nil {
			return reject("image")
		}
	}
	digest := sha256.Sum256(data)
	for n := 1; n <= InboundRenameMax; n++ {
		info.Attempts = n
		file := Attachment{Name: InboundCandidate(check.Name, n), Data: data}
		// A batch that started in a pre-intake revision can own this name
		// without a corresponding object in the new transfer namespace.
		if old, ok := b.names[file.Name]; ok && old != digest {
			continue
		}
		code := b.intake.PutInbound(p.name, file)
		if code == "exists-different" {
			continue
		}
		if code != "" {
			return reject(PutFailure(code))
		}
		info.Name, info.Kind = file.Name, check.Kind
		// The clipboard sequence/name is chosen before upload, but the
		// caption window starts only after the successful put, including
		// time spent retrying names on conflicts.
		now = b.intake.WaitForFile(0)
		if now.After(at) {
			at = now
		}
		return b.bufferFile(at, p, r, file, true)
	}
	return reject("name-taken")
}

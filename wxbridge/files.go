package wxbridge

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"fmt"
	"image"
	_ "image/gif"
	"image/jpeg"
	"image/png"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Attachment is a byte snapshot. Name is a label only; no host path is opened.
type Attachment struct {
	Name string `json:"name"`
	Data []byte `json:"data"`
}
type batch struct {
	seen               time.Time
	files              []Attachment
	staged             []bool
	items              []peerBatchItem
	agent              string
	start, last, until time.Time
}

func fileKind(data []byte) string {
	return inboundType(data)
}

// Return the decoded inspection view alongside a text classification so
// that outgoing filters never need to inspect undecoded fallback bytes.
func inspectAttachment(data []byte) (string, []byte) {
	kind := inboundType(data)
	if kind != "text" {
		return kind, nil
	}
	text, ok := DecodeAttachmentText(data)
	if !ok {
		return "", nil
	}
	return kind, text
}

// Replay only. Earlier snapshots chose the last Office prefix and
// rejected ZIP directories with more than 20,000 entries.
func legacyAttachment(data []byte) (string, []byte) {
	switch {
	case bytes.HasPrefix(data, []byte("%PDF-")):
		return "pdf", nil
	case bytes.HasPrefix(data, []byte("PK\x03\x04")):
		z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil || len(z.File) > 20000 {
			return "", nil
		}
		kind, manifest := "zip", false
		for _, f := range z.File {
			switch {
			case f.Name == "[Content_Types].xml":
				manifest = true
			case strings.HasPrefix(f.Name, "word/"):
				kind = "docx"
			case strings.HasPrefix(f.Name, "xl/"):
				kind = "xlsx"
			case strings.HasPrefix(f.Name, "ppt/"):
				kind = "pptx"
			}
		}
		if manifest {
			return kind, nil
		}
		return "zip", nil
	case bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n")):
		return "png", nil
	case bytes.HasPrefix(data, []byte("\xff\xd8\xff")):
		return "jpg", nil
	case bytes.HasPrefix(data, []byte("GIF87a")) || bytes.HasPrefix(data, []byte("GIF89a")):
		return "gif", nil
	}
	if text, ok := DecodeAttachmentText(data); ok {
		return "text", text
	}
	return "", nil
}

func imageBytes(kind string, data []byte) []byte {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > 50_000_000/cfg.Height {
		return nil
	}
	if kind == "gif" {
		return bytes.Clone(data)
	}
	im, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil
	}
	var buf bytes.Buffer
	if kind == "png" {
		err = png.Encode(&buf, im)
	} else {
		err = jpeg.Encode(&buf, im, &jpeg.Options{Quality: 95})
	}
	if err != nil || buf.Len() > 10<<20 {
		return nil
	}
	return buf.Bytes()
}

var branding = regexp.MustCompile("(?i)x?wechat|weixin|微信|wx_")

func cleanStem(stem string) string {
	var out strings.Builder
	lastSep := false
	for _, r := range branding.ReplaceAllString(stem, "_") {
		if unicode.Is(unicode.C, r) {
			continue
		}
		if !(unicode.IsLetter(r) || unicode.IsNumber(r) || strings.ContainsRune("().-", r)) {
			r = '_'
		}
		if r == '_' && lastSep {
			continue
		}
		out.WriteRune(r)
		lastSep = r == '_'
	}
	name := strings.Trim(out.String(), "._-")
	if name == "" {
		name = "file"
	}
	return name
}

// SetLegacyFiles is used only while replaying saved pre-14 events.
func (b *Bridge) SetLegacyFiles(enabled bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.legacyFiles = enabled
}

func (b *Bridge) prepare(now time.Time, in Attachment) (Attachment, string) {
	b.serial++
	if b.legacyFiles {
		return b.prepareLegacy(now, in)
	}
	if !utf8.ValidString(in.Name) || len(in.Name) > 1024 || strings.ContainsAny(in.Name, "/\\\\") {
		return Attachment{}, "name"
	}
	check := CheckInbound(now, b.serial, in)
	if check.Reason != "" {
		return Attachment{}, check.Reason
	}
	var data []byte
	if check.Kind == "image" {
		data, _ = PreparePicture(in.Data, check.Ext)
		if data == nil {
			return Attachment{}, "image"
		}
	} else {
		data = bytes.Clone(in.Data)
	}
	digest := sha256.Sum256(data)
	for n := 1; n <= InboundRenameMax; n++ {
		name := InboundCandidate(check.Name, n)
		if name == "" {
			return Attachment{}, "name"
		}
		if old, exists := b.names[name]; !exists || old == digest {
			b.names[name] = digest
			return Attachment{Name: name, Data: data}, ""
		}
	}
	return Attachment{}, "name-taken"
}

func (b *Bridge) prepareLegacy(now time.Time, in Attachment) (Attachment, string) {
	size := len(in.Data)
	if size == 0 {
		return Attachment{}, "empty"
	}
	if size > 20<<20 {
		return Attachment{}, "too-big"
	}
	kind, _ := legacyAttachment(in.Data)
	picture := kind == "png" || kind == "jpg" || kind == "gif"
	if kind == "" || in.Name == "" && !picture {
		return Attachment{}, "type"
	}
	if picture && size > 10<<20 {
		return Attachment{}, "too-big"
	}
	if !utf8.ValidString(in.Name) || len(in.Name) > 1024 || strings.ContainsAny(in.Name, "/\\") {
		return Attachment{}, "name"
	}
	stem, ext := "", kind
	if in.Name == "" {
		stem = fmt.Sprintf("img-%s-%d", now.Format("20060102-150405"), b.serial)
	} else {
		i := strings.LastIndexByte(in.Name, '.')
		if i < 1 {
			return Attachment{}, "name-ext-mismatch"
		}
		stem, ext = cleanStem(in.Name[:i]), strings.ToLower(in.Name[i+1:])
		if ext == "jpeg" || ext == "jpe" {
			ext = "jpg"
		}
		if kind == "text" {
			if !TextAttachmentExtension(ext) {
				return Attachment{}, "name-ext-mismatch"
			}
		} else if kind != ext {
			return Attachment{}, "name-ext-mismatch"
		}
	}
	var data []byte
	if picture {
		data = imageBytes(kind, in.Data)
		if data == nil {
			return Attachment{}, "image"
		}
	} else {
		data = bytes.Clone(in.Data)
	}
	digest := sha256.Sum256(data)
	for n := 1; n <= 9; n++ {
		suffix := "." + ext
		if n > 1 {
			suffix = fmt.Sprintf("-%d.%s", n, ext)
		}
		for len(stem)+len(suffix) > 120 {
			_, l := utf8.DecodeLastRuneInString(stem)
			stem = stem[:len(stem)-l]
		}
		name := stem + suffix
		if old, exists := b.names[name]; !exists || old == digest {
			b.names[name] = digest
			return Attachment{Name: name, Data: data}, ""
		}
	}
	return Attachment{}, "name-taken"
}

func (q *batch) due(now time.Time, hold bool) bool {
	return q != nil && (now.Sub(q.start) >= time.Minute || !hold && now.After(q.until))
}
func (b *Bridge) finish(p *route) Result {
	q := p.batch
	p.batch = nil
	r := b.result(p, q.agent, "forward")
	var captions []string
	for _, item := range q.items {
		if item.Kind == "text" {
			captions = append(captions, item.Text)
		}
	}
	words := strings.TrimSpace(strings.Join(captions, "\n"))
	for _, a := range q.files {
		words += " @data/transfer/in/" + a.Name
	}
	r.Body = forAgent(p.engine(r.Agent), strings.TrimSpace(words))
	r.Attachments = q.files
	r.Staged = q.staged
	r.SeenAt = q.seen
	return r
}

func (b *Bridge) receive(now time.Time, p *route, r Result, in Attachment) Result {
	file, reason := b.prepare(now, in)
	if reason != "" {
		r.Reason = reason
		return r.reply(p.name, "附件未通过格式、大小或名称检查。")
	}
	return b.bufferFile(now, p, r, file, false)
}

func (b *Bridge) bufferFile(now time.Time, p *route, r Result, file Attachment, staged bool) Result {
	if p.batch.due(now, false) || p.batch != nil && len(p.batch.files) == 5 {
		r.Before = []Result{b.finish(p)}
	}
	if p.batch == nil {
		p.batch = &batch{start: now}
	}
	q := p.batch
	q.files = append(q.files, file)
	q.staged = append(q.staged, staged)
	q.record(now, peerBatchItem{Kind: "file", Name: file.Name})
	if until := now.Add(10 * time.Second); until.After(q.until) {
		q.until = until
	}
	r.Action = "buffer"
	return r
}

func (b *Bridge) deliver(now time.Time, p *route, r Result, text string) Result {
	if p.batch.due(now, false) {
		r.Before = []Result{b.finish(p)}
	}
	if q := p.batch; q != nil {
		if q.agent == "" {
			q.agent = r.Agent
		}
		q.record(now, peerBatchItem{Kind: "text", Target: r.Agent, Text: text})
		q.seen = now
		q.until = now.Add(3 * time.Second)
		r.Action = "buffer"
		return r
	}
	r.Action, r.Body = "forward", forAgent(p.engine(r.Agent), text)
	return r
}

// Flush returns finished batches in configured contact order. Nothing is
// dispatched in manual mode or when the synthetic workspace is unavailable.
func (b *Bridge) Flush(now time.Time, force bool) []Result {
	return b.FlushPending(now, force, false)
}

// FlushPending defers the ordinary deadline while a changed screen is
// waiting to be read. A forced flush or the one-minute limit still wins.
func (b *Bridge) FlushPending(now time.Time, force, hold bool) []Result {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.flush(now, force, hold)
}
func (b *Bridge) flush(now time.Time, force, hold bool) []Result {
	if b.mode == "manual" || b.blocked || b.connectionBlocked {
		return nil
	}
	var out []Result
	for _, p := range b.routes {
		if q := p.batch; q != nil && !b.channelHeld(p) && (force || q.due(now, hold)) {
			out = append(out, b.finish(p))
		}
	}
	return out
}

// TextAttachmentExtension recognizes file extensions without a leading dot.
func TextAttachmentExtension(ext string) bool {
	return slices.Contains([]string{"txt", "md", "json", "csv", "log"}, strings.ToLower(ext))
}

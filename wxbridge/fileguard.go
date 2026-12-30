package wxbridge

import (
	"archive/zip"
	"bytes"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// InboundCheck contains either a normalized label and detected format, or a
// rejection code. The guard does not prepare an image or claim a destination.
type InboundCheck struct {
	Name   string `json:"name,omitempty"`
	Kind   string `json:"kind,omitempty"`
	Ext    string `json:"ext,omitempty"`
	Type   string `json:"type,omitempty"`
	Reason string `json:"reason,omitempty"`
}

// CheckInbound classifies a byte snapshot. An empty Name denotes a pasted
// image. The returned name is a suggested label, never a host path.
func CheckInbound(now time.Time, seq uint64, in Attachment) InboundCheck {
	if len(in.Data) == 0 {
		return InboundCheck{Reason: "empty"}
	}
	typ := inboundType(in.Data)
	if typ == "" || typ == "text" && in.Name == "" {
		return InboundCheck{Reason: "type"}
	}
	out := InboundCheck{Kind: "file", Type: typ, Ext: typ}
	limit := 20 << 20
	switch typ {
	case "png", "jpg", "gif", "webp":
		out.Kind, limit = "image", 10<<20
	}
	if len(in.Data) > limit {
		return InboundCheck{Reason: "too-big"}
	}
	if in.Name == "" {
		if out.Kind != "image" {
			return InboundCheck{Reason: "type"}
		}
		out.Name = fmt.Sprintf("img-%s-%d.%s", now.Format("20060102-150405"), seq, typ)
		return out
	}
	i := strings.LastIndexByte(in.Name, '.')
	if i <= 0 {
		return InboundCheck{Reason: "name-ext-mismatch"}
	}
	ext := in.Name[i+1:]
	// All allowed suffixes are ASCII. Avoid simple case-fold aliases such
	// as dotted capital I, whose full lowercase form has two code points.
	if !asciiFileExtension(ext) {
		return InboundCheck{Reason: "name-ext-mismatch"}
	}
	ext = strings.ToLower(ext)
	if ext == "jpeg" || ext == "jpe" {
		ext = "jpg"
	}
	if typ == "text" && !TextAttachmentExtension(ext) || typ != "text" && ext != typ {
		return InboundCheck{Reason: "name-ext-mismatch"}
	}
	stem := inboundStem(in.Name[:i])
	room := 120 - len(ext) - 1
	if len(stem) > room {
		for !utf8.RuneStart(stem[room]) {
			room--
		}
		stem = stem[:room]
	}
	out.Name, out.Ext = stem+"."+ext, ext
	return out
}

// Control characters disappear before matching brand words. Use Unicode
// letter and number categories here, since Go regexp's \w is ASCII-only.
var inboundBrand = regexp.MustCompile(`(?i)微信|x?wechat|we[iİı]x[iİı]n|wx_`)

func inboundStem(name string) string {
	stem := strings.Map(func(r rune) rune {
		if unicode.Is(unicode.C, r) {
			return -1
		}
		return r
	}, fileNFC(name))
	var out strings.Builder
	sep := false
	for _, r := range inboundBrand.ReplaceAllString(stem, "_") {
		if unicode.IsLetter(r) || unicode.IsNumber(r) || strings.ContainsRune("().-", r) {
			out.WriteRune(r)
			sep = false
		} else if !sep {
			out.WriteByte('_')
			sep = true
		}
	}
	if stem = strings.Trim(out.String(), "._-"); stem != "" {
		return stem
	}
	return "file"
}

func asciiFileExtension(ext string) bool {
	return len(ext) <= 4 && strings.IndexFunc(ext, func(r rune) bool { return r >= utf8.RuneSelf }) < 0
}

func inboundType(data []byte) string {
	switch {
	case bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n")):
		return "png"
	case bytes.HasPrefix(data, []byte("\xff\xd8\xff")):
		return "jpg"
	case bytes.HasPrefix(data, []byte("GIF87a")), bytes.HasPrefix(data, []byte("GIF89a")):
		return "gif"
	case len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP":
		return "webp"
	case bytes.HasPrefix(data, []byte("%PDF-")):
		return "pdf"
	case bytes.HasPrefix(data, []byte("PK\x03\x04")):
		return inboundArchive(data)
	}
	if len(data) > 0 && bytes.IndexByte(data, 0) < 0 && (utf8.Valid(data) || inboundGB18030(data)) {
		return "text"
	}
	return ""
}

// The receipt only needs strict validity. All 126*190 two-byte positions
// are mapped. Four-byte sequences must map through the same ranges used by
// DecodeAttachmentText. Check without allocating an expanded text copy,
// including when the later size check will reject a large attachment.
func inboundGB18030(p []byte) bool {
	for len(p) > 0 {
		if p[0] < 0x80 {
			p = p[1:]
			continue
		}
		if p[0] < 0x81 || p[0] > 0xfe || len(p) < 2 {
			return false
		}
		if p[1] >= 0x40 && p[1] <= 0xfe && p[1] != 0x7f {
			p = p[2:]
			continue
		}
		if len(p) < 4 || p[1] < '0' || p[1] > '9' || p[2] < 0x81 || p[2] > 0xfe || p[3] < '0' || p[3] > '9' {
			return false
		}
		index := ((int(p[0]-0x81)*10+int(p[1]-'0'))*126+int(p[2]-0x81))*10 + int(p[3]-'0')
		if r := gb18030Quad(index); r == 0 || !utf8.ValidRune(r) {
			return false
		}
		p = p[4:]
	}
	return true
}

// Use only the first 20,000 central-directory names. No member is opened.
func inboundArchive(data []byte) string {
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil && err != zip.ErrInsecurePath {
		return ""
	}
	var manifest, word, sheet, slides bool
	for _, entry := range z.File[:min(len(z.File), 20000)] {
		name, _, _ := strings.Cut(entry.Name, "\x00")
		switch {
		case name == "[Content_Types].xml":
			manifest = true
		case strings.HasPrefix(name, "word/"):
			word = true
		case strings.HasPrefix(name, "xl/"):
			sheet = true
		case strings.HasPrefix(name, "ppt/"):
			slides = true
		}
	}
	switch {
	case manifest && word:
		return "docx"
	case manifest && sheet:
		return "xlsx"
	case manifest && slides:
		return "pptx"
	}
	return "zip"
}

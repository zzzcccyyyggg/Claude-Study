package wxbridge

import (
	"bytes"
	"errors"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	InboundWaitMS    = 20000
	InboundRenameMax = 9
	inboundPollMS    = 1000
)

// FetchInput describes synthetic availability relative to the observation.
// Name is a single display label. No path, URI or host clock is consulted.
// A nil Data on a file means absent. A non-nil, empty snapshot is readable.
type FetchInput struct {
	Kind    string `json:"kind"`
	Name    string `json:"name,omitempty"`
	Data    []byte `json:"data"`
	ReadyMS int    `json:"ready_ms,omitempty"`
	Fault   string `json:"fault,omitempty"`
}

type FetchResult struct {
	Attachment Attachment `json:"-"`
	Reason     string     `json:"reason,omitempty"`
	Text       string     `json:"text,omitempty"`
	ElapsedMS  int        `json:"elapsed_ms"`
	Polls      int        `json:"polls"`
}

var errFetch = errors.New("invalid synthetic attachment observation")

func inboundLabel(name string) bool {
	return len(name) <= 1024 && name != "" && name != "." && name != ".." && utf8.ValidString(name) &&
		!strings.ContainsAny(name, "/\\:") && strings.IndexFunc(name, unicode.IsControl) < 0
}

// Fetch only takes an owned snapshot. It does not validate the file type,
// prepare images, select an upload destination, or claim delivery.
func Fetch(in FetchInput, configured bool) (FetchResult, error) {
	var r FetchResult
	fail := func(reason string) (FetchResult, error) {
		r.Reason, r.Text = reason, InboundError(reason)
		return r, nil
	}
	if in.Kind != "file" && in.Kind != "image" || in.ReadyMS < 0 {
		return r, errFetch
	}
	switch in.Fault {
	case "", "missing", "denied", "path", "not-fetched", "too-big", "symlink", "not-regular", "outside":
	default:
		return r, errFetch
	}
	if !configured {
		return fail("not-configured")
	}
	if in.Kind == "image" {
		if in.Fault == "too-big" {
			return fail("too-big")
		}
		if in.Fault != "" || len(in.Data) == 0 {
			return fail("not-fetched")
		}
		r.Attachment.Data = bytes.Clone(in.Data)
		return r, nil
	}
	for {
		r.Polls++
		// An invalid location or simulated refusal is a final result;
		// waiting for a download cannot make it eligible.
		switch in.Fault {
		case "denied", "path", "not-fetched", "symlink", "not-regular", "outside":
			return fail("not-fetched")
		}
		if in.Name != "" && !inboundLabel(in.Name) {
			return fail("not-fetched")
		}
		if r.ElapsedMS >= in.ReadyMS && in.Fault != "missing" {
			if in.Fault == "too-big" || len(in.Data) > 20<<20 {
				return fail("too-big")
			}
			if in.Data != nil {
				if in.Name == "" {
					return fail("not-fetched")
				}
				r.Attachment = Attachment{Name: in.Name, Data: bytes.Clone(in.Data)}
				return r, nil
			}
		}
		// A file becoming readable at the deadline succeeds on poll 21.
		if r.ElapsedMS >= InboundWaitMS {
			return fail("not-downloaded")
		}
		r.ElapsedMS += inboundPollMS
	}
}

// InboundCandidate is applied to the original checked base on each try.
// Callers retry only exists-different, stopping after attempt nine.
func InboundCandidate(name string, n int) string {
	if n < 1 || n > InboundRenameMax || !inboundLabel(name) {
		return ""
	}
	if n == 1 {
		return name
	}
	cut := strings.LastIndexByte(name, '.')
	if cut <= 0 {
		cut = len(name)
	}
	return name[:cut] + "-" + strconv.Itoa(n) + name[cut:]
}

// PutFailure converts the final transport error to a fixed public reason.
// A conflict here means no additional naming attempts remain.
func PutFailure(code string) string {
	switch code {
	case "":
		return ""
	case "exists-different":
		return "name-taken"
	case "not-configured":
		return "not-configured"
	case "bad-size", "too-big":
		return "too-big"
	default:
		return "unreachable"
	}
}

// InboundError never incorporates an attachment label or content.
func InboundError(reason string) string {
	switch reason {
	case "not-configured":
		return "收到了图片或文件，但文件通道还没打开，没有转过去。请在管理页面打开这个通讯区的「文件通道」开关，再重发"
	case "not-fetched", "name":
		return "这个图片或文件没取到，没有转过去，请重发"
	case "not-downloaded":
		return "这个文件还没下载到通讯区，没有转过去。等手机上显示发送完成后再重发"
	case "type":
		return "这个文件的类型不收（只收 png、jpg、gif、webp 图片和 txt、md、json、csv、log、pdf、docx、xlsx、pptx、zip），没有转过去"
	case "too-big":
		return "文件太大（图片最多 10 MB，文件最多 20 MB），没有转过去"
	case "name-ext-mismatch":
		return "文件的扩展名和内容对不上，没有转过去"
	case "empty":
		return "收到的是空文件，没有转过去"
	case "image":
		return "图片处理不了（太大或格式不对），没有转过去"
	case "unreachable":
		return "图片或文件没送到工作区（文件通道暂时不通），请稍后重发"
	case "name-taken":
		return "工作区里同名的文件太多了，没有转过去。请改个文件名再发"
	}
	return ""
}

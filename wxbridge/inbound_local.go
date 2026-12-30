package wxbridge

import (
	"bytes"
	"errors"
	"path"
	"strings"
)

// InboundRead describes the result of observing a synthetic POSIX file.
// Path, Home and Resolved are labels only. No path is ever opened or resolved.
// Size is the initial stat size. Data contains the bytes observed during the
// subsequent read, which may be shorter or longer. Use Fault "missing" for
// an absent file, distinct from a successful read of zero bytes.
type InboundRead struct {
	Path, Home, Resolved string
	Size                 int64
	Data                 []byte
	Fault                string
}

// ErrInboundIO models an error that escapes read_local after a successful
// open. The original receiver does not turn it into a normal file refusal.
var ErrInboundIO = errors.New("inbound: snapshot I/O failure")

// Snapshot projects the read_local outcome into the same FetchInput used
// by the bridge. The returned label is never the original directory.
func (f InboundRead) Snapshot() (FetchInput, error) {
	in := FetchInput{Kind: "file"}
	switch f.Fault {
	case "", "denied", "missing", "not-regular", "stat", "read", "close":
	default:
		return FetchInput{}, errFetch
	}
	root := strings.TrimRight(f.Home, "/") + "/"
	// POSIX normpath preserves exactly two leading slashes. The deployed
	// realpath collapses those to one, so that input fails the equality test.
	double := strings.HasPrefix(f.Path, "//") && !strings.HasPrefix(f.Path, "///")
	if !path.IsAbs(f.Path) || !path.IsAbs(f.Home) || double ||
		strings.ContainsRune(f.Path, 0) || f.Resolved != path.Clean(f.Path) ||
		!strings.HasPrefix(f.Resolved, root) {
		in.Fault = "path"
		return in, nil
	}
	switch f.Fault {
	case "denied", "missing", "not-regular":
		in.Fault = f.Fault
		return in, nil
	case "stat", "close":
		return FetchInput{}, ErrInboundIO
	}
	// Bound both the metadata and the actual bytes. Never copy a partial
	// buffer on failure, including when the file grew during the read.
	const maxBytes = 20 << 20
	if f.Size > maxBytes || len(f.Data) > maxBytes {
		in.Fault = "too-big"
		return in, nil
	}
	if f.Fault == "read" {
		return FetchInput{}, ErrInboundIO
	}
	name := f.Path[strings.LastIndexByte(f.Path, '/')+1:]
	if !inboundLabel(name) {
		in.Fault = "path"
		return in, nil
	}
	in.Name = name
	in.Data = bytes.Clone(f.Data)
	if in.Data == nil {
		in.Data = []byte{}
	}
	return in, nil
}

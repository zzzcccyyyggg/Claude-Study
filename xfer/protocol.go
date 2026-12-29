// Package xfer models a restricted file channel between two synthetic
// workspaces. In-process pipes serve either memory or private temporary files.
package xfer

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	MaxFileSize      = 25 << 20
	MaxDirectorySize = 500 << 20
	MaxFiles         = 500
	ListLimit        = 200
	ChunkSize        = 64 << 10
	maxCommand       = 600
	tempPrefix       = ".xfer-tmp-"
)

// Error is a fixed protocol word. Errors from the authorizer and storage
// never appear in a response, nor do file names or file contents.
type Error string

func (e Error) Error() string { return string(e) }

const (
	ErrBadRequest      Error = "bad-request"
	ErrBadName         Error = "bad-name"
	ErrBadSize         Error = "bad-size"
	ErrBadHash         Error = "bad-hash"
	ErrTooBig          Error = "too-big"
	ErrFull            Error = "full"
	ErrNotFound        Error = "not-found"
	ErrExistsDifferent Error = "exists-different"
	ErrBusy            Error = "busy"
	ErrUnavailable     Error = "unavailable"
	ErrTimeout         Error = "timeout"
	ErrUnreachable     Error = "unreachable"
	ErrBadReply        Error = "bad-reply"
	ErrNotConfigured   Error = "not-configured"
)

func serverError(code Error) Error {
	switch code {
	case ErrBadRequest, ErrBadName, ErrBadSize, ErrBadHash, ErrTooBig, ErrFull, ErrNotFound, ErrExistsDifferent, ErrBusy, ErrUnavailable, ErrTimeout:
		return code
	}
	return ErrBadReply
}

type Item struct {
	Name    string `json:"name"`
	Size    int64  `json:"size"`
	MTimeNS int64  `json:"mtime_ns"`
}

func digest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func validDigest(sum string) bool {
	return len(sum) == sha256.Size*2 && strings.Trim(sum, "0123456789abcdef") == ""
}

func writeChunks(w io.Writer, data []byte) error {
	for len(data) > 0 {
		n := min(len(data), ChunkSize)
		if written, err := w.Write(data[:n]); err != nil {
			return err
		} else if written != n {
			return io.ErrShortWrite
		}
		data = data[n:]
	}
	return nil
}

func unreserved(ch byte) bool {
	return 'a' <= ch && ch <= 'z' || 'A' <= ch && ch <= 'Z' || '0' <= ch && ch <= '9' || ch == '-' || ch == '_' || ch == '.' || ch == '~'
}

// EncodeName quotes UTF-8 bytes, including spaces and literal percent signs.
func EncodeName(name string) string {
	const alphabet = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(name); i++ {
		ch := name[i]
		if unreserved(ch) {
			b.WriteByte(ch)
			continue
		}
		b.WriteByte('%')
		b.WriteByte(alphabet[ch>>4])
		b.WriteByte(alphabet[ch&15])
	}
	return b.String()
}

func validName(name string) bool {
	if len(name) == 0 || len(name) > 120 || !utf8.ValidString(name) || strings.TrimSpace(name) != name ||
		name[0] == '.' || name[len(name)-1] == '.' || strings.ContainsAny(name, "/\\") {
		return false
	}
	for _, r := range name {
		// Accept only assigned, non-control Unicode categories.
		if !unicode.In(r, unicode.L, unicode.M, unicode.N, unicode.P, unicode.S, unicode.Z) {
			return false
		}
	}
	return true
}

func decodeName(encoded string) (string, Error) {
	var b strings.Builder
	for i := 0; i < len(encoded); i++ {
		if encoded[i] == '%' && i+2 < len(encoded) {
			var one [1]byte
			if _, e := hex.Decode(one[:], []byte(encoded[i+1:i+3])); e == nil {
				b.WriteByte(one[0])
				i += 2
				continue
			}
		}
		// A percent sign without two hexadecimal digits stays literal.
		b.WriteByte(encoded[i])
	}
	name := b.String()
	if !validName(name) {
		return "", ErrBadName
	}
	return name, ""
}

func parseRequest(command string) []string {
	if len(command) == 0 || len(command) > maxCommand {
		return nil
	}
	for i := 0; i < len(command); i++ {
		ch := command[i]
		if ch != '%' && ch != ' ' && !unreserved(ch) {
			return nil
		}
	}
	words := strings.Split(command, " ")
	for _, w := range words {
		if w == "" {
			return nil
		}
	}
	switch words[0] {
	case "put":
		if len(words) == 4 {
			return words
		}
	case "ls":
		if len(words) == 2 && (words[1] == "in" || words[1] == "out") {
			return words
		}
	case "get", "sweep":
		if len(words) == 2 {
			return words
		}
	}
	return nil
}

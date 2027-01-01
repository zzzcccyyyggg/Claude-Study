package vmagent

import (
	"bytes"
	"encoding/binary"
	"errors"
	"regexp"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

var mavenEncodingDeclaration = regexp.MustCompile("(?i)^<\\?xml\\s+[^?]*?\\bencoding\\s*=\\s*['\"]([^'\"]+)['\"]")
var errMavenEncoding = errors.New("invalid or unsupported Maven settings encoding")

type mavenEncoder func([]byte) ([]byte, error)

// XML offsets must refer to the decoded document. Restore the original BOM
// and byte encoding only after every edit, and reject lossy conversions.
func mavenSource(raw []byte) ([]byte, mavenEncoder, error) {
	data := raw
	var bom []byte
	if bytes.HasPrefix(data, []byte("\xef\xbb\xbf")) {
		bom, data = data[:3], data[3:]
	}
	var order interface {
		binary.ByteOrder
		binary.AppendByteOrder
	}
	switch {
	case bytes.HasPrefix(data, []byte("\xff\xfe")):
		order = binary.LittleEndian
		bom, data = data[:2], data[2:]
	case bytes.HasPrefix(data, []byte("\xfe\xff")):
		order = binary.BigEndian
		bom, data = data[:2], data[2:]
	case bytes.HasPrefix(data, []byte("<\x00")):
		order = binary.LittleEndian
	case bytes.HasPrefix(data, []byte("\x00<")):
		order = binary.BigEndian
	}
	var encode mavenEncoder
	if order != nil {
		if len(data)%2 != 0 {
			return nil, nil, errMavenEncoding
		}
		words := make([]uint16, len(data)/2)
		for i := range words {
			words[i] = order.Uint16(data[2*i:])
		}
		data = []byte(string(utf16.Decode(words)))
		encode = func(v []byte) ([]byte, error) {
			out := bytes.Clone(bom)
			for _, word := range utf16.Encode([]rune(string(v))) {
				out = order.AppendUint16(out, word)
			}
			return out, nil
		}
	} else {
		charset := "utf-8"
		if m := mavenEncodingDeclaration.FindSubmatch(data); m != nil {
			charset = strings.ToLower(string(m[1]))
		}
		switch charset {
		case "utf-8", "utf8", "us-ascii":
			if !utf8.Valid(data) {
				return nil, nil, errMavenEncoding
			}
			encode = func(v []byte) ([]byte, error) { return append(bytes.Clone(bom), v...), nil }
		case "latin1", "iso-8859-1":
			if len(bom) != 0 {
				return nil, nil, errMavenEncoding
			}
			var decoded bytes.Buffer
			for _, c := range data {
				decoded.WriteRune(rune(c))
			}
			data = decoded.Bytes()
			encode = func(v []byte) ([]byte, error) {
				out := make([]byte, 0, len(v))
				for _, r := range string(v) {
					if r > 255 {
						return nil, errMavenEncoding
					}
					out = append(out, byte(r))
				}
				return out, nil
			}
		default:
			return nil, nil, errMavenEncoding
		}
	}
	if check, err := encode(data); err != nil || !bytes.Equal(check, raw) {
		return nil, nil, errMavenEncoding
	}
	return data, encode, nil
}

// Package frame contains the common byte-level logic seen in both ELF families.
package frame

import (
	"encoding/binary"
	"errors"
	"io"
	"unicode/utf8"
)

const Max = 1 << 20

var (
	ErrTooLarge = errors.New("frame too large")
	ErrEmpty    = errors.New("empty frame")
	ErrEncoding = errors.New("not UTF-8")
)

func Read(r io.Reader) ([]byte, error) {
	var head [4]byte
	if _, err := io.ReadFull(r, head[:]); err != nil {
		return nil, err
	}
	n := binary.BigEndian.Uint32(head[:])
	if n == 0 {
		return nil, ErrEmpty
	}
	if n > Max {
		return nil, ErrTooLarge
	}
	b := make([]byte, n)
	if _, err := io.ReadFull(r, b); err != nil {
		if errors.Is(err, io.EOF) {
			err = io.ErrUnexpectedEOF
		}
		return nil, err
	}
	if !utf8.Valid(b) {
		return nil, ErrEncoding
	}
	return b, nil
}

func Write(w io.Writer, b []byte) error {
	if len(b) > Max {
		return ErrTooLarge
	}
	if len(b) == 0 {
		return ErrEmpty
	}
	out := make([]byte, 4+len(b))
	binary.BigEndian.PutUint32(out, uint32(len(b)))
	copy(out[4:], b)
	n, err := w.Write(out)
	// Keep the single Write used by the ELF. Report a non-conforming writer explicitly.
	if err == nil && n != len(out) {
		return io.ErrShortWrite
	}
	return err
}

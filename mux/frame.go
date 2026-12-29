// Framing shared by the offline workspace stream tests. The replay carries
// control and fixed VM file operations over the same inherited pipe.
package mux

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"unicode/utf8"
)

const (
	Open byte = iota + 1
	Accepted
	Refused
	Data
	Window
	Fin
	Reset
)
const MaxFrame = 64 << 10

var ErrProtocol = errors.New("mux: protocol violation")

type Frame struct {
	Kind   byte
	Stream uint32
	Data   []byte
}

func (f Frame) valid() error {
	if len(f.Data) > MaxFrame || f.Kind < Open || f.Kind > Reset {
		return ErrProtocol
	}
	switch f.Kind {
	case Open:
		if f.Stream == 0 || len(f.Data) > 1024 || !utf8.Valid(f.Data) {
			return ErrProtocol
		}
	case Accepted, Refused, Reset:
		if f.Stream == 0 {
			return ErrProtocol
		}
	case Window:
		if len(f.Data) != 4 || binary.BigEndian.Uint32(f.Data) == 0 {
			return ErrProtocol
		}
	case Fin:
		if len(f.Data) != 0 {
			return ErrProtocol
		}
	}
	return nil
}
func ReadFrame(r io.Reader) (Frame, error) {
	var header [9]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return Frame{}, err
	}
	n := binary.BigEndian.Uint32(header[5:])
	if n > MaxFrame || header[0] == 0 || header[0] > Reset {
		return Frame{}, fmt.Errorf("%w: invalid header", ErrProtocol)
	}
	f := Frame{Kind: header[0], Stream: binary.BigEndian.Uint32(header[1:]), Data: make([]byte, int(n))}
	if _, err := io.ReadFull(r, f.Data); err != nil {
		return Frame{}, err
	}
	if err := f.valid(); err != nil {
		return Frame{}, err
	}
	return f, nil
}
func WriteFrame(w io.Writer, f Frame) error {
	if err := f.valid(); err != nil {
		return err
	}
	b := make([]byte, 9+len(f.Data))
	b[0] = f.Kind
	binary.BigEndian.PutUint32(b[1:], f.Stream)
	binary.BigEndian.PutUint32(b[5:], uint32(len(f.Data)))
	copy(b[9:], f.Data)
	n, err := w.Write(b)
	if n != len(b) && err == nil {
		return io.ErrShortWrite
	}
	return err
}

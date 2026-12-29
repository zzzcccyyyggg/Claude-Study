package mux

import (
	"bytes"
	"errors"
	"io"
	"testing"
)

func TestControlFrame(t *testing.T) {
	var buffer bytes.Buffer
	frame := Frame{Kind: Open, Stream: 0x01020305, Data: []byte("test")}
	if err := WriteFrame(&buffer, frame); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(buffer.Bytes(), []byte{1, 1, 2, 3, 5, 0, 0, 0, 4, 't', 'e', 's', 't'}) {
		t.Fatal(buffer.Bytes())
	}
	got, err := ReadFrame(&buffer)
	if err != nil || got.Kind != Open || got.Stream != frame.Stream || string(got.Data) != "test" {
		t.Fatal(got, err)
	}
	for _, f := range []Frame{
		{Kind: Open}, {Kind: Reset}, {Kind: Open, Stream: 1, Data: make([]byte, 1025)},
		{Kind: Open, Stream: 1, Data: []byte{255}}, {Kind: Data, Data: make([]byte, 65537)},
		{Kind: Window, Data: make([]byte, 4)}, {Kind: Fin, Data: make([]byte, 1)},
	} {
		if !errors.Is(WriteFrame(&buffer, f), ErrProtocol) {
			t.Fatal(f.Kind)
		}
	}
	if _, err = ReadFrame(bytes.NewReader([]byte{Data, 0, 0, 0, 1, 0, 1, 0, 1})); !errors.Is(err, ErrProtocol) {
		t.Fatal(err)
	}
	if _, err = ReadFrame(bytes.NewReader([]byte{Data, 0, 0, 0, 1, 0, 0, 0, 2, 5})); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatal(err)
	}
}

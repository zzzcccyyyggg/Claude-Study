package proto

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"

	"wscompute/internal/frame"
)

func TestFrameReferenceUTF8(t *testing.T) {
	// Separators in the value, escaped backslashes, and literal escape text
	// must remain distinct after both the body and envelope are encoded.
	body := "<>&测\u2028\u2029" + `\u2028\\u2029` + "\\\u2028\n\t"
	m, err := NewMsg("回<&>\u2029", 9, body)
	if err != nil {
		t.Fatal(err)
	}
	want := frameOf("{\"t\":\"回<&>\u2029\",\"id\":9,\"body\":\"<>&测\u2028\u2029" +
		`\\u2028\\\\u2029\\` + "\u2028" + `\n\t"}`)
	var out bytes.Buffer
	if err = WriteMsg(&out, m); err != nil || !bytes.Equal(out.Bytes(), want) {
		t.Fatalf("encoded %q, want %q (%v)", out.Bytes(), want, err)
	}
	got, n, err := DecodeOne(out.Bytes())
	var s string
	if err != nil || n != len(want) || got.T != m.T || got.ID != 9 || got.Decode(&s) != nil || s != body {
		t.Fatalf("round trip %q: %d %v", s, n, err)
	}
}

func TestFrameReferenceIncremental(t *testing.T) {
	first := frameOf(`{"t":"reply","id":18446744073709551615,"body":{"title":"测试"}}`)
	next := frameOf(`{"t":"pong"}`)
	for cut := range first {
		m, n, err := DecodeOne(first[:cut])
		if err != nil || n != 0 || m.T != "" || m.Body != nil {
			t.Fatalf("cut=%d consumed=%d err=%v", cut, n, err)
		}
	}
	b := append(first, next...)
	m, n, err := DecodeOne(b)
	if err != nil || m.T != "reply" || m.ID != ^uint64(0) || n != len(first) {
		t.Fatal(m, n, err)
	}
	clear(b[:n])
	if string(m.Body) != `{"title":"测试"}` {
		t.Fatal("message still refers to the caller's buffer")
	}
	second, k, err := DecodeOne(b[n:])
	if err != nil || second.T != "pong" || k != len(next) {
		t.Fatal(second, k, err)
	}
}

func TestFrameReferenceEnvelope(t *testing.T) {
	for _, data := range []string{
		`{"T":"status"}`, `{"t":"reply","t":null}`, `{"t":0}`,
		`{"t":[],"T":"reply"}`, `{"t":"reply","id":-1}`, `{"t":"x","id":"1"}`,
		`{"t":"x","id":18446744073709551616}`, `{"t":"x"}{}`, `null`, `[]`,
	} {
		b := frameOf(data)
		if _, n, err := DecodeOne(b); !errors.Is(err, ErrProtocol) || n != 0 {
			t.Errorf("%q consumed=%d err=%v", data, n, err)
		}
		if _, err := ReadMsg(bytes.NewReader(b)); !errors.Is(err, ErrProtocol) {
			t.Errorf("read %q err=%v", data, err)
		}
	}
	for _, data := range []string{
		`{"t":"x","id":9,"body":true,"T":"y","ID":99,"Body":false}`,
		`{"t":null,"t":"x","id":8,"id":9,"body":[],"body":true}`,
		`{"\u0074":"x","i\u0064":9,"bo\u0064y":true,"ignored":42}`,
	} {
		b := frameOf(data)
		m, n, err := DecodeOne(b)
		if err != nil || n != len(b) || m.T != "x" || m.ID != 9 || string(m.Body) != "true" {
			t.Errorf("%q: %v %d %v", data, m, n, err)
		}
	}
}

func TestFrameReferenceBounds(t *testing.T) {
	for _, tc := range []struct {
		raw  []byte
		want error
	}{
		{make([]byte, 4), frame.ErrEmpty},
		{binary.BigEndian.AppendUint32(nil, MaxFrame+1), frame.ErrTooLarge},
		{binary.BigEndian.AppendUint32(nil, ^uint32(0)), frame.ErrTooLarge},
		{frameOf("{\"t\":\"\xff\"}"), frame.ErrEncoding},
	} {
		if _, n, err := DecodeOne(tc.raw); n != 0 || !errors.Is(err, tc.want) {
			t.Errorf("%x: %d %v", tc.raw, n, err)
		}
	}
	base := `{"t":"x","body":""}`
	body := "界\u2028" + strings.Repeat("<", MaxFrame-len(base)-6)
	var out bytes.Buffer
	m, err := NewMsg("x", 0, body)
	if err != nil || WriteMsg(&out, m) != nil || out.Len() != MaxFrame+4 {
		t.Fatal("valid frame exceeded the limit after serialization", err, out.Len())
	}
	if _, n, err := DecodeOne(out.Bytes()); err != nil || n != MaxFrame+4 {
		t.Fatal(n, err)
	}
	out.Reset()
	m, err = NewMsg("x", 0, body+"x")
	if err != nil || !errors.Is(WriteMsg(&out, m), frame.ErrTooLarge) || out.Len() != 0 {
		t.Fatal("oversized frame was written")
	}
	if !errors.Is(WriteMsg(&out, Msg{T: "\xff"}), frame.ErrEncoding) || out.Len() != 0 {
		t.Fatal("invalid type bytes were replaced silently")
	}
}

type frameReferenceStream struct {
	io.Reader
	io.Writer
	closed int
}

func (s *frameReferenceStream) Close() error {
	s.closed++
	return nil
}

type frameReferenceShortWriter struct{}

func (frameReferenceShortWriter) Write(b []byte) (int, error) { return len(b) - 1, nil }

func TestFrameReferenceRequest(t *testing.T) {
	status := Msg{T: "status", ID: 1}
	exact := frameOf(`{"t":"status","id":1}`)
	reply := frameOf(`{"t":"reply","id":1,"body":{"ok":true}}`)
	tail := frameOf(`{"t":"later"}`)
	in, out := bytes.NewReader(append(reply, tail...)), new(bytes.Buffer)
	stream := &frameReferenceStream{Reader: slow{in}, Writer: out}
	m, err := Request(stream, status)
	if err != nil || m.T != "reply" || m.ID != 1 || !bytes.Equal(m.Body, []byte(`{"ok":true}`)) ||
		stream.closed != 1 || in.Len() != len(tail) || !bytes.Equal(out.Bytes(), exact) {
		t.Fatal(m, err, stream.closed, in.Len(), out.Bytes())
	}
	for _, tc := range []struct {
		m      Msg
		w      io.Writer
		reply  []byte
		want   error
		unread int
	}{
		{Msg{}, io.Discard, reply, ErrProtocol, len(reply)},
		{status, frameReferenceShortWriter{}, reply, io.ErrShortWrite, len(reply)},
		{status, io.Discard, reply[:len(reply)-1], io.ErrUnexpectedEOF, 0},
		{status, io.Discard, nil, io.EOF, 0},
		{status, io.Discard, frameOf(`{"T":"wrong"}`), ErrProtocol, 0},
	} {
		in.Reset(tc.reply)
		s := &frameReferenceStream{Reader: in, Writer: tc.w}
		if _, err := Request(s, tc.m); !errors.Is(err, tc.want) || s.closed != 1 || in.Len() != tc.unread {
			t.Errorf("err=%v closed=%d unread=%d", err, s.closed, in.Len())
		}
	}
}

func TestFrameReferenceRawBody(t *testing.T) {
	body := json.RawMessage(`{"k": "<&>", "n": 9007199254740993, "arr":[null,true]}`)
	want := frameOf(`{"t":"reply","body":{"k":"<&>","n":9007199254740993,"arr":[null,true]}}`)
	var out bytes.Buffer
	if err := WriteMsg(&out, Msg{T: "reply", Body: body}); err != nil || !bytes.Equal(out.Bytes(), want) {
		t.Fatal(out.String(), err)
	}
}

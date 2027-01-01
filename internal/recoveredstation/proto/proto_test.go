package proto

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
)

type byteReader struct{ io.Reader }

func (r byteReader) Read(p []byte) (int, error) {
	if len(p) > 1 {
		p = p[:1]
	}
	return r.Reader.Read(p)
}

func TestWireBytes(t *testing.T) {
	payload, err := JSON(map[string]string{"x": "中"})
	if err != nil {
		t.Fatal(err)
	}
	data, err := encodePayload(payload)
	want := append([]byte{0, 0, 0, 11}, []byte(`{"x":"中"}`)...)
	if err != nil || !bytes.Equal(data, want) {
		t.Fatalf("Encode = %x, %v; want %x", data, err, want)
	}
	body, err := JSON("中<&>\u2028\u2029" + `\u2028`)
	if err != nil || string(body) != "\"中<&>\u2028\u2029\\\\u2028\"" {
		t.Fatalf("JSON = %q, %v", body, err)
	}
	if _, err := Encode(json.RawMessage(payload)); err == nil {
		t.Fatal("encoded a message without t")
	}
}

func TestPartialAndMultipleFrames(t *testing.T) {
	var stream bytes.Buffer
	for _, typ := range []string{"hello", "reply"} {
		msg := Frame{T: typ, ID: json.Number("9007199254740993"), Body: json.RawMessage(`{"x":"中"}`)}
		if err := WriteFrame(&stream, msg); err != nil {
			t.Fatal(err)
		}
	}
	for _, typ := range []string{"hello", "reply"} {
		frame, err := ReadFrame(byteReader{&stream})
		if err != nil || frame.T != typ || frame.ID != json.Number("9007199254740993") || string(frame.Body) != `{"x":"中"}` {
			t.Fatalf("ReadFrame = %+v, %v; want %s", frame, err, typ)
		}
	}
	if _, err := ReadFrame(&stream); !errors.Is(err, io.EOF) {
		t.Fatalf("want EOF, got %v", err)
	}
}

func TestFrameLimits(t *testing.T) {
	empty := `{"t":"x","body":""}`
	frame := Frame{T: "x", Body: json.RawMessage(`"` + strings.Repeat("a", MaxFrame-len(empty)) + `"`)}
	data, err := Encode(frame)
	if err != nil || len(data) != MaxFrame+4 {
		t.Fatalf("limit frame length %d, error %v", len(data), err)
	}
	if _, err := ReadFrame(bytes.NewReader(data)); err != nil {
		t.Fatal(err)
	}
	frame.Body = json.RawMessage(`"` + strings.Repeat("a", MaxFrame-len(empty)+1) + `"`)
	if _, err := Encode(frame); err == nil {
		t.Fatal("encoded a frame above the limit")
	}
}

func TestInvalidFrames(t *testing.T) {
	for _, tc := range []struct {
		name    string
		length  uint32
		payload string
	}{
		{"zero", 0, ""},
		{"over limit", MaxFrame + 1, ""},
		{"truncated", 9, `{"t"`},
		{"invalid UTF-8", 9, "{\"t\":\"\xff\"}"},
		{"invalid JSON", 4, `{"t"`},
		{"trailing data", 11, `{"t":"x"}{}`},
		{"missing type", 2, `{}`},
		{"empty type", 8, `{"t":""}`},
		{"wrong type", 7, `{"t":7}`},
		{"uppercase type key", 9, `{"T":"x"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var header [4]byte
			binary.BigEndian.PutUint32(header[:], tc.length)
			_, err := ReadFrame(io.MultiReader(bytes.NewReader(header[:]), strings.NewReader(tc.payload)))
			if err == nil {
				t.Fatal("accepted invalid frame")
			}
			if tc.name == "truncated" && !errors.Is(err, io.ErrUnexpectedEOF) {
				t.Fatalf("want unexpected EOF, got %v", err)
			}
		})
	}
}

func TestPythonCompatibility(t *testing.T) {
	module := os.Getenv("COMPUTE_PROTO_PY")
	if module == "" {
		t.Skip("set COMPUTE_PROTO_PY to the installed computeproto.py")
	}
	python := os.Getenv("COMPUTE_PROTO_PYTHON")
	if python == "" {
		python = "python3"
	}
	test := `
import json, runpy, sys
codec = runpy.run_path(sys.argv[1])
data = sys.stdin.buffer.read()
while data:
    message, n = codec["decode_one"](data)
    assert message is not None and n > 0
    sys.stdout.buffer.write(codec["encode"](message))
    data = data[n:]
`
	var frames bytes.Buffer
	for _, frame := range []Frame{
		{T: "hello", Body: json.RawMessage(`{"role":"gate","v":1,"ws":"ws02","mode":"station"}`)},
		{T: "reply", ID: json.Number("9007199254740993"), Body: json.RawMessage(`{"x":"中<&>\u2028\u2029"}`)},
		{T: "status"},
		{T: "rpc", ID: 1, Body: json.RawMessage(`{"op":"ls","path":"."}`)},
		{T: "x", Body: json.RawMessage(`"` + strings.Repeat("a", MaxFrame-len(`{"t":"x","body":""}`)) + `"`)},
	} {
		if err := WriteFrame(&frames, frame); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command(python, "-I", "-B", "-c", test, module)
	cmd.Stdin = bytes.NewReader(frames.Bytes())
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(out, frames.Bytes()) {
		t.Fatal("Python and Go emitted different wire bytes")
	}
}

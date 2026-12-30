// Message API reconstructed from wscompute/proto and the deployed Python client.
package proto

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	"wscompute/internal/frame"
)

const MaxFrame = frame.Max

var ErrProtocol = errors.New("proto: invalid message")

// The local client frames compact UTF-8, not JSON embedded in HTML or JS.
// Protect escaped backslashes so that a literal "\u2028" stays literal.
var lineSeparators = strings.NewReplacer(`\\`, `\\`, `\u2028`, "\u2028", `\u2029`, "\u2029")

func compactJSON(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	raw := bytes.TrimSuffix(b.Bytes(), []byte{'\n'})
	if bytes.Contains(raw, []byte(`\u202`)) {
		raw = []byte(lineSeparators.Replace(string(raw)))
	}
	return raw, nil
}

func NewMsg(t string, id uint64, body any) (Msg, error) {
	m := Msg{T: t, ID: id}
	if body == nil {
		return m, nil
	}
	b, err := compactJSON(body)
	if err != nil {
		return Msg{}, err
	}
	m.Body = b
	return m, nil
}

func (m Msg) Decode(v any) error {
	if len(m.Body) == 0 {
		return fmt.Errorf("%w: %s has no body", ErrProtocol, m.T)
	}
	return json.Unmarshal(m.Body, v)
}

func WriteMsg(w io.Writer, m Msg) error {
	if m.T == "" {
		return fmt.Errorf("%w: empty type", ErrProtocol)
	}
	if !utf8.ValidString(m.T) || !utf8.Valid(m.Body) {
		return frame.ErrEncoding
	}
	b, err := compactJSON(m)
	if err != nil {
		return err
	}
	return frame.Write(w, b)
}

func ReadMsg(r io.Reader) (Msg, error) {
	b, err := frame.Read(r)
	if err != nil {
		return Msg{}, err
	}
	return decodePayload(b)
}

// DecodeOne reads just the first frame. A partial header or body consumes
// nothing and returns zero with no error. The result owns its body bytes.
func DecodeOne(buf []byte) (Msg, int, error) {
	if len(buf) < 4 {
		return Msg{}, 0, nil
	}
	n := binary.BigEndian.Uint32(buf)
	if n == 0 {
		return Msg{}, 0, frame.ErrEmpty
	}
	if n > MaxFrame {
		return Msg{}, 0, frame.ErrTooLarge
	}
	end := 4 + int(n)
	if len(buf) < end {
		return Msg{}, 0, nil
	}
	if !utf8.Valid(buf[4:end]) {
		return Msg{}, 0, frame.ErrEncoding
	}
	m, err := decodePayload(buf[4:end])
	if err != nil {
		return Msg{}, 0, err
	}
	return m, end, nil
}

func decodePayload(b []byte) (Msg, error) {
	// Struct decoding folds case, accepting e.g. "T" in place of "t".
	// The deployed reader takes the last value of each exact key.
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(b, &fields); err != nil {
		return Msg{}, fmt.Errorf("%w: %w", ErrProtocol, err)
	}
	m := Msg{Body: fields["body"]}
	if json.Unmarshal(fields["t"], &m.T) != nil || m.T == "" {
		return Msg{}, fmt.Errorf("%w: empty type", ErrProtocol)
	}
	if id, ok := fields["id"]; ok {
		if err := json.Unmarshal(id, &m.ID); err != nil {
			return Msg{}, fmt.Errorf("%w: %w", ErrProtocol, err)
		}
	}
	return m, nil
}

// Request owns one already supplied stream and closes it on every outcome.
// Connection setup and deadlines are the caller's responsibility. Do not
// pass a multiplexed session: the local protocol returns the first reply.
func Request(stream io.ReadWriteCloser, m Msg) (Msg, error) {
	defer stream.Close()
	if err := WriteMsg(stream, m); err != nil {
		return Msg{}, err
	}
	return ReadMsg(stream)
}

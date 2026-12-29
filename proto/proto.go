// Message API reconstructed from wscompute/proto and the deployed Python client.
package proto

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"unicode/utf8"
	"wscompute/internal/frame"
)

const MaxFrame = frame.Max

var ErrProtocol = errors.New("proto: invalid message")

func NewMsg(t string, id uint64, body any) (Msg, error) {
	m := Msg{T: t, ID: id}
	if body == nil {
		return m, nil
	}
	b, err := json.Marshal(body)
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
	if !utf8.Valid(m.Body) {
		return frame.ErrEncoding
	}
	b, err := json.Marshal(m)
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
	var m Msg
	if err = json.Unmarshal(b, &m); err != nil {
		return Msg{}, fmt.Errorf("%w: %v", ErrProtocol, err)
	}
	if m.T == "" {
		return Msg{}, fmt.Errorf("%w: empty type", ErrProtocol)
	}
	return m, nil
}

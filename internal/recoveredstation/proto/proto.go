package proto

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"unicode/utf8"
)

const MaxFrame = 1 << 20
const ChunkSize = 256 << 10

type Frame struct {
	T    string          `json:"t"`
	ID   any             `json:"id,omitempty"`
	Body json.RawMessage `json:"body,omitempty"`
}

func Encode(msg any) ([]byte, error) {
	payload, err := JSON(msg)
	if err != nil {
		return nil, err
	}
	if len(payload) > MaxFrame {
		return nil, errors.New("invalid frame length")
	}
	if _, err := decodePayload(payload); err != nil {
		return nil, err
	}
	return encodePayload(payload)
}

func encodePayload(payload []byte) ([]byte, error) {
	if len(payload) == 0 || len(payload) > MaxFrame {
		return nil, errors.New("invalid frame length")
	}
	frame := make([]byte, 4+len(payload))
	binary.BigEndian.PutUint32(frame, uint32(len(payload)))
	copy(frame[4:], payload)
	return frame, nil
}

func JSON(msg any) (json.RawMessage, error) {
	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(msg); err != nil {
		return nil, err
	}
	payload := bytes.TrimSuffix(buf.Bytes(), []byte{'\n'})
	if !utf8.Valid(payload) {
		return nil, errors.New("invalid UTF-8")
	}
	// Go escapes these two Unicode characters in strings even with HTML
	// escaping disabled. Python's ensure_ascii=False emits them literally.
	if bytes.Contains(payload, []byte(`\u202`)) {
		out := make([]byte, 0, len(payload))
		for i := 0; i < len(payload); i++ {
			if payload[i] == '\\' && i+1 < len(payload) {
				if i+6 <= len(payload) && string(payload[i+1:i+5]) == "u202" {
					switch payload[i+5] {
					case '8':
						out = append(out, "\u2028"...)
						i += 5
						continue
					case '9':
						out = append(out, "\u2029"...)
						i += 5
						continue
					}
				}
				out = append(out, payload[i])
				i++
			}
			out = append(out, payload[i])
		}
		payload = out
	}
	return payload, nil
}

func WriteFrame(w io.Writer, msg any) error {
	data, err := Encode(msg)
	if err != nil {
		return err
	}
	n, err := w.Write(data)
	if err == nil && n != len(data) {
		return io.ErrShortWrite
	}
	return err
}

func ReadFrame(r io.Reader) (Frame, error) {
	var header [4]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return Frame{}, err
	}
	size := binary.BigEndian.Uint32(header[:])
	if size == 0 || size > MaxFrame {
		return Frame{}, errors.New("invalid frame length")
	}
	payload := make([]byte, size)
	if _, err := io.ReadFull(r, payload); err != nil {
		return Frame{}, err
	}
	return decodePayload(payload)
}

func decodePayload(payload []byte) (Frame, error) {
	if !utf8.Valid(payload) {
		return Frame{}, errors.New("invalid UTF-8")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(payload, &fields); err != nil {
		return Frame{}, errors.New("invalid JSON")
	}
	var frame Frame
	if err := json.Unmarshal(fields["t"], &frame.T); err != nil || frame.T == "" {
		return Frame{}, errors.New("missing or invalid frame type")
	}
	if id := fields["id"]; id != nil {
		decoder := json.NewDecoder(bytes.NewReader(id))
		decoder.UseNumber()
		if err := decoder.Decode(&frame.ID); err != nil {
			return Frame{}, err
		}
	}
	frame.Body = fields["body"]
	return frame, nil
}

type ErrorBody struct {
	Code    string `json:"code"`
	Message string `json:"message,omitempty"`
}

func ErrorFrame(id any, code, message string) Frame {
	body, _ := JSON(ErrorBody{Code: code, Message: message})
	return Frame{T: "error", ID: id, Body: body}
}

type StationStatus struct {
	Station string   `json:"station"`
	Version string   `json:"version"`
	Paused  bool     `json:"paused"`
	Tiers   []string `json:"tiers"`
	UsedMB  int64    `json:"used_mb"`
	LimitMB int64    `json:"limit_mb"`
}

type Chunk struct {
	Data      []byte `json:"data"`
	EOF       bool   `json:"eof"`
	TotalSize int64  `json:"total_size"`
	SHA256    string `json:"sha256,omitempty"`
}

type WriteChunk struct {
	Op         string `json:"op"`
	Path       string `json:"path"`
	Offset     int64  `json:"offset"`
	Truncate   bool   `json:"truncate"`
	Data       []byte `json:"data"`
	EOF        bool   `json:"eof"`
	TransferID string `json:"transfer_id,omitempty"`
}

type WriteResult struct {
	Written int64  `json:"bytes_written"`
	SHA256  string `json:"sha256,omitempty"`
}

func Tier(op string) string {
	switch op {
	case "ls", "search", "read", "write", "task", "cmd":
		return "task"
	case "script", "job.start", "job.logs", "job.list":
		return "script"
	case "native":
		return "native"
	default:
		return ""
	}
}

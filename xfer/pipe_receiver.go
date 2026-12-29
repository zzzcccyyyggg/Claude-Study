package xfer

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"strconv"
	"time"
)

// A rejected upload may already be present. Ask for the body only after
// the receiver has checked the request, duplicates and space reservation.
type pipeUpload struct {
	data    io.LimitedReader
	dst     io.Writer
	started bool
	failed  bool
}

func (u *pipeUpload) Read(p []byte) (int, error) {
	if !u.started {
		u.started = true
		if binary.Write(u.dst, binary.BigEndian, pipeSendBody) != nil {
			u.failed = true
			return 0, ErrUnreachable
		}
	}
	return u.data.Read(p)
}

type pipeReceiver struct {
	now   time.Time
	areas map[uint64]*Server
}

const pipeMaxAreas = 1024

// ServePipeWorker accepts only the private fixed-operation envelope on the
// owner's dedicated pipes. EOF retires all open temporary directories.
func ServePipeWorker(src io.Reader, dst io.Writer) (result error) {
	receiver := pipeReceiver{areas: make(map[uint64]*Server)}
	defer func() {
		for _, s := range receiver.areas {
			if s.Close() != nil {
				result = ErrUnavailable
			}
		}
	}()
	for {
		var req pipeFrame
		if err := binary.Read(src, binary.BigEndian, &req); err != nil {
			if err == io.EOF {
				return nil
			}
			return ErrBadRequest
		}
		if req.Magic != pipeMagic || req.Op < pipeCreate || req.Op > pipePublish || req.Area == 0 ||
			req.Command > maxCommand || req.Size > MaxFileSize || req.NSec >= 1e9 {
			return ErrBadRequest
		}
		cmd := make([]byte, req.Command)
		if _, err := io.ReadFull(src, cmd); err != nil {
			return ErrBadRequest
		}
		receiver.now = time.Unix(req.Sec, int64(req.NSec)).UTC()
		input := &pipeUpload{data: io.LimitedReader{R: src, N: int64(req.Size)}, dst: dst}
		var reply bytes.Buffer
		receiver.dispatch(req, string(cmd), input, &reply)
		if input.failed {
			return ErrUnreachable
		}
		if input.started && input.data.N != 0 {
			// A write error can end the request while more bytes are in
			// the pipe. Drain only the rest of this bounded upload.
			if _, err := io.Copy(io.Discard, &input.data); err != nil || input.data.N != 0 {
				return ErrBadSize
			}
		}
		if reply.Len() > pipeMaxReply || binary.Write(dst, binary.BigEndian, uint32(reply.Len())) != nil ||
			writeChunks(dst, reply.Bytes()) != nil {
			return ErrUnreachable
		}
	}
}

func (r *pipeReceiver) dispatch(req pipeFrame, cmd string, body *pipeUpload, reply *bytes.Buffer) {
	write := func(err error, data []byte) {
		h := header{"ok": err == nil}
		if err != nil {
			code, _ := err.(Error)
			if code == "" {
				code = ErrUnavailable
			}
			h["err"] = code
		} else if req.Op == pipeInput {
			h["size"] = len(data)
			h["sha256"] = digest(data)
		}
		_ = json.NewEncoder(reply).Encode(h)
		if err == nil {
			reply.Write(data)
		}
	}
	s := r.areas[req.Area]
	if req.Op == pipeCreate || req.Op == pipeRelease {
		if cmd != "" || req.Size != 0 {
			write(ErrBadRequest, nil)
			return
		}
		if req.Op == pipeRelease {
			if s == nil {
				write(ErrUnavailable, nil)
				return
			}
			delete(r.areas, req.Area)
			write(s.Close(), nil)
			return
		}
		if s != nil || len(r.areas) >= pipeMaxAreas {
			write(ErrFull, nil)
			return
		}
		server, err := NewDiskServer(func() time.Time { return r.now })
		if err == nil {
			r.areas[req.Area] = server
		}
		write(err, nil)
		return
	}
	if s == nil {
		write(ErrUnavailable, nil)
		return
	}
	words := parseRequest(cmd)
	if words == nil {
		write(ErrBadRequest, nil)
		return
	}
	if words[0] == "put" {
		n, err := strconv.ParseUint(words[2], 10, 64)
		if err != nil || n != uint64(req.Size) {
			write(ErrBadSize, nil)
			return
		}
	} else if req.Size != 0 {
		write(ErrBadRequest, nil)
		return
	}
	if req.Op == pipeChannel {
		first := true
		grant := func() error {
			if first {
				first = false
				return nil
			}
			if binary.Write(body.dst, binary.BigEndian, pipeRecheck) != nil {
				body.failed = true
				return ErrUnreachable
			}
			var decision byte
			if binary.Read(body.data.R, binary.BigEndian, &decision) != nil || decision > 1 {
				body.failed = true
				return ErrUnreachable
			}
			if decision == 0 {
				return ErrUnreachable
			}
			return nil
		}
		s.serve(context.Background(), grant, cmd, body, reply)
		return
	}

	// Only the workspace owner may read committed inputs or publish
	// outputs. Neither method is reachable through the channel parser.
	if (req.Op == pipeInput && words[0] != "get") || (req.Op == pipePublish && words[0] != "put") {
		write(ErrBadRequest, nil)
		return
	}
	name, code := decodeName(words[1])
	if code != "" {
		write(code, nil)
		return
	}
	if req.Op == pipeInput {
		data, err := s.Input(name)
		write(err, data)
		return
	}
	if !validDigest(words[3]) {
		write(ErrBadHash, nil)
		return
	}
	payload := make([]byte, req.Size)
	if _, err := io.ReadFull(body, payload); err != nil {
		write(ErrBadSize, nil)
		return
	}
	if digest(payload) != words[3] {
		write(ErrBadHash, nil)
		return
	}
	write(s.Publish(name, payload), nil)
}

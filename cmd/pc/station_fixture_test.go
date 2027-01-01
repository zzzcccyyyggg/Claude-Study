package main

import (
	"encoding/json"
	"errors"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	"wscompute/proto"
)

// A client may send many commands on its pipe. A second pipe is a station
// change, not another transport for the first station. The recorded paths
// are labels only; the fixture never dials an operating system socket.
type pcFixture struct {
	t       *testing.T
	replies []proto.Msg
	mu      sync.Mutex
	wg      sync.WaitGroup
	calls   []map[string]any
	paths   []string
}

func (f *pcFixture) dial(name string) (*client, error) {
	f.paths = append(f.paths, name)
	a, b := net.Pipe()
	_ = a.SetDeadline(time.Now().Add(5 * time.Second))
	_ = b.SetDeadline(time.Now().Add(5 * time.Second))
	f.wg.Add(1)
	go func() {
		defer f.wg.Done()
		defer b.Close()
		for id := uint64(1); ; id++ {
			m, err := proto.ReadMsg(b)
			if err != nil {
				if !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrClosedPipe) {
					f.t.Errorf("synthetic station read: %v", err)
				}
				return
			}
			if m.ID != id {
				f.t.Errorf("request %d on %q, expected id %d", m.ID, name, id)
				return
			}
			call := map[string]any{"t": m.T, "path": name}
			if m.Body != nil {
				call["body"] = json.RawMessage(m.Body)
			}
			f.mu.Lock()
			index := len(f.calls)
			f.calls = append(f.calls, call)
			f.mu.Unlock()
			if index >= len(f.replies) {
				f.t.Errorf("unexpected request %d to %q: %s", index, name, m.T)
				return
			}
			reply := f.replies[index]
			if reply.T == "disconnect" {
				return
			}
			if reply.ID == 0 {
				reply.ID = m.ID
			}
			if err := proto.WriteMsg(b, reply); err != nil {
				f.t.Errorf("synthetic station write: %v", err)
				return
			}
		}
	}()
	return &client{conn: a, route: name}, nil
}

func (f *pcFixture) verify() []map[string]any {
	f.wg.Wait()
	if len(f.calls) != len(f.replies) {
		f.t.Errorf("got %d requests, expected %d", len(f.calls), len(f.replies))
	}
	return append([]map[string]any{}, f.calls...)
}

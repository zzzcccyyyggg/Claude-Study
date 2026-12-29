// The recovered handlers can only be started in explicit offline mode.
// Use either stdin or an explicit local Unix control socket in the guest.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"wscompute/gate"
	"wscompute/internal/localpair"
	"wscompute/proto"
)

func serve(r io.Reader, w io.Writer, s *gate.Replay) error {
	for {
		req, err := proto.ReadMsg(r)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		resp, err := s.Handle(req)
		if err != nil {
			return err
		}
		if err = proto.WriteMsg(w, resp); err != nil {
			return err
		}
	}
}

func run() error {
	args := os.Args
	var policy string
	if len(args) == 9 && args[7] == "-policy" && args[8] != "" {
		policy = args[8]
		args = args[:7]
	}
	if (len(args) != 3 && len(args) != 5 && len(args) != 7) || args[1] != "-replay" || (len(args) >= 5 && args[3] != "-local-fd") || (len(args) == 7 && args[5] != "-listen") {
		return errors.New("usage: compute-gate -replay fixture.json [-local-fd N [-listen UNIX_PATH [-policy POLICY_JSON]]]")
	}
	data, err := os.ReadFile(args[2])
	if err != nil {
		return err
	}
	var state gate.Replay
	if err = json.Unmarshal(data, &state); err != nil {
		return err
	}
	stream := stdio{in: os.Stdin, out: os.Stdout}
	if len(args) >= 5 {
		c, err := localpair.FromFD(args[4])
		if err != nil {
			return err
		}
		if err = state.AttachLocal(c); err != nil {
			return err
		}
		defer state.Close()
	}
	if len(args) == 7 {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go func() { _, _ = io.Copy(io.Discard, os.Stdin); cancel() }()
		encoder := json.NewEncoder(os.Stdout)
		var mu sync.Mutex
		return state.ServeLocalPolicy(ctx, args[6], policy, func(t gate.Traffic) {
			mu.Lock()
			defer mu.Unlock()
			if encoder.Encode(t) != nil {
				cancel()
			}
		})
	}
	return serve(stream.in, stream.out, &state)
}
func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

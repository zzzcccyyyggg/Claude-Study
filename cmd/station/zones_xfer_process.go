package main

import (
	"os"
	"os/exec"
	"os/signal"
	"time"

	"wscompute/xfer"
)

// One fixed child per live allocation. No user-selectable binary, path,
// process arguments, or socket are part of the transfer protocol.
func (z *zoneSession) openXfer(now func() time.Time) (*xfer.Server, error) {
	if z.zoneRoute == nil {
		return nil, xfer.ErrUnavailable
	}
	if z.xferWorker == nil {
		worker, _, err := startXferProcess()
		if err != nil {
			return nil, err
		}
		z.xferWorker = worker
	}
	// An unexpected exit invalidates every namespace. Do not substitute
	// an empty receiver for a store whose prior uploads were acknowledged.
	return z.xferWorker.Open(now)
}

func xferWorker() error {
	// Let the controller handle console interrupts. Pipe EOF releases
	// the receiver's temporary directories even if the parent exits.
	signal.Ignore(os.Interrupt)
	for _, fd := range []*os.File{os.Stdin, os.Stdout} {
		info, err := fd.Stat()
		if err != nil || info.Mode()&os.ModeNamedPipe == 0 {
			return xfer.ErrUnavailable
		}
	}
	return xfer.ServePipeWorker(os.Stdin, os.Stdout)
}

type zoneXferPipe struct {
	in, out *os.File
	process *os.Process
	done    chan struct{}
	err     error
}

func (p *zoneXferPipe) Read(data []byte) (int, error)  { return p.out.Read(data) }
func (p *zoneXferPipe) Write(data []byte) (int, error) { return p.in.Write(data) }

func startXferProcess() (*xfer.PipeWorker, *os.Process, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, nil, xfer.ErrUnavailable
	}
	cmd := exec.Command(exe, "-offline-xfer-worker")
	cmd.Env = workerEnvironment()
	for _, key := range []string{"TEMP", "TMP", "TMPDIR"} {
		if dir := os.Getenv(key); dir != "" {
			cmd.Env = append(cmd.Env, key+"="+dir)
		}
	}
	childIn, in, err := os.Pipe()
	if err != nil {
		return nil, nil, xfer.ErrUnavailable
	}
	defer childIn.Close()
	out, childOut, err := os.Pipe()
	if err != nil {
		in.Close()
		return nil, nil, xfer.ErrUnavailable
	}
	defer childOut.Close()
	cmd.Stdin, cmd.Stdout = childIn, childOut
	if cmd.Start() != nil {
		in.Close()
		out.Close()
		return nil, nil, xfer.ErrUnavailable
	}
	link := &zoneXferPipe{in: in, out: out, process: cmd.Process, done: make(chan struct{})}
	worker := xfer.NewPipeWorker(link)
	go func() {
		if cmd.Wait() != nil {
			link.err = xfer.ErrUnreachable
		}
		close(link.done)
		_ = worker.Close()
	}()
	return worker, cmd.Process, nil
}

// Closing the input signals EOF, allowing the child to remove every
// remaining private tree. A failed child can never block host shutdown.
func (p *zoneXferPipe) Close() error {
	timer := time.AfterFunc(5*time.Second, func() { _ = p.process.Kill() })
	defer timer.Stop()
	p.in.Close()
	p.out.Close()
	<-p.done
	return p.err
}

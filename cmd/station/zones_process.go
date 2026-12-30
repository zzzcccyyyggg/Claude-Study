package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"time"

	"wscompute/proto"
	"wscompute/station"
)

// Only the public offline launchers enable process-backed workers. A JSON
// request cannot choose a program, its working directory, or its arguments.
type stationProcesses struct{}

func (z *zoneSession) openStation() (*localSlot, error) {
	if !z.processes {
		return openSlotMode(z.tools, z.vmEnabled)
	}
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	args := []string{"-offline-station-worker"}
	if z.vmEnabled {
		args[0] = "-offline-vm-station-worker"
	} else if z.tools.tableOnly {
		args = append(args, "-table-tools", z.tools.dir)
	} else if z.tools.dir != "" {
		args = append(args, z.tools.dir)
	}
	// Isolate every station in its own parent-owned temporary directory.
	// A killed child cannot run the defers in stationWorkerMode.
	scratch, err := os.MkdirTemp("", "zones-slot-worker-")
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(exe, args...)
	cmd.Env = append(cmd.Environ(), "TEMP="+scratch, "TMP="+scratch, "TMPDIR="+scratch)
	s, err := startStationProcessMode(cmd, z.vmEnabled, scratch)
	if err != nil {
		_ = removeWorkerScratch(scratch)
	}
	return s, err
}

// Only called with private directories created above or by the supervisor.
// On Windows an exiting file worker may briefly still have a file open.
func removeWorkerScratch(dir string) error {
	if dir == "" {
		return nil
	}
	until := time.Now().Add(3 * time.Second)
	for {
		err := os.RemoveAll(dir)
		if err == nil || time.Now().After(until) {
			return err
		}
		time.Sleep(30 * time.Millisecond)
	}
}

// Keep the existing framed station protocol on stdin/stdout. The separate
// observation pipe acknowledges only a region actually applied by the worker.
func stationWorker(tools string) error { return stationWorkerMode(stationToolset{dir: tools}, false) }
func stationWorkerMode(tools stationToolset, vm bool) error {
	for _, f := range []*os.File{os.Stdin, os.Stdout, os.Stderr} {
		info, e := f.Stat()
		if e != nil || info.Mode()&os.ModeNamedPipe == 0 {
			return errors.New("worker requires dedicated pipes")
		}
	}
	f, cleanup, e := openStationFolder(tools)
	if e != nil {
		return e
	}
	defer cleanup()
	conn := pipeLink(os.Stdin, os.Stdout)
	defer conn.Close()
	seen := make(chan proto.WorkspaceRegion, 1)
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		out := json.NewEncoder(os.Stderr)
		for v := range seen {
			if out.Encode(v) != nil {
				conn.Close()
				return
			}
		}
	}()
	var guest *nativeLink
	if vm {
		var finish func()
		guest, finish, e = openZoneVMGuest()
		if e != nil {
			close(seen)
			<-finished
			return e
		}
		defer finish()
	}
	e = serveObserved(conn, f, guest, seen)
	close(seen)
	<-finished
	if errors.Is(e, io.EOF) || errors.Is(e, io.ErrClosedPipe) || errors.Is(e, net.ErrClosed) {
		return nil
	}
	return e
}

// The parent owns the write end. Closing it also gives the worker EOF
// when this host exits without going through a graceful shutdown.
func startStationProcess(cmd *exec.Cmd) (*localSlot, error) {
	return startStationProcessMode(cmd, false, "")
}
func startStationProcessMode(cmd *exec.Cmd, vm bool, scratch string) (*localSlot, error) {
	childIn, send, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	recv, childOut, err := os.Pipe()
	if err != nil {
		childIn.Close()
		send.Close()
		return nil, err
	}
	notices, childNotice, err := os.Pipe()
	if err != nil {
		childOut.Close()
		childIn.Close()
		send.Close()
		recv.Close()
		return nil, err
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = childIn, childOut, childNotice
	err = cmd.Start()
	childIn.Close()
	childOut.Close()
	childNotice.Close()
	if err != nil {
		send.Close()
		recv.Close()
		notices.Close()
		return nil, err
	}
	s := newSlot()
	if vm {
		s.enableVMFiles()
	}
	s.worker = cmd.Process
	s.cleanup = func() { send.Close(); recv.Close(); notices.Close() }
	conn := pipeLink(recv, send)
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		scan := bufio.NewScanner(notices)
		scan.Buffer(make([]byte, 512), 1024)
		for scan.Scan() {
			var v proto.WorkspaceRegion
			if station.DecodeStrict(scan.Bytes(), &v) != nil || !v.Valid() {
				conn.Close()
				return
			}
			select {
			case s.observed <- v:
			default:
				conn.Close()
				return
			}
		}
	}()
	go func() {
		e := cmd.Wait()
		// An unexpected exit must also wake any pending gate calls.
		conn.Close()
		<-drained
		s.done <- errors.Join(e, removeWorkerScratch(scratch))
	}()
	if e := s.gateway.AttachLocal(conn); e != nil {
		s.close()
		return nil, e
	}
	return s, nil
}

func (s *localSlot) close() {
	if s.proxy != nil {
		_, _ = s.remote(stationCall{Op: "close"}, nil)
		return
	}
	s.gateway.Close()
	if s.worker != nil {
		s.cleanup()
		select {
		case <-s.done:
		case <-time.After(5 * time.Second):
			_ = s.worker.Kill()
			<-s.done
		}
	} else {
		<-s.done
		s.cleanup()
	}
	for id := range s.receivers {
		s.clearReceiver(id)
	}
	clear(s.checks)
}

func (s *localSlot) disconnected() bool {
	return (s.worker != nil || s.proxy != nil) && !s.liveStatus().Online
}

func (z *zoneSession) stationInUse(slot int) bool {
	for _, t := range z.turns {
		if t.job != nil && t.stationSlot == slot {
			return true
		}
	}
	return false
}

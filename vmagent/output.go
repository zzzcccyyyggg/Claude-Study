package vmagent

import (
	"context"
	"errors"
	"os"
	"time"
	"wscompute/vmproto"
)

// OutputHistory is shared by recorded fixtures and the fixed offline workers.
type OutputHistory struct {
	agent Agent
	dir   string
}

func NewOutputHistory(parent string) (*OutputHistory, error) {
	dir, err := os.MkdirTemp(parent, "output-")
	if err != nil {
		return nil, err
	}
	return &OutputHistory{dir: dir, agent: Agent{execs: make(map[string]*execution)}}, nil
}
func (h *OutputHistory) Close() error {
	h.agent.mu.Lock()
	defer h.agent.mu.Unlock()
	for _, job := range h.agent.execs {
		job.log.Remove()
	}
	return os.Remove(h.dir)
}
func (h *OutputHistory) Start(id string, segmentBytes int64) error {
	a := &h.agent
	a.mu.Lock()
	defer a.mu.Unlock()
	if _, ok := a.execs[id]; ok {
		return errors.New("duplicate job")
	}
	l, err := newOutLog(h.dir, id, segmentBytes)
	if err != nil {
		return err
	}
	a.execs[id] = &execution{id: id, log: l, start: time.Now(), changed: make(chan struct{})}
	return nil
}
func (j *execution) bump() { close(j.changed); j.changed = make(chan struct{}) }
func (h *OutputHistory) discard(id string) {
	a := &h.agent
	a.mu.Lock()
	defer a.mu.Unlock()
	if j := a.execs[id]; j != nil {
		delete(a.execs, id)
		j.log.Remove()
	}
}
func (a *Agent) get(id string) (*execution, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	j := a.execs[id]
	if j == nil || j.log == nil {
		return nil, &vmproto.Error{Code: "not_found", Msg: "no such command"}
	}
	return j, nil
}
func (h *OutputHistory) Append(id string, data []byte) error {
	j, err := h.agent.get(id)
	if err != nil {
		return err
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.exit != nil {
		return errors.New("job finished")
	}
	n, err := j.log.Write(data)
	if n > 0 {
		j.bump()
	}
	return err
}
func (h *OutputHistory) Finish(exit vmproto.ExecExit) error {
	j, err := h.agent.get(exit.ID)
	if err != nil {
		return err
	}
	j.mu.Lock()
	if j.exit != nil {
		j.mu.Unlock()
		return errors.New("job finished")
	}
	j.log.Finish()
	j.exit = &exit
	j.bump()
	j.mu.Unlock()
	h.agent.finish(exit.ID)
	return nil
}
func (a *Agent) finish(id string) {
	a.mu.Lock()
	a.finished = append(a.finished, id)
	if len(a.finished) > 64 {
		key := a.finished[0]
		a.finished = a.finished[1:]
		if old := a.execs[key]; old != nil {
			delete(a.execs, key)
			old.log.Remove()
		}
	}
	a.mu.Unlock()
}
func (h *OutputHistory) Read(ctx context.Context, q vmproto.ExecRead) (vmproto.ExecOutput, error) {
	if err := q.Validate(); err != nil {
		return vmproto.ExecOutput{}, err
	}
	return h.agent.execRead(ctx, q)
}
func (a *Agent) execRead(ctx context.Context, q vmproto.ExecRead) (vmproto.ExecOutput, error) {
	j, err := a.get(q.ID)
	if err != nil {
		return vmproto.ExecOutput{}, err
	}
	limit := q.Max
	if limit == 0 {
		limit = vmproto.MaxRead
	}
	timer := time.NewTimer(time.Duration(q.WaitMs) * time.Millisecond)
	defer timer.Stop()
	for {
		j.mu.Lock()
		exit, changed, end := j.exit, j.changed, j.log.End()
		j.mu.Unlock()
		if q.Offset < end || exit != nil || q.WaitMs == 0 {
			break
		}
		select {
		case <-ctx.Done():
			return vmproto.ExecOutput{}, ctx.Err()
		case <-timer.C:
			q.WaitMs = 0
		case <-changed:
		}
	}
	j.mu.Lock()
	exit := j.exit
	j.mu.Unlock()
	start, data, err := j.log.ReadAt(q.Offset, limit)
	if err != nil {
		return vmproto.ExecOutput{}, &vmproto.Error{Code: "internal", Msg: "read log: " + err.Error()}
	}
	out := vmproto.ExecOutput{Offset: start, Data: data, Next: start + int64(len(data))}
	if exit != nil && out.Next >= j.log.End() {
		copy := *exit
		out.Done = true
		out.Exit = &copy
	}
	return out, nil
}

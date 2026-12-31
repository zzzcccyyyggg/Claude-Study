package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"sync"
	"time"
	"wscompute/pcagent"
	"wscompute/proto"
)

const (
	pcAgentPath       = "/usr/local/bin/pc-agent"
	vmConnectTimeout  = 70 * time.Second
	vmConnectInterval = 500 * time.Millisecond
)

var (
	errVMConnectSocket = errors.New("pc vm connect 只接受已安装的 gate.sock")
	errVMConnectRoot   = errors.New("pc vm connect 不能由 root 运行")
	errVMConnectWait   = errors.New("等待算力站虚拟机连接超时")
)

// vmAgentProcess is deliberately smaller than os.Process. Tests can model a
// background pc-agent without starting a process, while production leaves the
// resident agent running after the stream becomes ready.
type vmAgentProcess interface {
	Poll() *int
}

type vmConnectDeps struct {
	launch func(string) (vmAgentProcess, error)
	status func(string) (bool, error)
	now    func() time.Time
	sleep  func(time.Duration)
}

var defaultVMConnectDeps = vmConnectDeps{
	launch: launchPcAgent,
	status: vmStreamConnected,
	now:    time.Now,
	sleep:  time.Sleep,
}

var currentVMConnectDeps = defaultVMConnectDeps

func validVMConnectSocket(name string) bool {
	return path.IsAbs(name) && path.Clean(name) == name && pcagent.ValidGateSocketRoute(name)
}

func sanitizedPcAgentEnv() []string {
	env := []string{"PATH=/usr/bin:/bin"}
	if home, err := os.UserHomeDir(); err == nil && filepath.IsAbs(home) {
		env = append(env, "HOME="+home)
	}
	if cache := os.Getenv("XDG_CACHE_HOME"); filepath.IsAbs(cache) {
		env = append(env, "XDG_CACHE_HOME="+cache)
	}
	return env
}

func pcAgentCommand(socket string) *exec.Cmd {
	cmd := exec.Command(pcAgentPath, "--socket", socket)
	cmd.Dir = string(filepath.Separator)
	cmd.Env = sanitizedPcAgentEnv()
	cmd.Stdin = nil
	cmd.Stdout = nil
	cmd.Stderr = nil
	configurePcAgentCommand(cmd)
	return cmd
}

type runningPcAgent struct {
	done chan int
	mu   sync.Mutex
	code *int
}

func (p *runningPcAgent) Poll() *int {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.code != nil {
		return p.code
	}
	select {
	case code := <-p.done:
		p.code = new(int)
		*p.code = code
		return p.code
	default:
		return nil
	}
}

func launchPcAgent(socket string) (vmAgentProcess, error) {
	if vmConnectRunningAsRoot() {
		return nil, errVMConnectRoot
	}
	if !validVMConnectSocket(socket) {
		return nil, errVMConnectSocket
	}
	cmd := pcAgentCommand(socket)
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	p := &runningPcAgent{done: make(chan int, 1)}
	go func() {
		err := cmd.Wait()
		code := 0
		if err != nil {
			if exit, ok := err.(*exec.ExitError); ok {
				code = exit.ExitCode()
			} else {
				code = 1
			}
		}
		p.done <- code
	}()
	return p, nil
}

func vmStreamConnected(socket string) (bool, error) {
	c, err := connect(socket)
	if err != nil {
		return false, err
	}
	defer c.close()
	var st proto.PcStatus
	if err := c.call("status", struct{}{}, &st); err != nil {
		return false, err
	}
	return validateVMConnectStatus(st)
}

func validateVMConnectStatus(st proto.PcStatus) (bool, error) {
	if !st.Online {
		return false, errors.New("算力站不在线")
	}
	if st.Paused {
		return false, errors.New("算力站已暂停")
	}
	if !slices.Contains(st.Effective, "native") {
		return false, errors.New("当前算力站未开放原生能力")
	}
	if !st.StreamSupported {
		return false, errors.New("当前算力站版本不支持虚拟机连接")
	}
	if st.VMState != "running" && !slices.Contains([]string{"off", "error", "starting", "configuring"}, st.VMState) {
		return false, errors.New("虚拟机状态不允许建立 Linux 连接")
	}
	return st.StreamConnected, nil
}

func runVMConnect() error {
	deps := currentVMConnectDeps
	if deps.launch == nil || deps.status == nil || deps.now == nil || deps.sleep == nil {
		return errors.New("pc vm connect 依赖未配置")
	}
	socket := socketPath()
	if !validVMConnectSocket(socket) {
		return errVMConnectSocket
	}
	ready, err := deps.status(socket)
	if err != nil {
		return err
	}
	if ready {
		return nil
	}
	child, err := deps.launch(socket)
	if err != nil {
		return fmt.Errorf("无法启动 pc-agent：%w", err)
	}
	deadline := deps.now().Add(vmConnectTimeout)
	for {
		ready, statusErr := deps.status(socket)
		if statusErr != nil {
			return statusErr
		}
		if ready {
			return nil
		}
		if code := child.Poll(); code != nil && *code != 4 {
			return fmt.Errorf("pc-agent 未能连接到算力站（退出码 %d）", *code)
		}
		now := deps.now()
		if !now.Before(deadline) {
			return errVMConnectWait
		}
		wait := vmConnectInterval
		if left := deadline.Sub(now); left < wait {
			wait = left
		}
		deps.sleep(wait)
	}
}

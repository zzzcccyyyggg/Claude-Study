// Local workspace session lifecycle. The replay refuses external data streams.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"wscompute/pcagent"
)

func pidName(socket string) string { return pcagent.PIDName(socket) }

// The PID file is a local coordination primitive. Keep every existing
// ancestor either owned by this account or a non-writable system directory so
// another account cannot replace the parent between MkdirAll and OpenFile.
func validatePIDParent(name string) error {
	dir := filepath.Dir(name)
	uid := uint32(os.Getuid())
	for {
		st, err := os.Lstat(dir)
		if err != nil {
			return err
		}
		sys, ok := st.Sys().(*syscall.Stat_t)
		if !ok || !st.IsDir() || (sys.Uid != uid && st.Mode().Perm()&0022 != 0 && st.Mode()&os.ModeSticky == 0) {
			return pcagent.ErrRefused
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return nil
		}
		dir = parent
	}
}

// Never replace a different user file with a PID. Existing PID files must be
// private, single-link, ordinary files containing only a previous number.
func lockPID(name string) (func(), error) {
	if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
		return nil, err
	}
	if err := validatePIDParent(name); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(name, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0600)
	if err != nil {
		return nil, err
	}
	keep := false
	defer func() {
		if !keep {
			f.Close()
		}
	}()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	sys := st.Sys().(*syscall.Stat_t)
	if !st.Mode().IsRegular() || st.Mode().Perm()&0077 != 0 || int(sys.Uid) != os.Getuid() || sys.Nlink != 1 || st.Size() > 32 {
		return nil, pcagent.ErrRefused
	}
	if err = syscall.Flock(int(f.Fd()), syscall.LOCK_NB|syscall.LOCK_EX); err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, pcagent.ErrLocked
		}
		return nil, err
	}
	if st.Size() > 0 {
		b := make([]byte, st.Size())
		if _, err = f.ReadAt(b, 0); err != nil {
			return nil, err
		}
		if _, err = strconv.ParseUint(strings.TrimSpace(string(b)), 10, 32); err != nil {
			return nil, pcagent.ErrRefused
		}
	}
	value := []byte(strconv.Itoa(os.Getpid()) + "\n")
	if _, err = f.WriteAt(value, 0); err != nil {
		return nil, err
	}
	if err = f.Truncate(int64(len(value))); err != nil {
		return nil, err
	}
	keep = true
	return func() { f.Close() }, nil
}
func run() int {
	socket := flag.String("socket", "/run/compute/gate.sock", "本工作区的网关套接字")
	pid := flag.String("pid-file", "", "本用户的后台锁文件，默认 ~/.cache/pc/pc-agent.pid（2、3 号算力站是 pc-agent-2.pid……）")
	keep := flag.Bool("keep", false, "常驻：这一套每台配对的算力站在线时都保持虚拟机流连接，不因空闲退出（wsNN-pcagent.service 用）")
	identity := flag.String("identity-file", "", "可选的本地部署身份清单，只校验本地文件和 gate 路由，不建立额外网络连接")
	flag.Parse()
	fail := func(code int, msg string) int { fmt.Fprintln(os.Stderr, msg); return code }
	if os.Geteuid() == 0 || flag.NArg() != 0 {
		return fail(2, "请以隔离区的普通账号运行 pc-agent")
	}
	if *keep && (*pid != "" || !filepath.IsAbs(*socket) || filepath.Base(*socket) != "gate.sock") {
		return fail(2, "常驻模式需要这一套的 gate.sock 绝对路径，按站号分别加锁")
	}
	gateUID := pcagent.GateUID
	if *identity != "" {
		manifest, err := pcagent.LoadDeploymentIdentity(*identity)
		if err != nil || manifest.ValidateForSocket(*socket, time.Now()) != nil {
			return fail(2, "部署身份清单与 gate 套接字不匹配")
		}
		// Keep discovers the three local slots.  A single manifest is bound to
		// one exact route, so refuse the other slots instead of silently using
		// an identity preflight for only the first socket.
		gateUID = func(name string) (uint32, error) {
			if manifest.ValidateForSocket(name, time.Now()) != nil {
				return 0, pcagent.ErrRefused
			}
			return pcagent.GateUID(name)
		}
	}
	cache, err := os.UserCacheDir()
	if err != nil && *pid == "" {
		return fail(1, "无法确定本用户的缓存目录")
	}
	lock := func(sock string) (func(), error) {
		path := *pid
		if path == "" {
			path = filepath.Join(cache, "pc", pidName(sock))
		}
		return lockPID(path)
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if *keep {
		pcagent.Keep(ctx, *socket, gateUID, lock, pcagent.RunPersistent)
		return 0
	}
	release, err := lock(*socket)
	if errors.Is(err, pcagent.ErrLocked) {
		return 4
	}
	if err != nil {
		return fail(1, "无法锁定 pc-agent")
	}
	defer release()
	uid, err := gateUID(*socket)
	if err != nil || pcagent.Run(ctx, *socket, uid) != nil {
		return fail(1, "未能建立已授权的虚拟机流连接")
	}
	return 0
}
func main() { os.Exit(run()) }

package vmagent

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"wscompute/station"
	"wscompute/vmproto"
)

// OfflineWorker is the sole child entry point of the reconstruction. Its
// executable and operation set are fixed. It receives file data on stdin.
func OfflineWorker(mode string, in io.Reader, out io.Writer) int {
	var err error
	switch mode {
	case "success":
		return 0
	case "failure":
		return 1
	case "text", "text-missing":
		_, err = io.Copy(out, io.LimitReader(in, 512<<10))
		if err == nil && mode == "text-missing" {
			return 1
		}
	case "pause":
		b, e := io.ReadAll(io.LimitReader(in, 8))
		n, e2 := strconv.Atoi(string(b))
		if e != nil || e2 != nil || n < 0 || n > 30 {
			return 2
		}
		time.Sleep(time.Duration(n) * time.Second)
	case "digest", "count":
		sum := sha256.New()
		var sink io.Writer = io.Discard
		if mode == "digest" {
			sink = sum
		}
		var n int64
		n, err = io.Copy(sink, io.LimitReader(in, vmproto.MaxSyncFile+1))
		if err == nil && n > vmproto.MaxSyncFile {
			return 2
		}
		if err == nil {
			if mode == "digest" {
				_, err = fmt.Fprintf(out, "%x", sum.Sum(nil))
			} else {
				_, err = fmt.Fprint(out, n)
			}
		}
	default:
		return 2
	}
	if err != nil {
		return 1
	}
	return 0
}

type workerInput struct {
	mode   string
	input  io.Reader
	suffix string
	file   *os.File
}

func (p workerInput) close() {
	if p.file != nil {
		p.file.Close()
	}
}

func (d *DiskProjects) workerInput(q vmproto.ExecStart, setup vmproto.Setup) (workerInput, error) {
	deny := &vmproto.Error{Code: "unsupported", Msg: "离线验收仅支持固定的环境查询、文件校验、计数及生命周期测试"}
	if station.EnvironmentQuery(q.Argv) && (q.Dir == "" || q.Dir == recoveredDefaultHome) {
		return d.environmentInput(q, setup)
	}
	if len(q.Env) != 0 {
		return workerInput{}, deny
	}
	project := strings.TrimPrefix(q.Dir, "/home/dev/项目/")
	d.mu.Lock()
	defer d.mu.Unlock()
	var projectRoot *os.Root
	if q.Dir != "" && q.Dir != "/home/dev" {
		if project == q.Dir || !vmproto.ValidSyncProject(project) {
			return workerInput{}, deny
		}
		dir := filepath.Join(projectDir, project)
		info, err := d.root.Lstat(dir)
		if err != nil || !info.IsDir() {
			return workerInput{}, &vmproto.Error{Code: "start", Msg: "找不到同步项目"}
		}
		projectRoot, err = d.root.OpenRoot(dir)
		if err != nil {
			return workerInput{}, err
		}
		defer projectRoot.Close()
	}
	args := q.Argv
	request := workerInput{}
	switch {
	case len(args) == 1 && args[0] == "true":
		request.mode = "success"
	case len(args) == 1 && args[0] == "false":
		request.mode = "failure"
	case len(args) == 1 && args[0] == "pwd":
		dir := q.Dir
		if dir == "" {
			dir = "/home/dev"
		}
		request.mode = "text"
		request.input = strings.NewReader(dir + "\n")
	case len(args) > 0 && args[0] == "echo":
		request.mode = "text"
		request.input = strings.NewReader(strings.Join(args[1:], " ") + "\n")
	case len(args) == 2 && args[0] == "sleep":
		seconds, err := strconv.Atoi(args[1])
		if err != nil || seconds < 0 || seconds > 30 {
			return workerInput{}, deny
		}
		request.mode = "pause"
		request.input = strings.NewReader(strconv.Itoa(seconds))
	case len(args) == 2 && args[0] == "sha256sum" || len(args) == 3 && args[0] == "wc" && args[1] == "-c":
		if projectRoot == nil {
			return workerInput{}, deny
		}
		name := args[len(args)-1]
		if (entry{Path: name, Kind: "dir"}).Validate() != nil || strings.ContainsAny(name, "\\\r\n") {
			return workerInput{}, deny
		}
		local, err := filepath.Localize(name)
		if err != nil {
			return workerInput{}, deny
		}
		// Refuse symlinks at every level, including a substituted parent.
		for p := filepath.Dir(local); p != "."; p = filepath.Dir(p) {
			item, e := projectRoot.Lstat(p)
			if e != nil || !item.IsDir() {
				return workerInput{}, deny
			}
		}
		info, err := projectRoot.Lstat(local)
		if err != nil || !info.Mode().IsRegular() || info.Size() > vmproto.MaxSyncFile {
			return workerInput{}, deny
		}
		f, err := projectRoot.Open(local)
		if err != nil {
			return workerInput{}, err
		}
		actual, err := f.Stat()
		if err != nil || !os.SameFile(info, actual) {
			f.Close()
			return workerInput{}, errors.New("文件已变化")
		}
		request.file = f
		request.input = f
		if args[0] == "wc" {
			request.mode = "count"
			request.suffix = " " + name + "\n"
		} else {
			request.mode = "digest"
			request.suffix = "  " + name + "\n"
		}
	default:
		return workerInput{}, deny
	}
	return request, nil
}

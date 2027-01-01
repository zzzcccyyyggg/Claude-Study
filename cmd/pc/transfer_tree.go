package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"wscompute/station"
)

const transferTreeFiles = 10000

type treeEntry struct {
	name string
	size int64
}
type transferTree struct {
	files   []treeEntry
	skipped []string
	total   int64
}

func (tree *transferTree) add(name string, size int64) error {
	if len(tree.files) >= transferTreeFiles {
		return errors.New("文件夹里的文件超过 10000 个")
	}
	if size < 0 || size > pcMaxFile {
		return errors.New("文件长度无效")
	}
	tree.total += size
	tree.files = append(tree.files, treeEntry{name, size})
	return nil
}
func transferMember(name string) bool {
	return station.ValidSharedName(name) && !station.InternalLeaf(name) && !strings.HasSuffix(name, partialSuffix+".json")
}
func walkLocalTree(root string) (transferTree, error) {
	var out transferTree
	stack := []string{""}
	visited := 0
	for len(stack) > 0 {
		rel := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		dir, err := realDir(filepath.Join(root, filepath.FromSlash(rel)), false)
		if err != nil {
			return out, err
		}
		files, dirs, skipped, err := listLocalTreeDir(dir, rel)
		dir.Close()
		if err != nil {
			return out, err
		}
		visited += len(files) + len(dirs) + len(skipped)
		if visited > station.UsageLimit {
			return out, errors.New("目录项过多，请分批上传")
		}
		out.skipped = append(out.skipped, skipped...)
		for _, f := range files {
			if err := out.add(f.name, f.size); err != nil {
				return out, err
			}
		}
		// Sorted depth-first walk, files in the current directory first.
		for i := len(dirs) - 1; i >= 0; i-- {
			stack = append(stack, dirs[i])
		}
	}
	return out, nil
}

func listLocalTreeDir(root *os.Root, rel string) (files []treeEntry, dirs, skipped []string, err error) {
	f, err := root.Open(".")
	if err != nil {
		return nil, nil, nil, err
	}
	defer f.Close()
	for {
		entries, e := f.ReadDir(256)
		for _, entry := range entries {
			if len(files) > transferTreeFiles || len(dirs)+len(skipped) >= station.UsageLimit {
				return nil, nil, nil, errors.New("文件夹过大，请分批上传")
			}
			name := entry.Name()
			full := path.Join(rel, name)
			st, statErr := root.Lstat(name)
			_, bad := station.CleanRel(full)
			switch {
			case statErr != nil || !transferMember(name) || bad != nil || transferLink(st):
				skipped = append(skipped, full)
			case st.IsDir():
				dirs = append(dirs, full)
			case st.Mode().IsRegular():
				files = append(files, treeEntry{full, st.Size()})
			default:
				skipped = append(skipped, full)
			}
		}
		if e == io.EOF {
			break
		}
		if e != nil {
			return nil, nil, nil, e
		}
	}
	slices.Sort(dirs)
	slices.Sort(skipped)
	slices.SortFunc(files, func(a, b treeEntry) int { return strings.Compare(a.name, b.name) })
	return files, dirs, skipped, nil
}

func walkSharedTree(c *client, root string) (transferTree, error) {
	var out transferTree
	todo := []string{""}
	visited := 0
	for len(todo) > 0 {
		rel := todo[0]
		todo = todo[1:]
		remote := path.Join(root, rel)
		// Preserve the distinction the archived pc makes between explicit
		// zero bytes and a file without a usable size in a listing.
		var reply struct {
			Dir       bool   `json:"dir"`
			Path      string `json:"path"`
			Truncated bool   `json:"truncated"`
			Entries   []struct {
				Name  string `json:"name"`
				Dir   bool   `json:"dir"`
				Other bool   `json:"other"`
				Size  *int64 `json:"size"`
			} `json:"entries"`
		}
		if err := c.call("ls", station.PathReq{Path: remote}, &reply); err != nil {
			return out, err
		}
		if !reply.Dir || reply.Path != "" && reply.Path != remote {
			return out, errors.New("算力站回复的目录与请求不符")
		}
		if reply.Truncated || len(reply.Entries) > station.ListLimit {
			return out, errors.New("算力站目录未列全，请分批取子文件夹")
		}
		visited += len(reply.Entries)
		if visited > station.UsageLimit {
			return out, errors.New("目录项过多，请分批下载")
		}
		seen := map[string]bool{}
		for _, e := range reply.Entries {
			if e.Other || !transferMember(e.Name) || !e.Dir && (e.Size == nil || *e.Size < 0) {
				out.skipped = append(out.skipped, e.Name)
				continue
			}
			file := path.Join(rel, e.Name)
			if _, err := station.CleanRel(path.Join(root, file)); err != nil {
				return out, err
			}
			key := strings.ToLower(e.Name)
			if seen[key] {
				return out, errors.New("算力站列表存在重复名称")
			}
			seen[key] = true
			if e.Dir {
				todo = append(todo, file)
				continue
			}
			if err := out.add(file, *e.Size); err != nil {
				return out, err
			}
		}
	}
	return out, nil
}

type treeResult struct {
	Done    int   `json:"done"`
	Same    int   `json:"same"`
	Skipped int   `json:"skipped"`
	Kept    int   `json:"kept"`
	Failed  int   `json:"failed"`
	Bytes   int64 `json:"bytes"`
}

func transferDirectory(c *client, put bool, local, remote string, force, jsonOut bool, budget *getBudget) error {
	var tree transferTree
	var err error
	verb := "取到"
	if put {
		verb = "放好"
		tree, err = walkLocalTree(local)
	} else {
		absolute, e := filepath.Abs(local)
		if e != nil {
			return e
		}
		parent, e := realDir(filepath.Dir(absolute), false)
		if e != nil {
			return e
		}
		info, e := parent.Lstat(filepath.Base(absolute))
		parent.Close()
		if e == nil && (!info.IsDir() || transferLink(info)) {
			return errors.New("本地文件夹已被其他文件或链接占用")
		}
		if e != nil && !os.IsNotExist(e) {
			return e
		}
		tree, err = walkSharedTree(c, remote)
		if err == nil {
			err = budget.check(tree.total)
		}
	}
	if err != nil {
		return err
	}
	result := treeResult{Skipped: len(tree.skipped)}
	if !jsonOut {
		for _, skip := range tree.skipped {
			fmt.Printf("跳过 %s（链接、特殊文件或不支持的名字）\n", pcDisplay(skip, 160))
		}
	}
	var fatal error
	for _, item := range tree.files {
		target := filepath.Join(local, filepath.FromSlash(item.name))
		source, e := station.CleanRel(path.Join(remote, item.name))
		var rec fileReceipt
		if e == nil && put {
			rec, e = putSharedFile(c, target, source, force)
		} else if e == nil {
			var dir *os.Root
			dir, e = realDir(filepath.Dir(target), true)
			if e == nil {
				_, check := dir.Lstat(filepath.Base(target))
				dir.Close()
				if check == nil && !force {
					result.Kept++
					continue
				}
				if check != nil && !os.IsNotExist(check) {
					e = check
				}
			}
			if e == nil {
				rec, e = getSharedFile(c, source, target, force, budget)
			}
		}
		switch {
		case e != nil && transferOffline(e):
			fatal = e
		case e != nil:
			result.Failed++
			fmt.Fprintf(os.Stderr, "%s：%s\n", pcDisplay(item.name, 180), pcDisplay(e.Error(), 240))
		case rec.Same:
			result.Same++
		default:
			result.Done++
			result.Bytes += rec.Size
			if !jsonOut {
				if e = rec.output(false); e != nil {
					return e
				}
			}
		}
		if fatal != nil {
			break
		}
	}
	if jsonOut {
		if err := printJSON(result); err != nil {
			return err
		}
	} else {
		parts := []string{fmt.Sprintf("%s %d 个（%s）", verb, result.Done, transferSize(result.Bytes))}
		if result.Same > 0 {
			parts = append(parts, fmt.Sprintf("同样内容没有再传 %d 个", result.Same))
		}
		if result.Skipped > 0 {
			parts = append(parts, fmt.Sprintf("跳过 %d 个", result.Skipped))
		}
		if result.Kept > 0 {
			parts = append(parts, fmt.Sprintf("本地已经有的没覆盖 %d 个（要覆盖加 -f）", result.Kept))
		}
		if result.Failed > 0 {
			parts = append(parts, fmt.Sprintf("失败 %d 个", result.Failed))
		}
		fmt.Println("共：" + strings.Join(parts, "，") + "。")
	}
	if fatal != nil {
		return transferConnectionError(fatal)
	}
	if result.Failed > 0 {
		return reportedExit(1)
	}
	return nil
}

func transferOffline(e error) bool { return pcExitCode(e) == 3 || lostDataLane(e) }
func transferConnectionError(e error) error {
	if lostDataLane(e) {
		return fmt.Errorf("本地算力站不在线（%w）", e)
	}
	return e
}
func localDirectory(name string) bool {
	st, err := os.Lstat(name)
	return err == nil && st.IsDir() && !transferLink(st)
}
func directorySuffix(name string) bool {
	return strings.HasSuffix(name, "/") || strings.HasSuffix(name, string(filepath.Separator))
}

func runTransfer(c *client, args []string, jsonOut, put bool) error {
	opts, err := parseTransferOptions(args)
	n := len(opts.args)
	if put && (err != nil || n < 2 || opts.yes) {
		return errors.New("用法：pc put [-rf] 本地文件… 远端路径")
	}
	if !put && (err != nil || n < 1) {
		return errors.New("用法：pc get [-rf] [--yes] 远端路径… [本地路径]")
	}
	dest := ""
	sources := opts.args
	if n > 1 {
		dest = opts.args[n-1]
		sources = opts.args[:n-1]
	}
	many := len(sources) > 1
	if put && many {
		target, e := transferRemote(dest)
		if e != nil {
			return e
		}
		if target != "" && !strings.HasSuffix(dest, "/") {
			return errors.New("用法：多个来源必须放到以 / 结尾的远端文件夹")
		}
	}
	if !put && many && !localDirectory(dest) {
		if !directorySuffix(dest) {
			return errors.New("用法：多个来源需要指定本地文件夹")
		}
		return errors.New("这里没有指定的本地文件夹")
	}
	budget := newGetBudget(opts.yes)
	one := func(src string) error {
		local, remote := dest, src
		if put {
			local, remote = src, dest
		}
		raw := remote
		remote, e := transferRemote(remote)
		if e != nil {
			return e
		}
		if put {
			if remote == "" || strings.HasSuffix(raw, "/") {
				base := filepath.Base(filepath.Clean(local))
				if !transferMember(base) {
					return errors.New("本地文件名无法用作算力站路径")
				}
				remote, e = station.CleanRel(path.Join(remote, base))
				if e != nil {
					return e
				}
			}
		} else {
			if remote == "" {
				return errors.New("用法：请指定算力站文件名")
			}
			if n == 1 {
				local = path.Base(remote)
			} else if many || directorySuffix(local) || !opts.recursive && localDirectory(local) {
				local = filepath.Join(local, path.Base(remote))
			}
		}
		if opts.recursive {
			return transferDirectory(c, put, local, remote, opts.force, jsonOut, budget)
		}
		var receipt fileReceipt
		if put {
			receipt, e = putSharedFile(c, local, remote, opts.force)
		} else {
			receipt, e = getSharedFile(c, remote, local, opts.force, budget)
		}
		if e != nil {
			return e
		}
		return receipt.output(jsonOut)
	}
	code := 0
	for _, src := range sources {
		if err = one(src); err == nil {
			continue
		}
		if !many || transferOffline(err) {
			return transferConnectionError(err)
		}
		var reported reportedExit
		if !errors.As(err, &reported) {
			fmt.Fprintf(os.Stderr, "%s：%s\n", pcDisplay(src, 160), pcDisplay(err.Error(), 220))
		}
		code = max(code, pcExitCode(err))
	}
	if code != 0 {
		return reportedExit(code)
	}
	return nil
}

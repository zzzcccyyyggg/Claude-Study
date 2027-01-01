package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"strings"
	"time"

	"wscompute/station"
)

type folderPlan struct {
	kind             string
	names            []string
	recursive, force bool
}

// Parse every path before opening the first station connection. An invalid
// last operand must never cause an earlier item to be removed.
func parseFolderPlan(kind string, args []string) (folderPlan, error) {
	p := folderPlan{kind: kind}
	opt, err := parseFileOptions(args, kind == "rm")
	invalid := err != nil || opt.yes || kind != "rm" && (opt.force || opt.recursive)
	switch kind {
	case "rm":
		if invalid || len(opt.args) == 0 {
			return p, errors.New("用法：pc rm [-r] [-f] 路径…    （删文件夹要加 -r；-f：不在也不算错）")
		}
		p.recursive, p.force = opt.recursive, opt.force
	case "mv":
		if invalid || len(opt.args) != 2 {
			return p, errors.New("用法：pc mv 从 到    （目标已经存在时不覆盖；「到」以 / 结尾就是挪进那个文件夹）")
		}
	case "ls", "du":
		if invalid || len(opt.args) > 1 {
			return p, fmt.Errorf("用法：pc %s [路径] [--json]", kind)
		}
		if len(opt.args) == 0 {
			opt.args = []string{""}
		}
	default:
		return p, errors.New("不认识的文件命令")
	}
	for i, raw := range opt.args {
		name, e := transferRemote(raw)
		if e != nil {
			return p, e
		}
		if kind == "rm" && name == "" {
			return p, errors.New("不能删除算力站根目录")
		}
		if kind == "mv" {
			if i == 0 && name == "" {
				return p, errors.New("源路径无效")
			}
			if i == 1 && (name == "" || strings.HasSuffix(raw, "/")) {
				name = path.Join(name, path.Base(p.names[0]))
				if _, e = station.CleanRel(name); e != nil {
					return p, e
				}
			}
		}
		p.names = append(p.names, name)
	}
	return p, nil
}

func showFolder(s string) string {
	if s == "" {
		return "算力站文件夹"
	}
	return "「" + safeScriptText(s) + "」"
}

func (p folderPlan) run(c *client, jsonOut bool) error {
	name := p.names[0]
	switch p.kind {
	case "ls", "du":
		if jsonOut {
			var raw json.RawMessage
			if err := c.commandCall(p.kind, station.PathReq{Path: name}, &raw, "pc ls"); err != nil {
				return err
			}
			if len(raw) == 0 || raw[0] != '{' {
				return errors.New("本地算力站回复不对，稍后再试")
			}
			return printJSON(raw)
		}
		if p.kind == "ls" {
			reply, err := listFolder(c, name)
			if err != nil {
				return err
			}
			return printFolderList(reply, false)
		}
		reply, err := folderUsage(c, name)
		if err != nil {
			return err
		}
		return printFolderUsage(reply, false)
	case "mv":
		to := p.names[1]
		if err := moveFolder(c, name, to); err != nil {
			return err
		}
		if jsonOut {
			return printJSON(map[string]bool{"moved": true})
		}
		_, err := fmt.Fprintf(os.Stdout, "已挪好：%s → %s\n", showFolder(name), showFolder(to))
		return err
	case "rm":
		return p.remove(c, jsonOut)
	}
	return errors.New("不认识的文件命令")
}

func (p folderPlan) remove(c *client, jsonOut bool) error {
	failed := false
	for _, name := range p.names {
		reply, err := removeFolder(c, name, p.recursive, p.force)
		if err != nil {
			var remote *remoteError
			// An explicit refusal is scoped to this item. A broken connection
			// or ambiguous confirmation is not a reason to act on another item.
			if !errors.As(err, &remote) || remote.Code == "offline" || remote.Code == "timeout" {
				return err
			}
			if _, e := fmt.Fprintf(os.Stderr, "%s 没删：%s\n", showFolder(name), err); e != nil {
				return e
			}
			failed = true
			continue
		}
		if jsonOut {
			if len(p.names) == 1 {
				err = printJSON(reply)
			} else {
				err = printJSON(struct {
					Path string `json:"path"`
					station.RmReply
				}{name, reply})
			}
		} else if reply.Removed > 0 {
			extra := ""
			if reply.Removed > 1 {
				extra = fmt.Sprintf("（连同里面的 %d 项）", reply.Removed-1)
			}
			_, err = fmt.Fprintf(os.Stdout, "已删除 %s%s\n", showFolder(name), extra)
		}
		if err != nil {
			return err
		}
	}
	if failed {
		return reportedExit(1)
	}
	return nil
}

func listFolder(c *client, raw string) (station.LsReply, error) {
	p, err := station.CleanRel(raw)
	if err != nil {
		return station.LsReply{}, err
	}
	var wire struct {
		Path      string
		Dir       *bool
		Truncated bool
		Entries   []struct {
			Name       *string
			Size       int64
			Other, Dir bool
			Mtime      string
		}
	}
	if err = c.commandCall("ls", station.PathReq{Path: p}, &wire, "pc ls"); err != nil {
		return station.LsReply{}, err
	}
	if wire.Path != "" && wire.Path != p || len(wire.Entries) > station.ListLimit {
		return station.LsReply{}, errors.New("算力站目录回复不匹配")
	}
	out := station.LsReply{Path: p, Dir: wire.Dir == nil || *wire.Dir, Truncated: wire.Truncated, Entries: make([]station.Entry, 0, len(wire.Entries))}
	for _, e := range wire.Entries {
		name := "?"
		if e.Name != nil {
			name = *e.Name
		}
		at, _ := time.Parse(time.RFC3339Nano, e.Mtime)
		out.Entries = append(out.Entries, station.Entry{Name: name, Size: e.Size, Dir: e.Dir, Other: e.Other, MTime: at})
	}
	return out, nil
}

func folderUsage(c *client, raw string) (station.DuReply, error) {
	p, err := station.CleanRel(raw)
	if err != nil {
		return station.DuReply{}, err
	}
	var out station.DuReply
	if err = c.commandCall("du", station.PathReq{Path: p}, &out, "pc ls"); err != nil {
		return station.DuReply{}, err
	}
	if out.Path != "" && out.Path != p {
		return station.DuReply{}, errors.New("算力站统计路径不匹配")
	}
	out.Path = p
	return out, nil
}

func moveFolder(c *client, from, to string) error {
	from, err := station.CleanRel(from)
	if err != nil || from == "" {
		return errors.New("源路径无效")
	}
	to, err = station.CleanRel(to)
	if err != nil || to == "" {
		return errors.New("目标路径无效")
	}
	var out json.RawMessage
	if err = c.commandCall("mv", station.MoveReq{From: from, To: to}, &out, "pc ls"); err != nil {
		var remote *remoteError
		if errors.As(err, &remote) && remote.Code == "exists" {
			return fmt.Errorf("%w（要挪进这个文件夹，目标写成「%s/」）", err, safeScriptText(to))
		}
		return err
	}
	fields, clean := exactPCFields(out, "moved")
	if !clean || string(fields["moved"]) != "true" {
		return errors.New("移动未完成")
	}
	return nil
}

func removeFolder(c *client, raw string, recursive, force bool) (station.RmReply, error) {
	p, err := station.CleanRel(raw)
	if err != nil || p == "" {
		return station.RmReply{}, errors.New("不能删除算力站根目录")
	}
	var out json.RawMessage
	if err = c.commandCall("rm", station.PathReq{Path: p, Recursive: recursive}, &out, "pc ls"); err != nil {
		var remote *remoteError
		if force && errors.As(err, &remote) && remote.Code == "notfound" {
			return station.RmReply{}, nil
		}
		return station.RmReply{}, err
	}
	fields, clean := exactPCFields(out, "removed")
	var answer station.RmReply
	if !clean || json.Unmarshal(fields["removed"], &answer.Removed) != nil || answer.Removed < 1 {
		return station.RmReply{}, errors.New("删除回执无效")
	}
	return answer, nil
}

func printFolderList(out station.LsReply, jsonOut bool) error {
	if jsonOut {
		return printJSON(out)
	}
	if len(out.Entries) == 0 && out.Dir {
		if _, err := fmt.Fprintln(os.Stdout, "（空文件夹）"); err != nil {
			return err
		}
	}
	for _, e := range out.Entries {
		at := "????-??-?? ??:??"
		if !e.MTime.IsZero() {
			at = e.MTime.Local().Format("2006-01-02 15:04")
		}
		name, size := safeScriptText(e.Name), "-"
		switch {
		case e.Other:
			name += "  （链接或特殊文件，不处理）"
		case e.Dir:
			name += "/"
		default:
			size = transferSize(e.Size)
		}
		if _, err := fmt.Fprintf(os.Stdout, "%s  %10s  %s\n", at, size, name); err != nil {
			return err
		}
	}
	if out.Truncated {
		_, err := fmt.Fprintf(os.Stdout, "……只列出了前 %d 个（文件太多）\n", len(out.Entries))
		return err
	}
	return nil
}

func printFolderUsage(out station.DuReply, jsonOut bool) error {
	if jsonOut {
		return printJSON(out)
	}
	if _, err := fmt.Fprintf(os.Stdout, "%s：%d 个文件，%d 个文件夹，共 %s（%d 字节）\n", showFolder(out.Path), out.Files, out.Dirs, transferSize(out.Bytes), out.Bytes); err != nil {
		return err
	}
	if out.Truncated {
		_, err := fmt.Fprintln(os.Stdout, "（文件太多或统计太久，只统计了一部分）")
		return err
	}
	return nil
}

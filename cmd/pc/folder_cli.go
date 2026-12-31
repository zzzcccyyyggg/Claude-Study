package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"wscompute/station"
)

func folderPath(raw string) (string, error) {
	if strings.HasPrefix(raw, "-") {
		return "", errors.New("算力站路径无效")
	}
	p, err := station.CleanRel(raw)
	if err != nil {
		return "", errors.New("算力站路径无效")
	}
	return p, nil
}

func listFolder(c *client, raw string) (station.LsReply, error) {
	p, err := folderPath(raw)
	if err != nil {
		return station.LsReply{}, err
	}
	var out station.LsReply
	if err = c.call("ls", station.PathReq{Path: p}, &out); err != nil {
		return station.LsReply{}, err
	}
	return out, nil
}

func folderUsage(c *client, raw string) (station.DuReply, error) {
	p, err := folderPath(raw)
	if err != nil {
		return station.DuReply{}, err
	}
	var out station.DuReply
	if err = c.call("du", station.PathReq{Path: p}, &out); err != nil {
		return station.DuReply{}, err
	}
	return out, nil
}

func moveFolder(c *client, from, to string) error {
	from, err := folderPath(from)
	if err != nil || from == "" {
		return errors.New("源路径无效")
	}
	to, err = folderPath(to)
	if err != nil || to == "" {
		return errors.New("目标路径无效")
	}
	var out struct {
		Moved bool `json:"moved"`
	}
	if err = c.call("mv", station.MoveReq{From: from, To: to}, &out); err != nil {
		return err
	}
	if !out.Moved {
		return errors.New("移动未完成")
	}
	return nil
}

func removeFolder(c *client, raw string, recursive, force bool) (station.RmReply, error) {
	p, err := folderPath(raw)
	if err != nil || p == "" {
		return station.RmReply{}, errors.New("不能删除算力站根目录")
	}
	var out station.RmReply
	if err = c.call("rm", station.PathReq{Path: p, Recursive: recursive}, &out); err != nil {
		var remote *remoteError
		if force && errors.As(err, &remote) && remote.Code == "notfound" {
			return out, nil
		}
		return station.RmReply{}, err
	}
	return out, nil
}

func printFolderList(out station.LsReply, jsonOut bool) error {
	if jsonOut {
		return printJSON(out)
	}
	for _, e := range out.Entries {
		name := e.Name
		if e.Dir {
			name += "/"
		}
		if e.Other {
			name += "\t特殊"
		} else if !e.Dir {
			name += fmt.Sprintf("\t%d", e.Size)
		}
		if _, err := fmt.Fprintln(os.Stdout, name); err != nil {
			return err
		}
	}
	return nil
}

func printFolderUsage(out station.DuReply, jsonOut bool) error {
	if jsonOut {
		return printJSON(out)
	}
	_, err := fmt.Fprintf(os.Stdout, "%s\t%d files\t%d dirs\t%d bytes\n", out.Path, out.Files, out.Dirs, out.Bytes)
	return err
}

func printJSON(v any) error {
	return json.NewEncoder(os.Stdout).Encode(v)
}

func folderArgs(args []string) (string, error) {
	if len(args) == 0 {
		return "", nil
	}
	if len(args) != 1 || strings.HasPrefix(args[0], "-") {
		return "", errors.New("路径参数无效")
	}
	return args[0], nil
}

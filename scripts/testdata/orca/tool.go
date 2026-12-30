package main

import (
	"encoding/json"
	"errors"
	"os"
	"regexp"
	"strconv"
	"strings"
)

const toolProfile = "zip-v1"

var (
	// The bridge has already normalized whitespace and punctuation.
	attachmentBase = regexp.MustCompile(`^[\p{L}\p{N}()_-][\p{L}\p{N}()._-]*$`)
	reservedBase   = regexp.MustCompile(`(?i)^(CON|PRN|AUX|NUL|(COM|LPT)[0-9¹²³])$`)
	zipResult      = regexp.MustCompile(`^ZIP打包已完成，生成 ([1-9][0-9]{0,7}) 字节的文件。\n(packed-[A-Za-z0-9_-]{1,64}\.zip)$`)
)

// Only one trailing path token is understood. Codex strips the leading
// '@' from a path mention, while Claude retains it. Never open this file.
func attachmentName(text string) string {
	const prefix = "data/transfer/in/"
	if strings.Count(text, prefix) != 1 {
		return ""
	}
	fields := strings.Fields(text)
	if len(fields) == 0 {
		return ""
	}
	last := strings.TrimPrefix(fields[len(fields)-1], "@")
	name, ok := strings.CutPrefix(last, prefix)
	if !ok || len(name) > 120 || strings.HasSuffix(name, ".") || !attachmentBase.MatchString(name) {
		return ""
	}
	stem, _, _ := strings.Cut(name, ".")
	if reservedBase.MatchString(stem) {
		return ""
	}
	return name
}

// One fixed synthetic behavior on the second submission of this pane.
// This peer never reads attachment bytes, runs a task, or chooses a station.
// The harness must validate the request against its authorized turn.
func (p *pane) requestArchive(root *os.Root, name string) error {
	if p.Count != 2 || name == "" {
		return nil
	}
	profile, err := read(root, "tool-profile", int64(len(toolProfile)))
	if err != nil || string(profile) != toolProfile {
		return nil
	}
	if _, err = root.Lstat("result-" + p.Handle + ".json"); !errors.Is(err, os.ErrNotExist) {
		return invalid
	}
	data, err := json.Marshal(object{
		"version": 1, "workspace": p.Workspace, "title": p.Title, "handle": p.Handle,
		"count": p.Count, "op": "archive", "file": name,
	})
	if err != nil {
		return err
	}
	key := "request-" + p.Handle + ".json"
	f, err := root.OpenFile(key, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		_ = root.Remove(key)
		return err
	}
	p.Archive = true
	return nil
}

func (p pane) resultReady(root *os.Root) bool {
	info, err := root.Lstat("result-" + p.Handle + ".json")
	return err == nil && info.Mode().IsRegular() && info.Size() > 0 && info.Size() <= 128<<10
}

// A station summary and one validated output basename are sufficient.
// The final chat answer is distinct from the task's raw result.
func archiveReply(text string) string {
	m := zipResult.FindStringSubmatch(text)
	if m == nil {
		return ""
	}
	size, err := strconv.Atoi(m[1])
	if err != nil || size > 20<<20 {
		return ""
	}
	return "已将附件打包为「" + m[2] + "」。"
}

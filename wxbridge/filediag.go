package wxbridge

import (
	"bytes"
	"image"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

const diagBytes = 30 << 20

// FileTarget is a synthetic clipboard observation. Files names refer only to
// the in-memory namespace file:///samples/<name>. No path is opened.
type FileTarget struct {
	Format string       `json:"format"`
	Data   []byte       `json:"data"`
	Files  []Attachment `json:"files,omitempty"`
}

type FileDiagCase struct {
	ID           string       `json:"id"`
	Pasted       []bool       `json:"pasted,omitempty"`
	Changed      bool         `json:"changed,omitempty"`
	DialogPasted bool         `json:"dialog_pasted,omitempty"`
	Menu         []string     `json:"menu,omitempty"`
	Bubble       []string     `json:"bubble,omitempty"`
	Targets      []FileTarget `json:"targets,omitempty"`
	Saved        []byte       `json:"saved,omitempty"`
	Downloaded   []byte       `json:"downloaded,omitempty"`
}

type FileDiagRequest struct {
	Only          string         `json:"only,omitempty"`
	Loopback      bool           `json:"loopback,omitempty"`
	PhoneChecked  bool           `json:"phone_checked,omitempty"`
	PhoneProblems string         `json:"phone_problems,omitempty"`
	Cases         []FileDiagCase `json:"cases,omitempty"`
	Before        []FileSnapshot `json:"before,omitempty"`
	After         []FileSnapshot `json:"after,omitempty"`
}

type FileAttempt struct {
	Method string `json:"method"`
	Pasted bool   `json:"pasted"`
}

type FileBubble struct {
	Lines       int      `json:"lines"`
	SizeText    bool     `json:"sizeText"`
	StemSeen    bool     `json:"stemSeen"`
	StatusWords []string `json:"statusWords"`
}

type FileDiagRow struct {
	FileSample
	Attempts      []FileAttempt `json:"attempts"`
	Pasted        bool          `json:"pasted"`
	SendMethod    string        `json:"sendMethod,omitempty"`
	Sent          bool          `json:"sent"`
	Verified      bool          `json:"verified"`
	Received      bool          `json:"received"`
	Method        string        `json:"method"`
	Exact         bool          `json:"exact"`
	DimsKept      *bool         `json:"dimsKept"`
	SavedExact    bool          `json:"savedExact"`
	SavedDimsKept bool          `json:"savedDimsKept"`
	Downloaded    bool          `json:"downloaded"`
	MenuWords     []string      `json:"menuWords"`
	Bubble        FileBubble    `json:"bubble"`
}

type FileDiagResult struct {
	Rows         []FileDiagRow  `json:"rows"`
	Missing      []string       `json:"missing"`
	Sent         int            `json:"sent"`
	Received     int            `json:"received"`
	Verified     int            `json:"verified"`
	NewFileCount int            `json:"newFileCount"`
	NewBytes     int            `json:"newBytes"`
	NewFiles     []FileCategory `json:"newFiles,omitempty"`
}

var (
	fileSizeText = regexp.MustCompile(`(?i)\p{Nd}+(\.\p{Nd}+)?[\s\p{Z}]?(kb|mb|gb|k|m|b)(?:[^\p{L}\p{N}_]|$)`)
	menuLabels   = map[string]string{
		"复制": "复制", "copy": "复制", "另存为": "另存为", "saveas": "另存为", "saveas...": "另存为",
		"转发": "转发", "forward": "转发", "收藏": "收藏", "favorite": "收藏", "favourite": "收藏",
		"引用": "引用", "quote": "引用", "多选": "多选", "multi-select": "多选", "select": "多选",
		"删除": "删除", "delete": "删除", "打开文件夹": "打开文件夹", "在文件夹中显示": "打开文件夹",
		"showinfolder": "打开文件夹", "openfolder": "打开文件夹",
		"下载": "下载", "download": "下载", "打开": "打开", "open": "打开", "翻译": "翻译", "translate": "翻译",
		"提醒": "提醒", "remind": "提醒", "搜一搜": "搜一搜", "search": "搜一搜", "撤回": "撤回", "recall": "撤回", "置顶": "置顶", "pin": "置顶",
	}
	fileStatus = []string{"未下载", "下载中", "已下载", "已过期", "已失效", "已取消", "发送中", "发送失败", "等待下载", "点击下载", "expired", "downloading", "download"}
)

func fileMenu(lines []string) []string {
	out := []string{}
	for _, l := range lines {
		word := strings.ReplaceAll(chatComparison(l), "…", "...")
		if name, ok := menuLabels[word]; ok && utf8.RuneCountInString(word) <= 12 && !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	return out
}

func fileBubble(lines []string, s FileSample) FileBubble {
	text := strings.Join(lines, " ")
	folded := chatComparison(text)
	stem := strings.TrimSuffix(s.Name, path.Ext(s.Name))
	b := FileBubble{Lines: len(lines), SizeText: fileSizeText.MatchString(text), StatusWords: []string{}, StemSeen: s.Kind == "file" && strings.Contains(folded, chatComparison(stem))}
	for _, w := range fileStatus {
		if strings.Contains(folded, w) {
			b.StatusWords = append(b.StatusWords, w)
		}
	}
	return b
}

// FileSampleTarget encodes the selected paste attempt without an OS clipboard.
func FileSampleTarget(s FileSample, method string) (FileTarget, error) {
	if !validLabel(s.Name) || strings.ContainsAny(s.Name, `/\`) || s.Name == "." || s.Name == ".." || s.Size != len(s.Data) || s.Size > diagBytes || sampleHash(s.Data) != s.SHA256 {
		return FileTarget{}, errSample
	}
	if s.Kind == "image" && method == "clip-image/png" {
		return FileTarget{Format: "image/png", Data: bytes.Clone(s.Data)}, nil
	}
	if s.Kind != "file" {
		return FileTarget{}, errSample
	}
	u := "file:///samples/" + url.PathEscape(s.Name)
	target := FileTarget{Files: []Attachment{{Name: s.Name, Data: bytes.Clone(s.Data)}}}
	switch method {
	case "clip-text/uri-list":
		target.Format = "text/uri-list"
		target.Data = []byte(u + "\r\n")
	case "clip-gnome-copied-files":
		target.Format = "x-special/gnome-copied-files"
		target.Data = []byte("copy\n" + u)
	default:
		return FileTarget{}, errSample
	}
	return target, nil
}

func matchTargetFiles(t FileTarget, s FileSample) bool {
	if t.Format != "text/uri-list" && t.Format != "x-special/gnome-copied-files" {
		return false
	}
	count := 0
	for line := range strings.SplitSeq(strings.ReplaceAll(string(t.Data), "\r", "\n"), "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "file://") {
			continue
		}
		count++
		if count > 3 {
			break
		}
		if !strings.HasPrefix(line, "file:///samples/") {
			continue
		}
		name, err := url.PathUnescape(strings.TrimPrefix(line, "file:///samples/"))
		if err != nil || !validLabel(name) || strings.ContainsAny(name, `/\`) || name == "." || name == ".." {
			continue
		}
		for _, f := range t.Files {
			if f.Name == name && bytes.Equal(f.Data, s.Data) {
				return true
			}
		}
	}
	return false
}

func sameDimensions(s FileSample, data []byte) *bool {
	if len(s.Dims) != 2 {
		return nil
	}
	config, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil
	}
	same := config.Width == s.Dims[0] && config.Height == s.Dims[1]
	return &same
}

func checkCopy(s FileSample, targets []FileTarget, r *FileDiagRow) {
	for _, t := range targets {
		switch t.Format {
		case "TARGETS", "TIMESTAMP", "MULTIPLE", "SAVE_TARGETS", "DELETE", "INSERT_SELECTION", "INSERT_PROPERTY":
			continue
		}
		if s.Kind == "image" {
			if strings.HasPrefix(t.Format, "image/") {
				if kept := sameDimensions(s, t.Data); kept != nil {
					r.Method = "copy-image"
					r.DimsKept = kept
					r.Exact = bytes.Equal(s.Data, t.Data)
					return
				}
			}
			continue
		}
		if !strings.HasPrefix(t.Format, "text/") && bytes.Equal(s.Data, t.Data) {
			r.Method = "copy-bytes"
			r.Exact = true
			return
		}
		if matchTargetFiles(t, s) {
			r.Method = "copy-uri"
			r.Exact = true
			return
		}
	}
}

func fileCaseOK(c FileDiagCase, budget *int) bool {
	if len(c.Targets) > 32 || len(c.Pasted) > 2 || len(c.Menu)+len(c.Bubble) > 256 {
		return false
	}
	*budget -= len(c.Saved) + len(c.Downloaded)
	for _, list := range [][]string{c.Menu, c.Bubble} {
		for _, v := range list {
			if len(v) > 4096 || !utf8.ValidString(v) {
				return false
			}
			*budget -= len(v)
		}
	}
	for _, t := range c.Targets {
		if !validLabel(t.Format) || len(t.Files) > 3 {
			return false
		}
		*budget -= len(t.Data)
		names := map[string]bool{}
		for _, f := range t.Files {
			if !validLabel(f.Name) || strings.ContainsAny(f.Name, `/\`) || names[f.Name] {
				return false
			}
			names[f.Name] = true
			*budget -= len(f.Data)
		}
	}
	return *budget >= 0
}

func fileSend(s FileSample, c FileDiagCase, asked map[string]bool, r *FileDiagRow) {
	methods := []string{"clip-text/uri-list", "clip-gnome-copied-files"}
	if s.Kind == "image" {
		methods = []string{"clip-image/png"}
	}
	for i, method := range methods {
		pasted := i < len(c.Pasted) && c.Pasted[i]
		r.Attempts = append(r.Attempts, FileAttempt{method, pasted})
		if pasted {
			r.SendMethod = method
			break
		}
	}
	if r.SendMethod == "" && !asked[s.Kind] {
		asked[s.Kind] = true
		if c.DialogPasted {
			r.SendMethod = "dialog"
		}
	}
	r.Pasted = r.SendMethod != ""
	r.Sent = r.Pasted && c.Changed
}

// DiagnoseFiles reports only synthetic observations. A send indication and an
// independent verification are deliberately separate from receipt of bytes.
func DiagnoseFiles(q FileDiagRequest) (FileDiagResult, error) {
	var empty FileDiagResult
	if len(q.Only) > 4096 || len(q.PhoneProblems) > 4096 || len(q.Cases) > len(fixtures) || q.Loopback && (len(q.Cases)+len(q.Before)+len(q.After) > 0) {
		return empty, errSample
	}
	samples, err := FileSamples(q.Only)
	if err != nil {
		return empty, err
	}
	budget := diagBytes
	cases := map[string]FileDiagCase{}
	for _, c := range q.Cases {
		if cases[c.ID].ID != "" || !slices.ContainsFunc(samples, func(s FileSample) bool { return s.ID == c.ID }) || !fileCaseOK(c, &budget) {
			return empty, errSample
		}
		cases[c.ID] = c
	}
	bad := strings.Fields(strings.NewReplacer(",", " ", "，", " ", "、", " ").Replace(strings.ToUpper(q.PhoneProblems)))
	out := FileDiagResult{Rows: []FileDiagRow{}, Missing: []string{}}
	matches, err := changedSamples(q.Before, q.After, samples, budget, &out)
	if err != nil {
		return empty, err
	}
	asked := map[string]bool{}
	for _, s := range samples {
		c := cases[s.ID]
		if q.Loopback {
			method := "clip-text/uri-list"
			if s.Kind == "image" {
				method = "clip-image/png"
			}
			t, err := FileSampleTarget(s, method)
			if err != nil {
				return empty, err
			}
			c = FileDiagCase{ID: s.ID, Pasted: []bool{true}, Changed: true, Targets: []FileTarget{t}, Menu: []string{"复制"}}
		}
		r := FileDiagRow{FileSample: s, MenuWords: fileMenu(c.Menu), Bubble: fileBubble(c.Bubble, s)}
		r.Data = nil
		fileSend(s, c, asked, &r)
		r.Verified = r.Sent && q.PhoneChecked && !slices.Contains(bad, s.ID)
		if r.Sent {
			out.Sent++
		}
		if r.Verified {
			out.Verified++
		}
		checkCopy(s, c.Targets, &r)
		if s.ID == "I1" || s.ID == "F1" {
			r.SavedExact = bytes.Equal(c.Saved, s.Data)
			if dims := sameDimensions(s, c.Saved); dims != nil {
				r.SavedDimsKept = *dims
			}
		}
		r.Downloaded = matches[s.ID] || bytes.Equal(c.Downloaded, s.Data)
		if r.Method != "" {
			r.Received = r.Exact || r.DimsKept != nil && *r.DimsKept
		} else {
			r.Received = r.SavedExact || r.SavedDimsKept || r.Downloaded
		}
		if r.Received {
			out.Received++
		} else {
			out.Missing = append(out.Missing, s.ID)
		}
		out.Rows = append(out.Rows, r)
	}
	return out, nil
}

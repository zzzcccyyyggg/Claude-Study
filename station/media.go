package station

import (
	"bytes"
	"encoding/csv"
	"errors"
	"io"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

var timeValue = regexp.MustCompile(`^(0|[1-9][0-9]{0,4})(?:\.([0-9]{1,3}))?$`)
var pageSpec = regexp.MustCompile(`^[1-9][0-9]{0,4}(-[1-9][0-9]{0,4})?$`)

func Milliseconds(s string) int64 {
	m := timeValue.FindStringSubmatch(s)
	if m == nil {
		return -1
	}
	sec, _ := strconv.Atoi(m[1])
	if sec >= 86400 {
		return -1
	}
	ms, _ := strconv.Atoi((m[2] + "000")[:3])
	return int64(sec)*1000 + int64(ms)
}
func SplitCutFrames(args []string) ([]int64, error) {
	bad := errors.New("需要 1 至 19 个严格递增的切点")
	if len(args) < 1 || len(args) > 19 {
		return nil, bad
	}
	var cuts []int64
	prev := int64(0)
	for _, s := range args {
		ms := Milliseconds(s)
		if ms <= prev {
			return nil, bad
		}
		cuts = append(cuts, ms*48)
		prev = ms
	}
	return cuts, nil
}
func PDFImagePages(s string) ([]int, error) {
	var result []int
	bad := errors.New("页码格式不正确或超过 20 页")
	for _, spec := range strings.Split(s, ",") {
		if !pageSpec.MatchString(spec) {
			return nil, bad
		}
		a, b, has := strings.Cut(spec, "-")
		start, _ := strconv.Atoi(a)
		end := start
		if has {
			end, _ = strconv.Atoi(b)
		}
		step := 1
		if end < start {
			step = -1
		}
		for n := start; ; n += step {
			if len(result) >= 20 {
				return nil, bad
			}
			result = append(result, n)
			if n == end {
				break
			}
		}
	}
	return result, nil
}

type Edit struct {
	Source            string
	StartMS, LengthMS int64
}

func ParseEditList(raw []byte) ([]Edit, error) {
	bad := errors.New("剪辑单内容不正确")
	if len(raw) > 65536 || !utf8.Valid(raw) {
		return nil, bad
	}
	reader := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf"))))
	hdr, e := reader.Read()
	if e != nil || !slices.Equal(hdr, []string{"源视频", "起点", "时长"}) {
		return nil, bad
	}
	var result []Edit
	for {
		row, e := reader.Read()
		if e == io.EOF {
			break
		}
		if e != nil || len(row) != 3 || len(result) >= 10 {
			return nil, bad
		}
		p, e := CleanRel(row[0])
		start, duration := Milliseconds(row[1]), Milliseconds(row[2])
		if e != nil || p != row[0] || !validMedia(p, videos) || start < 0 || duration < 34 || duration > 600000 {
			return nil, bad
		}
		result = append(result, Edit{p, start, duration})
	}
	if len(result) == 0 {
		return nil, bad
	}
	return result, nil
}

var videos = []string{".mp4", ".mkv", ".webm", ".mov"}
var audios = []string{".mp4", ".m4a", ".wav", ".mp3", ".flac"}

func validMedia(s string, suffix []string) bool {
	p, e := CleanRel(s)
	return e == nil && p == s && slices.Contains(suffix, strings.ToLower(path.Ext(p)))
}

// Validate the original command shape even when an external runtime is
// unavailable. The third result separates an unknown task from invalid args.
func (q TaskRequest) ExternalArguments() (files []string, err error, known bool) {
	a := q.Args
	n := len(a)
	count := 1
	ok := false
	input := func(suffix ...string) bool { return n > 0 && validMedia(a[0], suffix) }
	switch q.Task {
	case "工具自检":
		ok = n == 0
		count = 0
	case "视频信息", "视频转码", "视频预览", "视频缩略图", "提取音频":
		ok = n == 1 && input(videos...)
	case "视频抽帧":
		ok = n == 2 && input(videos...) && Milliseconds(a[1]) >= 0
	case "视频截取":
		ok = n == 3 && input(videos...) && Milliseconds(a[1]) >= 0 && Milliseconds(a[2]) > 0 && Milliseconds(a[2]) <= 600000
	case "视频拼接":
		count = n
		ok = n >= 2 && n <= 10
		for _, name := range a {
			ok = ok && validMedia(name, videos)
		}
	case "按剪辑单渲染":
		ok = n == 1 && input(".csv")
	case "字幕直显", "加字幕":
		count = 2
		ok = (n == 2 || q.Task == "加字幕" && n == 3 && slices.Contains([]string{"eng", "zho", "und"}, a[2])) && input(".mp4") && validMedia(a[1], []string{".srt"})
	case "响度统一":
		ok = n == 1 && input(audios...)
	case "音频切分":
		if n >= 2 && input(audios...) {
			_, e := SplitCutFrames(a[1:])
			ok = e == nil
		}
	case "语音转文字":
		ok = (n == 1 || n == 2 && slices.Contains([]string{"zh", "en", "auto"}, a[1])) && input(audios...)
	case "图片放大", "OCR文字识别":
		ok = n == 1 && input(".jpg", ".jpeg", ".png")
	case "文档转Word", "文档转PDF":
		ok = n == 1 && input(".md")
	case "PDF合并":
		count = n
		ok = n >= 2 && n <= 20
		for _, name := range a {
			ok = ok && validMedia(name, []string{".pdf"})
		}
	case "PDF拆分":
		if n == 2 && input(".pdf") {
			parts := strings.Split(a[1], ",")
			ok = len(parts) <= 50
			for _, s := range parts {
				ok = ok && pageSpec.MatchString(s)
			}
		}
	case "PDF转图片":
		ok = (n == 1 || n == 2) && input(".pdf")
		if ok && n == 2 {
			_, e := PDFImagePages(a[1])
			ok = e == nil
		}
	default:
		return nil, nil, false
	}
	if !ok {
		return nil, errors.New("固定任务参数不对"), true
	}
	return a[:count], nil, true
}

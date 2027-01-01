package vmagent

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"path"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
	"wscompute/station"
)

// readContextLimited mirrors io.ReadAll's bounded-read behavior while giving
// fixed tasks a chance to stop between source reads. The source files are
// regular files in the isolated folder, so a read completes promptly and the
// check at each boundary prevents a canceled task from scanning the rest of a
// large input.
func readContextLimited(ctx context.Context, r io.Reader, limit int64) ([]byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if limit < 0 {
		return nil, errTooLarge
	}
	readLimit := limit
	if limit < int64(^uint64(0)>>1) {
		readLimit++
	}
	lr := io.LimitReader(r, readLimit)
	var b bytes.Buffer
	buf := make([]byte, 64<<10)
	for {
		if e := ctx.Err(); e != nil {
			return b.Bytes(), e
		}
		n, e := lr.Read(buf)
		if n > 0 {
			_, _ = b.Write(buf[:n])
		}
		if ce := ctx.Err(); ce != nil {
			return b.Bytes(), ce
		}
		if e == io.EOF {
			return b.Bytes(), nil
		}
		if e != nil {
			return b.Bytes(), e
		}
	}
}

func (w *taskDir) readSmall(ctx context.Context, rel string, limit int64) ([]byte, error) {
	fd, st, e := w.files.input(rel, limit)
	if e != nil {
		return nil, e
	}
	b, e := readContextLimited(ctx, fd, limit)
	if ce := checkedClose(fd, st); ce != nil {
		return nil, ce
	}
	if int64(len(b)) > limit {
		return nil, errTooLarge
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return b, e
}

var srtTiming = regexp.MustCompile("^([0-9]{2}):([0-5][0-9]):([0-5][0-9]),([0-9]{3})[ \t]+-->[ \t]+([0-9]{2}):([0-5][0-9]):([0-5][0-9]),([0-9]{3})$")
var blankLine = regexp.MustCompile("\n[ \t]*\n(?:[ \t]*\n)*")
var errSubtitle = fileFailure("badsubtitle", "请使用 1 MiB 内的纯文字 UTF-8 SRT 字幕")

func srtMillis(m []string) int64 {
	h, _ := strconv.Atoi(m[0])
	min, _ := strconv.Atoi(m[1])
	s, _ := strconv.Atoi(m[2])
	ms, _ := strconv.Atoi(m[3])
	return int64(((h*60+min)*60+s)*1000 + ms)
}
func normalizeSRT(raw []byte, burn bool) ([]byte, error) {
	if len(raw) > 1<<20 || !utf8.Valid(raw) {
		return nil, errSubtitle
	}
	text := strings.TrimSpace(strings.ReplaceAll(strings.TrimPrefix(string(raw), "\ufeff"), "\r\n", "\n"))
	if text == "" || strings.IndexFunc(text, func(r rune) bool { return unicode.IsControl(r) && r != '\n' && r != '\t' }) >= 0 {
		return nil, errSubtitle
	}
	var result strings.Builder
	var prev int64
	for i, block := range blankLine.Split(text, -1) {
		lines := strings.Split(block, "\n")
		if len(lines) < 3 || i >= 65535 {
			return nil, errSubtitle
		}
		number, e := strconv.ParseUint(strings.TrimSpace(lines[0]), 10, 32)
		if e != nil || number == 0 {
			return nil, errSubtitle
		}
		m := srtTiming.FindStringSubmatch(strings.TrimSpace(lines[1]))
		if m == nil {
			return nil, errSubtitle
		}
		start, end := srtMillis(m[1:]), srtMillis(m[5:])
		if start < prev || end <= start {
			return nil, fileFailure("badsubtitle", fmt.Sprintf("字幕第 %d 条的时间无效、重叠或乱序", i+1))
		}
		prev = end
		fmt.Fprintf(&result, "%d\n%s:%s:%s,%s --> %s:%s:%s,%s\n", i+1, m[1], m[2], m[3], m[4], m[5], m[6], m[7], m[8])
		for _, line := range lines[2:] {
			if strings.TrimSpace(line) == "" || strings.Contains(line, "-->") || strings.ContainsAny(line, "<>") || strings.Contains(line, "{\\") || strings.Contains(line, "\\N") || strings.Contains(line, "\\n") {
				return nil, errSubtitle
			}
			if burn {
				line = strings.NewReplacer("{", "\\{", "}", "\\}").Replace(line)
			}
			if len(line) > 4095 {
				return nil, fileFailure("badsubtitle", fmt.Sprintf("字幕第 %d 条有一行超过 4095 字节，请分行", i+1))
			}
			result.WriteString(line)
			result.WriteByte('\n')
		}
		result.WriteByte('\n')
	}
	return []byte(result.String()), nil
}
func (w *taskDir) subtitle(ctx context.Context, id, name string, q station.TaskRequest) (out station.TaskResult, err error) {
	raw, e := w.readSmall(ctx, q.Args[1], 1<<20)
	if e != nil {
		return out, e
	}
	burn := q.Task == "字幕直显"
	data, e := normalizeSRT(raw, burn)
	if e != nil {
		return out, e
	}
	if e = w.root.WriteFile("captions.srt", data, 0600); e != nil {
		return out, e
	}
	args := ffInput(append(ffBase(), "-copyts"), name, -1)
	if !burn {
		args = append(args, "-protocol_whitelist", "file", "-f", "srt", "-i", "captions.srt")
	}
	args = append(args, "-map", "0:V:0", "-map", "0:a:0?")
	if burn {
		args = append(args, "-sn", "-dn")
	} else {
		args = append(args, "-map", "1:s:0")
	}
	args = noMeta(append(args, "-map_metadata:s", "-1"))
	if !burn {
		lang := "und"
		if len(q.Args) == 3 {
			lang = q.Args[2]
		}
		args = append(args, "-c:v", "copy", "-c:a", "copy", "-c:s", "mov_text", "-metadata:s:s:0", "language="+lang, "-disposition:s:0", "0")
		return w.movie(ctx, id, "subtitle", ".mp4", args, true)
	}
	if e = w.root.Mkdir("fonts", 0700); e != nil {
		return out, e
	}
	filter := "subtitles=filename=captions.srt:fontsdir=fonts:force_style='Fontname=Microsoft YaHei,Fontsize=24,Outline=1.4,Shadow=0,MarginV=12',pad=ceil(iw/2)*2:ceil(ih/2)*2"
	args = append(args, "-vf", filter, "-fps_mode:v", "passthrough", "-enc_time_base:v", "demux", "-c:v", "libopenh264", "-b:v", "8M", "-pix_fmt", "yuv420p", "-threads", "1", "-c:a", "copy", "-avoid_negative_ts", "disabled")
	return w.movie(ctx, id, "burned", ".mp4", args, true)
}

type mediaSegment struct {
	name          string
	start, frames int64
	mediaReport
}

func segmentGraph(parts []mediaSegment, editing bool) (string, bool) {
	width, height := parts[0].display()
	width += width % 2
	height += height % 2
	sound := false
	for _, s := range parts {
		sound = sound || s.audio
	}
	var graph, labels strings.Builder
	for i, s := range parts {
		fmt.Fprintf(&graph, "[%d:V:0]setpts=PTS-STARTPTS,scale=%d:%d:force_original_aspect_ratio=decrease,pad=%d:%d:(ow-iw)/2:(oh-ih)/2:color=black,setsar=1,fps=30:start_time=0:round=up,trim=end_frame=%d,settb=1/30,setpts=N[v%d];", i, width, height, width, height, s.frames, i)
		fmt.Fprintf(&labels, "[v%d]", i)
		if sound {
			if s.audio {
				fmt.Fprintf(&graph, "[%d:a:0]aresample=48000,aformat=channel_layouts=stereo", i)
			} else {
				graph.WriteString("anullsrc=r=48000:cl=stereo")
			}
			fmt.Fprintf(&graph, ",apad=whole_len=%d,atrim=end_sample=%d,asetpts=N/SR/TB[a%d];", s.frames*1600, s.frames*1600, i)
			fmt.Fprintf(&labels, "[a%d]", i)
		}
	}
	graph.WriteString(labels.String())
	videoLabel := "[v]"
	if editing {
		videoLabel = "[joined]"
	}
	if sound {
		fmt.Fprintf(&graph, "concat=n=%d:v=1:a=1%s[a]", len(parts), videoLabel)
	} else {
		fmt.Fprintf(&graph, "concat=n=%d:v=1:a=0%s", len(parts), videoLabel)
	}
	if editing {
		graph.WriteString(";[joined]settb=1/30,setpts=N[v]")
	}
	return graph.String(), sound
}
func (w *taskDir) join(ctx context.Context, id string, q station.TaskRequest) (out station.TaskResult, err error) {
	var specs []station.Edit
	editing := q.Task == "按剪辑单渲染"
	prefix := "joined"
	if editing {
		prefix = "edit"
		b, e := w.readSmall(ctx, q.Args[0], 65536)
		if e != nil {
			return out, e
		}
		specs, e = station.ParseEditList(b)
		if e != nil {
			return out, fileFailure("badedit", e.Error())
		}
	} else {
		for _, s := range q.Args {
			specs = append(specs, station.Edit{Source: s})
		}
	}
	var total int64
	var parts []mediaSegment
	args := ffBase()
	for i, spec := range specs {
		name := fmt.Sprintf("input%d%s", i, strings.ToLower(path.Ext(spec.Source)))
		size, e := w.copyIn(ctx, spec.Source, name, min(512<<20, (2<<30)-total))
		if e != nil {
			return out, e
		}
		total += size
		if total > 2<<30 {
			return out, errTooLarge
		}
		meta, e := w.probe(ctx, name)
		if e != nil {
			return out, e
		}
		if meta.DurationMS <= 0 || meta.DurationMS > 86400000 || meta.Width > 8192 || meta.Height > 8192 || meta.Width*meta.Height > 16777216 {
			return out, errMedia
		}
		duration := meta.DurationMS
		seek := int64(-1)
		if editing {
			duration = spec.LengthMS
			seek = spec.StartMS
			if seek+duration > meta.DurationMS {
				return out, fileFailure("badedit", fmt.Sprintf("剪辑单第 %d 段超过视频时长", i+1))
			}
		}
		args = ffInput(args, name, seek)
		parts = append(parts, mediaSegment{name, seek, max(1, (duration*30+500)/1000), meta})
	}
	graph, sound := segmentGraph(parts, editing)
	args = append(args, "-filter_complex", graph, "-map", "[v]")
	if sound {
		args = append(args, "-map", "[a]")
	}
	if editing {
		args = append(args, "-fps_mode:v", "passthrough")
	}
	args = h264(append(noMeta(args), "-g", "60"), "8M", "160k")
	return w.movie(ctx, id, prefix, ".mp4", args, false)
}

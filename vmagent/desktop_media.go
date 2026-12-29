package vmagent

import (
	"context"
	"fmt"
	"image"
	"io"
	"math"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"
	"wscompute/station"
)

// These names are assigned to private snapshots, never supplied by the client.
const maxMovie = 4 << 30

var errMedia = fileFailure("format", "视频格式、时长或画面信息不正确")
var errNoSound = fileFailure("noaudio", "视频没有声音")
var errNoFrame = fileFailure("bounds", "指定时间没有可用的画面")
var codecName = regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9 ._+()/:-]{0,63}$")

type mediaReport struct {
	station.VideoInfo
	audio    bool
	rotation int
}

func (m mediaReport) display() (int, int) {
	if m.rotation%180 != 0 {
		return m.Height, m.Width
	}
	return m.Width, m.Height
}
func parseMediaReport(ext string, raw []byte) (m mediaReport, err error) {
	rows := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(rows) < 2 {
		return m, errMedia
	}
	g := strings.Split(strings.TrimSuffix(rows[0], "\r"), "|")
	v := strings.Split(strings.TrimSuffix(rows[1], "\r"), "|")
	if len(g) != 4 || len(v) != 5 || g[0] != "G" || v[0] != "V" || !codecName.MatchString(v[3]) {
		return m, errMedia
	}
	switch ext {
	case ".mp4", ".mov":
		if g[2] != "MPEG-4" && g[2] != "QuickTime" {
			return m, errMedia
		}
	case ".mkv", ".webm":
		if g[2] != "Matroska" && g[2] != "WebM" {
			return m, errMedia
		}
	default:
		return m, errMedia
	}
	ms, a := strconv.ParseInt(g[1], 10, 64)
	width, b := strconv.Atoi(v[1])
	height, c := strconv.Atoi(v[2])
	if a != nil || b != nil || c != nil || ms < 0 || width < 1 || height < 1 || width > 65535 || height > 65535 {
		return m, errMedia
	}
	m.VideoInfo = station.VideoInfo{DurationMS: ms, Width: width, Height: height, Codec: v[3]}
	if g[3] != "" {
		n, e := strconv.Atoi(g[3])
		if e != nil || n < 0 {
			return m, errMedia
		}
		m.audio = n > 0
	}
	if v[4] != "" {
		d, e := strconv.ParseFloat(v[4], 64)
		if e != nil || math.IsNaN(d) || math.Abs(d) > 360 || math.Mod(d, 90) != 0 {
			return m, errMedia
		}
		m.rotation = int(d)
	}
	return m, nil
}
func (w *taskDir) probe(ctx context.Context, name string) (mediaReport, error) {
	// Combine parseVideoReport and probeMediaIn fields in a single pass.
	out, _, e := w.execute(ctx, "MediaInfo.exe", []string{"--File_TestDirectory=0", "--File_TestContinuousFileNames=0", "--File_CheckSideCarFiles=0",
		"--Output=General;G|%Duration%|%Format%|%AudioCount%\\n\r\nVideo;V|%Width%|%Height%|%Format%|%Rotation%\\n", name}, nil, 30*time.Second)
	if e != nil {
		return mediaReport{}, e
	}
	return parseMediaReport(path.Ext(name), out)
}
func seconds(ms int64) string { return fmt.Sprintf("%d.%03d", ms/1000, ms%1000) }
func ffBase() []string {
	return []string{"-nostdin", "-hide_banner", "-loglevel", "error", "-xerror", "-filter_threads", "1", "-filter_complex_threads", "1"}
}
func ffInput(args []string, name string, seek int64) []string {
	args = append(args, "-threads", "1", "-max_pixels", "16777216", "-protocol_whitelist", "file")
	switch ext := path.Ext(name); ext {
	case ".mov", ".mp4", ".m4a":
		args = append(args, "-f", "mov", "-enable_drefs", "0", "-use_absolute_path", "0")
	case ".mkv", ".webm":
		args = append(args, "-f", "matroska")
	case ".mp3", ".wav", ".flac":
		args = append(args, "-f", ext[1:])
	default:
		panic("unvalidated snapshot format")
	}
	if seek >= 0 {
		args = append(args, "-ss", seconds(seek))
	}
	return append(args, "-i", name)
}
func noMeta(a []string) []string { return append(a, "-map_metadata", "-1", "-map_chapters", "-1") }
func h264(a []string, video, audio string) []string {
	return append(a, "-c:v", "libopenh264", "-b:v", video, "-pix_fmt", "yuv420p", "-threads", "1", "-c:a", "aac", "-b:a", audio)
}
func finishMovie(a []string, name string, exactTime bool) []string {
	a = append(a, "-fflags", "+bitexact", "-movflags", "+faststart")
	if exactTime {
		a = append(a, "-movie_timescale", "1000000", "-write_tmcd", "0")
	}
	mux := "mp4"
	if path.Ext(name) == ".m4a" {
		mux = "ipod"
	}
	return append(a, "-abort_on", "empty_output_stream", "-fs", "4294967296", "-f", mux, name)
}
func (w *taskDir) encode(ctx context.Context, args []string) error {
	_, _, e := w.execute(ctx, "ffmpeg.exe", args, nil, 2*time.Hour)
	return e
}
func (w *taskDir) movie(ctx context.Context, id, prefix, ext string, a []string, exact bool) (station.TaskResult, error) {
	name := "output" + ext
	if e := w.encode(ctx, finishMovie(a, name, exact)); e != nil {
		return station.TaskResult{}, e
	}
	return w.publish(ctx, name, "成果/"+prefix+"-"+id+ext, maxMovie-1)
}
func (w *taskDir) mediaTask(ctx context.Context, id string, q station.TaskRequest) (out station.TaskResult, err error) {
	if q.Task == "视频拼接" || q.Task == "按剪辑单渲染" {
		return w.join(ctx, id, q)
	}
	a := q.Args
	name := "input" + strings.ToLower(path.Ext(a[0]))
	if _, err = w.copyIn(ctx, a[0], name, 512<<20); err != nil {
		return out, err
	}
	switch q.Task {
	case "音频切分":
		return w.decodeSplit(ctx, id, name, q)
	case "响度统一":
		return w.loudness(ctx, id, name)
	}
	info, e := w.probe(ctx, name)
	if e != nil {
		return out, e
	}
	if q.Task == "视频信息" {
		out.Video = &info.VideoInfo
		return out, nil
	}
	if info.Width > 8192 || info.Height > 8192 || info.Width*info.Height > 16777216 || info.DurationMS <= 0 {
		return out, errMedia
	}
	switch q.Task {
	case "视频抽帧", "视频缩略图":
		return w.picture(ctx, id, name, info, q)
	case "提取音频":
		if !info.audio {
			return out, errNoSound
		}
		args := noMeta(append(ffInput(ffBase(), name, -1), "-map", "0:a:0", "-vn", "-sn", "-dn"))
		args = append(args, "-c:a", "aac", "-b:a", "192k", "-flags:a", "+bitexact")
		return w.movie(ctx, id, "audio", ".m4a", args, false)
	case "加字幕", "字幕直显":
		return w.subtitle(ctx, id, name, q)
	}
	var prefix string
	seek := int64(-1)
	switch q.Task {
	case "视频转码":
		prefix = "convert"
	case "视频预览":
		prefix = "preview"
	case "视频截取":
		prefix = "clip"
		seek = station.Milliseconds(a[1])
		if seek >= info.DurationMS {
			return out, errNoFrame
		}
	default:
		return out, errFolderRequest
	}
	args := ffInput(ffBase(), name, seek)
	if prefix == "clip" {
		args = append(args, "-t", seconds(station.Milliseconds(a[2])))
	}
	args = noMeta(append(args, "-map", "0:V:0", "-map", "0:a:0?", "-sn", "-dn"))
	if prefix == "preview" {
		args = append(args, "-vf", "scale='min(854,iw)':'min(854,ih)':force_original_aspect_ratio=decrease:force_divisible_by=2,fps=15")
		args = append(h264(args, "600k", "64k"), "-ac", "1")
	} else {
		if info.Width%2 != 0 || info.Height%2 != 0 {
			args = append(args, "-vf", "pad=ceil(iw/2)*2:ceil(ih/2)*2")
		}
		args = h264(args, "8M", "160k")
	}
	return w.movie(ctx, id, prefix, ".mp4", args, false)
}
func contactSheet(info mediaReport) (string, int, int) {
	x, y := info.display()
	even := func(a, b int) int { return max(2, 2*((a*240+b/2)/b)) }
	if x >= y {
		x, y = 480, even(y, x)
	} else {
		x, y = even(x, y), 480
	}
	filter := fmt.Sprintf("select='lt(selected_n,9)*gte(floor((t-start_t)*9000/%d),selected_n)',scale=%d:%d:force_original_aspect_ratio=decrease,pad=%d:%d:(ow-iw)/2:(oh-ih)/2:color=black,setsar=1,tile=3x3:padding=6:margin=6:color=white", info.DurationMS, x, y, x, y)
	return filter, 3*x + 24, 3*y + 24
}
func (w *taskDir) picture(ctx context.Context, id, name string, info mediaReport, q station.TaskRequest) (out station.TaskResult, err error) {
	frame := q.Task == "视频抽帧"
	seek := int64(-1)
	prefix, ext := "thumbs", ".jpg"
	if frame {
		seek = station.Milliseconds(q.Args[1])
		if seek >= info.DurationMS {
			return out, errNoFrame
		}
		prefix = "frame"
		ext = ".png"
	}
	args := noMeta(append(ffInput(ffBase(), name, seek), "-map", "0:V:0", "-an", "-sn", "-dn"))
	var width, height int
	if frame {
		args = append(args, "-fps_mode", "passthrough", "-frames:v", "1", "-threads", "1", "-c:v", "png", "-pix_fmt", "rgb24")
	} else {
		filter, x, y := contactSheet(info)
		width, height = x, y
		args = append(args, "-vf", filter, "-fps_mode", "passthrough", "-frames:v", "1", "-c:v", "mjpeg", "-q:v", "2", "-pix_fmt", "yuvj420p", "-flags:v", "+bitexact", "-fflags", "+bitexact")
	}
	dest := "output" + ext
	if err = w.encode(ctx, append(args, "-abort_on", "empty_output_stream", "-fs", "67108864", "-f", "image2pipe", dest)); err != nil {
		return out, err
	}
	fd, err := w.root.Open(dest)
	if err != nil {
		return out, err
	}
	config, format, err := image.DecodeConfig(io.LimitReader(fd, 64<<20))
	fd.Close()
	x, y := config.Width, config.Height
	if err != nil || x <= 0 || y <= 0 || x > 8192 || y > 8192 || x*y > 16777216 || frame && format != "png" || !frame && (format != "jpeg" || x != width || y != height) {
		return out, errNoFrame
	}
	out, err = w.publish(ctx, dest, "成果/"+prefix+"-"+id+ext, 64<<20)
	if err == nil && frame {
		out.Frame = &station.VideoFrame{Path: out.Output.Path, Width: x, Height: y}
		out.Output = nil
	}
	return out, err
}

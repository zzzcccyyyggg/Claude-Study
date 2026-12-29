package vmagent

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"path"
	"strconv"
	"time"
	"wscompute/station"
)

func (w *taskDir) decodeSplit(ctx context.Context, id, name string, q station.TaskRequest) (out station.TaskResult, err error) {
	cuts, e := station.SplitCutFrames(q.Args[1:])
	if e != nil {
		return out, errFolderRequest
	}
	args := ffInput(ffBase(), name, -1)
	filter := "aresample=48000:osf=s16:ochl=stereo:async=1:min_hard_comp=0.001"
	if path.Ext(name) == ".mp4" {
		meta, e := w.probe(ctx, name)
		if e != nil {
			return out, e
		}
		if !meta.audio {
			return out, errNoSound
		}
		if meta.DurationMS > 0 && meta.DurationMS < 86400000 {
			filter += fmt.Sprintf(",atrim=end_sample=%d", meta.DurationMS*48)
		}
	}
	args = append(args, "-map", "0:a:0", "-vn", "-sn", "-dn", "-map_metadata", "-1", "-af", filter, "-c:a", "pcm_s16le", "-ar", "48000", "-ac", "2", "-abort_on", "empty_output_stream", "-fs", "2147483648", "-f", "s16le", "audio.pcm")
	if e = w.encode(ctx, args); e != nil {
		return out, e
	}
	fd, st, e := openCopySource(w.root, "audio.pcm")
	if e != nil {
		return out, e
	}
	defer fd.Close()
	if st.Size() <= 0 || st.Size() >= 2<<30 || st.Size()%4 != 0 {
		return out, errTooLarge
	}
	return w.files.packageAudio(ctx, id, fd, st, waveAudio{channels: 2, frames: st.Size() / 4}, cuts)
}

const normFilter = "aresample=async=1:min_hard_comp=0.001,loudnorm=I=-16:LRA=11:TP=-2"

type audioStats struct{ level, peak, spread, threshold, offset float64 }

var errLoudness = fileFailure("loudness", "无法测得有效响度，请确认音轨包含声音")

func parseLoudness(raw []byte) (audioStats, error) {
	var m map[string]string
	if json.Unmarshal(raw, &m) != nil {
		return audioStats{}, errLoudness
	}
	var s audioStats
	for key, dst := range map[string]*float64{"input_i": &s.level, "input_tp": &s.peak, "input_lra": &s.spread, "input_thresh": &s.threshold, "target_offset": &s.offset} {
		v, e := strconv.ParseFloat(m[key], 64)
		if e != nil || math.IsNaN(v) || v < -200 || v > 100 {
			return audioStats{}, errLoudness
		}
		*dst = v
	}
	if s.spread < 0 {
		return audioStats{}, errLoudness
	}
	return s, nil
}
func (w *taskDir) measure(ctx context.Context, name string) (audioStats, error) {
	args := ffInput(ffBase(), name, -1)
	args = append(args, "-map", "0:a:0", "-vn", "-sn", "-dn", "-af", normFilter+":print_format=json:stats_file=-", "-f", "null", "-")
	b, _, e := w.execute(ctx, "ffmpeg.exe", args, nil, time.Hour)
	if e != nil {
		return audioStats{}, e
	}
	return parseLoudness(b)
}
func (w *taskDir) loudness(ctx context.Context, id, name string) (out station.TaskResult, err error) {
	ext := ".m4a"
	base := ffBase()
	if path.Ext(name) == ".mp4" {
		meta, e := w.probe(ctx, name)
		if e != nil {
			return out, e
		}
		if !meta.audio {
			return out, errNoSound
		}
		ext = ".mp4"
		base = append(base, "-copyts")
	}
	from, e := w.measure(ctx, name)
	if e != nil {
		return out, e
	}
	base = ffInput(base, name, -1)
	if ext == ".mp4" {
		base = append(base, "-map", "0:V:0", "-map", "0:a:0", "-map", "0:s?", "-c:v", "copy", "-c:s", "copy")
	} else {
		base = append(base, "-map", "0:a:0", "-vn", "-sn")
	}
	base = noMeta(append(base, "-dn"))
	filter := fmt.Sprintf("%s:measured_I=%.2f:measured_TP=%.2f:measured_LRA=%.2f:measured_thresh=%.2f:offset=%.2f:linear=true", normFilter, from.level, from.peak, from.spread, from.threshold, from.offset)
	gain := -16 - from.level
	// Always encode from the original snapshot. Re-measure the AAC file, not
	// loudnorm's predicted output_i, before exposing it to the station.
	for i := 0; i < 3; i++ {
		dest := fmt.Sprintf("output%d%s", i, ext)
		args := append(base, "-af", filter+",aresample=48000,asetpts=STARTPTS+round(N/SR/TB)", "-ar:a", "48000", "-c:a", "aac", "-b:a", "192k", "-flags:a", "+bitexact")
		if e = w.encode(ctx, finishMovie(args, dest, true)); e != nil {
			return out, e
		}
		after, e := w.measure(ctx, dest)
		if e != nil {
			return out, e
		}
		if math.Abs(after.level+16) <= 0.5 && after.peak <= -1.5 {
			out, err = w.publish(ctx, dest, "成果/loudness-"+id+ext, maxMovie-1)
			if err == nil {
				out.Loudness = &station.LoudnessResult{InputLUFS: from.level, InputDBTP: from.peak, OutputLUFS: after.level, OutputDBTP: after.peak}
			}
			return out, err
		}
		if e = w.root.Remove(dest); e != nil {
			return out, e
		}
		if i != 0 {
			gain += -16 - after.level
		}
		filter = fmt.Sprintf("aresample=async=1:min_hard_comp=0.001,volume=%.3fdB", gain)
		if after.peak > -1.5 || from.peak+gain > -2 {
			limit := math.Pow(10, (-2.0-math.Max(0, after.peak+1.5))/20)
			filter += fmt.Sprintf(",aresample=192000,alimiter=level=0:latency=1:limit=%.6f", math.Max(0.0625, limit))
		}
	}
	return out, fileFailure("loudness", "成品未通过响度和真峰值复测")
}

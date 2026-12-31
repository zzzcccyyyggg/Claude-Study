package vmagent

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"path"
	"strings"
	"wscompute/station"
)

var errWave = fileFailure("format", "离线切分仅支持 8–192 kHz、16 位、单声道或双声道 PCM WAV")

type waveAudio struct {
	start, frames int64
	channels      int
	sampleRate    int64
}

func parseWave(in io.ReaderAt, size int64) (a waveAudio, err error) {
	le := binary.LittleEndian
	// WAVE_FORMAT_EXTENSIBLE stores the PCM subtype as a GUID after the
	// standard 16-byte format header.  Accept only the canonical PCM GUID.
	// Other extensible codecs need the Windows decoder and must not enter the
	// raw PCM fallback.
	pcmGUID := [16]byte{1, 0, 0, 0, 0, 0, 16, 0, 128, 0, 0, 170, 0, 56, 155, 113}
	var head [16]byte
	if size < 44 {
		return a, errWave
	}
	if _, e := in.ReadAt(head[:12], 0); e != nil || string(head[:4]) != "RIFF" || string(head[8:12]) != "WAVE" || int64(le.Uint32(head[4:]))+8 != size {
		return a, errWave
	}
	dataSize := int64(0)
	pos := int64(12)
	for chunks := 0; pos < size; chunks++ {
		if size-pos < 8 || chunks >= 4096 {
			return a, errWave
		}
		if _, e := in.ReadAt(head[:8], pos); e != nil {
			return a, errWave
		}
		n := int64(le.Uint32(head[4:]))
		pos += 8
		if n > size-pos {
			return a, errWave
		}
		switch string(head[:4]) {
		case "fmt ":
			if a.channels != 0 || n < 16 {
				return a, errWave
			}
			// Read the fixed portion first. The optional extensible fields are
			// read below only after their declared size has been checked.
			if _, e := in.ReadAt(head[:], pos); e != nil {
				return a, errWave
			}
			format := le.Uint16(head[:])
			channels := int(le.Uint16(head[2:]))
			rate := int64(le.Uint32(head[4:]))
			bits := le.Uint16(head[14:])
			valid := bits
			if format == 0xfffe {
				if n < 40 {
					return a, errWave
				}
				var ext [24]byte
				if _, e := in.ReadAt(ext[:], pos+16); e != nil {
					return a, errWave
				}
				if le.Uint16(ext[:]) != 22 || le.Uint16(ext[2:]) != 16 || !bytes.Equal(ext[8:], pcmGUID[:]) {
					return a, errWave
				}
				valid = le.Uint16(ext[2:])
			} else if format != 1 {
				return a, errWave
			}
			if channels < 1 || channels > 2 || rate < 8000 || rate > 192000 || valid != 16 || int64(le.Uint32(head[8:])) != rate*int64(channels)*2 || int(le.Uint16(head[12:])) != channels*2 {
				return a, errWave
			}
			a.channels = channels
			a.sampleRate = rate
		case "data":
			if a.start != 0 || n == 0 {
				return a, errWave
			}
			a.start = pos
			dataSize = n
		}
		pos += n + n%2
	}
	if pos != size || a.start == 0 || a.channels == 0 || a.sampleRate == 0 || dataSize%int64(a.channels*2) != 0 {
		return a, errWave
	}
	a.frames = dataSize / int64(a.channels*2)
	return a, nil
}
func waveHeader(frames int64, sampleRates ...int64) []byte {
	rate := int64(48000)
	if len(sampleRates) > 0 && sampleRates[0] > 0 {
		rate = sampleRates[0]
	}
	b := make([]byte, 44)
	le := binary.LittleEndian
	copy(b, "RIFF")
	le.PutUint32(b[4:], uint32(frames*4+36))
	copy(b[8:], "WAVEfmt ")
	le.PutUint32(b[16:], 16)
	le.PutUint16(b[20:], 1)
	le.PutUint16(b[22:], 2)
	le.PutUint32(b[24:], uint32(rate))
	le.PutUint32(b[28:], uint32(rate*4))
	le.PutUint16(b[32:], 4)
	le.PutUint16(b[34:], 16)
	copy(b[36:], "data")
	le.PutUint32(b[40:], uint32(frames*4))
	return b
}
func (a waveAudio) write(ctx context.Context, fd *os.File, dst io.Writer, begin, end int64) error {
	rate := a.sampleRate
	if rate == 0 {
		rate = 48000
	}
	if _, e := dst.Write(waveHeader(end-begin, rate)); e != nil {
		return e
	}
	width := int64(a.channels * 2)
	src := io.NewSectionReader(fd, a.start+width*begin, width*(end-begin))
	w := &taskWriter{ctx: ctx, w: dst, max: (end - begin) * 4}
	if width == 4 {
		_, e := io.CopyN(w, src, w.max)
		return e
	}
	// Duplicate each mono sample to produce a stereo WAV.
	b := make([]byte, 64<<10)
	for left := end - begin; left > 0; {
		n := int(min(left, int64(len(b)/4)))
		if _, e := io.ReadFull(src, b[:n*2]); e != nil {
			return e
		}
		for i := n - 1; i >= 0; i-- {
			x, y := b[2*i], b[2*i+1]
			b[4*i], b[4*i+1], b[4*i+2], b[4*i+3] = x, y, x, y
		}
		if _, e := w.Write(b[:n*4]); e != nil {
			return e
		}
		left -= int64(n)
	}
	return nil
}

// waveCutFrames converts the client-facing 48 kHz frame cuts back to
// milliseconds and then into source-rate frame positions. SplitCutFrames
// deliberately uses integer milliseconds, so floor conversion preserves that
// contract for rates which do not divide evenly into one thousand.
func waveCutFrames(cuts []int64, sampleRate int64) ([]int64, error) {
	if len(cuts) == 0 || sampleRate < 8000 || sampleRate > 192000 {
		return nil, errWave
	}
	out := make([]int64, len(cuts))
	prev := int64(0)
	for i, cut := range cuts {
		if cut <= 0 || cut%48 != 0 {
			return nil, errFolderRequest
		}
		ms := cut / 48
		frames := ms * sampleRate / 1000
		if frames <= prev {
			return nil, errFolderRequest
		}
		out[i] = frames
		prev = frames
	}
	return out, nil
}
func (f *FolderService) splitWave(ctx context.Context, id string, q station.TaskRequest) (out station.TaskResult, err error) {
	cuts, e := station.SplitCutFrames(q.Args[1:])
	if e != nil {
		return out, errFolderRequest
	}
	in, st, e := f.input(q.Args[0], 512<<20)
	if e != nil {
		return out, e
	}
	defer in.Close()
	a, e := parseWave(in, st.Size())
	if e != nil {
		return out, e
	}
	return f.packageAudio(ctx, id, in, st, a, cuts)
}
func (f *FolderService) packageAudio(ctx context.Context, id string, in *os.File, st os.FileInfo, a waveAudio, cuts []int64) (station.TaskResult, error) {
	var out station.TaskResult
	rate := a.sampleRate
	if rate == 0 {
		rate = 48000
	}
	converted, e := waveCutFrames(cuts, rate)
	if e != nil {
		return out, e
	}
	if converted[len(converted)-1] >= a.frames {
		return out, fileFailure("bounds", "切点必须早于音轨结尾")
	}
	return f.stageResult(ctx, "成果/split-"+id+".zip", 2<<30, func(w io.Writer) error {
		z := zip.NewWriter(w)
		start := int64(0)
		for i, end := range append(converted, a.frames) {
			member, e := z.Create(fmt.Sprintf("%02d.wav", i+1))
			if e != nil {
				return e
			}
			if e = a.write(ctx, in, member, start, end); e != nil {
				return e
			}
			start = end
		}
		if now, e := in.Stat(); e != nil || !unchanged(st, now) {
			return errFolderChanged
		}
		return z.Close()
	})
}

// Keep validation and the missing backend distinct. No needtool reply is
// emitted on the offline link since that would trigger a client download.
func (f *FolderService) externalTask(ctx context.Context, id string, q station.TaskRequest) (out station.TaskResult, err error) {
	files, e, ok := q.ExternalArguments()
	if !ok || e != nil {
		return out, errFolderRequest
	}
	switch q.Task {
	case "语音转文字", "OCR文字识别", "图片放大":
		w, e := f.workspace()
		if e != nil {
			return out, e
		}
		defer w.close()
		if w.tools != nil && w.tools.tableOnly {
			w.tools = nil
		}
		return w.modelTask(ctx, id, q)
	}
	if f.tools != nil && !f.tools.tableOnly {
		switch q.Task {
		case "PDF合并", "PDF拆分", "PDF转图片", "文档转Word", "文档转PDF", "工具自检":
			w, e := f.workspace()
			if e != nil {
				return out, e
			}
			defer w.close()
			switch q.Task {
			case "PDF合并", "PDF拆分", "PDF转图片":
				return w.pdfTask(ctx, id, q)
			default:
				return w.documentTask(ctx, id, q)
			}
		case "视频信息", "视频转码", "视频预览", "视频抽帧", "视频截取", "视频缩略图", "提取音频", "加字幕", "字幕直显", "视频拼接", "按剪辑单渲染", "音频切分", "响度统一":
			w, e := f.workspace()
			if e != nil {
				return out, e
			}
			defer w.close()
			return w.mediaTask(ctx, id, q)
		}
	}
	if q.Task == "音频切分" && strings.EqualFold(path.Ext(files[0]), ".wav") {
		return f.splitWave(ctx, id, q)
	}
	// The table-only Windows profile deliberately contains no MediaInfo.exe.
	// Keep the read-only MP4/MOV probe available in that profile instead of
	// turning an otherwise independent video-info task into an unsupported one.
	if q.Task == "视频信息" && (f.tools == nil || f.tools.tableOnly) {
		return f.offlineVideoInfo(ctx, q)
	}
	var total int64
	for _, v := range files {
		limit := int64(512 << 20)
		switch strings.ToLower(path.Ext(v)) {
		case ".pdf":
			limit = 256 << 20
		case ".md":
			limit = 16 << 20
		case ".csv":
			limit = 64 << 10
		case ".srt":
			limit = 1 << 20
		case ".jpeg", ".jpg", ".png":
			limit = 64 << 20
		}
		in, st, e := f.input(v, limit)
		if e != nil {
			return out, e
		}
		total += st.Size()
		if q.Task == "按剪辑单渲染" {
			raw, e := io.ReadAll(io.LimitReader(in, limit+1))
			in.Close()
			if e != nil {
				return out, e
			}
			edits, e := station.ParseEditList(raw)
			if e != nil {
				return out, fileFailure("badrequest", e.Error())
			}
			for _, edit := range edits {
				src, _, e := f.input(edit.Source, 512<<20)
				if e != nil {
					return out, e
				}
				src.Close()
			}
		} else {
			in.Close()
		}
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
	}
	if q.Task == "视频拼接" && total > 2<<30 {
		return out, errTooLarge
	}
	names := []string{}
	for _, pin := range station.ToolPlan(q.Task, false) {
		names = append(names, pin.File)
	}
	return out, fileFailure("unsupported", "已核对参数，离线环境未接入 "+strings.Join(names, "、"))
}

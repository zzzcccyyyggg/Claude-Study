package vmagent

// This file contains the small, read-only media probe used when the station
// has no MediaInfo installation. It reads only bounded ISO Base Media or EBML
// metadata. Encoding, decoding and frame extraction continue to use the
// pinned station tools when those tools are available.

import (
	"context"
	"encoding/binary"
	"io"
	"math"
	"path"
	"strings"
	"unicode/utf8"
	"wscompute/station"
)

const offlineProbeLimit = 64 << 20

type mp4Track struct {
	handler       string
	codec         string
	width, height int
}

type mp4Movie struct {
	timescale uint64
	duration  uint64
	tracks    []mp4Track
}

// forEachISOBox walks one complete ISO BMFF box region. Extended-size and
// size-to-end boxes are accepted, while truncated or overflowing boxes are
// rejected before any payload is inspected.
func forEachISOBox(raw []byte, fn func(typ string, payload []byte) error) error {
	for len(raw) > 0 {
		if len(raw) < 8 {
			return errMedia
		}
		size := uint64(binary.BigEndian.Uint32(raw))
		typ := string(raw[4:8])
		header := 8
		if size == 1 {
			if len(raw) < 16 {
				return errMedia
			}
			size = binary.BigEndian.Uint64(raw[8:16])
			header = 16
		} else if size == 0 {
			size = uint64(len(raw))
		}
		if size < uint64(header) || size > uint64(len(raw)) {
			return errMedia
		}
		if err := fn(typ, raw[header:size]); err != nil {
			return err
		}
		raw = raw[size:]
	}
	return nil
}

func u32(raw []byte, off int) (uint32, bool) {
	if off < 0 || off+4 > len(raw) {
		return 0, false
	}
	return binary.BigEndian.Uint32(raw[off:]), true
}

func u64(raw []byte, off int) (uint64, bool) {
	if off < 0 || off+8 > len(raw) {
		return 0, false
	}
	return binary.BigEndian.Uint64(raw[off:]), true
}

func parseMP4Movie(raw []byte) (mp4Movie, error) {
	var movie mp4Movie
	foundFTYP, foundMOOV := false, false
	err := forEachISOBox(raw, func(typ string, payload []byte) error {
		switch typ {
		case "ftyp":
			if len(payload) < 8 {
				return errMedia
			}
			foundFTYP = true
		case "moov":
			foundMOOV = true
			return parseMP4Moov(payload, &movie)
		}
		return nil
	})
	if err != nil || !foundFTYP || !foundMOOV || movie.timescale == 0 || movie.duration == 0 {
		return movie, errMedia
	}
	return movie, nil
}

func parseMP4Moov(raw []byte, movie *mp4Movie) error {
	return forEachISOBox(raw, func(typ string, payload []byte) error {
		switch typ {
		case "mvhd":
			if len(payload) < 20 {
				return errMedia
			}
			version := payload[0]
			switch version {
			case 0:
				ts, ok := u32(payload, 12)
				d, dok := u32(payload, 16)
				if !ok || !dok {
					return errMedia
				}
				movie.timescale, movie.duration = uint64(ts), uint64(d)
			case 1:
				if len(payload) < 32 {
					return errMedia
				}
				ts, ok := u32(payload, 20)
				d, dok := u64(payload, 24)
				if !ok || !dok {
					return errMedia
				}
				movie.timescale, movie.duration = uint64(ts), d
			default:
				return errMedia
			}
		case "trak":
			track, err := parseMP4Track(payload)
			if err != nil {
				return err
			}
			movie.tracks = append(movie.tracks, track)
		}
		return nil
	})
}

func parseMP4Track(raw []byte) (mp4Track, error) {
	var track mp4Track
	err := forEachISOBox(raw, func(typ string, payload []byte) error {
		switch typ {
		case "tkhd":
			return parseMP4TrackHeader(payload, &track)
		case "mdia":
			return parseMP4Media(payload, &track)
		}
		return nil
	})
	if err != nil || track.handler == "" {
		return track, errMedia
	}
	// Audio and metadata tracks have no visual dimensions in tkhd.  They are
	// still valid members of a movie and must not make the read-only video
	// probe reject an otherwise usable video track.  A visual track continues
	// to require positive dimensions below.
	if track.handler == "vide" && (track.width < 1 || track.height < 1) {
		return track, errMedia
	}
	return track, nil
}

func parseMP4TrackHeader(raw []byte, track *mp4Track) error {
	if len(raw) < 8 {
		return errMedia
	}
	var off int
	switch raw[0] {
	case 0:
		off = 76
	case 1:
		off = 88
	default:
		return errMedia
	}
	width, ok := u32(raw, off)
	height, hok := u32(raw, off+4)
	if !ok || !hok {
		return errMedia
	}
	if width == 0 || height == 0 {
		// Non-visual tracks legally carry zero width and height.
		track.width, track.height = 0, 0
		return nil
	}
	track.width, track.height = int(width>>16), int(height>>16)
	if track.width < 1 || track.height < 1 || track.width > 65535 || track.height > 65535 {
		return errMedia
	}
	return nil
}

func parseMP4Media(raw []byte, track *mp4Track) error {
	return forEachISOBox(raw, func(typ string, payload []byte) error {
		switch typ {
		case "hdlr":
			if len(payload) < 12 {
				return errMedia
			}
			track.handler = string(payload[8:12])
		case "minf":
			return parseMP4Minf(payload, track)
		}
		return nil
	})
}

func parseMP4Minf(raw []byte, track *mp4Track) error {
	return forEachISOBox(raw, func(typ string, payload []byte) error {
		if typ != "stbl" {
			return nil
		}
		return forEachISOBox(payload, func(typ string, payload []byte) error {
			if typ != "stsd" || len(payload) < 8 {
				return nil
			}
			count, ok := u32(payload, 4)
			if !ok || count < 1 || len(payload) < 16 {
				return errMedia
			}
			entry := payload[8:]
			size, ok := u32(entry, 0)
			if !ok || size < 8 || int(size) > len(entry) {
				return errMedia
			}
			track.codec = normalizeMP4Codec(string(entry[4:8]))
			return nil
		})
	})
}

func normalizeMP4Codec(codec string) string {
	switch strings.ToLower(codec) {
	case "avc1", "avc2", "avc3", "avc4":
		return "AVC"
	case "hev1", "hvc1":
		return "HEVC"
	case "vp09", "vp9 ":
		return "VP9"
	case "av01":
		return "AV1"
	case "mp4v":
		return "MPEG-4 Visual"
	default:
		return codec
	}
}

func parseOfflineMP4(raw []byte, ext string) (station.VideoInfo, error) {
	if ext != ".mp4" && ext != ".mov" || len(raw) > offlineProbeLimit {
		return station.VideoInfo{}, errMedia
	}
	movie, err := parseMP4Movie(raw)
	if err != nil {
		return station.VideoInfo{}, err
	}
	var video *mp4Track
	for i := range movie.tracks {
		t := &movie.tracks[i]
		if t.handler == "vide" && video == nil {
			video = t
		}
	}
	if video == nil || video.codec == "" || video.width < 1 || video.height < 1 {
		return station.VideoInfo{}, errMedia
	}
	if movie.duration > uint64(^uint64(0)/1000) {
		return station.VideoInfo{}, errMedia
	}
	ms := movie.duration * 1000 / movie.timescale
	if ms < 1 || ms > uint64(^uint64(0)>>1) {
		return station.VideoInfo{}, errMedia
	}
	return station.VideoInfo{DurationMS: int64(ms), Width: video.width, Height: video.height, Codec: video.codec}, nil
}

// EBML uses a leading marker bit to encode the width of both element IDs and
// element sizes. The small reader below is deliberately limited to the
// metadata needed for a read-only WebM/MKV video probe. It never interprets
// Cluster payloads, and it rejects truncated or overflowing elements before
// handing their contents to a caller.
const (
	ebmlHeaderID   = 0x1a45dfa3
	ebmlSegmentID  = 0x18538067
	ebmlClusterID  = 0x1f43b675
	ebmlDocTypeID  = 0x4282
	ebmlInfoID     = 0x1549a966
	ebmlTracksID   = 0x1654ae6b
	ebmlTrackID    = 0xae
	ebmlScaleID    = 0x2ad7b1
	ebmlDurationID = 0x4489
	ebmlTypeID     = 0x83
	ebmlCodecID    = 0x86
	ebmlVideoID    = 0xe0
	ebmlWidthID    = 0xb0
	ebmlHeightID   = 0xba
)

func ebmlVINTWidth(first byte) int {
	for i := 1; i <= 8; i++ {
		if first&(0x80>>uint(i-1)) != 0 {
			return i
		}
	}
	return 0
}

func ebmlElementID(raw []byte) (uint32, int, bool) {
	if len(raw) == 0 {
		return 0, 0, false
	}
	w := ebmlVINTWidth(raw[0])
	if w < 1 || w > 4 || len(raw) < w {
		return 0, 0, false
	}
	var id uint32
	for _, b := range raw[:w] {
		id = id<<8 | uint32(b)
	}
	return id, w, true
}

func ebmlElementSize(raw []byte) (size uint64, width int, unknown, ok bool) {
	if len(raw) == 0 {
		return 0, 0, false, false
	}
	w := ebmlVINTWidth(raw[0])
	if w < 1 || w > 8 || len(raw) < w {
		return 0, 0, false, false
	}
	mask := byte(0xff >> uint(w))
	size = uint64(raw[0] & mask)
	for _, b := range raw[1:w] {
		size = size<<8 | uint64(b)
	}
	unknown = size == (uint64(1)<<(7*uint(w)))-1
	return size, w, unknown, true
}

func forEachEBMLElement(raw []byte, allowUnknownSegment bool, fn func(uint32, []byte) error) error {
	for len(raw) > 0 {
		id, idWidth, ok := ebmlElementID(raw)
		if !ok {
			return errMedia
		}
		size, sizeWidth, unknown, ok := ebmlElementSize(raw[idWidth:])
		if !ok {
			return errMedia
		}
		header := idWidth + sizeWidth
		if unknown {
			if !allowUnknownSegment || id != ebmlSegmentID && id != ebmlClusterID {
				return errMedia
			}
			if err := fn(id, raw[header:]); err != nil {
				return err
			}
			return nil
		}
		if size > uint64(len(raw)-header) {
			return errMedia
		}
		if err := fn(id, raw[header:header+int(size)]); err != nil {
			return err
		}
		raw = raw[header+int(size):]
	}
	return nil
}

func ebmlUnsigned(raw []byte) (uint64, bool) {
	if len(raw) < 1 || len(raw) > 8 {
		return 0, false
	}
	var n uint64
	for _, b := range raw {
		n = n<<8 | uint64(b)
	}
	return n, true
}

type webmTrack struct {
	typ       uint64
	codec     string
	width     uint64
	height    uint64
	widthSet  bool
	heightSet bool
}

type webmMovie struct {
	timecodeScale uint64
	duration      float64
	durationSet   bool
	video         *webmTrack
}

func parseWebMInfo(raw []byte, movie *webmMovie) error {
	return forEachEBMLElement(raw, false, func(id uint32, payload []byte) error {
		switch id {
		case ebmlScaleID:
			n, ok := ebmlUnsigned(payload)
			if !ok || n == 0 {
				return errMedia
			}
			movie.timecodeScale = n
		case ebmlDurationID:
			var duration float64
			switch len(payload) {
			case 4:
				duration = float64(math.Float32frombits(binary.BigEndian.Uint32(payload)))
			case 8:
				duration = math.Float64frombits(binary.BigEndian.Uint64(payload))
			default:
				return errMedia
			}
			if math.IsNaN(duration) || math.IsInf(duration, 0) || duration <= 0 {
				return errMedia
			}
			movie.duration, movie.durationSet = duration, true
		}
		return nil
	})
}

func parseEBMLHeader(raw []byte) error {
	docType := ""
	err := forEachEBMLElement(raw, false, func(id uint32, payload []byte) error {
		if id != ebmlDocTypeID {
			return nil
		}
		if len(payload) == 0 || !utf8.Valid(payload) {
			return errMedia
		}
		docType = strings.ToLower(string(payload))
		return nil
	})
	if err != nil || docType != "webm" && docType != "matroska" {
		return errMedia
	}
	return nil
}

func parseWebMVideo(raw []byte, track *webmTrack) error {
	return forEachEBMLElement(raw, false, func(id uint32, payload []byte) error {
		switch id {
		case ebmlWidthID:
			n, ok := ebmlUnsigned(payload)
			if !ok {
				return errMedia
			}
			track.width, track.widthSet = n, true
		case ebmlHeightID:
			n, ok := ebmlUnsigned(payload)
			if !ok {
				return errMedia
			}
			track.height, track.heightSet = n, true
		}
		return nil
	})
}

func parseWebMTrack(raw []byte) (webmTrack, error) {
	var track webmTrack
	err := forEachEBMLElement(raw, false, func(id uint32, payload []byte) error {
		switch id {
		case ebmlTypeID:
			n, ok := ebmlUnsigned(payload)
			if !ok {
				return errMedia
			}
			track.typ = n
		case ebmlCodecID:
			if len(payload) == 0 || !utf8.Valid(payload) {
				return errMedia
			}
			track.codec = string(payload)
		case ebmlVideoID:
			return parseWebMVideo(payload, &track)
		}
		return nil
	})
	return track, err
}

func parseWebMTracks(raw []byte, movie *webmMovie) error {
	return forEachEBMLElement(raw, false, func(id uint32, payload []byte) error {
		if id != ebmlTrackID {
			return nil
		}
		track, err := parseWebMTrack(payload)
		if err != nil {
			return err
		}
		if track.typ == 1 && movie.video == nil {
			movie.video = &track
		}
		return nil
	})
}

func normalizeWebMCodec(codec string) string {
	switch strings.ToUpper(codec) {
	case "V_AV1":
		return "AV1"
	case "V_VP8":
		return "VP8"
	case "V_VP9":
		return "VP9"
	case "V_MPEG4/ISO/AVC":
		return "AVC"
	case "V_MPEG4/ISO/ASP":
		return "MPEG-4 Visual"
	default:
		return codec
	}
}

func parseOfflineWebM(raw []byte, ext string) (station.VideoInfo, error) {
	if ext != ".webm" && ext != ".mkv" || len(raw) > offlineProbeLimit {
		return station.VideoInfo{}, errMedia
	}
	movie := webmMovie{timecodeScale: 1000000}
	foundHeader, foundSegment := false, false
	err := forEachEBMLElement(raw, true, func(id uint32, payload []byte) error {
		switch id {
		case ebmlHeaderID:
			if foundHeader || len(payload) == 0 || parseEBMLHeader(payload) != nil {
				return errMedia
			}
			foundHeader = true
		case ebmlSegmentID:
			if !foundHeader || foundSegment {
				return errMedia
			}
			foundSegment = true
			return forEachEBMLElement(payload, true, func(child uint32, data []byte) error {
				switch child {
				case ebmlInfoID:
					return parseWebMInfo(data, &movie)
				case ebmlTracksID:
					return parseWebMTracks(data, &movie)
				}
				return nil
			})
		}
		return nil
	})
	if err != nil || !foundHeader || !foundSegment || !movie.durationSet || movie.video == nil {
		return station.VideoInfo{}, errMedia
	}
	video := movie.video
	if video.codec == "" || !video.widthSet || !video.heightSet || video.width < 1 || video.height < 1 || video.width > 65535 || video.height > 65535 {
		return station.VideoInfo{}, errMedia
	}
	ms := movie.duration * float64(movie.timecodeScale) / 1e6
	if math.IsNaN(ms) || math.IsInf(ms, 0) || ms < 1 || ms > float64(^uint64(0)>>1) {
		return station.VideoInfo{}, errMedia
	}
	return station.VideoInfo{DurationMS: int64(ms), Width: int(video.width), Height: int(video.height), Codec: normalizeWebMCodec(video.codec)}, nil
}

func parseOfflineVideo(raw []byte, ext string) (station.VideoInfo, error) {
	switch ext {
	case ".mp4", ".mov":
		return parseOfflineMP4(raw, ext)
	case ".mkv", ".webm":
		return parseOfflineWebM(raw, ext)
	default:
		return station.VideoInfo{}, errMedia
	}
}

func (f *FolderService) offlineVideoInfo(ctx context.Context, q station.TaskRequest) (station.TaskResult, error) {
	var out station.TaskResult
	if err := ctx.Err(); err != nil {
		return out, err
	}
	fd, st, err := f.input(q.Args[0], 512<<20)
	if err != nil {
		return out, err
	}
	data, readErr := io.ReadAll(io.LimitReader(fd, offlineProbeLimit+1))
	closeErr := checkedClose(fd, st)
	if readErr != nil {
		return out, readErr
	}
	if closeErr != nil {
		return out, closeErr
	}
	info, err := parseOfflineVideo(data, strings.ToLower(path.Ext(q.Args[0])))
	if err != nil {
		return out, err
	}
	out.Video = &info
	return out, nil
}

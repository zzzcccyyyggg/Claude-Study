package vmagent

// This file contains the small, read-only media probe used when the station
// has no MediaInfo installation. It intentionally handles the ISO Base Media
// File Format only. Encoding, decoding and frame extraction continue to use
// the pinned station tools when those tools are available.

import (
	"context"
	"encoding/binary"
	"io"
	"path"
	"strings"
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
	info, err := parseOfflineMP4(data, strings.ToLower(path.Ext(q.Args[0])))
	if err != nil {
		return out, err
	}
	out.Video = &info
	return out, nil
}

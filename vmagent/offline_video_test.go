package vmagent

import (
	"encoding/binary"
	"errors"
	"math"
	"testing"
	"wscompute/station"
)

func offlineMP4Box(typ string, payload []byte) []byte {
	b := make([]byte, 8+len(payload))
	binary.BigEndian.PutUint32(b, uint32(len(b)))
	copy(b[4:8], typ)
	copy(b[8:], payload)
	return b
}

func offlineMP4Fixture() []byte {
	ftyp := make([]byte, 8)
	copy(ftyp, []byte("isom\x00\x00\x02\x00"))

	mvhd := make([]byte, 20)
	binary.BigEndian.PutUint32(mvhd[12:], 1000)
	binary.BigEndian.PutUint32(mvhd[16:], 2500)
	tkhd := make([]byte, 84)
	binary.BigEndian.PutUint32(tkhd[76:], 1920<<16)
	binary.BigEndian.PutUint32(tkhd[80:], 1080<<16)
	hdlr := make([]byte, 12)
	copy(hdlr[8:], "vide")
	entry := make([]byte, 40)
	binary.BigEndian.PutUint32(entry, uint32(len(entry)))
	copy(entry[4:], "avc1")
	stsd := make([]byte, 8+len(entry))
	binary.BigEndian.PutUint32(stsd[4:], 1)
	copy(stsd[8:], entry)
	stbl := offlineMP4Box("stbl", offlineMP4Box("stsd", stsd))
	minf := offlineMP4Box("minf", stbl)
	mdia := offlineMP4Box("mdia", append(offlineMP4Box("hdlr", hdlr), minf...))
	trak := offlineMP4Box("trak", append(offlineMP4Box("tkhd", tkhd), mdia...))
	moovPayload := append(offlineMP4Box("mvhd", mvhd), trak...)
	return append(offlineMP4Box("ftyp", ftyp), offlineMP4Box("moov", moovPayload)...)
}

func offlineMP4FixtureWithAudio() []byte {
	// Keep the video track fixture above and add a normal audio trak.  Audio
	// tkhd boxes carry zero width and height, which is valid ISO BMFF and must
	// not make the video-only probe reject the movie.
	mvhd := make([]byte, 20)
	binary.BigEndian.PutUint32(mvhd[12:], 1000)
	binary.BigEndian.PutUint32(mvhd[16:], 2500)
	tkhd := make([]byte, 84)
	hdlr := make([]byte, 12)
	copy(hdlr[8:], "soun")
	entry := make([]byte, 40)
	binary.BigEndian.PutUint32(entry, uint32(len(entry)))
	copy(entry[4:], "mp4a")
	stsd := make([]byte, 8+len(entry))
	binary.BigEndian.PutUint32(stsd[4:], 1)
	copy(stsd[8:], entry)
	stbl := offlineMP4Box("stbl", offlineMP4Box("stsd", stsd))
	minf := offlineMP4Box("minf", stbl)
	mdia := offlineMP4Box("mdia", append(offlineMP4Box("hdlr", hdlr), minf...))
	audioTrak := offlineMP4Box("trak", append(offlineMP4Box("tkhd", tkhd), mdia...))
	// Replace the original moov with one containing both tracks.  This keeps
	// the fixture independent from any external media files.
	ftyp := make([]byte, 8)
	copy(ftyp, []byte("isom\x00\x00\x02\x00"))
	video := offlineMP4Fixture()
	moovStart := len(offlineMP4Box("ftyp", ftyp))
	videoMoov := video[moovStart:]
	moovPayload := videoMoov[8:]
	return append(offlineMP4Box("ftyp", ftyp), offlineMP4Box("moov", append(append([]byte{}, moovPayload...), audioTrak...))...)
}

func offlineEBMLElement(id []byte, payload []byte) []byte {
	if len(payload) >= 127 {
		panic("fixture payload too large")
	}
	return append(append(append([]byte{}, id...), byte(0x80|len(payload))), payload...)
}

func offlineWebMFixture() []byte {
	duration := make([]byte, 8)
	binary.BigEndian.PutUint64(duration, math.Float64bits(2500))
	info := append(
		offlineEBMLElement([]byte{0x2a, 0xd7, 0xb1}, []byte{0x0f, 0x42, 0x40}),
		offlineEBMLElement([]byte{0x44, 0x89}, duration)...)
	video := append(
		offlineEBMLElement([]byte{0xb0}, []byte{0x05, 0x00}),
		offlineEBMLElement([]byte{0xba}, []byte{0x02, 0xd0})...)
	track := append(
		offlineEBMLElement([]byte{0x83}, []byte{0x01}),
		offlineEBMLElement([]byte{0x86}, []byte("V_VP9"))...)
	track = append(track, offlineEBMLElement([]byte{0xe0}, video)...)
	tracks := offlineEBMLElement([]byte{0x16, 0x54, 0xae, 0x6b}, offlineEBMLElement([]byte{0xae}, track))
	segment := append(offlineEBMLElement([]byte{0x15, 0x49, 0xa9, 0x66}, info), tracks...)
	// Real WebM files commonly use an unknown-sized final Cluster. Metadata
	// probing must consume it without attempting to decode media blocks.
	segment = append(segment, []byte{0x1f, 0x43, 0xb6, 0x75, 0xff, 0x00}...)
	header := offlineEBMLElement([]byte{0x42, 0x82}, []byte("webm"))
	return append(offlineEBMLElement([]byte{0x1a, 0x45, 0xdf, 0xa3}, header), offlineEBMLElement([]byte{0x18, 0x53, 0x80, 0x67}, segment)...)
}

func TestOfflineMP4VideoInfo(t *testing.T) {
	info, err := parseOfflineMP4(offlineMP4Fixture(), ".mp4")
	if err != nil {
		t.Fatal(err)
	}
	if info.DurationMS != 2500 || info.Width != 1920 || info.Height != 1080 || info.Codec != "AVC" {
		t.Fatalf("unexpected info %+v", info)
	}
	if _, err = parseOfflineMP4(offlineMP4Fixture(), ".mkv"); err == nil {
		t.Fatal("accepted unsupported container")
	}
}

func TestOfflineMP4VideoInfoAllowsAudioTrack(t *testing.T) {
	info, err := parseOfflineMP4(offlineMP4FixtureWithAudio(), ".mp4")
	if err != nil {
		t.Fatal(err)
	}
	if info.DurationMS != 2500 || info.Width != 1920 || info.Height != 1080 || info.Codec != "AVC" {
		t.Fatalf("unexpected info %+v", info)
	}
}

func TestOfflineWebMVideoInfo(t *testing.T) {
	info, err := parseOfflineWebM(offlineWebMFixture(), ".webm")
	if err != nil {
		t.Fatal(err)
	}
	if info.DurationMS != 2500 || info.Width != 1280 || info.Height != 720 || info.Codec != "VP9" {
		t.Fatalf("unexpected info %+v", info)
	}
	if _, err = parseOfflineWebM(offlineWebMFixture(), ".mp4"); err == nil {
		t.Fatal("accepted unsupported container")
	}
	for _, bad := range [][]byte{
		offlineEBMLElement([]byte{0x1a, 0x45, 0xdf, 0xa3}, nil),
		append(offlineWebMFixture(), 0),
	} {
		if _, err = parseOfflineWebM(bad, ".webm"); err == nil {
			t.Fatalf("accepted malformed EBML %x", bad)
		}
	}
}

func TestOfflineVideoInfoTaskWithoutMediaInfo(t *testing.T) {
	f := newTestFolder(t, -1)
	const name = "素材/样片.mp4"
	if err := f.desktop.WriteFile(name, offlineMP4Fixture(), 0600); err != nil {
		t.Fatal(err)
	}
	out, err := f.perform(t.Context(), "probe", station.TaskRequest{Task: "视频信息", Args: []string{name}})
	if err != nil || out.Video == nil {
		t.Fatal(err, out)
	}
	if out.Video.DurationMS != 2500 || out.Video.Width != 1920 || out.Video.Height != 1080 || out.Video.Codec != "AVC" {
		t.Fatal(out.Video)
	}
	if err := out.Finish(false); err != nil {
		t.Fatal(err)
	}
	const webmName = "素材/样片.webm"
	if err := f.desktop.WriteFile(webmName, offlineWebMFixture(), 0600); err != nil {
		t.Fatal(err)
	}
	out, err = f.perform(t.Context(), "webm-probe", station.TaskRequest{Task: "视频信息", Args: []string{webmName}})
	if err != nil || out.Video == nil || out.Video.DurationMS != 2500 || out.Video.Width != 1280 || out.Video.Height != 720 || out.Video.Codec != "VP9" {
		t.Fatalf("webm probe failed: %+v %v", out.Video, err)
	}
	if err := out.Finish(false); err != nil {
		t.Fatal(err)
	}
	if err := f.desktop.WriteFile(name, []byte("not a movie"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := f.perform(t.Context(), "bad", station.TaskRequest{Task: "视频信息", Args: []string{name}}); !errors.Is(err, errMedia) {
		t.Fatalf("expected media error, got %v", err)
	}
}

func TestOfflineVideoInfoTaskWithTableOnlyProfile(t *testing.T) {
	f := newTestFolder(t, -1)
	f.tools = &desktopTools{files: map[string]verifiedFile{}, tableOnly: true}
	const name = "素材/表格环境样片.mp4"
	if err := f.desktop.WriteFile(name, offlineMP4FixtureWithAudio(), 0600); err != nil {
		t.Fatal(err)
	}
	out, err := f.perform(t.Context(), "table-only-probe", station.TaskRequest{Task: "视频信息", Args: []string{name}})
	if err != nil || out.Video == nil || out.Video.Width != 1920 || out.Video.Height != 1080 {
		t.Fatalf("table-only video probe failed: %+v %v", out.Video, err)
	}
}

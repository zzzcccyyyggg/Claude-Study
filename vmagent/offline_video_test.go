package vmagent

import (
	"encoding/binary"
	"errors"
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

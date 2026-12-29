package wxbridge

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestInboundDownloadClock(t *testing.T) {
	for _, tc := range []struct {
		ready, elapsed, polls int
		reason                string
	}{
		{0, 0, 1, ""}, {1, 1000, 2, ""}, {999, 1000, 2, ""}, {1000, 1000, 2, ""},
		{1001, 2000, 3, ""}, {19000, 19000, 20, ""}, {19001, 20000, 21, ""},
		{20000, 20000, 21, ""}, {20001, 20000, 21, "not-downloaded"},
	} {
		payload := []byte("plain test bytes")
		result, err := Fetch(FetchInput{Kind: "file", Name: "待检查.xlsx", Data: payload, ReadyMS: tc.ready}, true)
		if err != nil || result.Reason != tc.reason || result.ElapsedMS != tc.elapsed || result.Polls != tc.polls {
			t.Fatal(tc, result, err)
		}
		if tc.reason == "" {
			if result.Attachment.Name != "待检查.xlsx" || !bytes.Equal(result.Attachment.Data, payload) {
				t.Fatal(result)
			}
			payload[0] ^= 1
			if result.Attachment.Data[0] != 'p' {
				t.Fatal("retained mutable caller data")
			}
		} else if result.Attachment.Name != "" || result.Attachment.Data != nil {
			t.Fatal("failed fetch exposed bytes")
		}
	}
}

func TestInboundDownloadEmptyOrMissing(t *testing.T) {
	v := FetchInput{Kind: "file", Name: "零字节.txt", Data: []byte{}}
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var copy FetchInput
	if err = json.Unmarshal(raw, &copy); err != nil {
		t.Fatal(err)
	}
	got, err := Fetch(copy, true)
	if err != nil || got.Reason != "" || got.Attachment.Data == nil || got.Polls != 1 {
		t.Fatal(got, err)
	}
	copy.Data = nil
	got, err = Fetch(copy, true)
	if err != nil || got.Reason != "not-downloaded" || got.Polls != 21 {
		t.Fatal(got, err)
	}
	got, err = Fetch(copy, false)
	if err != nil || got.Reason != "not-configured" || got.Polls != 0 || got.ElapsedMS != 0 {
		t.Fatal(got, err)
	}
	pic := FetchInput{Kind: "image", ReadyMS: 10000}
	got, err = Fetch(pic, true)
	if err != nil || got.Reason != "not-fetched" || got.Polls != 0 || got.ElapsedMS != 0 {
		t.Fatal(got, err)
	}
	pic.Data = []byte("synthetic clipboard")
	got, err = Fetch(pic, true)
	if err != nil || got.Reason != "" || got.Attachment.Name != "" || got.Polls != 0 || got.ElapsedMS != 0 || !bytes.Equal(got.Attachment.Data, pic.Data) {
		t.Fatal(got, err)
	}
	pic.Data[0] ^= 1
	if got.Attachment.Data[0] != 's' {
		t.Fatal("retained clipboard data")
	}
}

func TestInboundRefusalAndNoDisclosure(t *testing.T) {
	for _, fault := range []string{"missing", "denied", "symlink", "path", "not-fetched", "not-regular", "outside", "too-big"} {
		in := FetchInput{Kind: "file", Name: "示例.txt", Data: []byte("payload"), Fault: fault}
		got, err := Fetch(in, true)
		reason, polls := "not-fetched", 1
		if fault == "too-big" {
			reason = "too-big"
		}
		if fault == "missing" {
			reason, polls = "not-downloaded", 21
		}
		if err != nil || got.Reason != reason || got.Polls != polls || got.Text == "" || got.Attachment.Data != nil || got.Attachment.Name != "" {
			t.Fatal(fault, got, err)
		}
		raw, err := json.Marshal(got)
		if err != nil || strings.Contains(string(raw), in.Name) || strings.Contains(string(raw), "payload") {
			t.Fatal(string(raw), err)
		}
	}
	for _, name := range []string{"../other.txt", "mock/path.txt", "dir\\file.txt", "a:b", "bad\x00name", ".."} {
		in := FetchInput{Kind: "file", Name: name, Data: []byte("fixture")}
		if r, err := Fetch(in, true); err != nil || r.Reason != "not-fetched" || InboundCandidate(name, 2) != "" {
			t.Fatal(name, r, err)
		}
	}
	for _, in := range []FetchInput{{Kind: "link"}, {Kind: "file", ReadyMS: -1}, {Kind: "file", Fault: "invented"}} {
		if _, err := Fetch(in, true); err == nil {
			t.Fatal(in)
		}
	}
	if r, err := Fetch(FetchInput{Kind: "file", Name: "large.txt", Data: make([]byte, (20<<20)+1)}, true); err != nil || r.Reason != "too-big" {
		t.Fatal(r, err)
	}
}

func TestInboundCandidatesAndTransportErrors(t *testing.T) {
	for base, want := range map[string]string{"示例.txt": "示例-2.txt", "明细.2026.csv": "明细.2026-2.csv", "无扩展名": "无扩展名-2", ".label": ".label-2", "first.": "first-2."} {
		if InboundCandidate(base, 1) != base || InboundCandidate(base, 2) != want || InboundCandidate(base, 0) != "" || InboundCandidate(base, 10) != "" {
			t.Fatal(base)
		}
	}
	if InboundCandidate("a.txt", 9) != "a-9.txt" || InboundRenameMax != 9 {
		t.Fatal("rename limit")
	}
	for code, want := range map[string]string{"not-configured": "not-configured", "exists-different": "name-taken", "too-big": "too-big", "bad-size": "too-big", "timeout": "unreachable", "other": "unreachable"} {
		if got := PutFailure(code); got != want || InboundError(got) == "" {
			t.Fatal(code, got)
		}
	}
	if PutFailure("") != "" || InboundError("") != "" || InboundError("user payload") != "" {
		t.Fatal("unrecognized codes leaked into notices")
	}
}

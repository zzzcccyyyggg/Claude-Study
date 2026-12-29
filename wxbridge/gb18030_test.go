package wxbridge

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"testing"
	"unicode/utf8"
)

const gbSample = "\xba\xcf\xb3\xc9\xd1\xf9\xb1\xbe" // 合成样本

func TestGB18030AttachmentText(t *testing.T) {
	for _, tc := range []struct{ wire, text string }{
		{"普通 UTF-8 文本", "普通 UTF-8 文本"},
		{"\xc2\xa2", "¢"},          // also a legal GB pair, UTF-8 has priority
		{"\xc2\xa2\xd6\xd0", "垄中"}, // decode the entire stream again
		{gbSample, "合成样本"},
		{"main: \xd6\xd0\xce\xc4 \xa2\xe3\r\n\x94\x39\xb4\x37", "main: 中文 €\r\n🌱"},
		{"\x81\x40\x81\x7e\x81\x80\x81\xfe\x82\x40\xfe\xfe", "\u4e02\u4e8a\u4e90\u4fa2\u4fa4\ue4c5"},
		{"\xa8\xbc\x81\x35\xf4\x37", "\ue7c7\u1e3f"},
		{"\x81\x30\x81\x30\x84\x31\xa4\x39", "\u0080\uffff"},
		{"\x90\x30\x81\x30\xe3\x32\x9a\x35", "\U00010000\U0010ffff"},
		{"\x84\x31\xa4\x37", "\ufffd"}, // a real encoded code point
	} {
		got, ok := DecodeAttachmentText([]byte(tc.wire))
		if !ok || string(got) != tc.text {
			t.Fatalf("input %x: got %q, %v", tc.wire, got, ok)
		}
	}
}

func TestGB18030RejectIncompleteAndInvalid(t *testing.T) {
	for _, raw := range []string{"", "\x00", gbSample + "\x00\t", "\x80", "\xff", "\x81", "\x81\x30", "\x81\x30\x81",
		"\x81\x7f", "\x81\xff", "\x81\x30\xff\x30", "\x81\x30\x81\x40", "\x84\x31\xa5\x30", "\x8f\x39\xfe\x39",
		"\xe3\x32\x9a\x36", "\xfe\x39\xfe\x39", gbSample + "\x81", "新\xba\xcf", "ok \x81\x30\x81\n"} {
		data := []byte(raw)
		if text, ok := DecodeAttachmentText(data); ok || text != nil {
			t.Fatalf("accepted bytes %x", data)
		}
		if fileKind(data) != "" {
			t.Fatalf("accepted file %x", data)
		}
		reason := "type"
		if len(data) == 0 {
			reason = "empty"
		}
		if inbound := testBridge(t).Handle(epoch, fileEvent("样本.txt", raw)); inbound.Action != "reply" || inbound.Reason != reason {
			t.Fatalf("bad incoming decision %x %v", data, inbound)
		}
		if d := NewOutbound(true).Check(epoch, "甲", "get", Attachment{Name: "样本.txt", Data: data}); d.Status != "held" || d.Reason != reason || d.ID != "" {
			t.Fatalf("bad outgoing decision %x %v", data, d)
		}
	}
}

func TestGB18030TransferAndContentCheck(t *testing.T) {
	b := testBridge(t)
	if r := b.Handle(epoch, fileEvent("样本.TXT", gbSample)); r.Action != "buffer" {
		t.Fatal(r)
	}
	rows := b.Flush(epoch, true)
	if len(rows) != 1 || len(rows[0].Attachments) != 1 || string(rows[0].Attachments[0].Data) != gbSample {
		t.Fatal("changed incoming bytes")
	}
	for _, ext := range []string{"txt", "md", "csv", "log", "json", "TXT", "bin", "pdf"} {
		o := NewOutbound(true)
		f := Attachment{Name: "sample." + ext, Data: []byte(gbSample)}
		d := o.Check(epoch, "甲", "auto", f)
		if ext == "bin" || ext == "pdf" {
			if d.Status != "held" || d.Reason != "name-ext-mismatch" {
				t.Fatal(d)
			}
			continue
		}
		if d.Status != "queued" || d.Media != "file" {
			t.Fatal(d)
		}
		got, ok := o.Take(epoch, "甲", d.ID)
		if !ok || !bytes.Equal(got.Data, f.Data) {
			t.Fatal("changed outgoing bytes")
		}
	}
	for _, raw := range []string{
		gbSample + "\n\xc3\xdc\xc2\xeb\xa3\xba\xd1\xf9\xc0\xfd\xc4\xda\xc8\xdd", // 密码：样例内容
		"\xc3\xdc\xd4\xbf=\xca\xbe\xc0\xfd\xce\xc4\xb1\xbe",                     // 密钥=示例文本
		"\x94\x39\xb4\x37\npassword=" + gbSample,
	} {
		for _, method := range []string{"auto", "mention", "get"} {
			o := NewOutbound(true)
			d := o.Check(epoch, "甲", method, Attachment{Name: "样本.txt", Data: []byte(raw)})
			if d.Status != "held" || d.Reason != "secret" || d.ID != "" {
				t.Fatalf("missed decoded finding on %s", method)
			}
		}
	}
}

// Hash every code point in wire order, including invalid four-byte holes
// as zero. These digests are independent of table compression and Go source.
func TestGB18030CompleteCodeSpace(t *testing.T) {
	pairs, quads := sha256.New(), sha256.New()
	var buf [4]byte
	for a := 0x81; a <= 0xfe; a++ {
		for b := 0x40; b <= 0xfe; b++ {
			if b == 0x7f {
				continue
			}
			decoded, ok := decodeGB18030([]byte{byte(a), byte(b)})
			cp, n := utf8.DecodeRune(decoded)
			if !ok || n != len(decoded) || cp > 0xffff {
				t.Fatalf("pair %x%x", a, b)
			}
			binary.BigEndian.PutUint16(buf[:2], uint16(cp))
			pairs.Write(buf[:2])
		}
	}
	if hex.EncodeToString(pairs.Sum(nil)) != "6f9763a961666ba3a710f7df6ee555342456d11eacac1a25429a71ae48ce1d17" {
		t.Fatal("two-byte codec differs from the reference")
	}
	valid := 0
	for ptr := 0; ptr < 126*10*126*10; ptr++ {
		raw := [4]byte{byte(0x81 + ptr/12600), byte(0x30 + ptr/1260%10), byte(0x81 + ptr/10%126), byte(0x30 + ptr%10)}
		decoded, ok := decodeGB18030(raw[:])
		var value uint32
		if ok {
			cp, n := utf8.DecodeRune(decoded)
			if !utf8.Valid(decoded) || n != len(decoded) {
				t.Fatalf("bad character %x", raw)
			}
			value = uint32(cp)
			valid++
		} else if decoded != nil {
			t.Fatalf("partial output %x", raw)
		}
		binary.BigEndian.PutUint32(buf[:], value)
		quads.Write(buf[:])
	}
	if valid != 1087996 || hex.EncodeToString(quads.Sum(nil)) != "834602297793108f40dec1e249a459a68a746c555f77a49871a6d41affc1ad3f" {
		t.Fatalf("four-byte codec differs from the reference (%d valid)", valid)
	}
}

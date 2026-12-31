package proto

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"time"
	"wscompute/vmproto"
)

type slow struct{ io.Reader }

func (r slow) Read(b []byte) (int, error) {
	if len(b) > 1 {
		b = b[:1]
	}
	return r.Reader.Read(b)
}
func frameOf(s string) []byte {
	return append(binary.BigEndian.AppendUint32(nil, uint32(len(s))), s...)
}

func TestStatusRequest(t *testing.T) {
	// The actual Python CLI sends a compact numeric id, with no body.
	exact := frameOf("{\"t\":\"status\",\"id\":1}")
	m, err := NewMsg("status", 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	if m.Decode(&struct{}{}) == nil {
		t.Fatal("expected missing body error")
	}
	var wire bytes.Buffer
	if err = WriteMsg(&wire, m); err != nil || !bytes.Equal(exact, wire.Bytes()) {
		t.Fatalf("%x %v", wire.Bytes(), err)
	}
	if _, err = NewMsg("x", 1, make(chan int)); err == nil {
		t.Fatal("unencodable body accepted")
	}
}
func TestPartialReadsAndLargeIDs(t *testing.T) {
	var out bytes.Buffer
	for _, id := range []uint64{0, 1, 9007199254740993, ^uint64(0)} {
		m, e := NewMsg("reply", id, ErrorBody{Code: "busy", Msg: "排队 <中文>"})
		if e != nil {
			t.Fatal(e)
		}
		if e = WriteMsg(&out, m); e != nil {
			t.Fatal(e)
		}
	}
	for _, id := range []uint64{0, 1, 9007199254740993, ^uint64(0)} {
		m, e := ReadMsg(slow{&out})
		var b ErrorBody
		if e != nil || m.ID != id || m.Decode(&b) != nil || b.Msg != "排队 <中文>" {
			t.Fatal(m, e)
		}
	}
	if _, e := ReadMsg(&out); !errors.Is(e, io.EOF) {
		t.Fatal(e)
	}
}
func TestMalformedFrames(t *testing.T) {
	for _, b := range [][]byte{{0, 0, 0, 0}, {0, 16, 0, 1}, {0, 0, 0, 1, 255}, {0, 0, 1}, {0, 0, 0, 4, '{', '}'},
		frameOf("{}"), frameOf("{\"t\":\"\"}"), frameOf("{\"t\":\"x\",\"id\":\"pc\"}"),
		frameOf("{\"t\":\"x\",\"id\":-1}"), frameOf("{\"t\":\"x\",\"id\":18446744073709551616}"),
		frameOf("{\"t\":\"x\"}{}")} {
		if _, err := ReadMsg(bytes.NewReader(b)); err == nil {
			t.Errorf("accepted %x", b)
		}
		if _, err := vmproto.ReadMsg(bytes.NewReader(b)); err == nil {
			t.Errorf("VM accepted %x", b)
		}
	}
	if _, err := ReadMsg(bytes.NewReader([]byte{0, 0, 0, 5})); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatal(err)
	}
	if WriteMsg(io.Discard, Msg{}) == nil || WriteMsg(io.Discard, Msg{T: "x", Body: json.RawMessage{255}}) == nil {
		t.Fatal("bad output accepted")
	}
}
func TestMaxFrame(t *testing.T) {
	template := "{\"t\":\"x\",\"body\":\"\"}"
	for _, extra := range []int{0, 1} {
		msg, _ := NewMsg("x", 0, strings.Repeat("X", MaxFrame-len(template)+extra))
		var out bytes.Buffer
		err := WriteMsg(&out, msg)
		if extra == 1 {
			if err == nil || out.Len() != 0 {
				t.Fatal("oversized frame written")
			}
		} else {
			if err != nil || out.Len() != MaxFrame+4 {
				t.Fatal(err, out.Len())
			}
			if _, err = ReadMsg(&out); err != nil {
				t.Fatal(err)
			}
		}
	}
}
func TestNegotiate(t *testing.T) {
	a := Hello{Role: "gate", Min: 1, Max: 4, Caps: []string{"a", "b", "c"}}
	b := Hello{Role: "station", Min: 2, Max: 3, Caps: []string{"b", "b", "d", "a"}}
	n, err := Negotiate(a, b)
	if err != nil || n.Version != 3 || !slices.Equal(n.Caps, []string{"b", "a"}) {
		t.Fatal(n, err)
	}
	if _, err = Negotiate(a, a); err == nil {
		t.Fatal("same roles")
	}
	b.Min = 5
	b.Max = 6
	if _, err = Negotiate(a, b); err == nil {
		t.Fatal("no overlap")
	}
}

func TestNegotiateRejectsMalformedHello(t *testing.T) {
	valid := Hello{Role: "station", Min: 1, Max: 3}
	for _, tc := range []struct {
		name  string
		local Hello
		peer  Hello
	}{
		{"empty local role", Hello{Min: 1, Max: 3}, valid},
		{"empty peer role", Hello{Role: "gate", Min: 1, Max: 3}, Hello{Min: 1, Max: 3}},
		{"zero local minimum", Hello{Role: "gate", Min: 0, Max: 3}, valid},
		{"negative local minimum", Hello{Role: "gate", Min: -1, Max: 3}, valid},
		{"reversed local range", Hello{Role: "gate", Min: 3, Max: 2}, valid},
		{"zero peer maximum", Hello{Role: "gate", Min: 1, Max: 3}, Hello{Role: "station", Min: 1, Max: 0}},
		{"reversed peer range", Hello{Role: "gate", Min: 1, Max: 3}, Hello{Role: "station", Min: 4, Max: 3}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := Negotiate(tc.local, tc.peer); err == nil {
				t.Fatal("malformed hello accepted")
			}
		})
	}
}
func TestRegionAndRTT(t *testing.T) {
	good := WorkspaceRegion{Timezone: "Asia/Shanghai", Locale: "zh_CN.UTF-8"}
	if !good.Valid() {
		t.Fatal(good)
	}
	for _, tz := range []string{"zone", "zone1970", "tzdata", "iso3166", "posixrules", "leapseconds", "../etc", "/UTC"} {
		good.Timezone = tz
		if good.Valid() {
			t.Fatal(tz)
		}
	}
	base := time.Unix(100, 0)
	s := Session{pings: []time.Time{base, base.Add(time.Second)}}
	s.gotPong(base.Add(2 * time.Millisecond))
	s.gotPong(base.Add(time.Second + 10*time.Millisecond))
	s.gotPong(base.Add(2 * time.Second))
	if s.RTT() != 3*time.Millisecond {
		t.Fatal(s.RTT())
	}
}

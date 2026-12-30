package gate

import (
	"bytes"
	"compress/zlib"
	"crypto/sha256"
	"fmt"
	"testing"
	"time"
)

func TestLocalProjectAbandonment(t *testing.T) {
	var slots transfers
	now := time.Now()
	first := uploadRequest{ID: "tx", Project: "a", Size: transferChunk + 1, Hash: fmt.Sprintf("%064x", 1)}
	second := first
	second.Hash = fmt.Sprintf("%064x", 2)
	one, err := slots.newXfer(first, now)
	if err != nil {
		t.Fatal(err)
	}
	two, err := slots.newXfer(second, now)
	if err != nil {
		t.Fatal(err)
	}
	slots.abandonProject(one)
	if slots.slots[one] != nil || slots.slots[two] == nil {
		t.Fatal("cancellation released the wrong project reservation")
	}
	if _, code := slots.attach(two, 0, now); code != "" {
		t.Fatal(code)
	}
	defer slots.endXfer(two, 0)
	slots.abandonProject(two)
	if slots.slots[two] == nil {
		t.Fatal("active project lane lost its reservation")
	}
	token, err := slots.newXfer(uploadRequest{folder: "put", lanes: 1}, now)
	if err != nil {
		t.Fatal(err)
	}
	slots.abandonProject(token)
	if slots.slots[token] == nil {
		t.Fatal("released a station folder reservation")
	}
}

func TestUploadSlots(t *testing.T) {
	var slots transfers
	now := time.Unix(100, 0)
	one := uploadRequest{ID: "one", Size: transferChunk + 1, Hash: fmt.Sprintf("%064x", 1)}
	id, err := slots.newXfer(one, now)
	if err != nil || len(id) != 32 {
		t.Fatal(err, id)
	}
	if _, err = slots.newXfer(one, now); err == nil {
		t.Fatal("duplicate")
	}
	if q, code := slots.attach(id, 0, now); code != "" || q.uploadRequest != one {
		t.Fatal(q, code)
	}
	if _, code := slots.attach(id, 0, now); code != "busy" {
		t.Fatal("double attach")
	}
	if _, code := slots.attach(id, 1, now); code != "" {
		t.Fatal(code)
	}
	for _, i := range []int{-1, 2, 64} {
		if _, code := slots.attach(id, i, now); code != "badrequest" {
			t.Fatal(i, code)
		}
	}
	slots.endXfer(id, 0)
	pending, err := slots.newXfer(uploadRequest{ID: "two"}, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = slots.newXfer(uploadRequest{ID: "three"}, now); err == nil {
		t.Fatal("third slot")
	}
	now = now.Add(attachWait + time.Second)
	if _, code := slots.attach(pending, 0, now); code != "expired" {
		t.Fatal("expired")
	}
	if _, err = slots.newXfer(uploadRequest{ID: "three"}, now); err != nil {
		t.Fatal(err)
	}
	slots.release("three", "")
	if len(slots.slots) != 1 {
		t.Fatal("active upload discarded")
	}
	slots.endXfer(id, 1)
	if len(slots.slots) > 0 {
		t.Fatal("leaked slot")
	}
}
func TestChunkIntegrity(t *testing.T) {
	payload := bytes.Repeat([]byte("1234"), transferChunk/4)
	digest := fmt.Sprintf("%x", sha256.Sum256(payload))
	h := chunkHeader{Hash: digest}
	read := func(b []byte, size int, reject bool) {
		t.Helper()
		got, err := readChunk(bytes.NewReader(b), h, size)
		if reject != (err != nil) || !reject && !bytes.Equal(payload, got) {
			t.Fatal(size, len(got), err)
		}
	}
	read(payload, len(payload), false)
	read(payload, len(payload)+1, true)
	read(payload[:len(payload)-1], len(payload), true)
	var buf bytes.Buffer
	zw := zlib.NewWriter(&buf)
	if _, err := zw.Write(payload); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	h.Z = "zlib"
	h.N = buf.Len()
	read(buf.Bytes(), len(payload), false)
	read(buf.Bytes(), len(payload)/2, true)
	h.N++
	read(append(buf.Bytes(), 0), len(payload), true)
	h.N--
	h.Hash = fmt.Sprintf("%064d", 0)
	read(buf.Bytes(), len(payload), true)
	h.Hash = digest
	h.Z = "other"
	read(buf.Bytes(), len(payload), true)
}

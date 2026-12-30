package wxbridge

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"sort"
	"sync"
	"unicode/utf8"
)

// Regeneration is optional. The compiled program uses only Go's standard
// library and the pinned, generated table.
//go:generate python ../scripts/generate_gb18030.py

type gb18030Block struct{ first, last, base int }

const gb18030Pairs = 126 * 190

// Expand signed deltas only when a non-UTF-8 attachment needs the table.
// A zero delta introduces a run of consecutive code points. Reject malformed
// table data instead of returning a partial result or a replacement character.
var gb18030Table = sync.OnceValue(func() *[gb18030Pairs]uint16 {
	packed, err := base64.StdEncoding.DecodeString(gb18030PairData)
	if err != nil {
		return nil
	}
	table := new([gb18030Pairs]uint16)
	index := 0
	var cp int64
	for len(packed) > 0 {
		delta, n := binary.Varint(packed)
		if n <= 0 {
			return nil
		}
		packed = packed[n:]
		count := 1
		if delta == 0 {
			run, size := binary.Uvarint(packed)
			if size <= 0 || run == 0 || run > uint64(len(table)-index) {
				return nil
			}
			packed = packed[size:]
			count, delta = int(run), 1
		}
		for range count {
			cp += delta
			if index >= len(table) || cp < 128 || cp > 0xffff || !utf8.ValidRune(rune(cp)) {
				return nil
			}
			table[index] = uint16(cp)
			index++
		}
	}
	if index != len(table) {
		return nil
	}
	return table
})

func gb18030Quad(ptr int) rune {
	index := sort.Search(len(gb18030Blocks), func(i int) bool { return gb18030Blocks[i].last >= ptr })
	if index == len(gb18030Blocks) || ptr < gb18030Blocks[index].first {
		return 0
	}
	block := gb18030Blocks[index]
	return rune(block.base + ptr - block.first)
}

// DecodeAttachmentText follows the file guard's strict whole-document order.
// A valid UTF-8 result can alias data; use it only as a read-only inspection
// view. The attachment keeps its original bytes for hashing and delivery.
func DecodeAttachmentText(data []byte) ([]byte, bool) {
	if len(data) > 20<<20 {
		return nil, false
	}
	return DecodeWorkspaceText(data)
}

// DecodeWorkspaceText is an inspection view for the larger transfer
// directory. Content that cannot be sent must still be screened before
// it can be stored. Delivery uses the narrower DecodeAttachmentText.
func DecodeWorkspaceText(data []byte) ([]byte, bool) {
	if len(data) == 0 || len(data) > 25<<20 || bytes.IndexByte(data, 0) >= 0 {
		return nil, false
	}
	if utf8.Valid(data) {
		return data, true
	}
	return decodeGB18030(data)
}

func decodeGB18030(data []byte) ([]byte, bool) {
	// Two-byte sequences expand to at most three UTF-8 bytes. The other
	// forms never expand. Reject an invalid sequence anywhere in the input.
	out := make([]byte, 0, len(data)+len(data)/2)
	for len(data) > 0 {
		a := data[0]
		if a < 0x80 {
			out = append(out, a)
			data = data[1:]
			continue
		}
		if a < 0x81 || a > 0xfe || len(data) < 2 {
			return nil, false
		}
		b := data[1]
		var cp rune
		switch {
		case b >= 0x30 && b <= 0x39:
			if len(data) < 4 {
				return nil, false
			}
			c, d := data[2], data[3]
			if c < 0x81 || c > 0xfe || d < 0x30 || d > 0x39 {
				return nil, false
			}
			ptr := ((int(a-0x81)*10+int(b-0x30))*126+int(c-0x81))*10 + int(d-0x30)
			cp = gb18030Quad(ptr)
			if cp == 0 || !utf8.ValidRune(cp) {
				return nil, false
			}
			data = data[4:]
		case b >= 0x40 && b <= 0xfe && b != 0x7f:
			table := gb18030Table()
			if table == nil {
				return nil, false
			}
			col := int(b - 0x40)
			if b > 0x7f {
				col--
			}
			cp = rune(table[int(a-0x81)*190+col])
			data = data[2:]
		default:
			return nil, false
		}
		out = utf8.AppendRune(out, cp)
	}
	return out, true
}

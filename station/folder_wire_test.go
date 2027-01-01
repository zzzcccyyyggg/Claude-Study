package station

import (
	"encoding/json"
	"testing"
	"time"
)

func TestFolderSizeInListings(t *testing.T) {
	now := time.Date(2026, 11, 12, 0, 0, 0, 0, time.UTC)
	for _, e := range []Entry{
		{Name: "空.txt", MTime: now},
		{Name: "file.bin", Size: 42, MTime: now},
		{Name: "sub", Dir: true, MTime: now},
		{Name: "other", Other: true, MTime: now},
	} {
		b, err := json.Marshal(LsReply{Dir: true, Entries: []Entry{e}})
		if err != nil {
			t.Fatal(err)
		}
		var raw struct {
			Entries []struct {
				Size *int64 `json:"size"`
			} `json:"entries"`
		}
		if err = json.Unmarshal(b, &raw); err != nil || len(raw.Entries) != 1 {
			t.Fatal(string(b), err)
		}
		got := raw.Entries[0].Size
		if (got != nil) != (!e.Other && !e.Dir) || (got != nil && *got != e.Size) {
			t.Errorf("size field %s", b)
		}
		var reply LsReply
		if err = DecodeStrict(b, &reply); err != nil || len(reply.Entries) != 1 || reply.Entries[0] != e {
			t.Errorf("roundtrip %s: %v", b, err)
		}
	}
}

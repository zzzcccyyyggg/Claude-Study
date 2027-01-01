package vmagent

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"runtime"
	"strings"
	"testing"
)

const aptRecoveryStart = `{"removing":"jq","packages":["jq","git"],"pending":["jq","tree"],"failed":["jq","tree"],"reason":"上次未完成"}`
const aptRecoveryFirst = `{"Add":["tree","cmake","cmake","jq"],"Remove":["jq"]}`
const aptRecoveryNext = `{"Add":["jq","git"],"Remove":["tree"]}`
const aptRecoveryMid = `{"removing":"jq","packages":["cmake","git","tree"],"pending":["tree"],"failed":["tree"],"reason":"上次未完成"}`
const aptRecoveryEnd = `{"removing":"jq","packages":["cmake","git","jq"]}`

func checkAPTJSON(t *testing.T, s aptState, want string) {
	t.Helper()
	raw, err := json.Marshal(s)
	if err != nil || string(raw) != want {
		t.Fatalf("state %q, want %q: %v", raw, want, err)
	}
}

func TestAPTRecoveryStateAndOwnerEvents(t *testing.T) {
	s, err := DecodeAPTState([]byte(aptRecoveryStart))
	if err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct{ change, want string }{
		{aptRecoveryFirst, aptRecoveryMid},
		{aptRecoveryFirst, aptRecoveryMid},
		{aptRecoveryNext, aptRecoveryEnd},
		{aptRecoveryNext, aptRecoveryEnd},
	} {
		if err := s.applyOwnerEvent([]byte(step.change)); err != nil {
			t.Fatal(err)
		}
		checkAPTJSON(t, s, step.want)
	}
	// The generated metadata has no JSON tags on ownerAptChange.
	raw, err := json.Marshal(ownerAptChange{Add: []string{"zip"}})
	if err != nil || string(raw) != `{"Add":["zip"],"Remove":null}` {
		t.Fatal("unexpected owner event spelling", string(raw), err)
	}
	for _, invalid := range []string{`[]`, `null`, `{}`, `{}{}`, `{"Add":[],"Remove":null}`,
		`{"Add":["zip"],"Remove":["bad/name"]}`,
		`{"Add":["-bad"]}`, `{"Add":["jq"],"add":["zip"]}`, `{"package":"jq"}`} {
		if s.applyOwnerEvent([]byte(invalid)) == nil {
			t.Fatal("accepted malformed event", invalid)
		}
		checkAPTJSON(t, s, aptRecoveryEnd)
	}
}

func TestAPTRecoveryDecodeGuards(t *testing.T) {
	for i, raw := range []string{``, `null`, `{"packages":[null]}`, `{"removing":"x/y"}`,
		`{"pending":["bad name"]}`, `{"failed":["$HOME"]}`, `{"packages":[],"Packages":[]}`,
		`{"packages":[],"unknown":true}`, `{}{}`, "{\"reason\":\"\xff\"}",
		`{}` + strings.Repeat(" ", maxToolFile-1)} {
		if _, err := DecodeAPTState([]byte(raw)); err == nil {
			t.Fatal("accepted malformed state", i)
		}
	}
	if _, err := DecodeAPTState([]byte(`{}` + strings.Repeat(" ", maxToolFile-2))); err != nil {
		t.Fatal("rejected exact length boundary", err)
	}
	if _, err := RecoverOfflineAPT(t.Context(), nil); !errors.Is(err, os.ErrInvalid) {
		t.Fatal(err)
	}
	dir := aptTestRoot(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := RecoverOfflineAPT(ctx, dir); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if runtime.GOOS != "linux" {
		if _, err := RecoverOfflineAPT(t.Context(), dir); !errors.Is(err, errors.ErrUnsupported) {
			t.Fatal(err)
		}
	}
}

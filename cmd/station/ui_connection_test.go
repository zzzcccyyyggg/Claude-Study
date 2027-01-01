package main

import (
	"encoding/json"
	"fmt"
	"io"
	"reflect"
	"strings"
	"testing"
	"time"
)

// Drive the same line reader as -offline-ui so a reply can be fed back into
// just this in-memory session. No HTTP handler or background station runs.
func replayUI(t *testing.T, mac bool) func(string, int) map[string]any {
	t.Helper()
	in, send := io.Pipe()
	receive, out := io.Pipe()
	done := make(chan error, 1)
	ctx := t.Context()
	go func() {
		err := platformSession(ctx, in, out, mac)
		in.CloseWithError(err)
		out.CloseWithError(err)
		done <- err
	}()
	t.Cleanup(func() {
		send.Close()
		receive.Close()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	dec := json.NewDecoder(receive)
	return func(line string, code int) map[string]any {
		t.Helper()
		if _, err := io.WriteString(send, line+"\n"); err != nil {
			t.Fatal(err)
		}
		var r operatorReply
		if err := dec.Decode(&r); err != nil || r.Status != code {
			t.Fatalf("got status %d, want %d, decode error %v", r.Status, code, err)
		}
		body, _ := r.Body.(map[string]any)
		return body
	}
}

const (
	replayOff     = `{"method":"POST","path":"/api/connection","body":{"disconnected":true}}`
	replayOn      = `{"method":"POST","path":"/api/connection","body":{"disconnected":false}}`
	replayRequest = `{"method":"FIXTURE","path":"connection.request"}`
	replayState   = `{"method":"GET","path":"/api/state"}`
	replayStart   = `{"method":"POST","path":"/api/vm/start","body":{}}`
)

func replayConfirmation(c map[string]any, allowed string) string {
	return fmt.Sprintf(`{"method":"FIXTURE","path":"connection.confirm","body":{"epoch":%v,"nonce":%q,"allowed":%s}}`, c["epoch"], c["nonce"], allowed)
}

func TestOperatorSessionReconnect(t *testing.T) {
	for _, platform := range []string{"windows", "darwin"} {
		t.Run(platform, func(t *testing.T) {
			call := replayUI(t, platform == "darwin")
			call(replayRequest, 409)
			connect := func() map[string]any {
				t.Helper()
				call(replayOff, 200)
				call(replayRequest, 409)
				call(replayOn, 200)
				call(replayStart, 409)
				c := call(replayRequest, 200)
				nonce, _ := c["nonce"].(string)
				epoch, _ := c["epoch"].(float64)
				if len(c) != 2 || nonce == "" || epoch <= 0 {
					t.Fatal("invalid replay request")
				}
				return c
			}
			first := connect()
			stale := replayConfirmation(first, `["native"]`)
			c := connect()
			call(stale, 409)
			call(replayConfirmation(map[string]any{"epoch": first["epoch"], "nonce": c["nonce"]}, `["native"]`), 409)
			if first["epoch"] == c["epoch"] || first["nonce"] == c["nonce"] {
				t.Fatal("reused a previous observation")
			}
			confirm := func(c map[string]any, allowed, effective string) {
				t.Helper()
				ack := call(replayConfirmation(c, allowed), 200)
				if len(ack) != 1 || ack["ok"] != true {
					t.Fatal("confirmation must only acknowledge the fixture")
				}
				call(replayConfirmation(c, `["native"]`), 409)
				call(replayOn, 200)
				call(replayRequest, 409)
				home := call(replayState, 200)
				raw, _ := json.Marshal(home)
				for _, key := range []string{`"nonce"`, `"epoch"`, `"disk_token"`, c["nonce"].(string)} {
					if strings.Contains(string(raw), key) {
						t.Fatal("fixture or disk confirmation leaked to home")
					}
				}
				s, _ := home["status"].(map[string]any)
				a, _ := json.Marshal(s["allowed"])
				e, _ := json.Marshal(s["effective"])
				if home["platform"] != platform || home["vm_desktop"] != "missing" || home["can_switch"] != true ||
					s["paired"] != true || s["online"] != true || string(a) != allowed || string(e) != effective {
					t.Fatal("incorrect post-confirmation state")
				}
			}
			confirm(c, `["task"]`, `["task"]`)
			call(replayStart, 409)
			confirm(connect(), `["native"]`, `["native"]`)
			call(replayStart, 200)
			confirm(connect(), `[]`, `[]`)
			call(replayStart, 409)
			c = connect()
			call(`{"method":"POST","path":"/api/settings","body":{"tiers":["task"],"paused":false,"max_jobs":4,"cpu_percent":50,"memory_mb":4096,"folder_gb":100,"update_disabled":false}}`, 200)
			confirm(c, `["native"]`, `[]`)
			call(replayStart, 409)
		})
	}
}

func TestOperatorSessionReconnectInvalid(t *testing.T) {
	a, b := replayUI(t, false), replayUI(t, true)
	for _, call := range []func(string, int) map[string]any{a, b} {
		call(replayOff, 200)
		call(replayOn, 200)
		call(`{"method":"FIXTURE","path":"connection.confirm","body":{"epoch":2,"nonce":"fake","allowed":["native"]}}`, 409)
	}
	current := a(replayRequest, 200)
	foreign := b(replayRequest, 200)
	if current["epoch"] != foreign["epoch"] || current["nonce"] == foreign["nonce"] {
		t.Fatal("independent sessions were not isolated")
	}
	a(replayConfirmation(foreign, `["native"]`), 409)
	valid := replayConfirmation(current, `["task","native"]`)
	for _, raw := range []string{
		strings.Replace(replayRequest, `"FIXTURE"`, `"POST"`, 1),
		strings.Replace(replayRequest, `}`, `,"sample":""}`, 1),
		strings.Replace(valid, `"FIXTURE"`, `"POST"`, 1),
		strings.Replace(valid, `"body":`, `"binary":null,"body":`, 1),
		strings.Replace(valid, `"body":`, `"body":{},"body":`, 1),
		strings.Replace(valid, `"nonce"`, `"Nonce"`, 1),
		strings.Replace(valid, `"epoch"`, `"epoch":0,"epoch"`, 1),
		strings.Replace(valid, `"epoch"`, `"other":1,"epoch"`, 1),
		strings.Replace(valid, fmt.Sprintf(`"epoch":%v,`, current["epoch"]), "", 1),
		strings.Replace(valid, fmt.Sprintf(`"nonce":%q,`, current["nonce"]), "", 1),
		strings.Replace(valid, `,"allowed":["task","native"]`, "", 1),
		replayConfirmation(current, "null"),
		replayConfirmation(current, `["script"]`),
		replayConfirmation(current, `["native","native"]`),
		replayConfirmation(current, `["task",null]`),
	} {
		a(raw, 400)
	}
	a(replayStart, 409)
	if !reflect.DeepEqual(current, a(replayRequest, 200)) {
		t.Fatal("invalid confirmation displaced the pending replay")
	}
	a(valid, 200)
	a(valid, 409)
	a(replayStart, 200)
}

func TestOperatorSessionReconnectUnpaired(t *testing.T) {
	p := newPanel(time.Now(), nil)
	call := func(raw string, code int) operatorReply {
		t.Helper()
		var req operatorRequest
		if json.Unmarshal([]byte(raw), &req) != nil {
			t.Fatal("bad test request")
		}
		reply, err := p.call(t.Context(), time.Now(), req)
		if err != nil || reply.Status != code {
			t.Fatalf("status %d, want %d", reply.Status, code)
		}
		return reply
	}
	call(replayOff, 200)
	call(replayOn, 200)
	raw, _ := json.Marshal(call(replayRequest, 200).Body)
	var challenge map[string]any
	if json.Unmarshal(raw, &challenge) != nil {
		t.Fatal("bad challenge")
	}
	p.view.Status.Paired = false
	call(replayConfirmation(challenge, `["native"]`), 409)
	call(replayRequest, 409)
	if p.view.Status.Online || len(p.view.Status.Effective) != 0 {
		t.Fatal("unpaired fixture was granted access")
	}
}

func TestOperatorSessionReconnectPairSwitch(t *testing.T) {
	call := replayUI(t, false)
	call(replayOff, 200)
	call(replayOn, 200)
	old := replayConfirmation(call(replayRequest, 200), `["native"]`)
	apply, err := json.Marshal(operatorRequest{
		Method: "POST", Path: "/api/pair?name=sample.lcs&apply=1",
		Binary: []byte(`{"fixture":"offline-v1","pairId":"qa-sample","zone":"another","expires":"9999-12-31T23:59:59Z"}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	call(string(apply), 200)
	if call(`{"method":"FIXTURE","path":"pair.complete","body":{"pairId":"qa-sample","ok":true}}`, 200)["ok"] != true {
		t.Fatal("pair fixture was not applied")
	}
	call(old, 409)
	call(replayOff, 200)
	call(replayOn, 200)
	call(replayRequest, 409)
	call(replayStart, 409)
	status, _ := call(replayState, 200)["status"].(map[string]any)
	if status["account"] != "another" || status["online"] != false {
		t.Fatal("initial replay crossed into a new pairing")
	}
}

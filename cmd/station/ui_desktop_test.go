package main

import (
	"bytes"
	"encoding/json"
	"testing"
)

// Exercise both settings-page sessions, including the update and pairing
// decorators that run after Maintenance. Keep configuration replies private.
func TestOperatorSessionDesktop(t *testing.T) {
	const settings = `{"tiers":["task","native"],"paused":false,"update_disabled":false,"max_jobs":4,"cpu_percent":50,"memory_mb":4096,"folder_gb":100}`
	steps := []struct {
		path, body  string
		vm, desktop string // empty vm denotes a configuration reply or a failure
		memory      int
		online      bool
	}{
		{"state", "", "off", "missing", 0, true},
		{"vm/start", "{}", "running", "missing", 2048, true},
		{"vm/prepare-desktop", "{}", "", "ready", 0, false},
		{"state", "", "running", "ready", 2048, true},
		{"vm/config", `{"memory_mb":3072}`, "", "ready", 0, false},
		{"vm/restart", `{"confirm":true}`, "", "attached", 0, false},
		{"state", "", "running", "attached", 3072, true},
		{"settings", settings, "running", "attached", 3072, true},
		{"vm/stop", "{}", "off", "ready", 0, true},
		{"vm/start", "{}", "running", "attached", 3072, true},
		{"connection", `{"disconnected":true}`, "off", "ready", 0, false},
		{"state", "", "off", "ready", 0, false},
		{"connection", `{"disconnected":false}`, "off", "ready", 0, false},
		{"state", "", "off", "ready", 0, false},
		{"vm/start", "{}", "", "", 0, false},
	}
	var input bytes.Buffer
	enc := json.NewEncoder(&input)
	for _, step := range steps {
		q := operatorRequest{Method: "GET", Path: "/api/" + step.path}
		if step.body != "" {
			q.Method, q.Body = "POST", json.RawMessage(step.body)
		}
		if err := enc.Encode(q); err != nil {
			t.Fatal(err)
		}
	}
	for _, platform := range []string{"windows", "darwin"} {
		t.Run(platform, func(t *testing.T) {
			var out bytes.Buffer
			if err := platformSession(t.Context(), bytes.NewReader(input.Bytes()), &out, platform == "darwin"); err != nil {
				t.Fatal(err)
			}
			lines := bytes.Split(bytes.TrimSpace(out.Bytes()), []byte{'\n'})
			if len(lines) != len(steps) {
				t.Fatalf("got %d replies, want %d", len(lines), len(steps))
			}
			var confirmation string
			var disconnected bool
			var homes int
			for i, step := range steps {
				var reply operatorReply
				if json.Unmarshal(lines[i], &reply) != nil {
					t.Fatalf("step %d: invalid reply", i+1)
				}
				if step.vm != "" || step.desktop == "" {
					if bytes.Contains(lines[i], []byte(`"disk_token"`)) || (confirmation != "" && bytes.Contains(lines[i], []byte(confirmation))) {
						t.Fatalf("step %d: disk confirmation outside the configuration", i+1)
					}
				}
				if step.desktop == "" {
					if msg, ok := reply.Body.(string); reply.Status != 409 || !ok || msg == "" {
						t.Fatal("start without a new connection confirmation must fail")
					}
					continue
				}
				body, ok := reply.Body.(map[string]any)
				if reply.Status != 200 || !ok {
					t.Fatalf("step %d: expected successful object, got status %d", i+1, reply.Status)
				}
				if step.vm == "" {
					token, _ := body["disk_token"].(string)
					if token == "" || (confirmation != "" && token != confirmation) {
						t.Fatalf("step %d: missing or replaced disk confirmation", i+1)
					}
					confirmation = token
					if _, mixed := body["vm_desktop"]; mixed || body["desktop_state"] != step.desktop || body["vm_state"] != nil {
						t.Fatalf("step %d: invalid configuration reply", i+1)
					}
					continue
				}
				homes++
				status, _ := body["status"].(map[string]any)
				cfg, _ := body["settings"].(map[string]any)
				if step.path == "connection" {
					disconnected = step.body == `{"disconnected":true}`
				}
				if body["platform"] != platform || body["can_switch"] != true || cfg == nil || (cfg["disconnected"] == true) != disconnected ||
					body["vm_state"] != step.vm || body["vm_desktop"] != step.desktop ||
					status["paired"] != true || status["online"] != step.online {
					t.Fatalf("step %d: wrong home state after %s", i+1, step.path)
				}
				if !step.online {
					for _, key := range []string{"allowed", "effective"} {
						if values, ok := status[key].([]any); !ok || len(values) != 0 {
							t.Fatalf("step %d: stale %s before reconfirmation", i+1, key)
						}
					}
				}
				if mb, present := body["vm_memory_mb"]; present != (step.memory > 0) || present && mb != float64(step.memory) {
					t.Fatalf("step %d: wrong running memory", i+1)
				}
				for _, key := range []string{"desktop_state", "vm_desktop_size", "vm_desktop_download_percent", "vm_channel", "epoch", "nonce"} {
					if _, exists := body[key]; exists {
						t.Fatalf("step %d: unexpected home field %s", i+1, key)
					}
				}
			}
			if homes != 11 {
				t.Fatalf("got %d home replies", homes)
			}
		})
	}
}

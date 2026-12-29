package station

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestUpdateVersion(t *testing.T) {
	for _, tt := range []struct {
		a, b string
		want bool
	}{
		{"1.10.0", "1.9.999999", true}, {"1.6.8", "1.6.8", false}, {"1.6.6", "1.6.7", false},
		{"1.0.0", "0.999999.99", true}, {"0.0.1", "0.0.0", true}, {"999999.999999.999999", "999999.999999.999998", true},
	} {
		if newerUpdate(tt.a, tt.b) != tt.want {
			t.Errorf("newer(%q,%q)", tt.a, tt.b)
		}
	}
	for _, v := range []string{"", "v2.0.0", "2.0", "2.0.0.0", "02.0.0", "2.000.0", "2.0.00", "2.0.1-rc1", "1000000.0.0", "1.2.3\n", "2.0.+1", "２.0.1"} {
		if newerUpdate(v, "0.0.0") || newerUpdate("999999.999999.999999", v) {
			t.Fatal(v)
		}
	}
}

func updateCheck(t *testing.T, p *UpdatePanel, ui *VMUI, want bool) string {
	t.Helper()
	r := fieldsOf(t, p.Handle(ui, "POST", "/api/update/check", []byte("{}")))
	message, ok := r["message"].(string)
	if len(r) != 2 || r["ok"] != want || !ok || message == "" {
		t.Fatal(r)
	}
	return message
}

func TestUpdateCheckOfferAndReady(t *testing.T) {
	ui, now := testVMUI()
	p := NewUpdatePanel("1.6.7", "1.6.8")
	state := func() map[string]any {
		return fieldsOf(t, p.Decorate(ui, "/api/state", ui.Handle(now, "GET", "/api/state", nil)))
	}
	save := func(disabled bool) map[string]any {
		r := saveOwner(t, ui, now, []string{"native"}, false, 4096, map[string]any{"update_disabled": disabled})
		return fieldsOf(t, p.Decorate(ui, "/api/settings", r))
	}
	s := state()
	if s["version"] != "1.6.7" || s["can_update"] != true || s["update_state"] != waitingUpdate || s["update_ready"] != nil || s["update_offer"] != nil {
		t.Fatal(s)
	}
	if s = save(true); s["update_state"] != "自动更新已关闭。" {
		t.Fatal(s)
	}
	if msg := updateCheck(t, &p, ui, true); !strings.HasPrefix(msg, "有新版本 1.6.8（现在是 1.6.7）") {
		t.Fatal(msg)
	}
	if s = state(); s["update_offer"] != "1.6.8" || s["update_ready"] != nil || p.pending.version != "" {
		t.Fatal(s)
	}
	if s = save(false); s["update_offer"] != nil || s["update_ready"] != nil {
		t.Fatal(s)
	}
	if msg := updateCheck(t, &p, ui, true); !strings.HasPrefix(msg, "已收到签名更新 1.6.8") {
		t.Fatal(msg)
	}
	if s = state(); s["update_offer"] != nil || s["update_ready"] != "1.6.8" || s["update_state"] != "已收到签名更新 1.6.8，下次开机时安装。" {
		t.Fatal(s)
	}
	if s = save(true); s["update_ready"] != nil || s["update_offer"] != "1.6.8" {
		t.Fatal(s)
	}
	if s = save(false); s["update_ready"] != "1.6.8" {
		t.Fatal(s)
	}
	if r := p.Handle(ui, "POST", "/api/install-update", []byte("{}")); r.Status != 404 || p.SubmittedVersion() != "" {
		t.Fatal(r)
	}
	other := uiJSON(map[string]string{"result": "value"})
	if r := p.Decorate(ui, "/api/vm/config", other); string(r.Body) != string(other.Body) {
		t.Fatal(r)
	}
	p.Service = false
	if s = state(); s["can_update"] != false || s["update_ready"] != nil || s["update_state"] != nil {
		t.Fatal(s)
	}
	if r := p.Handle(ui, "POST", "/api/update/check", nil); r.Status != 409 {
		t.Fatal(r)
	}
}
func TestUpdateNoReleaseAndFailures(t *testing.T) {
	ui, _ := testVMUI()
	for _, v := range []string{"1.5.9", "1.6.7", ""} {
		p := NewUpdatePanel("1.6.7", v)
		want := "已是最新版本 1.6.7。"
		if v == "" {
			want = "服务器上还没有发布更新，当前是 1.6.7。"
		}
		if msg := updateCheck(t, &p, ui, true); msg != want || p.pending.version != "" {
			t.Fatal(msg)
		}
	}
	p := NewUpdatePanel("1.6.7", "1.6.8")
	if r := p.Handle(ui, "GET", "/api/update/check", nil); r.Status != 405 || r.Header["Allow"] != "POST" {
		t.Fatal(r)
	}
	if r := p.Handle(ui, "POST", "/api/update", nil); r.Status != 404 {
		t.Fatal(r)
	}
	ui.Status.Paired = false
	if msg := updateCheck(t, &p, ui, false); !strings.Contains(msg, "配对") {
		t.Fatal(msg)
	}
	ui.Power.limits.Disconnected = true
	if msg := updateCheck(t, &p, ui, false); !strings.Contains(msg, "断开连接") {
		t.Fatal(msg)
	}
	ui.Power.limits.Disconnected = false
	ui.Status.Paired = true
	p.CheckUnavailable = true
	if msg := updateCheck(t, &p, ui, false); msg != checkFailed {
		t.Fatal(msg)
	}
	p.trust = nil
	if msg := updateCheck(t, &p, ui, false); msg != noUpdateKey {
		t.Fatal(msg)
	}
}
func TestUpdateRejectCorruptAndRollback(t *testing.T) {
	ui, _ := testVMUI()
	p := NewUpdatePanel("1.6.7", "1.6.8")
	updateCheck(t, &p, ui, true)
	signed := p.samples["windows"]
	for _, tamper := range []func(*updateSample){
		func(s *updateSample) { s.version = "1.6.9" },
		func(s *updateSample) { s.platform = "darwin" },
		func(s *updateSample) { s.digest[1] ^= 1 },
		func(s *updateSample) { s.signature = nil },
	} {
		s := signed
		tamper(&s)
		p.samples["windows"] = s
		if msg := updateCheck(t, &p, ui, false); msg != checkFailed {
			t.Fatal(msg)
		}
		if _, ready, _ := p.state(false); ready != "1.6.8" {
			t.Fatal("failed check corrupted pending data")
		}
	}
	p.samples["windows"] = signed
	if p.RecordRollback("1.6.7") || !p.RecordRollback("1.6.8") || p.RecordRollback("1.6.8") {
		t.Fatal("rollback identity or duplicate report")
	}
	if msg := updateCheck(t, &p, ui, false); !strings.Contains(msg, "已恢复原版本") {
		t.Fatal(msg)
	}
	if _, ready, _ := p.state(false); ready != "" {
		t.Fatal(ready)
	}
	p.rejected = [32]byte{}
	p.pending.signature[0] ^= 1
	if _, ready, _ := p.state(false); ready != "" {
		t.Fatal(ready)
	}
	// An authentic record with a false digest still cannot be staged.
	pub, priv, e := ed25519.GenerateKey(rand.Reader)
	if e != nil {
		t.Fatal(e)
	}
	p.trust = pub
	signed.digest[0] ^= 1
	signed.signature = ed25519.Sign(priv, signed.record())
	p.samples["windows"] = signed
	if msg := updateCheck(t, &p, ui, false); msg != checkFailed {
		t.Fatal(msg)
	}
}
func TestUpdateMacConfirmedHandoff(t *testing.T) {
	ui, now := testVMUI()
	p := NewUpdatePanel("1.6.7", "1.6.8")
	p.Platform = "darwin"
	p.Service = false
	body := func(version string) string {
		b, _ := json.Marshal(map[string]string{"version": version})
		return string(b)
	}
	install := func(b string, status int) {
		t.Helper()
		r := p.Handle(ui, "POST", "/api/install-update", []byte(b))
		if r.Status != status || status == 204 && len(r.Body) != 0 || status != 204 && p.SubmittedVersion() != "" {
			t.Fatal(r.Status, string(r.Body), p.SubmittedVersion())
		}
	}
	v := body("1.6.8")
	install(v, 409)
	updateCheck(t, &p, ui, true)
	for _, b := range []string{"null", "[]", v + v, "{\"version\":false}", "{\"version\":\"1.6.8\",\"confirm\":true}", "{\"version\":\"1.6.8\",\"version\":\"1.6.8\"}", strings.Repeat(" ", 4097) + v} {
		install(b, 400)
	}
	install("{}", 409)
	install(body("1.6.7"), 409)
	ui.Power.limits.Disconnected = true
	install(v, 409)
	ui.Power.limits.Disconnected = false
	ui.Power.limits.UpdateDisabled = true
	install(v, 409)
	ui.Power.limits.UpdateDisabled = false
	ui.Work = []ControlActivity{{Kind: "task"}}
	install(v, 409)
	ui.Work = nil
	ui.Activity.Copies = 1
	install(v, 409)
	ui.Activity = GuestActivity{}
	ui.DesktopBusy = true
	install(v, 409)
	ui.DesktopBusy = false
	p.VMDownloading = true
	install(v, 409)
	p.VMDownloading = false
	fieldsOf(t, ui.Handle(now, "POST", "/api/vm/start", []byte("{}")))
	install(v, 409)
	fieldsOf(t, ui.Handle(now.Add(time.Second), "POST", "/api/vm/stop", []byte("{}")))
	p.SubmitUnavailable = true
	install(v, 503)
	p.SubmitUnavailable = false
	install(v, 204)
	if p.SubmittedVersion() != "1.6.8" || p.current != "1.6.7" || ui.Power.State() != "off" {
		t.Fatal("handoff changed installed state")
	}
}

package station

import (
	"fmt"
	"testing"
	"time"
)

func TestDesktopRegistration(t *testing.T) {
	const id = "qa-0011223344556677"
	for _, outcome := range []string{"ok", "invalid", "unavailable", "used", "expired", "timeout", "stale", "deadline"} {
		t.Run(outcome, func(t *testing.T) {
			ui, now := testVMUI()
			ui.Status.Account = "old"
			p := &PairPanel{}
			stage := func() string {
				fieldsOf(t, p.Handle(now, ui, "POST", pairTestApply, pairTestType,
					syntheticPair(t, id, "ws01c", "工作机", now.Add(time.Minute))))
				if p.Register(now, ui, "unknown", "fixture").Status != 400 {
					t.Fatal("arbitrary alias accepted")
				}
				r := fieldsOf(t, p.Register(now, ui, "qa-device-1", "fixture"))
				if r["pairId"] != id[3:] || r["pub"] != "qa-device-1" || len(r["nonce"].(string)) != 32 {
					t.Fatal(r)
				}
				return r["nonce"].(string)
			}
			n := stage()
			if p.Complete(now, ui, id, true).Status != 409 || p.Register(now, ui, "qa-device-1", "fixture").Status != 409 {
				t.Fatal("request overwritten")
			}
			prefix := fmt.Sprintf(`{"v":1,"nonce":%q,`, n)
			success := []byte(prefix + `"ok":true,"fingerprint":"fixture"}`)
			for _, raw := range []string{
				prefix + `"ok":true,"fingerprint":"other"}`,
				prefix + `"ok":true,"fingerprint":"fixture","code":""}`,
				prefix + `"ok":false,"code":"unknown"}`,
				prefix + `"ok":true,"ok":true,"fingerprint":"fixture"}`,
				prefix + `"ok":null,"fingerprint":"fixture"}`,
				`{"v":1,"ok":true,"nonce":"late","fingerprint":"fixture"}`,
			} {
				if p.RegistrationResult(now, ui, []byte(raw), false).Status < 400 || ui.Status.Account != "old" || !p.receipt.Pending {
					t.Fatal("accepted invalid result", raw)
				}
			}
			reply, want := success, outcome
			switch outcome {
			case "timeout":
				reply = []byte(fmt.Sprintf(`{"nonce":%q}`, n))
			case "stale":
				fieldsOf(t, ui.Handle(now, "POST", "/api/connection", []byte(`{"disconnected":true}`)))
			case "deadline":
				now = now.Add(time.Minute)
				want = "expired"
			case "ok":
			default:
				reply = []byte(prefix + fmt.Sprintf(`"ok":false,"code":%q}`, outcome))
			}
			result := fieldsOf(t, p.RegistrationResult(now, ui, reply, outcome == "timeout"))
			if want == "ok" {
				if result["ok"] != true || ui.Status.Account != "ws01c" || ui.Status.Online || !ui.Status.Paired {
					t.Fatal(result, ui.Status)
				}
			} else if result["ok"] != false || result["code"] != want || ui.Status.Account != "old" {
				t.Fatal(result, ui.Status)
			}
			if p.RegistrationResult(now, ui, success, false).Status != 409 {
				t.Fatal("duplicate accepted")
			}
			if stage() == n || p.RegistrationResult(now, ui, success, false).Status != 409 {
				t.Fatal("old receipt completed retry")
			}
		})
	}
}

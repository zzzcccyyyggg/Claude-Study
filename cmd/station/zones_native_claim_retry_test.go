package main

import (
	"bytes"
	"fmt"
	"maps"
	"strings"
	"testing"
	"time"

	"wscompute/wxbridge"
)

const retryClaimName = "明细.txt"

// Select two real archive members. Leave the first independently offered.
func retryClaimFixture(t *testing.T, body string) (*collectionFlow, string) {
	t.Helper()
	f := completedFlow(t, false)
	names := []string{"摘要.txt", retryClaimName}
	sent, paths := multiGetSource(f, "claude", names, []string{"摘要", body})
	get := multiGetInput(sent, paths...)
	f.send(get, "pc-get")
	finishGet(f, get.ID)
	for i, action := range []string{"outbox", "notice"} {
		out := f.send(zoneInput{Op: "dispatch-peek"}, action)
		if out["to"] != "主控" || out["file"].(wxbridge.FileDecision).Name != names[i] || out["attachment"] != nil {
			t.Fatal("unexpected station offer")
		}
		f.send(zoneInput{Op: "ack", ID: out["id"].(string)}, "ack")
	}
	f.send(zoneInput{Op: "advance", Seconds: 30}, "flushed")
	r := f.send(dispatchMsg("claim", "/取 "+retryClaimName), "reply")
	if string(r["attachment"].(*labFile).Data) != body || len(f.z.offers) != 1 ||
		len(f.z.claims) != 1 || !f.z.liveClaimSource(f.z.claims[0]) || !f.z.claims[0].retry.multi {
		t.Fatal("expected one held source and one independent offer")
	}
	return f, r["receipt"].(string)
}

func retryClaimBody(n int) string {
	var b strings.Builder
	for i := 0; b.Len() < n; i++ {
		fmt.Fprintf(&b, "item %06d sample text\n", i)
	}
	return b.String()
}

func TestReplyDeliveryNativeClaimRoundTrip(t *testing.T) {
	body := retryClaimBody(400 << 10)
	f, id := retryClaimFixture(t, body)
	tree := turnsSnapshot(f)
	raw := tree["snapshot.json"]
	if len(raw) <= 512<<10 || validBridgeJSONSize("control/contacts.json", raw) ||
		validBridgeJSONSize("snapshot.json", append(bytes.Clone(raw), bytes.Repeat([]byte(" "), 512<<10)...)) {
		t.Fatal("retry allowance leaked to other bridge metadata")
	}
	meta, err := readNativeIndex(tree)
	if err != nil || len(meta.Claims) != 1 || meta.Claims[0].ID != id || meta.Claims[0].Retry == nil ||
		len(meta.Outputs) != 1 || meta.Outputs[0].Name != "摘要.txt" || !meta.Outputs[0].Once ||
		tree[nativeOutputRoot+retryClaimName] != nil || len(meta.Stages) != 0 || string(tree[completedSendq]) != "[]" {
		t.Fatal("a held result was republished or queued")
	}
	for i, g := range []*collectionFlow{
		nativeStoreFlow(t, nativeFresh(t, tree)), hostCycle(t, f, false), hostCycle(t, f, true),
	} {
		g.restart()
		if len(g.z.claims) != 1 || g.z.claims[0].id != id || !g.z.liveClaimSource(g.z.claims[0]) ||
			!g.z.claims[0].retry.multi || !g.z.claims[0].retry.at.Equal(meta.Claims[0].Retry.At) ||
			g.z.claims[0].at.Sub(g.z.claims[0].retry.at) != 30*time.Second {
			t.Fatal("lost receipt or original offer time", i)
		}
		peek := zoneInput{Op: "dispatch-peek"}
		g.reject(peek)
		early := g.send(dispatchMsg("early", "/取 "+retryClaimName), "reply")
		if early["attachment"] != nil || early["receipt"] != nil {
			t.Fatal("claim visible before the original delivery completed")
		}
		confirmTextReply(g, early)
		fault := zoneInput{Op: "drain", ID: id, Mode: "missing"}
		if i == 1 {
			fault.Mode = ""
			fault.Delivery = []wxbridge.ChatEvidence{{Title: "主控", Checks: []wxbridge.ChatCheck{{Cleared: true}}}}
			expectDrain(g, fault, "unsure", true, 1500)
		} else {
			expectDrain(g, fault, "failed", true, 1500)
		}
		g.restart()
		g.reject(fault)
		warn := deliveryIssue(g, "/取 "+retryClaimName)
		g.send(zoneInput{Op: "ack", ID: warn["id"].(string)}, "ack")
		g.reject(peek)
		denied := g.send(commandPeer("other", "乙方", "/取 "+retryClaimName), "reply")
		if denied["attachment"] != nil || denied["receipt"] != nil {
			t.Fatal("other peer acquired the retry")
		}
		confirmTextReply(g, denied)
		next := g.send(dispatchMsg("retry", "/取 "+retryClaimName), "reply")
		current := next["receipt"].(string)
		if current == id || next["to"] != "主控" || string(next["attachment"].(*labFile).Data) != body {
			t.Fatal("retry bytes or receipt were wrong")
		}
		ok := zoneInput{Op: "verify-delivery", ID: current, Delivery: []wxbridge.ChatEvidence{{
			Title: "主控", Checks: []wxbridge.ChatCheck{{Changed: true, Cleared: true}},
		}}}
		g.send(ok, "ack")
		g.restart()
		g.reject(ok)
		if len(g.z.claims) != 0 || len(g.z.offers) != 1 || g.z.offers[0].file.Name != "摘要.txt" {
			t.Fatal("success restored a consumed result or retired an independent offer")
		}
	}
}

func TestReplyDeliveryNativeClaimGuard(t *testing.T) {
	f, id := retryClaimFixture(t, "正确正文")
	tree := turnsSnapshot(f)
	for _, bad := range []string{"owner", "slot", "time", "multi", "binding", "payload", "digest", "ledger", "directory", "duplicate", "entry", "offer", "legacy"} {
		t.Run(bad, func(t *testing.T) {
			cp := maps.Clone(tree)
			m, err := readNativeIndex(cp)
			if err != nil {
				t.Fatal(err)
			}
			c := &m.Claims[0]
			r := c.Retry
			switch bad {
			case "owner":
				c.Peer, r.Slot = "乙方", "2"
			case "slot":
				r.Slot = "2"
			case "time":
				r.At = c.At.Add(time.Second)
			case "multi":
				r.Multi = false
			case "binding":
				r.Binding = ""
			case "payload":
				r.Bytes[0] ^= 1
			case "digest":
				r.Bytes = []byte("替换正文")
				r.SHA256 = digestFile(r.Bytes)
			case "ledger":
				delete(cp, nativeRoot+"got.json")
				delete(m.Hashes, nativeRoot+"got.json")
			case "directory":
				cp[nativeOutputRoot+c.Name] = r.Bytes
				m.Outputs = append(m.Outputs, nativeOutput{Name: c.Name, Owners: []string{c.Peer},
					State: "queued", Claim: id, SHA256: r.SHA256, ModifiedNS: c.At.UnixNano()})
			case "duplicate":
				other, retry := *c, *r
				m.Sequence++
				other.ID = fmt.Sprintf("claim-0-file-%d", m.Sequence)
				other.Retry = &retry
				retry.Binding = f.z.claimRetryBinding(other)
				m.Claims = append(m.Claims, other)
			case "entry", "offer":
				name := strings.ToUpper(c.Name)
				cp[nativeOutputRoot+name] = []byte("同名替代")
				m.Outputs = append(m.Outputs, nativeOutput{Name: name, Owners: []string{"乙方"},
					State: "offered", Once: bad == "offer", SHA256: digestFile(cp[nativeOutputRoot+name]), ModifiedNS: c.At.UnixNano()})
			}
			if bad == "owner" || bad == "slot" || bad == "time" || bad == "digest" {
				r.Binding = f.z.claimRetryBinding(*c)
			}
			delete(cp, "snapshot.json")
			m.seal(cp)
			g := collectionStart(t, false)
			g.z.now = m.At
			g.z.legacyV24 = bad == "legacy"
			if g.z.loadBridgeSeed(&bridgeSeed{Files: cp}) == nil {
				t.Fatal("invalid retry restored", bad)
			}
		})
	}
}

func TestReplyDeliveryNativeClaimBudget(t *testing.T) {
	body := retryClaimBody(wxbridge.ClaimSourceLimit + 1)
	f, id := retryClaimFixture(t, body)
	if _, err := f.z.nativeSnapshot(); err == nil {
		t.Fatal("ordinary bridge silently lost a large pending result")
	}
	if _, err := f.z.hostFiles(false); err == nil {
		t.Fatal("ordinary host silently lost a large pending result")
	}
	backup, err := f.z.hostFiles(true)
	if err != nil || bytes.Contains(backup["study/bridges/ws02.json"], []byte(`"retry":`)) {
		t.Fatal("duplicated a result already in the transcript", err)
	}
	g := hostCycle(t, f, true)
	if len(g.z.claims) != 1 || g.z.claims[0].id != id || !g.z.liveClaimSource(g.z.claims[0]) ||
		string(g.z.claims[0].retry.file.Data) != body {
		t.Fatal("full replay lost the station result")
	}
}

package main

import (
	"bytes"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"wscompute/wxbridge"
)

// Recreate a deployed tree without either offline index. The first contact
// retains slot 4. The older private contact still owns the root (slot 1).
func groupNoticeTree(t *testing.T) (wxbridge.BridgeTree, string) {
	t.Helper()
	f := collectionStart(t, false)
	f.send(groupHintRoster("picked", "high", "编辑", "张三", "李四"), "roster")
	tree, err := f.z.hostFiles(false)
	if err != nil {
		t.Fatal(err)
	}
	c, _ := f.z.manager.Get("ws02")
	root := hostHome(c) + nativeRoot
	for key := range tree {
		if strings.HasPrefix(key, root) {
			delete(tree, key)
		}
	}
	delete(tree, wxbridge.HostIndexFile)
	delete(tree, hostRouteIndex(c.ID))
	tree[wxbridge.HostLimitsFile] = []byte(fullProfile)
	tree[root+"peers.json"] = []byte(`{"slots":{"主控":1,"编辑":4},"next":5}`)
	tree[root+"group-slots.json"] = []byte(`{"slots":{"旧群":1,"项目组":7},"next":8}`)
	tree[root+"peers/g7/inflight.json"] = nativeJSON(row{"t": time.Now().Unix() - 10, "text": "核对数据"})
	if len(tree[hostControl(c.ID)+"contacts.json"]) == 0 {
		t.Fatal("missing saved control")
	}
	return tree, root
}

func groupNoticeRead(t *testing.T, tree wxbridge.BridgeTree) *collectionFlow {
	t.Helper()
	z, err := readHostSnapshot(t.Context(), tree)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(z.close)
	return &collectionFlow{t, z}
}

const groupNoticeBody = "[群「项目组」] 微信桥处理群里的「核对数据」时意外停了（多半是通讯区内存不够，被系统停掉了），已经重新起来。这条可能没有转给智能体，需要的话请重发"

func groupNoticePeek(t *testing.T, f *collectionFlow, text string) string {
	t.Helper()
	if f.z.sendCount() != 1 || len(f.z.turns) != 0 {
		t.Fatalf("sendq=%d turns=%d", f.z.sendCount(), len(f.z.turns))
	}
	n := f.send(zoneInput{Op: "dispatch-peek"}, "notice")
	if n["to"] != "编辑" || n["kind"] != "restarted" || !slices.Equal(n["parts"].([]string), []string{text}) {
		t.Fatalf("unexpected recovery destination or content: %v", n)
	}
	return n["id"].(string)
}

func TestNativeGroupNotice(t *testing.T) {
	tree, root := groupNoticeTree(t)
	key := root + "peers/g7/inflight.json"
	before := bytes.Clone(tree[key])
	f := groupNoticeRead(t, tree)
	id := groupNoticePeek(t, f, groupNoticeBody)
	if !slices.Equal(f.send(zoneInput{Op: "bridge-status"}, "bridge-status")["notes"].([]string), []string{"restarted"}) {
		t.Fatal("missing recovery observation")
	}
	f.restart()
	if groupNoticePeek(t, f, groupNoticeBody) != id {
		t.Fatal("different notice on replay")
	}
	f = hostCycle(t, f, true)
	if groupNoticePeek(t, f, groupNoticeBody) != id {
		t.Fatal("different notice on backup restore")
	}
	plain, err := f.z.hostFiles(false)
	if err != nil || plain[key] != nil || !bytes.Equal(tree[key], before) {
		t.Fatal("rewrote or retained source marker", err)
	}
	f = groupNoticeRead(t, plain)
	next := groupNoticePeek(t, f, groupNoticeBody)
	f.reject(zoneInput{Op: "ack", ID: id})
	f.send(zoneInput{Op: "ack", ID: next}, "ack")
	f.restart()
	assertGroupRestart(t, f)
	assertGroupRestart(t, hostCycle(t, f, false))
}

func groupNoticeBridge(t *testing.T, tree wxbridge.BridgeTree, root string) wxbridge.BridgeTree {
	t.Helper()
	b := wxbridge.BridgeTree{nativeControl: tree[hostControl("ws02")+"contacts.json"]}
	for name, raw := range tree {
		if key, found := strings.CutPrefix(name, root); found {
			b[nativeRoot+key] = raw
		}
	}
	return b
}

func TestNativeGroupNoticeHistory(t *testing.T) {
	tree, root := groupNoticeTree(t)
	epoch := time.Now().UTC().Truncate(time.Second)
	marker := root + "peers/g7/inflight.json"
	tree[marker] = nativeJSON(row{"text": "", "t": epoch.Unix() - 86400})
	for _, standalone := range []bool{true, false} {
		t.Run(fmt.Sprintf("standalone=%t", standalone), func(t *testing.T) {
			legacy := zoneHistory{Version: 1, Epoch: epoch, QueueClock: true, SeedRevision: 44}
			if standalone {
				legacy.Bridge = &bridgeSeed{Files: groupNoticeBridge(t, tree, root), ImportID: freshImportID()}
			} else {
				legacy.Host = &hostSeed{Files: tree, ImportID: freshImportID()}
			}
			f, err := replayConnectionHistory(t, &legacy)
			if err != nil {
				t.Fatal(err)
			}
			assertGroupRestart(t, f)
			f.restart()
			assertGroupRestart(t, hostCycle(t, f, true))
			if standalone {
				legacy.Bridge.GroupNotices = true
			} else {
				legacy.Host.GroupNotices = true
			}
			f, err = replayConnectionHistory(t, &legacy)
			if err != nil {
				t.Fatal(err)
			}
			empty := strings.ReplaceAll(groupNoticeBody, "「核对数据」", "一条消息")
			groupNoticePeek(t, f, empty)
			f.restart()
			groupNoticePeek(t, f, empty)
			legacy.Epoch = epoch.Add(time.Second)
			f, err = replayConnectionHistory(t, &legacy)
			if err != nil {
				t.Fatal(err)
			}
			assertGroupRestart(t, f)
			legacy.SeedRevision = 43
			if _, err = replayConnectionHistory(t, &legacy); err == nil {
				t.Fatal("accepted notice flag before revision 44")
			}
		})
	}
}

func TestNativeGroupNoticeEvidence(t *testing.T) {
	tree, root := groupNoticeTree(t)
	marker := root + "peers/g7/inflight.json"
	contacts, groups := root+"peers.json", root+"group-slots.json"
	for _, tc := range []struct {
		name, key string
		data      []byte
	}{
		{"missing-control", "", nil},
		{"missing-contacts", contacts, nil},
		{"implicit-primary", contacts, []byte(`{"slots":{"主控":1},"next":4}`)},
		{"retired-admin", groups, []byte(`{"slots":{"项目组":7,"编辑":1},"next":8}`)},
		{"retired-group", contacts, []byte(`{"slots":{"编辑":4,"主控":1,"项目组":2},"next":5}`)},
		{"duplicate-admin", contacts, []byte(`{"slots":{"编辑":4,"旧人":4,"主控":1},"next":5}`)},
		{"implicit-group", groups, []byte(`{"slots":{},"next":7}`)},
		{"duplicate-group", groups, []byte(`{"slots":{"项目组":7,"旧群":7},"next":8}`)},
		{"invalid-json", marker, []byte(`{"text":`)},
		{"extra-field", marker, nativeJSON(row{"t": time.Now().Unix(), "text": "核对数据", "sender": "张三"})},
		{"sensitive", marker, nativeJSON(row{"t": time.Now().Unix(), "text": "密码=示例"})},
		{"wrong-type", marker, nativeJSON(row{"t": time.Now().Unix(), "text": false})},
		{"bad-gist", marker, nativeJSON(row{"t": time.Now().Unix(), "text": "  两个词   "})},
		{"not-current", marker, nativeJSON(row{"t": time.Now().Unix() - 86405, "text": "旧消息"})},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cp := maps.Clone(tree)
			if tc.key == "" {
				for key := range cp {
					if strings.HasPrefix(key, hostControl("ws02")) {
						delete(cp, key)
					}
				}
			} else if tc.data == nil {
				delete(cp, tc.key)
			} else {
				cp[tc.key] = tc.data
			}
			if tc.name == "invalid-json" {
				if z, err := readHostSnapshot(t.Context(), cp); err == nil {
					z.close()
					t.Fatal("accepted syntactically invalid directory")
				}
				return
			}
			f := groupNoticeRead(t, cp)
			assertGroupRestart(t, f)
		})
	}
}

func TestNativeGroupNoticeRevocation(t *testing.T) {
	tree, _ := groupNoticeTree(t)
	old := groupHintRoster("picked", "high", "编辑", "张三", "李四")
	rename := func(a, b string) zoneInput {
		return zoneInput{Op: "roster", Roster: bytes.ReplaceAll(old.Roster, []byte(a), []byte(b))}
	}
	for _, change := range []struct {
		name   string
		roster zoneInput
	}{
		{"member", groupHintRoster("picked", "high", "编辑", "李四")},
		{"primary", rename(`{"name":"编辑"},{"name":"主控"}`, `{"name":"主控"},{"name":"编辑"}`)},
		{"self", rename("助手", "新助手")},
		{"group", rename("项目组", "另一个群")},
		{"model", groupHintRoster("other", "high", "编辑", "张三", "李四")},
		{"primary-config", rename(`"name":"编辑"`, `"name":"编辑","model":"new"`)},
	} {
		for _, phase := range []string{"presented", "retry", "failed"} {
			t.Run(change.name+"/"+phase, func(t *testing.T) {
				f := groupNoticeRead(t, tree)
				id := groupNoticePeek(t, f, groupNoticeBody)
				peek := zoneInput{Op: "dispatch-peek"}
				wrong := deliveryObservation(f.send(peek, "notice"), 0, wxbridge.ChatEvidence{Title: "项目组(3)"})
				saved := zoneInput{Op: "unsent", ID: id}
				if phase != "presented" {
					expectDrain(f, wrong, "retry", false, 0)
				}
				if phase == "failed" {
					expectDrain(f, wrong, "failed", true, 0)
					f.reject(saved)
					f.reject(peek)
					f = hostCycle(t, f, true)
					f.reject(peek)
				}
				f.send(change.roster, "roster")
				f.restart()
				f.reject(peek)
				f.reject(wrong)
				f.reject(saved)
				f.reject(zoneInput{Op: "ack", ID: id})
				f.send(old, "roster")
				f.restart()
				f.reject(peek)
				f.reject(saved)
				if len(f.z.dispatch.notes) != 0 || f.z.unsentCount() != 0 || len(listArchive(f, "unsent")) != 0 {
					t.Fatal("revoked warning came back")
				}
			})
		}
	}
}

func TestNativeGroupNoticeIndex(t *testing.T) {
	tree, _ := groupNoticeTree(t)
	f := groupNoticeRead(t, tree)
	wire := turnsSnapshot(f)
	for _, mode := range []string{"untouched", "no-index", "no-binding", "no-primary-table", "no-group-table", "old-revision", "target", "member", "type", "rename", "to-group", "wrong-text", "other-valid", "missing", "partial", "foreign-slot", "unused", "other-admin", "roster", "wrong-id", "extra-index", "wrong-member-slot"} {
		t.Run(mode, func(t *testing.T) {
			cp := maps.Clone(wire)
			m, err := readNativeIndex(cp)
			if err != nil || len(m.Replies) != 1 {
				t.Fatal("missing notice index", err)
			}
			items, err := nativeList[nativeReply](cp[groupWaitKey], 256)
			if err != nil || len(items) != 1 {
				t.Fatal("missing notice", err)
			}
			item := items[0]
			id := item.ID
			c := m.Replies[id]
			if !groupNoticeID(id) || c.Route.GroupNotice == "" || c.SubjectSlot != "g7" || c.Slot != "4" ||
				c.Route.Subject != "项目组" || c.Member != "" || c.Agent != "" || c.Missing != "" || c.digest(item) != c.SHA256 ||
				item != (nativeReply{To: "编辑", ID: id, Kind: "notice", Text: groupNoticeBody}) {
				t.Fatal("unexpected fields")
			}
			delete(cp, "snapshot.json")
			revision := uint8(zoneRevision)
			switch mode {
			case "no-primary-table":
				cp[nativeRoot+"peers.json"] = []byte(`{"slots":{"主控":1},"next":4}`)
			case "no-group-table":
				cp[nativeRoot+"group-slots.json"] = []byte(`{"slots":{"旧群":1},"next":7}`)
			case "old-revision":
				revision = 43
			case "target":
				item.Target = "codex"
			case "member":
				c.Member = "张三"
			case "type":
				item.Kind = ""
			case "rename":
				c.Route.Subject = "另一个群"
			case "to-group":
				item.To = "项目组"
			case "wrong-text":
				item.Text = "自定义"
			case "other-valid":
				item.Text = strings.ReplaceAll(item.Text, "核对数据", "另一个摘要")
			case "missing":
				c.Missing = "文件.txt"
			case "partial":
				c.Route.Files = true
			case "foreign-slot":
				c.SubjectSlot = "g1"
			case "unused":
				m.Replies["fake"] = c
			case "other-admin":
				item.To, c.To, c.Slot = "主控", "主控", "1"
			case "roster":
				cp[nativeControl] = bytes.ReplaceAll(cp[nativeControl], []byte("李四"), []byte("王五"))
			case "wrong-id":
				delete(m.Replies, id)
				item.ID = "other"
			case "extra-index":
				m.QueueFull = map[string]nativeQueueFull{id: {}}
			case "wrong-member-slot":
				c.Slot = "1"
			}
			cp[groupWaitKey] = nativeJSON([]nativeReply{item})
			c.SHA256 = c.digest(item)
			m.Replies[item.ID] = c
			if mode == "no-binding" {
				m.Replies = nil
			}
			if mode != "no-index" {
				m.seal(cp)
			}
			h := zoneHistory{Version: 1, Epoch: f.z.now, QueueClock: true, SeedRevision: revision, Bridge: &bridgeSeed{Files: cp}}
			g, err := replayConnectionHistory(t, &h)
			if mode == "untouched" {
				if err != nil {
					t.Fatal(err)
				}
				groupNoticePeek(t, g, groupNoticeBody)
				if !bytes.Equal(turnsSnapshot(g)[groupWaitKey], wire[groupWaitKey]) {
					t.Fatal("unstable native sendq")
				}
			} else if err == nil {
				t.Fatal("accepted detached or altered notice")
			}
		})
	}
}

func TestNativeGroupNoticeChannel(t *testing.T) {
	tree, _ := groupNoticeTree(t)
	for _, profile := range []string{"private", "group"} {
		t.Run(profile, func(t *testing.T) {
			f := groupNoticeRead(t, tree)
			id := groupNoticePeek(t, f, groupNoticeBody)
			change := strings.ReplaceAll(fullProfile, "private,group", profile)
			runProfilePoll(f, row{"hostLimits": change, "commWriteFailed": []string{"ws02"}}, 0, 0)
			f.reject(zoneInput{Op: "dispatch-peek"})
			f.reject(zoneInput{Op: "ack", ID: id})
			f = hostCycle(t, f, true)
			f.reject(zoneInput{Op: "dispatch-peek"})
			runProfilePoll(f, row{"hostLimits": change}, 1, 0)
			runProfilePoll(f, row{"hostLimits": fullProfile}, 1, 0)
			f.restart()
			f.reject(zoneInput{Op: "dispatch-peek"})
			f.reject(zoneInput{Op: "ack", ID: id})
		})
	}
}

func TestNativeGroupNoticePreservesQueue(t *testing.T) {
	tree, root := groupNoticeTree(t)
	var queue []nativeReply
	for i := 0; i < 256; i++ {
		queue = append(queue, nativeReply{ID: fmt.Sprintf("saved-%d", i), To: "主控", Text: fmt.Sprintf("原有提醒 %d", i), Kind: "notice"})
	}
	tree[root+"sendq.json"] = nativeJSON(queue)
	f := groupNoticeRead(t, tree)
	expect, err := nativeList[nativeReply](turnsSnapshot(f)[groupWaitKey], 256)
	if err != nil || !slices.Equal(queue, expect) {
		t.Fatal("lost earlier queue contents", err)
	}
	r := f.send(zoneInput{Op: "bridge-status"}, "bridge-status")
	if r["sendq"] != 256 || !slices.Equal(r["notes"].([]string), []string{"restarted"}) {
		t.Fatal("missing status at queue limit")
	}
}

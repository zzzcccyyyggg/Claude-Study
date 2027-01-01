package wxbridge

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func slotControl(t *testing.T, contacts, groups []string) []byte {
	t.Helper()
	c := []map[string]any{}
	g := []map[string]any{}
	for _, name := range contacts {
		c = append(c, map[string]any{"name": name, "agent": "codex"})
	}
	for _, name := range groups {
		g = append(g, map[string]any{"name": name, "self": "助手", "members": []string{"甲"}})
	}
	data, err := json.Marshal(map[string]any{"contacts": c, "private": len(c) > 0, "groups": g})
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func checkPeerSlots(t *testing.T, b *Bridge, want ...PeerSlot) {
	t.Helper()
	got := b.PeerSlots()
	if !slices.Equal(got, want) {
		t.Fatalf("slots = %+v, want %+v", got, want)
	}
	primary := ""
	for _, p := range want {
		if p.Primary {
			primary = p.Name
		}
		targets := b.DispatchTargets(p.Name)
		if len(targets) == 0 {
			t.Fatal("missing route")
		}
		for _, target := range targets {
			if target.Thread != "ext-"+target.Agent+p.Suffix {
				t.Fatal("thread mismatch", p, target)
			}
		}
	}
	if b.PrimaryContact() != primary {
		t.Fatal("primary contact changed with slot 1")
	}
}

func TestPeerSlotsRestoreAndReorder(t *testing.T) {
	files := PeerSlotFiles{
		Peers:  json.RawMessage("{\"slots\":{\"旧主控\":1,\"现主控\":4,\"已退\":2},\"next\":10}"),
		Groups: json.RawMessage("{\"slots\":{\"群二\":7,\"群一\":1},\"next\":2}"),
	}
	initial := slotControl(t, []string{"现主控", "旧主控", "新号"}, []string{"群二", "群三"})
	b, e := NewFromControlWithSlots(initial, files)
	if e != nil {
		t.Fatal(e)
	}
	current := PeerSlot{"现主控", false, true, "4", "peers/4", "-4"}
	old := PeerSlot{"旧主控", false, false, "1", ".", ""}
	fresh := PeerSlot{"新号", false, false, "10", "peers/10", "-10"}
	second := PeerSlot{"群二", true, false, "g7", "peers/g7", "-g7"}
	third := PeerSlot{"群三", true, false, "g8", "peers/g8", "-g8"}
	checkPeerSlots(t, b, current, old, fresh, second, third)
	if b.DispatchTargets("已退") != nil || b.DispatchTargets("群一") != nil {
		t.Fatal("exported label authorized")
	}
	if !b.UniquePeerSlot("已退") || !b.UniquePeerSlot("群一") || !b.UniquePeerSlot("群二") || b.UniquePeerSlot("群一(3)") || b.UniquePeerSlot("未知") {
		t.Fatal("stored slots must match exact names")
	}
	live := b.PeerSlots()
	if RecipientProblem(live, "现主控") != "" || RecipientProblem(live, "群二") != "" ||
		RecipientProblem(live, "已退") != "not-listed" || RecipientProblem(live, "群二(3)") != "not-listed" ||
		RecipientProblem(live, "") != "no-recipient" || RecipientProblem(live[:1], "") != "" {
		t.Fatal("delivery gate used a title guess, historical name or ambiguous recipient")
	}
	if !b.LoadSeen("旧主控", false, []byte("[]")) || !b.LoadSeen("群二(2)", true, []byte("[]")) {
		t.Fatal("baseline")
	}
	if err := b.ReloadControl(slotControl(t, []string{"旧主控", "现主控"}, []string{"群一"})); err != nil {
		t.Fatal(err)
	}
	old.Primary = true
	current.Primary = false
	checkPeerSlots(t, b, old, current, PeerSlot{"群一", true, false, "g1", "peers/g1", "-g1"})
	if !b.ChatState()[0].Baseline {
		t.Fatal("renumbered baseline")
	}
	if err := b.ReloadControl(slotControl(t, nil, []string{"群二"})); err != nil {
		t.Fatal(err)
	}
	checkPeerSlots(t, b, second)
	if b.ChatState()[0].Baseline {
		t.Fatal("revoked group regained previous screen")
	}
	raw := slotControl(t, []string{"改名", "新号"}, []string{"群二", "群三"})
	if err := b.ReloadControl(raw); err != nil {
		t.Fatal(err)
	}
	renamed := PeerSlot{"改名", false, true, "11", "peers/11", "-11"}
	checkPeerSlots(t, b, renamed, fresh, second, third)
	detached := b.ExportSlots()
	rebuilt, err := NewFromControlWithSlots(raw, detached)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(rebuilt.ExportSlots(), detached) || !reflect.DeepEqual(rebuilt.PeerSlots(), b.PeerSlots()) {
		t.Fatal("round trip")
	}
	detached.Peers[0] = 'X'
	b.PeerSlots()[0].Dir = "different"
	if !reflect.DeepEqual(rebuilt.ExportSlots(), b.ExportSlots()) {
		t.Fatal("borrowed a mutable table")
	}
	checkPeerSlots(t, b, renamed, fresh, second, third)
}

func TestPeerSlotRepairBySourceOrder(t *testing.T) {
	raw := slotControl(t, []string{"Ada", "Zed", "Dev"}, []string{"群"})
	// The first name in the source is not the first in lexical or roster order.
	files := PeerSlotFiles{Peers: json.RawMessage("{\"next\":20,\"slots\":{\"Zed\":8,\"Ada\":8,\"Dev\":true,\"Bad\":1.0,\"Odd\":-2,\"Old\":12}}")}
	b, err := NewFromControlWithSlots(raw, files)
	if err != nil {
		t.Fatal(err)
	}
	checkPeerSlots(t, b, PeerSlot{"Ada", false, true, "20", "peers/20", "-20"},
		PeerSlot{"Zed", false, false, "8", "peers/8", "-8"},
		PeerSlot{"Dev", false, false, "21", "peers/21", "-21"},
		PeerSlot{"群", true, false, "g1", "peers/g1", "-g1"})
	if string(b.ExportSlots().Peers) != "{\"slots\":{\"Ada\":20,\"Dev\":21,\"Old\":12,\"Zed\":8},\"next\":22}" {
		t.Fatal(string(b.ExportSlots().Peers))
	}
	if err = b.ReloadControl(slotControl(t, []string{"ada"}, nil)); err != nil {
		t.Fatal(err)
	}
	checkPeerSlots(t, b, PeerSlot{"ada", false, true, "22", "peers/22", "-22"})
	if err = b.ReloadControl(slotControl(t, nil, []string{"Ada"})); err != nil {
		t.Fatal(err)
	}
	checkPeerSlots(t, b, PeerSlot{"Ada", true, false, "g2", "peers/g2", "-g2"})
	if b.UniquePeerSlot("Ada") {
		t.Fatal("former private name now also belongs to a group")
	}
	before := b.ExportSlots()
	if err = b.ReloadControl(slotControl(t, []string{"同名"}, []string{"同名"})); err == nil || !reflect.DeepEqual(before, b.ExportSlots()) {
		t.Fatal("ambiguous control changed allocation")
	}
	// Unlike the original lower()-only list check, the bridge's title
	// matcher treats these two labels as indistinguishable.
	if err = b.ReloadControl(slotControl(t, []string{"A"}, []string{"Ａ"})); err == nil || !reflect.DeepEqual(before, b.ExportSlots()) {
		t.Fatal("fullwidth ambiguity changed allocation")
	}
}

func TestPeerSlotsHighWaterAndRetention(t *testing.T) {
	slots := map[string]int{}
	for i := 1; i <= 66; i++ {
		slots[fmt.Sprintf("号%d", i)] = i
	}
	file, _ := json.Marshal(map[string]any{"slots": slots, "next": 5000})
	raw := slotControl(t, []string{"号1", "号3", "首位新人"}, nil)
	b, e := NewFromControlWithSlots(raw, PeerSlotFiles{Peers: file})
	if e != nil {
		t.Fatal(e)
	}
	table, err := readSlots(b.ExportSlots().Peers)
	if err != nil || len(table.ids) != 64 || table.ids["号1"] != 1 || table.ids["号3"] != 3 || table.ids["号6"] != 6 ||
		table.ids["号2"] != 0 || table.ids["号4"] != 0 || table.ids["号5"] != 0 || table.ids["首位新人"] != 5000 || table.last != 5000 {
		t.Fatal(table, err)
	}
	if err = b.ReloadControl(slotControl(t, []string{"号2"}, nil)); err != nil {
		t.Fatal(err)
	}
	checkPeerSlots(t, b, PeerSlot{"号2", false, true, "5001", "peers/5001", "-5001"})
}

func TestPeerSlotsRejectedInput(t *testing.T) {
	raw := slotControl(t, []string{"甲"}, nil)
	for _, file := range []string{
		"{", "null", "[]", "{\"slots\":null}", "{\"slots\":{\"甲\":1,\"甲\":2}}",
		"{\"slots\":{\"..\":1}}", "{\"slots\":{\"" + strings.Repeat("甲", 33) + "\":1}}",
		"{\"slots\":{\"../bad\":1}}", "{\"slots\":{\"x\\\\y\":1}}", "{\"slots\":{\"\\ud800\":2}}",
		"{\"next\":18446744073709551615}", "{\"next\":9223372036854775807}",
		"{\"slots\":{\"甲\":9223372036854775807}}", "{\"slots\":{\"甲\":999999999999999999999999999999}}",
		"{\"next\":1,\"next\":2}", strings.Repeat(" ", 64<<10) + "{}",
	} {
		for _, files := range []PeerSlotFiles{{Peers: json.RawMessage(file)}, {Groups: json.RawMessage(file)}} {
			b, err := NewFromControlWithSlots(raw, files)
			if err == nil || b != nil {
				t.Fatalf("unsafe snapshot accepted: %.44s", file)
			}
		}
	}
	for _, names := range [][]string{{"甲", "甲"}, {"a", "A"}, {"甲/乙"}, {"../甲"}} {
		if b, e := NewFromControlWithSlots(slotControl(t, names, nil), PeerSlotFiles{}); b != nil || e == nil {
			t.Fatal(names)
		}
	}
	b, err := NewFromControlWithSlots(raw, PeerSlotFiles{})
	if err != nil || string(b.ExportSlots().Groups) != "{\"slots\":{},\"next\":1}" {
		t.Fatal("missing table", err)
	}
	checkPeerSlots(t, b, PeerSlot{"甲", false, true, "1", ".", ""})
}

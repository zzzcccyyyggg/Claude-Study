// Read a synthetic batch from stdin for scripts/wechat_source_compare.py.
// Only the public offline bridge API is exercised.
package main

import (
	"encoding/json"
	"os"
	"strings"
	"time"

	"wscompute/wxbridge"
)

type samples struct {
	Drops    []dropSample
	Backend  []backendSample
	Recovery []backendSample
	Rosters  []json.RawMessage
	Messages []wxbridge.Event
	Room     json.RawMessage
	Groups   []wxbridge.Event
	Answers  []string
	Statuses []struct {
		Status json.RawMessage
		Now    int64
		Since  *int64
	}
}

type dropSample struct {
	Roster json.RawMessage
	Item   struct{ ID, To string }
}

func drop(in dropSample) any {
	b, err := wxbridge.NewFromControl(in.Roster)
	if err != nil {
		panic(err)
	}
	reason := wxbridge.RecipientProblem(b.PeerSlots(), in.Item.To)
	var pacer wxbridge.DrainPacer
	result, err := pacer.Step(time.Unix(1700000000, 0), "text", reason, 0)
	if err != nil || !result.Done || result.Status != "dropped" || result.Paced {
		panic("expected an early recipient rejection")
	}
	return map[string]any{"removed": in.Item.ID, "note": result.Note, "reason": result.Reason}
}

func roster(raw json.RawMessage) any {
	conn := wxbridge.Connect(wxbridge.ConnectionInput{Contacts: raw, Environments: []string{"ws01"}, TargetHome: "/home/sample"})
	names := append([]string{}, wxbridge.StatusContacts(raw)...)
	groups := []map[string]any{}
	for _, p := range conn.Peers {
		if p.Kind == "group" {
			g := map[string]any{"name": p.Name, "self": p.Self, "members": p.Members, "agent": p.Agent}
			if p.Model != "" {
				g["model"] = p.Model
			}
			if p.Effort != "" {
				g["effort"] = p.Effort
			}
			groups = append(groups, g)
		}
	}
	return map[string]any{"names": names, "groups": groups, "bad": conn.ContactsBad}
}

// Project the bridge result back to gate.group_incoming's tuple.
// Obtain the actual pending text by confirming it in this isolated bridge.
func group(raw json.RawMessage, e wxbridge.Event) []string {
	b, err := wxbridge.NewFromControl(raw)
	if err != nil {
		panic(err)
	}
	now := time.Unix(1700000000, 0)
	r := b.Handle(now, e)
	switch r.Action {
	case "drop":
		return []string{"drop", r.Reason}
	case "retry":
		return []string{"retry"}
	case "reply":
		if r.Reason != "pending" {
			return []string{"reply", r.Reply}
		}
		r = b.HandleSelected(now, wxbridge.Event{Title: b.PrimaryContact(), Side: "L", Text: "/确认"})
		if r.Action != "forward" {
			panic("lost pending group message")
		}
		r.Action = "confirm"
	case "forward":
	default:
		panic("unexpected group result")
	}
	body, ok := strings.CutPrefix(r.Body, r.Sender+"：")
	if !ok || r.Sender == "" {
		panic("missing group sender")
	}
	return []string{r.Action, r.Sender, body}
}

func main() {
	var in samples
	if err := json.NewDecoder(os.Stdin).Decode(&in); err != nil {
		panic(err)
	}
	out := map[string][]any{}
	for _, item := range in.Drops {
		out["drops"] = append(out["drops"], drop(item))
	}
	for _, item := range in.Backend {
		out["backend"] = append(out["backend"], backend(item))
	}
	for _, item := range in.Recovery {
		out["recovery"] = append(out["recovery"], recovery(item))
	}
	for _, raw := range in.Rosters {
		out["rosters"] = append(out["rosters"], roster(raw))
	}
	for _, e := range in.Messages {
		out["messages"] = append(out["messages"], wxbridge.DecideText(e.OCR, e.Copied, e.Notified, e.Retried))
	}
	for _, e := range in.Groups {
		out["groups"] = append(out["groups"], group(in.Room, e))
	}
	for _, a := range in.Answers {
		out["answers"] = append(out["answers"], wxbridge.PauseConfirmed(a))
	}
	for _, s := range in.Statuses {
		out["statuses"] = append(out["statuses"], wxbridge.FreshStatus(s.Status, time.Unix(s.Now, 0), s.Since))
	}
	if err := json.NewEncoder(os.Stdout).Encode(out); err != nil {
		panic(err)
	}
}

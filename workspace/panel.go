package workspace

import (
	"bytes"
	"encoding/json"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"
)

// PanelStep describes one local manager operation, never a shell command.
// Payload belongs only to the step that consumes it.
type PanelStep struct {
	Argv    []string        `json:"argv"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

func panelSteps(payload any, commands ...[]string) ([]PanelStep, error) {
	plan := make([]PanelStep, len(commands))
	for i, argv := range commands {
		if _, err := ParseCommand(argv); err != nil {
			return nil, ErrInvalid
		}
		plan[i].Argv = argv
	}
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return nil, ErrInvalid
		}
		plan[0].Payload = raw
	}
	return plan, nil
}

// PlanPanel maps a subset of literal panel routes into an ordered plan.
// The owner checks workspace roles, live state, grants and available ports
// before applying a plan. Never attempt a later step after a failed one.
func PlanPanel(method, path string, body json.RawMessage) ([]PanelStep, error) {
	if len(body) > 4096 || len(body) > 0 && (!utf8.Valid(body) || !json.Valid(body)) {
		return nil, ErrInvalid
	}
	if method == "GET" && path == "/api/mihomo" {
		if len(body) != 0 {
			return nil, ErrInvalid
		}
		return panelSteps(nil, []string{"mihomo", "list"})
	}
	if action, ok := strings.CutPrefix(path, "/api/mihomo/"); ok && method == "POST" {
		switch action {
		case "add", "update", "refresh", "remove", "default", "test":
			fields, e := panelObject(body)
			if e != nil {
				return nil, ErrInvalid
			}
			if action != "test" && string(fields["dryRun"]) != "true" {
				var check string
				if json.Unmarshal(fields["check"], &check) != nil || len(check) != 64 || strings.Trim(check, "0123456789abcdef") != "" {
					return nil, ErrInvalid
				}
			}
			return panelSteps(body, []string{"mihomo", action})
		default:
			return nil, ErrNotFound
		}
	}
	if path == "/api/host/clean" {
		switch method {
		case "GET":
			return panelSteps(nil, []string{"host-clean", "scan"})
		case "POST":
			var items []string
			if _, e := requestFields(body, map[string]any{"items": &items}); e != nil || len(items) == 0 || len(items) > cleanMaxItems {
				return nil, ErrInvalid
			}
			seen := map[string]bool{}
			for _, k := range items {
				if !cleanItemPattern.MatchString(k) || seen[k] {
					return nil, ErrInvalid
				}
				seen[k] = true
			}
			return panelSteps(body, []string{"host-clean", "run"})
		}
	}
	if method == "GET" && path == "/api/orca-runtime" {
		return panelSteps(nil, []string{"orca-runtime", "status"})
	}
	if method == "POST" && path == "/api/orca-runtime/update" {
		return panelSteps(nil, []string{"orca-runtime", "update"})
	}
	if method == "GET" && path == "/api/host" {
		return panelSteps(nil, []string{"host-status"})
	}
	rest, ok := strings.CutPrefix(path, "/api/workspaces/")
	if !ok {
		return nil, ErrNotFound
	}
	id, route, hasSuffix := strings.Cut(rest, "/")
	if !commandID(id) {
		return nil, ErrInvalid
	}
	if method == "GET" {
		switch {
		case !hasSuffix:
			return panelSteps(nil, []string{"status", id})
		case route == "link":
			return panelSteps(nil, []string{"status", id}, []string{"link", id})
		case route == "compute":
			return panelSteps(nil, []string{"compute", "status", id})
		default:
			return nil, ErrNotFound
		}
	}
	if method != "POST" {
		return nil, ErrNotFound
	}
	switch route {
	case "egress", "egress/clear":
		if len(body) > 0 {
			if _, e := panelObject(body); e != nil {
				return nil, ErrInvalid
			}
		}
		verb := "set-egress"
		if route == "egress/clear" {
			verb = "clear-egress"
		}
		if len(body) == 0 {
			return panelSteps(nil, []string{verb, id})
		}
		return panelSteps(body, []string{verb, id})
	case "egress/test", "rdp-password":
		if len(body) > 0 {
			if _, e := requestFields(body, nil); e != nil {
				return nil, ErrInvalid
			}
		}
		if route == "egress/test" {
			return panelSteps(nil, []string{"test-egress", id})
		}
		return panelSteps(nil, []string{"rdp-password", id})
	case "compute/tiers":
		tiers, e := ParseComputeTiers(body)
		if e != nil || len(tiers) > 0 && tiers[0] != "task" {
			return nil, ErrInvalid
		}
		return panelSteps(map[string][]string{"tiers": tiers}, []string{"compute", "set", id}, []string{"compute", "status", id})
	case "compute/disconnect":
		slot, e := ParseStationRemoval(body)
		if e != nil {
			return nil, ErrInvalid
		}
		var q any
		if slot != 0 {
			q = map[string]int{"slot": slot}
		}
		return panelSteps(q, []string{"compute", "remove", id}, []string{"compute", "status", id})
	case "pairing":
		return panelSteps(nil, []string{"status", id}, []string{"pair-offer", id})
	case "identity":
		if !ValidateLocaleJSON(body) {
			return nil, ErrInvalid
		}
		return panelSteps(body, []string{"set-identity", id})
	case "identity/clear":
		return panelSteps(nil, []string{"clear-identity", id})
	case "open-ports":
		obj, err := panelObject(body)
		if err != nil {
			return nil, ErrInvalid
		}
		if names, ok := obj["names"]; ok {
			if _, err = panelObject(names); err != nil {
				return nil, ErrInvalid
			}
		}
		q, err := ParseOpenPorts(body)
		if err != nil {
			return nil, ErrInvalid
		}
		for _, port := range q.Ports {
			if OpenPortReservedReason(port, 0) != "" {
				return nil, ErrInvalid
			}
		}
		return panelSteps(body, []string{"set-open-ports", id})
	case "agents":
		var action, agent string
		keys, e := requestFields(body, map[string]any{"agent": &agent, "action": &action})
		if e != nil || len(keys) != 2 {
			return nil, ErrInvalid
		}
		return panelSteps(nil, []string{"agent", id, action, agent})
	case "destroy":
		_, del, e := PanelRemoval(body)
		if e != nil {
			return nil, ErrInvalid
		}
		flag := "--keep-home"
		if del {
			flag = "--delete-home"
		}
		return panelSteps(nil, []string{"destroy", id, flag})
	case "start", "stop", "provision", "setup", "repair-agents":
		// The corresponding simple operation only uses the route ID.
		return panelSteps(nil, []string{route, id})
	case "components":
		var name string
		var on bool
		keys, err := requestFields(body, map[string]any{"component": &name, "on": &on})
		if err != nil || len(keys) != 2 {
			return nil, ErrInvalid
		}
		state := "off"
		if on {
			state = "on"
		}
		return panelSteps(nil, []string{"set-component", id, name, state})
	case "orcalink", "filelink":
		var on bool
		keys, err := requestFields(body, map[string]any{"on": &on})
		if err != nil || !keys["on"] {
			return nil, ErrInvalid
		}
		if !on {
			return panelSteps(nil, []string{route, "remove", id})
		}
		finish := "pair"
		if route == "filelink" {
			finish = "key"
		}
		return panelSteps(nil, []string{route, "add", id}, []string{route, finish, id})
	case "wxbridge-mode", "compute/mode":
		var mode string
		keys, err := requestFields(body, map[string]any{"mode": &mode})
		if err != nil || !keys["mode"] {
			return nil, ErrInvalid
		}
		if route == "wxbridge-mode" {
			return panelSteps(nil, []string{"wxbridge-mode", id, mode})
		}
		if mode != "single" && mode != "multi" {
			return nil, ErrInvalid
		}
		return panelSteps(map[string]string{"mode": mode}, []string{"compute", "stations", id}, []string{"compute", "status", id})
	case "resources":
		var cpus, memory float64
		keys, err := requestFields(body, map[string]any{"cpus": &cpus, "memoryMB": &memory})
		if err != nil || len(keys) != 2 || !panelWhole(cpus, 1024) || !panelWhole(memory, 16<<20) {
			return nil, ErrInvalid
		}
		return panelSteps(map[string]int{"cpus": int(cpus), "memoryMB": int(memory)}, []string{"set-resources", id})
	case "port":
		// Automatic selection requires a live occupancy report, which
		// does not exist in a pure plan. Accept only an explicit port.
		obj, err := panelObject(body)
		if err != nil {
			return nil, ErrInvalid
		}
		var v any
		if json.Unmarshal(obj["port"], &v) != nil {
			return nil, ErrInvalid
		}
		var port string
		switch value := v.(type) {
		case string:
			port = value
		case float64:
			if !panelWhole(value, 9999) {
				return nil, ErrInvalid
			}
			port = strconv.Itoa(int(value))
		default:
			return nil, ErrInvalid
		}
		return panelSteps(nil, []string{"set-port", id, port})
	case "contacts":
		return panelRoster(id, body)
	default:
		return nil, ErrNotFound
	}
}

func panelWhole(value, max float64) bool {
	return value >= 1 && value <= max && value == math.Trunc(value)
}

// Objects here are either the prevalidated body or its nested JSON items.
// Preserve field spelling and reject duplicate keys, including escaped aliases.
func panelObject(raw json.RawMessage) (map[string]json.RawMessage, error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	if first, e := d.Token(); e != nil || first != json.Delim('{') {
		return nil, ErrInvalid
	}
	obj := map[string]json.RawMessage{}
	for d.More() {
		token, e := d.Token()
		key, ok := token.(string)
		if e != nil || !ok || obj[key] != nil {
			return nil, ErrInvalid
		}
		var value json.RawMessage
		if d.Decode(&value) != nil {
			return nil, ErrInvalid
		}
		obj[key] = value
	}
	return obj, nil
}

func panelPerson(raw json.RawMessage, g *Group) (Contact, error) {
	obj, err := panelObject(raw)
	if err != nil {
		return Contact{}, err
	}
	c := Contact{Agent: "claude"}
	fields := map[string]any{"name": &c.Name, "agent": &c.Agent, "model": &c.Model, "effort": &c.Effort}
	if g != nil {
		fields["self"] = &g.Self
		fields["members"] = &g.Members
	}
	for key, value := range obj {
		dst, ok := fields[key]
		if !ok || (string(value) == "null" && key != "model" && key != "effort") || json.Unmarshal(value, dst) != nil {
			return Contact{}, ErrInvalid
		}
	}
	if c.Agent == "" {
		return Contact{}, ErrInvalid
	}
	if g != nil {
		g.Name, g.Agent, g.Model, g.Effort = c.Name, c.Agent, c.Model, c.Effort
	}
	return c, nil
}

func panelRoster(id string, body json.RawMessage) ([]PanelStep, error) {
	var private, rooms []json.RawMessage
	_, err := requestFields(body, map[string]any{"contacts": &private, "groups": &rooms})
	if err != nil || len(private) < 1 || len(private) > 5 || len(rooms) > 5 {
		return nil, ErrInvalid
	}
	data := struct {
		Contacts []Contact `json:"contacts"`
		Groups   []Group   `json:"groups,omitempty"`
	}{Contacts: make([]Contact, len(private)), Groups: make([]Group, len(rooms))}
	for i, raw := range private {
		if data.Contacts[i], err = panelPerson(raw, nil); err != nil {
			return nil, err
		}
	}
	for i, raw := range rooms {
		if _, err = panelPerson(raw, &data.Groups[i]); err != nil {
			return nil, err
		}
	}
	if !validateContacts(data.Contacts, data.Groups) {
		return nil, ErrInvalid
	}
	return panelSteps(data, []string{"set-contacts", id})
}

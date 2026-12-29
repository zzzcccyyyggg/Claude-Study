package workspace

import (
	"encoding/json"
	"regexp"
	"strings"
	"unicode/utf8"
)

var panelName = regexp.MustCompile(`^[一-鿿A-Za-z0-9 _-]{1,40}$`)

func validDisplay(s string) bool { return strings.TrimSpace(s) != "" && panelName.MatchString(s) }

// Display names, orchestration preferences and the allocation payload have
// different owners. Only the allocation request goes to the manager.
type PanelCreate struct {
	Identity string        `json:"identity,omitempty"`
	Name     string        `json:"name"`
	Request  CreateRequest `json:"request"`
	AutoPair bool          `json:"orcalink"`
}

func ParsePanelCreate(body json.RawMessage) (PanelCreate, error) {
	var draft PanelCreate
	if len(body) > 4096 || !utf8.Valid(body) || !json.Valid(body) {
		return draft, ErrInvalid
	}
	fields, err := panelObject(body)
	if err != nil {
		return draft, ErrInvalid
	}
	q := &draft.Request
	for key, v := range fields {
		if string(v) == "null" && key != "user" {
			return PanelCreate{}, ErrInvalid
		}
		switch key {
		case "name":
			err = json.Unmarshal(v, &draft.Name)
		case "user":
			err = json.Unmarshal(v, &q.User)
		case "contact":
			err = json.Unmarshal(v, &q.Contact)
		case "role":
			err = json.Unmarshal(v, &q.Role)
		case "target":
			err = json.Unmarshal(v, &q.Target)
		case "identity":
			if !ValidateLocaleJSON(v) {
				return PanelCreate{}, ErrInvalid
			}
			draft.Identity = string(v)
		case "orcalink":
			err = json.Unmarshal(v, &draft.AutoPair)
		case "cpus", "memoryMB":
			bound := float64(1024)
			if key == "memoryMB" {
				bound = 16 * 1024 * 1024
			}
			var n float64
			if json.Unmarshal(v, &n) != nil || !panelWhole(n, bound) {
				return PanelCreate{}, ErrInvalid
			}
			if key == "cpus" {
				q.CPUs = int(n)
			} else {
				q.MemoryMB = int(n)
			}
		default:
			return PanelCreate{}, ErrInvalid
		}
		if err != nil {
			return PanelCreate{}, ErrInvalid
		}
	}
	if !validDisplay(draft.Name) || q.User != "" && !validUser(q.User) {
		return PanelCreate{}, ErrInvalid
	}
	if fields["role"] == nil {
		q.Role = Work
	}
	switch q.Role {
	case Comm:
		if !commandID(q.Target) {
			return PanelCreate{}, ErrInvalid
		}
		if fields["contact"] == nil {
			q.Contact = "主控"
		}
		if !validName(q.Contact) {
			return PanelCreate{}, ErrInvalid
		}
		if fields["orcalink"] == nil {
			draft.AutoPair = true
		}
	case Work:
		if fields["target"] != nil || fields["contact"] != nil || fields["orcalink"] != nil {
			return PanelCreate{}, ErrInvalid
		}
	default:
		return PanelCreate{}, ErrInvalid
	}
	return draft, nil
}

func PanelRemoval(body json.RawMessage) (string, bool, error) {
	var name string
	var del bool
	keys, e := requestFields(body, map[string]any{"name": &name, "deleteHome": &del})
	if e != nil || len(keys) != 2 || !validDisplay(name) {
		return "", false, ErrInvalid
	}
	return name, del, nil
}

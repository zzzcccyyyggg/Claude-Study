package workspace

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// InventorySnapshot contains only explicitly supplied fixture text. No
// function in this file reads a host path, service or network namespace.
type InventorySnapshot struct {
	PortGroup      int                    `json:"portGroup"`
	CPUCores       int                    `json:"cpuCores"`
	NetNS          string                 `json:"netns"`
	Addresses      string                 `json:"addresses"`
	Routes         string                 `json:"routes"`
	Links          string                 `json:"links"`
	Listeners      string                 `json:"listeners"`
	NSListeners    map[string]string      `json:"nsListeners"`
	Users          string                 `json:"users"`
	DirectoryUsers string                 `json:"directoryUsers"`
	Declarations   []InventoryDeclaration `json:"declarations"`
	Limits         string                 `json:"limits"`
	MemInfo        string                 `json:"meminfo"`
	Running        string                 `json:"running"`
}

// Kind is one of unit, sbin or bin. Name is a synthetic basename. The
// original directory labels appear in declaredBy only as output strings.
type InventoryDeclaration struct {
	Kind       string `json:"kind"`
	Name       string `json:"name"`
	Text       string `json:"text"`
	NonRegular bool   `json:"nonRegular,omitempty"`
}

type InventoryOccupied struct {
	NetNS           []string         `json:"netns"`
	Subnets         []int            `json:"subnets"`
	DeclaredSubnets []int            `json:"declaredSubnets"`
	HostPorts       []int            `json:"hostPorts"`
	NSPorts         map[string][]int `json:"nsPorts"`
	DeclaredPorts   []int            `json:"declaredPorts"`
	DeclaredBy      []string         `json:"declaredBy"`
	Users           []string         `json:"users"`
}

type InventoryReport struct {
	Capacity         InventoryCapacity `json:"capacity"`
	Occupied         InventoryOccupied `json:"occupied"`
	firstPort        int
	invalidPorts     bool
	failedInspection bool
	extraPorts       []int
	extraIDs         []string
	links            []string
}

var (
	inventoryNamespace = regexp.MustCompile(`^[a-zA-Z0-9_.-]{1,64}$`)
	inventorySubnet    = regexp.MustCompile(`\b10\.200\.(\d{1,3})\.\d{1,3}\b`)
	inventoryAddr      = regexp.MustCompile(`\binet (\d+\.\d+\.\d+\.\d+)/\d+`)
	inventoryLink      = regexp.MustCompile(`^\d+:\s+([^:\s@]+)`)
	inventoryPorts     = []*regexp.Regexp{
		regexp.MustCompile(`--port[= ]+(\d{2,5})\b`),
		regexp.MustCompile(`\b(?:127\.0\.0\.1|10\.200\.\d{1,3}\.\d{1,3})["']?\s*[:,]\s*(\d{2,5})\b`),
	}
)

func inventoryKeys[T int | string](m map[T]bool) []T {
	if len(m) == 0 {
		return []T{}
	}
	return slices.Sorted(maps.Keys(m))
}

func inventoryLines(text string) []string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	return strings.Split(strings.ReplaceAll(text, "\r", "\n"), "\n")
}

func inventoryNames(text string) []string {
	found := map[string]bool{}
	for _, line := range inventoryLines(text) {
		first, _, _ := strings.Cut(line, " ")
		name := strings.TrimSpace(first)
		if inventoryNamespace.MatchString(name) {
			found[name] = true
		}
	}
	return inventoryKeys(found)
}

func inventoryUsers(text string) []string {
	found := []string{}
	for _, line := range inventoryLines(text) {
		name, _, _ := strings.Cut(line, ":")
		if commandID(name) {
			found = append(found, name)
		}
	}
	slices.Sort(found)
	return found
}

// HostAddresses and LinkNames project only the requested identifiers.
func HostAddresses(text string) []string {
	seen := map[string]bool{}
	for _, match := range inventoryAddr.FindAllStringSubmatch(text, -1) {
		seen[match[1]] = true
	}
	return inventoryKeys(seen)
}
func LinkNames(text string) []string {
	seen := map[string]bool{}
	for _, line := range inventoryLines(text) {
		if match := inventoryLink.FindStringSubmatch(strings.TrimSpace(line)); match != nil {
			seen[match[1]] = true
		}
	}
	return inventoryKeys(seen)
}

func inventorySubnets(text string, found map[int]bool) bool {
	hit := false
	for _, match := range inventorySubnet.FindAllStringSubmatch(text, -1) {
		n, _ := strconv.Atoi(match[1])
		if n <= 255 {
			found[n] = true
			hit = true
		}
	}
	return hit
}

// A listener's local endpoint occupies field four. Use the last colon so
// that bracketed IPv6 and wildcard addresses work identically to IPv4.
func inventoryListenPorts(text string, first int) []int {
	found := map[int]bool{}
	for _, line := range inventoryLines(text) {
		cols := strings.Fields(line)
		if len(cols) < 4 {
			continue
		}
		local := cols[3]
		i := strings.LastIndexByte(local, ':')
		if i < 0 {
			continue
		}
		port, e := strconv.ParseUint(local[i+1:], 10, 16)
		if e == nil && int(port) >= first && int(port) <= first+11 {
			found[int(port)] = true
		}
	}
	return inventoryKeys(found)
}

const inventoryMarker = "# managed-by: workspace-mgr"

func inventoryManaged(text string) bool {
	for i, line := range inventoryLines(text) {
		if i == 5 {
			break
		}
		if strings.TrimSpace(line) == inventoryMarker {
			return true
		}
	}
	return false
}

func inventoryBasename(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsAny(name, "/\\") && strings.IndexFunc(name, unicode.IsControl) < 0
}

func inventoryDeclarations(items []InventoryDeclaration, first int, out *InventoryOccupied) error {
	sources := map[string][]string{}
	ports, subnets := map[int]bool{}, map[int]bool{}
	for _, item := range items {
		if item.NonRegular || item.Text == "" {
			continue
		}
		if !inventoryBasename(item.Name) {
			return ErrInvalid
		}
		var prefix string
		switch item.Kind {
		case "unit":
			if !strings.HasSuffix(item.Name, ".service") {
				continue
			}
			prefix = "/etc/systemd/system/"
		case "sbin", "bin":
			prefix = "/usr/local/" + item.Kind + "/"
		default:
			return ErrInvalid
		}
		if inventoryManaged(item.Text) {
			continue
		}
		hit := inventorySubnets(item.Text, subnets)
		for _, rx := range inventoryPorts {
			for _, match := range rx.FindAllStringSubmatch(item.Text, -1) {
				port, _ := strconv.Atoi(match[1])
				if port >= first && port <= first+11 {
					ports[port] = true
					hit = true
				}
			}
		}
		if hit {
			sources[item.Kind] = append(sources[item.Kind], prefix+item.Name)
		}
	}
	out.DeclaredPorts = inventoryKeys(ports)
	out.DeclaredSubnets = inventoryKeys(subnets)
	out.DeclaredBy = []string{}
	for _, kind := range []string{"unit", "sbin", "bin"} {
		out.DeclaredBy = append(out.DeclaredBy, sources[kind]...)
	}
	return nil
}

// SummarizeInventory only parses its arguments. A nil records slice denotes
// an unavailable store. A non-nil empty slice represents a known empty store.
func SummarizeInventory(s InventorySnapshot, records []Record) (InventoryReport, error) {
	return summarizeInventory(s, records, inventoryListenPorts)
}

func summarizeInventory(s InventorySnapshot, records []Record, listenPorts func(string, int) []int) (InventoryReport, error) {
	if s.PortGroup < 0 || s.PortGroup > 3 {
		return InventoryReport{}, ErrInvalid
	}
	first := 6768 + 1000*s.PortGroup
	subnets := map[int]bool{}
	inventorySubnets(s.Addresses, subnets)
	inventorySubnets(s.Routes, subnets)
	out := InventoryOccupied{
		NetNS: inventoryNames(s.NetNS), Subnets: inventoryKeys(subnets), Users: inventoryUsers(s.Users),
		HostPorts: listenPorts(s.Listeners, first), NSPorts: map[string][]int{},
	}
	for _, name := range out.NetNS {
		if ports := listenPorts(s.NSListeners[name], first); len(ports) > 0 {
			out.NSPorts[name] = ports
		}
	}
	if err := inventoryDeclarations(s.Declarations, first, &out); err != nil {
		return InventoryReport{}, err
	}
	capacity, valid := inventoryCapacity(s, records, first)
	return InventoryReport{Capacity: capacity, Occupied: out, firstPort: first, invalidPorts: !valid,
		extraIDs: inventoryUsers(s.DirectoryUsers), links: LinkNames(s.Links)}, nil
}

// NextSlot projects the first free ID and the independently selected port.
// This does not reserve resources. Pass a current snapshot before each use.
func (r InventoryReport) NextSlot(records []Record) (string, int, error) {
	if r.failedInspection {
		return "", 0, &AllocationError{6, "清点资源", "这一步失败"}
	}
	if r.firstPort == 0 || r.invalidPorts {
		return "", 0, ErrInvalid
	}
	ids := map[string]bool{}
	ports := map[int]bool{}
	for _, v := range records {
		ids[v.ID] = true
		ports[v.Port] = true
	}
	o := r.Occupied
	for _, names := range [][]string{o.NetNS, o.Users, r.extraIDs} {
		for _, name := range names {
			ids[name] = true
		}
	}
	for _, list := range [][]int{o.HostPorts, o.DeclaredPorts, r.Capacity.ReservedPorts, r.extraPorts} {
		for _, port := range list {
			ports[port] = true
		}
	}
	for _, list := range o.NSPorts {
		for _, port := range list {
			ports[port] = true
		}
	}
	for n := 0; n < 8; n++ {
		id := fmt.Sprintf("ws%02d", n+1)
		if ids[id] || slices.Contains(r.links, "veth-"+id) || slices.Contains(o.Subnets, n) || slices.Contains(o.DeclaredSubnets, n) {
			continue
		}
		for p := r.firstPort; p < r.firstPort+8; p++ {
			if !ports[p] {
				return id, p, nil
			}
		}
		break
	}
	return "", 0, ErrCapacity
}

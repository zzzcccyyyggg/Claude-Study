package workspace

import (
	"os"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// identity.facts is shared by work and communication areas. Do not read
// machine IDs or turn an absent sample into a query of the current host.
type offlineStatusIdentity struct {
	Facts offlineIdentityFacts `json:"facts"`
}

type offlineIdentityFacts struct {
	Hostname     *string `json:"hostname"`
	Kernel       *string `json:"kernel"`
	OS           *string `json:"os"`
	CPUModel     *string `json:"cpuModel"`
	HostCPUs     *int    `json:"hostCpus"`
	HostMemoryMB *int    `json:"hostMemoryMB"`
	HostTimezone *string `json:"hostTimezone"`
}

func offlineRecordIdentity(root *os.Root) *offlineStatusIdentity {
	present := false
	sample := func(parent, name string) (string, bool) {
		dir, err := offlineDir(root, parent, false)
		if err != nil {
			return "", false
		}
		defer dir.Close()
		f, err := offlineBoundedRead(dir, name, ManagedReadLimit, true)
		if err != nil || f.data == nil {
			return "", false
		}
		present = true
		complete := len(f.data) < ManagedReadLimit
		if !complete {
			info, e := dir.Lstat(name)
			complete = e == nil && info.Size() == ManagedReadLimit
		}
		// Display strings use the original replacement decoder. A CPU
		// count additionally needs a complete, valid UTF-8 inventory,
		// as in the offline host-status capacity projection.
		return managedText(f.data), complete && utf8.Valid(f.data)
	}
	hostname, _ := sample("proc/sys/kernel", "hostname")
	kernel, _ := sample("proc/sys/kernel", "osrelease")
	release, _ := sample("etc", "os-release")
	zone, _ := sample("etc", "timezone")
	cpu, complete := sample("proc", "cpuinfo")
	mem, _ := sample("proc", "meminfo")
	if !present {
		return nil
	}

	facts := offlineIdentityFacts{
		Hostname: identityLine(hostname), Kernel: identityLine(kernel), HostTimezone: identityLine(zone),
		HostMemoryMB: identityMemoryMB(mem),
	}
	// The original cpu_count() needs a running host. Use the same explicit
	// processor sample as offline host-status, never a truncated inventory.
	if complete {
		if count := offlineProcessors(cpu); count > 0 {
			facts.HostCPUs = &count
		}
	}
	for _, line := range observationLines(release) {
		if name, ok := strings.CutPrefix(line, "PRETTY_NAME="); ok {
			facts.OS = identityLine(strings.Trim(trimManaged(name), `"`))
			break
		}
	}
	for _, line := range observationLines(cpu) {
		if strings.HasPrefix(line, "model name") {
			_, model, _ := strings.Cut(line, ":")
			facts.CPUModel = identityLine(model)
			break
		}
	}
	return &offlineStatusIdentity{Facts: facts}
}

// identity._clean_line takes the first physical line, even if it is blank.
// The 120-character limit is measured in code points, not UTF-8 bytes.
func identityLine(text string) *string {
	line, _ := splitManagedLine(text)
	line = trimManaged(line)
	if line == "" || utf8.RuneCountInString(line) > 120 || strings.IndexFunc(line, func(r rune) bool { return r < 32 || r == 127 }) >= 0 {
		return nil
	}
	return &line
}

// identity._mem_total_mb is stricter than the host capacity parser. Require
// a separator after the colon, one to twelve decimals and exactly " kB".
func identityMemoryMB(text string) *int {
	for _, line := range observationLines(text) {
		field, ok := strings.CutPrefix(line, "MemTotal:")
		if !ok {
			continue
		}
		field, ok = strings.CutSuffix(field, " kB")
		if !ok {
			continue
		}
		digits := strings.TrimLeftFunc(field, func(r rune) bool { return unicode.IsSpace(r) || r == 0x1f })
		if len(field) == len(digits) || len(digits) > 12*utf8.UTFMax {
			continue
		}
		digits = strings.Map(memoryDecimal, digits)
		if len(digits) > 12 {
			continue
		}
		if n, err := strconv.ParseUint(digits, 10, 64); err == nil {
			return inventoryNumber(int(n / 1024))
		}
	}
	return nil
}

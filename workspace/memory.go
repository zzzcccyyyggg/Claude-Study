package workspace

import (
	"math/big"
	"regexp"
	"strconv"
)

// MemorySample contains the three cgroup file contents observed for a single
// status query. It does not name a path, read a host, or set a workspace limit.
type MemorySample struct {
	Current  string `json:"current"`
	High     string `json:"high"`
	Pressure string `json:"pressure"`
}

type MemoryReading struct {
	UsedMB     uint64  `json:"usedMB"`
	HighMB     *uint64 `json:"highMB"`
	FullAvg60  float64 `json:"fullAvg60"`
	FullAvg300 float64 `json:"fullAvg300"`
}

type ResourceStatus struct {
	LifecycleView
	MemoryNow *MemoryReading `json:"memoryNow"`
}

var (
	memoryBytes = regexp.MustCompile(`^[0-9]{1,20}$`)
	memoryFull  = regexp.MustCompile(`(?m)^full avg10=[0-9]{1,3}\.[0-9]{2} avg60=([0-9]{1,3}\.[0-9]{2}) avg300=([0-9]{1,3}\.[0-9]{2}) `)
)

func memoryMiB(s string) *uint64 {
	if !memoryBytes.MatchString(s) {
		return nil
	}
	// A 20-digit byte count can exceed uint64 before conversion to MiB.
	n, ok := new(big.Int).SetString(s, 10)
	if !ok {
		return nil
	}
	v := n.Rsh(n, 20).Uint64()
	return &v
}

func (s MemorySample) Reading(id string) *MemoryReading {
	if !commandID(id) {
		return nil
	}
	trim := func(v string) string { return featureTrim(v[:min(64, len(v))]) }
	used := memoryMiB(trim(s.Current))
	highText := trim(s.High)
	high := memoryMiB(highText)
	full := memoryFull.FindStringSubmatch(s.Pressure[:min(512, len(s.Pressure))])
	if used == nil || highText != "max" && high == nil || full == nil {
		return nil
	}
	a60, _ := strconv.ParseFloat(full[1], 64)
	a300, _ := strconv.ParseFloat(full[2], 64)
	if a60 > 100 || a300 > 100 {
		return nil
	}
	return &MemoryReading{*used, high, a60, a300}
}

// ResourceStatus reports a sample only for a persisted running record, even
// when the derived state or the main service tells a different story.
func (m *Manager) ResourceStatus(id string, raw []byte) (ResourceStatus, error) {
	v, err := m.LifecycleStatus(id)
	if err != nil {
		return ResourceStatus{}, err
	}
	var s MemorySample
	if len(raw) > 8192 {
		return ResourceStatus{}, ErrInvalid
	}
	keys, err := requestFields(raw, map[string]any{"current": &s.Current, "high": &s.High, "pressure": &s.Pressure})
	if err != nil || len(keys) == 0 {
		return ResourceStatus{}, ErrInvalid
	}
	out := ResourceStatus{LifecycleView: v}
	if v.State == "running" {
		out.MemoryNow = s.Reading(id)
	}
	return out, nil
}

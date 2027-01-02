package workspace

import "os"

// Keep this projection separate from LifecycleView and Record. The original
// status command does not return private contacts, and a saved "running"
// state cannot establish that any service or listener is currently live.
type offlineRecordView struct {
	Scope        string                 `json:"scope"`
	ID           string                 `json:"id"`
	Port         int                    `json:"port"`
	State        string                 `json:"state"`
	FailedStep   *string                `json:"failedStep"`
	CPUs         int                    `json:"cpus"`
	MemoryMB     int                    `json:"memoryMB"`
	MemoryNow    *MemoryReading         `json:"memoryNow"`
	RDPPort      int                    `json:"rdpPort"`
	NoVNCPort    int                    `json:"novncPort"`
	SetupVersion int                    `json:"setupVersion"`
	SetupMissing []string               `json:"setupMissing"`
	Components   map[string]bool        `json:"components"`
	Link         *Link                  `json:"link"`
	Xfer         *Xfer                  `json:"xfer"`
	Units        []fileUnitMetadata     `json:"units,omitempty"`
	Files        *offlineRecordFiles    `json:"files,omitempty"`
	Desktop      *offlineDesktopView    `json:"desktop,omitempty"`
	Identity     *offlineStatusIdentity `json:"identity,omitempty"`
	*offlineAgentReport
}

func offlineRecordStatus(root *os.Root, rec Record, setup setupState) offlineRecordView {
	// The ID is validated by both ParseCommand and LoadNativeState. Ignore
	// any persisted home, network, unit or slice names when deriving paths.
	offset := int(rec.ID[3] - '1')
	v := offlineRecordView{
		Scope: "offline-record-only", ID: rec.ID, Port: rec.Port, State: rec.State,
		CPUs: rec.CPUs, MemoryMB: rec.MemoryMB,
		RDPPort: 33890 + offset, NoVNCPort: 35890 + offset,
		SetupVersion: setup.version, SetupMissing: append([]string{}, setup.missing...),
		Components: rec.Components, Link: rec.Link, Xfer: rec.Xfer,
	}
	if setup.failedStep != "" {
		v.FailedStep = &setup.failedStep
	}
	if rec.State == "running" {
		v.MemoryNow = offlineMemoryNow(root, rec.ID)
	}
	v.Identity = offlineRecordIdentity(root)
	v.offlineAgentReport = offlineAgents(root, rec, setup.version)
	if units, err := offlineDir(root, offlineSystemUnits, false); err == nil {
		defer units.Close()
		// lifecycle.status exposes present separately from active/sub/load.
		// A missing file is false. An untrusted observation stays unknown.
		for _, name := range nativeCoreUnits(rec.ID) {
			v.Units = append(v.Units, fileUnitMetadata{Name: name, Present: offlineRegularSample(units, name)})
		}
		v.Files = offlineStatusFilesFromUnits(units, rec)
		v.Desktop = offlineStatusDesktop(units, rec, setup.version)
	}
	return v
}

// Open only an optional sample tree under this copy. Missing, inaccessible
// or unsafe leaves have the same effect as unavailable memory readings.
func offlineMemoryNow(root *os.Root, id string) *MemoryReading {
	dir, err := offlineDir(root, "sys/fs/cgroup/"+id+".slice", false)
	if err != nil {
		return nil
	}
	defer dir.Close()
	read := func(name string, limit int) string {
		f, err := offlineBoundedRead(dir, name, limit, true)
		if err != nil {
			return ""
		}
		return string(f.data)
	}
	return (MemorySample{
		Current:  read("memory.current", 64),
		High:     read("memory.high", 64),
		Pressure: read("memory.pressure", 512),
	}).Reading(id)
}

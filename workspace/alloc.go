package workspace

import "slices"

// AllocationObservation supplies the two inspections made under the original
// allocation lock. These values are synthetic. They never initiate a probe.
// Both snapshots must use the manager's port group. A custom username also
// requires explicit passwd and group lookup results, in that order.
type AllocationObservation struct {
	Scans         [2]InventorySnapshot `json:"scans"`
	Failed        [2]bool              `json:"failed"`
	UserLookup    *[2]int              `json:"userLookup,omitempty"`
	OSRelease     string               `json:"osRelease,omitempty"`
	DefaultEgress bool                 `json:"defaultEgress,omitempty"`
	DefaultWasSet bool                 `json:"defaultWasSet,omitempty"`
	// Only a complete InventoryFlow supplies measured creation limits.
	// The original observation API continues to use the manager profile.
	measured *InventoryCapacity
}

type AllocationError struct {
	Code    int    `json:"code"`
	Step    string `json:"step"`
	Message string `json:"message"`
}

func (e *AllocationError) Error() string { return e.Message }
func (e *AllocationError) Unwrap() error {
	switch e.Code {
	case 3:
		return ErrDenied
	case 4:
		return ErrCapacity
	case 6:
		return ErrState
	}
	return ErrInvalid
}

// AllocateObserved reserves a record. CreateObserved additionally models
// successful provisioning. Neither method starts a workspace.
func (m *Manager) AllocateObserved(q CreateRequest, obs AllocationObservation) (Record, error) {
	return m.createObserved(q, false, &obs)
}

func (m *Manager) CreateObserved(q CreateRequest, obs AllocationObservation) (Record, error) {
	return m.createObserved(q, true, &obs)
}

func (m *Manager) checkAllocationRequest(q CreateRequest, obs AllocationObservation) error {
	if q.User != "" && !validUser(q.User) || q.CPUs < 1 || q.CPUs > 1_000_000_000 ||
		q.MemoryMB < 1 || q.MemoryMB > 1_000_000_000 ||
		q.Role != Work && q.Role != Comm || q.Role == Work && (q.Target != "" || q.Contact != "") ||
		q.Role == Comm && (!commandID(q.Target) || q.Contact != "" && !validName(q.Contact)) {
		return &AllocationError{2, "参数校验", "资源参数不合法"}
	}
	if obs.measured != nil {
		if err := obs.measured.checkCreation(q); err != nil {
			return err
		}
	}
	l := m.limits
	if l.CPUs < 1 {
		return &AllocationError{3, "资源检查", "读不到整机的核数"}
	}
	if q.CPUs > l.CPUs {
		return &AllocationError{3, "资源检查", "核数要在 1 到整机核数之间"}
	}
	if l.ReservedMB < 0 || l.ReservedMB > 65536 {
		return &AllocationError{3, "资源检查", "保留内存配置无效"}
	}
	if q.MemoryMB < 1024 || q.MemoryMB > l.MemoryMB-l.ReservedMB {
		return &AllocationError{3, "资源检查", "内存要在最小值和整机可分配量之间"}
	}
	if q.Role == Comm {
		if obs.measured != nil {
			if f := ParseCommFeatures(obs.Scans[0].Limits); !f.Comm {
				return &AllocationError{3, "分配", f.Describe() + "，不能建通讯区"}
			}
		}
		if !m.features.Comm {
			f := CommFeatures{Valid: m.profile.CommValid}
			return &AllocationError{3, "分配", f.Describe() + "，不能建通讯区"}
		}
		if !CheckPlatform(obs.OSRelease, "").CommVersionAllowed {
			return &AllocationError{3, "分配", "这台服务器的系统还不能建通讯区：微信识别文字的组件只有 Ubuntu 22.04 能用的版本"}
		}
		if t := m.records[q.Target]; t == nil || t.Role != Work || t.retired() {
			return &AllocationError{3, "分配", "目标工作区不存在，或者不是工作区"}
		}
	}
	return nil
}

// The caller holds m.mu through both selections and publication. An
// exhausted first scan still requires the second inspection to succeed.
func (m *Manager) selectAllocation(user string, obs *AllocationObservation) (string, int, error) {
	l := m.limits
	records := make([]Record, 0, len(m.records))
	blocked := slices.Concat(l.UnavailableIDs, l.UnavailableUsers)
	for _, u := range m.records {
		records = append(records, u.Record)
		blocked = append(blocked, u.User)
	}
	if obs == nil {
		r := InventoryReport{firstPort: 6768 + 1000*l.PortGroup, extraIDs: blocked,
			Capacity: InventoryCapacity{ReservedPorts: l.ReservedPorts}}
		return r.NextSlot(records)
	}
	var id string
	var port int
	listenPorts := inventoryListenPorts
	if obs.measured != nil {
		listenPorts = observedListenPorts
	}
	for i, scan := range obs.Scans {
		if obs.Failed[i] {
			return "", 0, &AllocationError{6, "清点资源", "这一步失败"}
		}
		if scan.PortGroup != l.PortGroup {
			return "", 0, ErrInvalid
		}
		r, err := summarizeInventory(scan, records, listenPorts)
		if err != nil {
			return "", 0, err
		}
		if r.invalidPorts {
			return "", 0, &AllocationError{3, "整机准备", "保留端口配置无效"}
		}
		r.extraIDs = append(r.extraIDs, blocked...)
		r.Capacity.ReservedPorts = append(r.Capacity.ReservedPorts, l.ReservedPorts...)
		next, p, err := r.NextSlot(records)
		if err != nil && err != ErrCapacity {
			return "", 0, err
		}
		if i == 1 && (id == "" || id != next || port != p) {
			return "", 0, &AllocationError{4, "分配", "没有空闲的编号或端口"}
		}
		id, port = next, p
	}
	if user != "" {
		for _, u := range records {
			if u.User == user {
				return "", 0, &AllocationError{3, "分配", "这个用户名已经有别的工作区在用"}
			}
		}
		if slices.Contains(l.UnavailableUsers, user) {
			return "", 0, &AllocationError{3, "分配", "服务器上已经有这个用户名（或同名的组），换一个"}
		}
		if obs.UserLookup == nil {
			return "", 0, &AllocationError{6, "分配", "这一步失败"}
		}
		for _, code := range *obs.UserLookup {
			switch code {
			case 0:
				return "", 0, &AllocationError{3, "分配", "服务器上已经有这个用户名（或同名的组），换一个"}
			case 2:
			default:
				return "", 0, &AllocationError{6, "分配", "这一步失败"}
			}
		}
	}
	return id, port, nil
}

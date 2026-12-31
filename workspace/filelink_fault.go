package workspace

// ObserveFileLinkFailure applies an explicit offline observation. Ordinary
// successes still use EnableFileLink and SetFileLink. No external operation
// or credential is performed, accepted or retained. The return flag reports
// whether the failure changed the durable authorization.
func (m *Manager) ObserveFileLinkFailure(id, operation string, payload []byte) (bool, *SetupError) {
	const step = "文件互传通道"
	var fault string
	if len(payload) > 512 {
		return false, &SetupError{2, "参数校验", ErrInvalid.Error()}
	}
	_, err := requestFields(payload, map[string]any{"fault": &fault})
	if err != nil || !(operation == "add" && fault == "reconcile" || operation == "remove" && (fault == "reconcile" || fault == "cleanup")) {
		return false, &SetupError{2, "参数校验", ErrInvalid.Error()}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	c := m.records[id]
	if c == nil {
		return false, &SetupError{7, "状态", "编号不存在"}
	}
	if c.Role != Comm || c.Xfer == nil {
		return false, &SetupError{3, step, "只有通讯区有文件互传通道"}
	}
	if operation == "add" {
		if _, _, err = m.endpoints(id); err != nil {
			return false, &SetupError{3, step, "通讯区的目标工作区不存在，或已经拆除"}
		}
		if _, _, err = m.fileEndpoints(id); err != nil {
			return false, &SetupError{3, step, "目标工作区的文件通道被关掉了（组件开关），先把它打开"}
		}
		// A failed first add is rolled back. A failed re-add preserves
		// both flags. Never publish an intermediate permission.
		return false, &SetupError{6, step, "规则没有加上"}
	}

	// Revocation precedes cleanup and also works while stopped. A failed
	// cleanup must not restore a grant or touch the conversation channel.
	// An earlier detailed cleanup failure can leave a registration with both
	// public flags off. Journal this legacy removal even in that state.
	changed := *c.Xfer != (Xfer{}) || c.fileRegistered
	*c.Xfer = Xfer{}
	c.fileRegistered = false
	if fault == "cleanup" {
		return changed, &SetupError{6, step, "规则已经撤掉，但目标上的钥匙没有删干净"}
	}
	return changed, &SetupError{6, step, "规则没有删干净"}
}

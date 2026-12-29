package workspace

// ForgetAllocation discards observations for a retired allocation before
// its display number can be assigned to another workspace.
func (h *HostClean) ForgetAllocation(id string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.inventory.Workspaces[id]; ok {
		delete(h.inventory.Workspaces, id)
		h.revision++
	}
}

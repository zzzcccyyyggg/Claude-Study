package hostinstall

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"wscompute/workspace"
)

// TargetRoot is an explicit filesystem root for host lifecycle operations.
// It is deliberately separate from the process root. Callers must provide it
// explicitly, so an offline planner cannot silently turn a request into an
// operation on the current machine.
type TargetRoot struct {
	path string
}

// NewTargetRoot validates a caller-selected absolute root without reading or
// changing it. The process root is rejected because it is too easy to pass by
// accident from a command-line wrapper.
func NewTargetRoot(root string) (TargetRoot, error) {
	if root == "" || strings.ContainsRune(root, '\x00') || !filepath.IsAbs(root) {
		return TargetRoot{}, workspace.ErrInvalid
	}
	clean := filepath.Clean(root)
	if clean == "." || clean == string(filepath.Separator) || clean != root {
		return TargetRoot{}, workspace.ErrInvalid
	}
	return TargetRoot{path: clean}, nil
}

// String returns the normalized root for diagnostics owned by the caller.
func (r TargetRoot) String() string { return r.path }

// Validate checks an existing target root without following any symlink
// component. It is intended to run immediately before a platform runner
// consumes HostExecutionPlan. A missing root is rejected so a caller cannot
// accidentally create a new tree under an unexpected parent.
func (r TargetRoot) Validate() error {
	if r.path == "" {
		return workspace.ErrInvalid
	}
	volume := filepath.VolumeName(r.path)
	base := volume + string(filepath.Separator)
	rel, err := filepath.Rel(base, r.path)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return workspace.ErrInvalid
	}
	current := base
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		if part == "" || part == "." || part == ".." {
			return workspace.ErrInvalid
		}
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return workspace.ErrInvalid
		}
	}
	return nil
}

// Join resolves a fixed relative path beneath the target root. It rejects
// absolute paths, traversal and platform-specific separators. This function
// does not follow links or touch the filesystem.
func (r TargetRoot) Join(rel string) (string, error) {
	if r.path == "" || rel == "" || filepath.IsAbs(rel) || strings.ContainsAny(rel, `\`+"\x00") {
		return "", workspace.ErrInvalid
	}
	clean := filepath.Clean(filepath.FromSlash(rel))
	if clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", workspace.ErrInvalid
	}
	return filepath.Join(r.path, clean), nil
}

// HostExecutionPlan is the fixed operation sequence corresponding to one
// parsed workspace-ctl command. It is an authorization boundary, not an
// executor. A platform-specific runner must explicitly consume this plan and
// perform its own root and service-manager checks.
type HostExecutionPlan struct {
	Target       string            `json:"target"`
	Command      workspace.Command `json:"command"`
	Steps        []string          `json:"steps"`
	MutatesHost  bool              `json:"mutatesHost"`
	RequiresRoot bool              `json:"requiresRoot"`
}

var hostExecutionSteps = map[string][]string{
	"host-status":     {"read-host-status"},
	"allocate":        {"read-host-status", "calculate-allocation"},
	"host-packages":   {"read-host-status", "verify-host-packages"},
	"comm-packages":   {"read-host-status", "verify-communication-packages"},
	"fw-compat":       {"read-host-status", "verify-firewall", "apply-firewall-compat"},
	"files-list":      {"read-host-status", "list-managed-files"},
	"port-group":      {"read-host-status", "verify-port-group"},
	"open-ports-list": {"read-host-status", "list-open-ports"},
	"provision":       {"read-host-status", "validate-input", "create-identity", "write-unit-files", "reload-systemd"},
	"setup":           {"read-host-status", "validate-input", "prepare-workspace", "apply-network", "start-units"},
	"start":           {"read-host-status", "validate-workspace", "start-units"},
	"stop":            {"read-host-status", "validate-workspace", "stop-units"},
	"status":          {"read-host-status", "read-workspace-status"},
	"destroy":         {"read-host-status", "stop-units", "remove-managed-units", "remove-identity"},
	"set-port":        {"read-host-status", "validate-workspace", "write-port-config", "reload-systemd"},
	"set-component":   {"read-host-status", "validate-workspace", "write-component-config", "reload-systemd"},
	"link":            {"read-host-status", "validate-workspace", "apply-link", "reload-systemd"},
	"wxbridge-mode":   {"read-host-status", "validate-communication", "write-bridge-mode", "reload-systemd"},
	"agent":           {"read-host-status", "validate-workspace", "apply-agent-package", "reload-systemd"},
	"orcalink":        {"read-host-status", "validate-communication", "apply-orca-link", "reload-systemd"},
	"filelink":        {"read-host-status", "validate-communication", "apply-file-link", "reload-systemd"},
	"compute":         {"read-host-status", "validate-workspace", "apply-compute-pairing", "reload-systemd"},
	"pair-offer":      {"read-host-status", "validate-workspace", "read-pair-offer"},
	"rdp-password":    {"read-host-status", "validate-communication", "read-desktop-status"},
	"wxbridge-status": {"read-host-status", "validate-communication", "read-bridge-status"},
	"set-egress":      {"read-host-status", "validate-workspace", "write-egress-config", "reload-systemd"},
	"clear-egress":    {"read-host-status", "validate-workspace", "remove-egress-config", "reload-systemd"},
	"test-egress":     {"read-host-status", "validate-workspace", "run-egress-health-check"},
	"set-identity":    {"read-host-status", "validate-workspace", "write-identity-config", "reload-systemd"},
	"clear-identity":  {"read-host-status", "validate-workspace", "remove-identity-config", "reload-systemd"},
	"set-resources":   {"read-host-status", "validate-workspace", "write-resource-config", "reload-systemd"},
	"set-contacts":    {"read-host-status", "validate-communication", "write-contact-config", "reload-systemd"},
	"set-sshkey":      {"read-host-status", "validate-workspace", "write-sshkey", "reload-systemd"},
	"clear-sshkey":    {"read-host-status", "validate-workspace", "remove-sshkey", "reload-systemd"},
	"files-info":      {"read-host-status", "validate-workspace", "read-files-status"},
	"repair-agents":   {"read-host-status", "validate-workspace", "repair-agent-files", "reload-systemd"},
	"set-open-ports":  {"read-host-status", "validate-workspace", "write-open-ports", "reload-systemd"},
	"orca-runtime":    {"read-host-status", "validate-workspace", "apply-orca-runtime", "reload-systemd"},
	"host-clean":      {"read-host-status", "scan-managed-residue"},
	"mihomo":          {"read-host-status", "validate-workspace", "apply-egress-proxy", "reload-systemd"},
}

// BuildExecutionPlan validates an explicit target and returns a fixed set of
// lifecycle steps. It never reads the target, invokes commands, talks to
// systemd, creates accounts or changes network state.
func BuildExecutionPlan(target string, cmd workspace.Command) (HostExecutionPlan, error) {
	r, err := NewTargetRoot(target)
	if err != nil {
		return HostExecutionPlan{}, err
	}
	steps, ok := hostExecutionSteps[cmd.Name]
	if !ok || len(steps) == 0 {
		return HostExecutionPlan{}, errors.Join(workspace.ErrInvalid, errors.New("unsupported host command"))
	}
	mutates := false
	for _, step := range steps {
		if strings.HasPrefix(step, "write-") || strings.HasPrefix(step, "remove-") || strings.HasPrefix(step, "apply-") || strings.HasPrefix(step, "create-") || strings.HasPrefix(step, "start-") || strings.HasPrefix(step, "stop-") || step == "reload-systemd" {
			mutates = true
			break
		}
	}
	return HostExecutionPlan{
		Target:       r.String(),
		Command:      cmd,
		Steps:        append([]string(nil), steps...),
		MutatesHost:  mutates,
		RequiresRoot: true,
	}, nil
}

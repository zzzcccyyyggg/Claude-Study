package station

import (
	"encoding/json"
	"errors"
	"slices"
	"time"
)

func preferenceSupport(tiers []string) []string {
	if tiers == nil {
		return []string{"task", "script", "native"}
	}
	return tiers
}

// Filter in the owner's (or server's) order. An unknown value can never
// become effective, even when it appears in all three input lists.
func preferenceTiers(tiers, supported []string) []string {
	out := []string{}
	for _, tier := range tiers {
		if (tier == "task" || tier == "script" || tier == "native") && slices.Contains(supported, tier) && !slices.Contains(out, tier) {
			out = append(out, tier)
		}
	}
	return out
}

// DefaultPreferences models LoadSettings' fallback followed by the host's
// limits. A nil supported list means all known capabilities; [] means none.
func DefaultPreferences(host HostFacts, supported []string) Settings {
	s := Settings{Tiers: preferenceTiers([]string{"task", "script"}, preferenceSupport(supported))}
	return s.Limits(host.MemoryMB, host.CPUCount)
}

func (s *Settings) preferenceFields() map[string]any {
	return map[string]any{
		"tiers": &s.Tiers, "paused": &s.Paused, "update_disabled": &s.UpdateDisabled,
		"vm_web_sharing": &s.VMWebSharing, "allow_task_sleep": &s.AllowTaskSleep,
		"max_jobs": &s.MaxJobs, "cpu_percent": &s.CPUPercent, "memory_mb": &s.MemoryMB, "folder_gb": &s.FolderGB,
	}
}

// ParsePreferences decodes the contents of a synthetic settings.json. Missing
// input returns defaults. A corrupt file also returns defaults, with an error
// so that importing a malformed snapshot need not overwrite the current one.
func ParsePreferences(raw []byte, host HostFacts, supported []string) (Settings, error) {
	if raw == nil {
		return DefaultPreferences(host, supported), nil
	}
	var s Settings
	fields := s.preferenceFields()
	fields["disconnected"] = &s.Disconnected
	if !uiObject(raw, fields) || s.Tiers == nil || !validControlTiers(s.Tiers, preferenceSupport(nil)) {
		return DefaultPreferences(host, supported), errors.New("本地设置无效")
	}
	s.Tiers = preferenceTiers(s.Tiers, preferenceSupport(supported))
	return s.Limits(host.MemoryMB, host.CPUCount), nil
}

// PreferenceJSON produces a complete replacement payload for the caller's
// offline store. Never encode a disabled tier list as null (load fallback).
func (s Settings) PreferenceJSON() ([]byte, error) {
	if !validControlTiers(s.Tiers, preferenceSupport(nil)) || s.MaxJobs < 0 || s.MaxJobs > 16 ||
		s.CPUPercent != 0 && (s.CPUPercent < 10 || s.CPUPercent > 100) ||
		s.MemoryMB != 0 && s.MemoryMB < 512 || s.FolderGB < 0 || s.FolderGB > 100000 {
		return nil, errors.New("本地设置无效")
	}
	s.Tiers = append([]string{}, s.Tiers...)
	b, e := json.MarshalIndent(s, "", " ")
	if e != nil {
		return nil, e
	}
	return append(b, '\n'), nil
}

// SavePreferences applies the complete page submission to a detached copy.
// Only two optional switches inherit their old values. Connection changes
// have their own endpoint. On failure neither s nor its backing array changes.
func (s Settings) SavePreferences(body []byte, host HostFacts, supported []string) (Settings, error) {
	next := s
	next.Tiers = nil
	fields := next.preferenceFields()
	if !uiObject(body, fields) {
		return s, errors.New("设置参数无效")
	}
	delete(fields, "vm_web_sharing")
	delete(fields, "allow_task_sleep")
	if len(fields) != 0 || !validControlTiers(next.Tiers, preferenceSupport(supported)) {
		return s, errors.New("设置不完整或包含不可用的档位")
	}
	limits := next.Limits(host.MemoryMB, host.CPUCount)
	if next.FolderGB != limits.FolderGB {
		return s, errors.New("上限要填 1 到 100000 之间的整数")
	}
	if next.CPUPercent != limits.CPUPercent || next.MaxJobs != limits.MaxJobs || next.MemoryMB != limits.MemoryMB {
		return s, errors.New("资源上限超出范围")
	}
	return next, nil
}

// PreferenceStatus projects the current server observation against local
// preferences. A previous Effective list is never a substitute for a grant.
func (s Settings) PreferenceStatus(server Status, supported []string) Status {
	server.Paused = s.Paused
	server.Online = server.Online && server.Paired && !s.Disconnected
	server.Mine = preferenceTiers(s.Tiers, preferenceSupport(supported))
	server.Allowed = preferenceTiers(server.Allowed, preferenceSupport(nil))
	server.Effective = []string{}
	if server.Online && !s.Paused {
		server.Effective = preferenceTiers(server.Allowed, server.Mine)
	}
	return server
}

// SetConnection stages the station owner's local connection switch. The
// pairing survives both edges. A server confirmation must follow reconnect.
func (s Settings) SetConnection(disconnected bool, server Status, now time.Time) (Settings, Status, error) {
	if !server.Paired {
		return s, server, errors.New("还没有连接服务器")
	}
	s.Tiers = slices.Clone(s.Tiers)
	if s.Disconnected != disconnected {
		s.Disconnected = disconnected
		server.Online = false
		server.Since = now
		server.Problem = ""
		server.Allowed = []string{}
	}
	return s, s.PreferenceStatus(server, nil), nil
}

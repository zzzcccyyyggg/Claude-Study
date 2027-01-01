package workspace

import (
	"bytes"
	"errors"
	"os"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Count only explicitly supplied processors. A missing offline observation
// must not fall back to the CPU count or memory of the machine running ctl.
func offlineProcessors(text string) int {
	seen := map[int]bool{}
	for line := range strings.SplitSeq(text, "\n") {
		k, v, ok := strings.Cut(line, ":")
		if !ok || strings.TrimSpace(k) != "processor" {
			continue
		}
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil || n < 0 || seen[n] {
			return 0
		}
		seen[n] = true
	}
	return len(seen)
}

func (c *offlineControl) resize(rec Record, raw []byte) (Resources, error) {
	q := Resources{ID: rec.ID}
	if !decodeResourceUpdate(&q, raw) {
		return Resources{}, &SetupError{2, "参数校验", "资源参数不合法"}
	}
	cpus, err := offlineOptional(c.root, "proc", "cpuinfo", ManagedReadLimit)
	if err != nil {
		return Resources{}, &SetupError{3, "资源检查", "读不到整机的核数"}
	}
	mem, err := offlineOptional(c.root, "proc", "meminfo", ManagedReadLimit)
	if err != nil {
		return Resources{}, &SetupError{3, "资源检查", "读不到整机的内存"}
	}
	snapshot := InventorySnapshot{CPUCores: offlineProcessors(string(cpus)), MemInfo: string(mem), Limits: c.limits}
	capacity, _ := inventoryCapacity(snapshot, nil, 6768+1000*c.manager.PortGroup())
	if err := capacity.checkCreation(CreateRequest{CPUs: q.CPUs, MemoryMB: q.MemoryMB}); err != nil {
		return Resources{}, err
	}
	c.manager.limits.CPUs = *capacity.CPUCores
	c.manager.limits.MemoryMB = *capacity.MemTotalMB
	c.manager.limits.ReservedMB = *capacity.MemReserveMB
	if _, _, err = c.manager.resize(q, nil, false, ResizeUnits{}, true); err != nil {
		return Resources{}, err
	}
	// The in-memory copy above is private. Publish the files first and the
	// state last. A stopped installation without any unit files is valid.
	dir, err := offlineDir(c.root, "etc/systemd/system", false)
	if errors.Is(err, os.ErrNotExist) {
		if err := c.saveState(rec.ID); err != nil {
			return Resources{}, err
		}
		return q, nil
	}
	if err != nil {
		return Resources{}, &SetupError{6, "修改资源", "这一步失败"}
	}
	defer dir.Close()
	if err := c.commitResize(dir, q); err != nil {
		return Resources{}, err
	}
	return q, nil
}

type offlineUnitChange struct {
	name   string
	before offlineFile
	after  []byte
}

func (c *offlineControl) commitResize(dir *os.Root, q Resources) error {
	failed := &SetupError{6, "修改资源", "这一步失败"}
	var changes []offlineUnitChange
	for _, suffix := range []string{".service", ".slice", "-files.service"} {
		name := q.ID + suffix
		old, err := offlineRead(dir, name, ManagedReadLimit)
		if err != nil {
			return failed
		}
		if old.data == nil {
			continue
		}
		if !inventorySourceManaged(string(old.data)) {
			return &SetupError{6, "单元文件冲突", "已有同名文件不是本系统生成的，不覆盖"}
		}
		next, err := offlineQuotaText(old.data, suffix, q)
		if err != nil {
			return &SetupError{6, "修改资源", "单元文件的资源配置无效"}
		}
		if !bytes.Equal(old.data, next) {
			changes = append(changes, offlineUnitChange{name, old, next})
		}
	}
	var err error
	written := 0
	for _, change := range changes {
		if offlineReplace(dir, change.name, change.before, change.after) != nil {
			err = failed
			break
		}
		written++
	}
	if err == nil {
		err = c.saveState(q.ID)
	}
	if err != nil {
		for i := written - 1; i >= 0; i-- {
			change := changes[i]
			current := offlineFile{data: change.after, mode: change.before.mode}
			if offlineReplace(dir, change.name, current, change.before.data) != nil {
				err = &SetupError{6, "修改资源", "没有完成单元文件回滚，请核对离线目录"}
			}
		}
	}
	return err
}

// Only three deployed templates contain resource placeholders. Replace the
// exact assignments in their expected sections, preserving all other lines.
// Never install a template, add a missing unit, or run daemon-reload here.
func offlineQuotaText(raw []byte, suffix string, q Resources) ([]byte, error) {
	if !utf8.Valid(raw) || bytes.IndexByte(raw, 0) >= 0 {
		return nil, ErrInvalid
	}
	core, files := resourceQuotas(q.CPUs, q.MemoryMB)
	want := map[string]string{
		"CPUQuota":   strconv.Itoa(core.CPUPercent) + "%",
		"MemoryHigh": strconv.Itoa(core.MemoryHighMB) + "M",
		"MemoryMax":  strconv.Itoa(core.MemoryMaxMB) + "M",
		"TasksMax":   strconv.Itoa(core.TasksMax),
	}
	section := "[Service]"
	if suffix == ".slice" {
		section = "[Slice]"
	} else if suffix == "-files.service" {
		delete(want, "CPUQuota")
		delete(want, "MemoryHigh")
		want["MemoryMax"] = strconv.Itoa(files.MemoryMaxMB) + "M"
	}
	seen := map[string]bool{}
	active := false
	var result strings.Builder
	for line := range strings.SplitAfterSeq(string(raw), "\n") {
		body := strings.TrimRight(line, "\r\n")
		trimmed := strings.TrimSpace(body)
		if strings.HasPrefix(trimmed, "[") {
			active = trimmed == section
		}
		key, _, _ := strings.Cut(trimmed, "=")
		key = strings.TrimSpace(key)
		if value, ok := want[key]; ok && active {
			if seen[key] || !strings.HasPrefix(trimmed, key+"=") {
				return nil, ErrInvalid
			}
			seen[key] = true
			line = key + "=" + value + line[len(body):]
		}
		result.WriteString(line)
	}
	if len(seen) != len(want) || result.Len() > ManagedReadLimit {
		return nil, ErrInvalid
	}
	return []byte(result.String()), nil
}

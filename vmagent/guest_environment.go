package vmagent

import (
	"os"
	"sort"
	"strings"

	"wscompute/vmproto"
)

// Reconstruct the guest's logical /opt/tools tree from validated installed
// receipts. Never glob /opt or read an environment variable on the host.
func (d *DiskProjects) environmentPath() (string, error) {
	const system = "/usr/local/bin:/usr/bin:/bin"
	dir, _, err := copyParent(d.root, ".pc/offline-tools/x", false)
	if os.IsNotExist(err) {
		return system, nil
	}
	if err != nil {
		return "", err
	}
	defer dir.Close()
	receipts, err := readReceipts(dir)
	if err != nil {
		return "", err
	}
	bins := make([]string, 0, len(receipts.Tools)+1)
	for _, item := range receipts.Tools {
		bins = append(bins, "/opt/tools/"+toolDirName(item.ID)+"/bin")
	}
	sort.Strings(bins)
	return strings.Join(append(bins, system), ":"), nil
}

// environmentInput runs only after the fixed query grammar has been checked.
// Pass the result to the text worker on stdin. Values are never evaluated.
func (d *DiskProjects) environmentInput(q vmproto.ExecStart, setup vmproto.Setup) (workerInput, error) {
	path, err := d.environmentPath()
	if err != nil {
		return workerInput{}, &vmproto.Error{Code: "start", Msg: "工具链记录无效"}
	}
	lines, err := BuildRecoveredEnvironment(q, RecoveredEnvironmentOptions{Path: path, Lang: setup.Lang, Timezone: setup.TZ})
	if err != nil {
		return workerInput{}, &vmproto.Error{Code: "bad_request", Msg: "环境参数无效"}
	}
	mode := "text"
	if len(q.Argv) > 1 {
		values := make(map[string]string, len(lines))
		for _, line := range lines {
			key, value, _ := strings.Cut(line, "=")
			values[key] = value
		}
		lines = nil
		for _, name := range q.Argv[1:] {
			if v, ok := values[name]; ok {
				lines = append(lines, v)
			} else {
				mode = "text-missing"
			}
		}
	}
	var text strings.Builder
	for _, line := range lines {
		if len(line)+1 > (512<<10)-text.Len() {
			return workerInput{}, &vmproto.Error{Code: "bad_request", Msg: "环境查询输出超过上限"}
		}
		text.WriteString(line)
		text.WriteByte('\n')
	}
	return workerInput{mode: mode, input: strings.NewReader(text.String())}, nil
}

package main

import (
	"fmt"
	"path"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"wscompute/station"
)

// Keep terminal observations separate from the short, private reply offered
// to the chat. Archive tasks share the same transcript and opt-in history
// field. Old journals without observations retain their original rows.
type tableReceipt struct {
	TransferLimited bool                     `json:"transfer_limited,omitempty"`
	Progress        []tableProgress          `json:"progress"`
	CSV             *station.CSVOverview     `json:"csv,omitempty"`
	Stats           *station.CSVStats        `json:"stats,omitempty"`
	Query           *station.CSVQuery        `json:"query,omitempty"`
	Counts          *tableCounts             `json:"query_counts,omitempty"`
	Output          *station.OutputFile      `json:"output,omitempty"`
	Checksum        *station.ArchiveDigest   `json:"checksum,omitempty"`
	Unpacked        *station.UnpackedArchive `json:"unpacked,omitempty"`
}
type tableProgress struct {
	State   string `json:"state"`
	Step    string `json:"step,omitempty"`
	Message string `json:"message,omitempty"`
}

func tableTask(name string) bool {
	switch name {
	case "表格概览", "表格统计", "表格查询", "表格转Excel":
		return true
	}
	return false
}

func archiveTask(name string) bool {
	return name == "ZIP打包" || name == "ZIP解包" || name == "文件校验"
}

var archiveDigestPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// The original client uses JSON string quoting, then escapes every
// nonprintable code point, including nonbreaking spaces and format marks.
func tablePrintable(value any) string {
	var b strings.Builder
	for _, r := range pcOutputJSON(value) {
		if unicode.IsPrint(r) {
			b.WriteRune(r)
		} else if r <= 0xffff {
			fmt.Fprintf(&b, "\\u%04x", r)
		} else {
			hi, lo := utf16.EncodeRune(r)
			fmt.Fprintf(&b, "\\u%04x\\u%04x", hi, lo)
		}
	}
	return b.String()
}

var tableType = regexp.MustCompile(`^[A-Z][A-Z0-9_ (),]{0,31}$`)

func validTableSize(rows int64, cols int) bool {
	return rows >= 0 && rows <= 32<<20 && cols >= 1 && cols <= 64
}

func tableOverview(v *station.CSVOverview) (string, bool) {
	if v == nil || !validTableSize(v.Rows, len(v.Columns)) {
		return "", false
	}
	for _, c := range v.Columns {
		if utf8.RuneCountInString(c) > 128 {
			return "", false
		}
	}
	return fmt.Sprintf("数据行数：%d\n列名：%s", v.Rows, tablePrintable(v.Columns)), true
}

func tableStats(v *station.CSVStats) (string, bool) {
	if v == nil || !validTableSize(v.Rows, len(v.Columns)) {
		return "", false
	}
	var b strings.Builder
	fmt.Fprintf(&b, "数据行数：%d", v.Rows)
	for _, c := range v.Columns {
		if c.Name == "" || utf8.RuneCountInString(c.Name) > 128 || !tableType.MatchString(c.Type) || c.Distinct < 0 || c.Distinct > 32<<20 {
			return "", false
		}
		fmt.Fprintf(&b, "\n  %s（%s）：不同值约 %d", tablePrintable(c.Name), c.Type, c.Distinct)
		for i, p := range []*string{c.Nulls, c.Min, c.Max, c.Avg} {
			if p == nil {
				continue
			}
			if utf8.RuneCountInString(*p) > 64 {
				return "", false
			}
			cell := tablePrintable(*p)
			if i == 0 {
				fmt.Fprintf(&b, "，空值 %s%%", cell[1:len(cell)-1])
			} else {
				fmt.Fprintf(&b, "，%s %s", [...]string{"", "最小", "最大", "平均"}[i], cell)
			}
		}
	}
	return b.String(), true
}

func validTableQuery(q *station.CSVQuery) bool {
	if q == nil || q.Rows < 0 || len(q.Columns) < 1 || len(q.Columns) > 64 || q.Preview == nil || int64(len(q.Preview)) != min(q.Rows, 20) {
		return false
	}
	for _, c := range q.Columns {
		if c == "" || utf8.RuneCountInString(c) > 128 {
			return false
		}
	}
	for _, row := range q.Preview {
		if len(row) != len(q.Columns) {
			return false
		}
		for _, v := range row {
			if v != nil && utf8.RuneCountInString(*v) > 64 {
				return false
			}
		}
	}
	return true
}

// A wide preview can exceed the journal allowance after JSON escaping
// even for a small CSV. Only a live, valid and screened observation may
// discard the preview. Replay never repairs or rewrites an old receipt.
type tableCounts struct {
	Rows    int64 `json:"rows"`
	Columns int   `json:"columns"`
}

func (c *tableCounts) valid() bool {
	return c != nil && c.Rows > 0 && validTableSize(c.Rows, c.Columns)
}

func (c *tableCounts) text() string {
	return fmt.Sprintf("结果行数：%d\n列数：%d\n（预览过大，已省略。完整结果在上面的 CSV 里。）", c.Rows, c.Columns)
}

func limitTablePreview(q *station.CSVQuery, envelope any) (*station.CSVQuery, *tableCounts) {
	if q == nil {
		return nil, nil
	}
	raw := nativeJSON(envelope)
	if len(raw) <= station.InlineBytes || !validTableQuery(q) || restrictedJSON(raw) {
		return q, nil
	}
	return nil, &tableCounts{Rows: q.Rows, Columns: len(q.Columns)}
}

func (r *tableReceipt) limitPreview() {
	if r != nil && r.Counts == nil {
		r.Query, r.Counts = limitTablePreview(r.Query, r)
	}
}

func tableQuery(q *station.CSVQuery) (string, bool) {
	if !validTableQuery(q) {
		return "", false
	}
	var b strings.Builder
	fmt.Fprintf(&b, "结果行数：%d\n列名：%s", q.Rows, tablePrintable(q.Columns))
	for _, row := range q.Preview {
		b.WriteByte('\n')
		for _, v := range row {
			if v == nil {
				b.WriteString("  NULL")
				continue
			}
			b.WriteString("  " + tablePrintable(*v))
		}
	}
	if int64(len(q.Preview)) < q.Rows {
		fmt.Fprintf(&b, "\n（只显示前 %d 行，全部结果在上面的 CSV 里，需要时用 pc get 取回）", len(q.Preview))
	}
	return b.String(), true
}

func (r *tableReceipt) summary(j labTask) (string, bool) {
	done := j.State == "done"
	if (r.CSV != nil) != (done && j.Task == "表格概览") || (r.Stats != nil) != (done && j.Task == "表格统计") ||
		(r.Query != nil || r.Counts != nil) != (done && j.Task == "表格查询") ||
		r.Counts != nil && (r.Query != nil || !r.Counts.valid()) ||
		(r.Checksum != nil) != (done && j.Task == "文件校验") ||
		(r.Unpacked != nil) != (done && j.Task == "ZIP解包") ||
		(r.Output != nil) != (done && (j.Task == "表格查询" || j.Task == "表格转Excel" || j.Task == "ZIP打包")) {
		return "", false
	}
	if !done {
		return "", true
	}
	if d := r.Checksum; d != nil {
		if !archiveDigestPattern.MatchString(d.SHA256) || d.Bytes < 0 || d.Bytes > 4<<30 {
			return "", false
		}
		return fmt.Sprintf("SHA-256：%s\n大小：%d 字节", d.SHA256, d.Bytes), true
	}
	if u := r.Unpacked; u != nil {
		if u.Path != "成果/unpacked-"+j.ID || u.Files < 0 || u.Files > 2048 || u.Bytes < 0 || u.Bytes > 1<<30 {
			return "", false
		}
		return fmt.Sprintf("目录：%s\n文件：%d 个，%s", u.Path, u.Files, pcSize(float64(u.Bytes))), true
	}
	if r.CSV != nil {
		return tableOverview(r.CSV)
	}
	if r.Stats != nil {
		return tableStats(r.Stats)
	}
	f := r.Output
	// The CLI can describe a file larger than this lab can download.
	// The transfer itself still uses the local attachment limit.
	prefix, ext, ok := strings.Cut(nativeFixedOutput[j.Task], ".")
	if f == nil || !ok || f.Bytes <= 0 || f.Bytes >= 4<<30 || f.Path != "成果/"+prefix+"-"+j.ID+"."+ext {
		return "", false
	}
	out := fmt.Sprintf("%s：%s\n大小：%s", outputLabel(j.Task), f.Path, pcSize(float64(f.Bytes)))
	if r.Query != nil {
		preview, ok := tableQuery(r.Query)
		if !ok {
			return "", false
		}
		out += "\n" + preview
	} else if r.Counts != nil {
		out += "\n" + r.Counts.text()
	}
	return out, true
}

func (r *tableReceipt) stdout(j labTask) (string, bool) {
	if r == nil || !tableTask(j.Task) && !archiveTask(j.Task) || !validSlotJob(j.ID, j.Task, j.State) || len(r.Progress) == 0 ||
		r.Progress[len(r.Progress)-1].State != j.State {
		return "", false
	}
	// Archives have no preview. Keep their trace inside the standard
	// observation allowance, leaving room for station metadata and requests.
	limit := station.InlineBytes
	if archiveTask(j.Task) {
		limit = 32 << 10
	}
	if raw := nativeJSON(r); len(raw) > limit || restrictedJSON(raw) {
		return "", false
	}
	var lines []string
	for i, p := range r.Progress {
		line, ok := p.line(j)
		if !ok || i < len(r.Progress)-1 && !slotJobPending(p.State) {
			return "", false
		}
		if len(lines) == 0 || lines[len(lines)-1] != line {
			lines = append(lines, line)
		}
	}
	summary, ok := r.summary(j)
	if !ok {
		return "", false
	}
	if summary != "" {
		lines = append(lines, summary)
	}
	return strings.Join(lines, "\n"), true
}

func (p tableProgress) line(j labTask) (string, bool) {
	label := pcExecState(p.State)
	if label == "" || utf8.RuneCountInString(p.Step) > 120 || utf8.RuneCountInString(p.Message) > 300 ||
		pcVisible(p.Step) != p.Step || pcVisible(p.Message) != p.Message {
		return "", false
	}
	line := j.ID + "  " + j.Task + "  " + label
	if p.Step != "" {
		line += "  " + p.Step
	}
	if p.Message != "" {
		line += "  " + p.Message
	}
	return line, true
}

func terminalObservation(info station.JobInfo) tableReceipt {
	visible := func(s string, n int) string {
		r := []rune(pcVisible(s))
		return string(r[:min(len(r), n)])
	}
	return tableReceipt{CSV: info.CSV, Stats: info.Stats, Query: info.Query, Output: info.Output, Checksum: info.Checksum, Unpacked: info.Unpacked,
		Progress: []tableProgress{{State: info.State, Step: visible(info.Step, 120), Message: visible(info.Message, 300)}}}
}

func tableObservation(info station.JobInfo) *tableReceipt {
	if !tableTask(info.Task) && !archiveTask(info.Task) {
		return nil
	}
	r := terminalObservation(info)
	return &r
}

func (j labTask) tableFailure() bool {
	return j.Table != nil && (j.State == "failed" || j.State == "cancelled")
}

// One observation follows each run or wait request. Uploads and downloads
// only move bytes and must not introduce terminal status lines.
func (j labTask) tableOutput(out row, background bool) bool {
	r := j.Table
	if r == nil {
		return true
	}
	text, ok := r.stdout(j)
	if !ok || j.Deferred != nil || j.WaitInfo != nil || j.ReadyImage != nil {
		return false
	}
	n := 0
	for _, request := range j.Trace {
		if request == "run" || request == "wait" {
			n++
		}
	}
	if n != len(r.Progress) {
		return false
	}
	if r.TransferLimited {
		if background || !j.validLimitedTable() {
			return false
		}
	} else if background {
		if n != 1 || j.Text != "" || j.File != nil {
			return false
		}
	} else if j.State == "done" {
		var expected string
		switch {
		case r.Checksum != nil:
			m := checksumSummary.FindStringSubmatch(j.Text)
			if m == nil || !station.ValidSharedName(m[1]) {
				return false
			}
			expected = fmt.Sprintf("%s 共 %d 字节，SHA-256 为 %s", m[1], r.Checksum.Bytes, r.Checksum.SHA256)
		case r.Unpacked != nil:
			expected = fmt.Sprintf("解包完成，共 %d 个文件，%d 字节。", r.Unpacked.Files, r.Unpacked.Bytes)
		case r.CSV != nil:
			expected = fmt.Sprintf("表格共 %d 行，%d 列。", r.CSV.Rows, len(r.CSV.Columns))
		case r.Stats != nil:
			expected = fmt.Sprintf("统计完成，共 %d 行，%d 列。", r.Stats.Rows, len(r.Stats.Columns))
		case r.Output != nil:
			f := r.Output
			if j.File == nil || !validDeferredOutput(j.ID, j.Task, *f) || j.File.Name != path.Base(f.Path) || int64(len(j.File.Data)) != f.Bytes {
				return false
			}
			expected = fmt.Sprintf("%s已完成，生成 %d 字节的文件。", j.Task, f.Bytes)
		}
		if j.Text != expected || (j.File != nil) != (r.Output != nil) {
			return false
		}
	} else if !j.tableFailure() || j.Text != "" || j.File != nil {
		return false
	}
	if out != nil {
		out["stdout"], out["exit_code"] = text, 0
		switch {
		case r.TransferLimited:
			out["state"], out["reason"] = "done", "result-transfer-limit"
			out["path"], out["size"] = r.Output.Path, r.Output.Bytes
		case r.Checksum != nil:
			out["sha256"], out["size"] = r.Checksum.SHA256, r.Checksum.Bytes
		case r.Unpacked != nil:
			out["path"], out["files"], out["size"] = r.Unpacked.Path, r.Unpacked.Files, r.Unpacked.Bytes
		case j.Task == "ZIP打包" && r.Output != nil:
			out["path"], out["size"] = r.Output.Path, r.Output.Bytes
		}
		if !background && j.State != "done" {
			out["exit_code"] = 1
		}
	}
	return true
}

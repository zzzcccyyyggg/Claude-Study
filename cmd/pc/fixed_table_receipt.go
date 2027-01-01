package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"wscompute/station"
)

// tableSummary handles only the terminal table fields. The caller validates
// job identity and, for queries, the separate output file before this text.
func tableSummary(raw json.RawMessage, job station.JobInfo) (string, error) {
	if job.State != "done" || strings.HasPrefix(job.ID, "vm-") {
		return "", nil
	}
	switch job.Task {
	case "表格概览":
		return tableResult(raw, "csv", "表格概览", "表格行数或列名", job.CSV, tableOverviewText)
	case "表格统计":
		return tableResult(raw, "stats", "表格统计", "表格统计", job.Stats, tableStatsText)
	case "表格查询":
		return tableResult(raw, "query", "查询结果", "查询结果", job.Query, tableQueryText)
	}
	return "", nil
}

// Missing or null integers decode as zero, and a null element of []string
// decodes as "". Check those distinctions before accepting a wire receipt.
// Display of an already validated JobInfo only needs the typed checks.
func tableResult[T any](raw json.RawMessage, key, label, invalid string, value *T, render func(*T) (string, bool)) (string, error) {
	if raw != nil {
		// The caller already checks the JobInfo keys, including the exact
		// result name. Apply strict field checks to that object only.
		var envelope map[string]json.RawMessage
		if json.Unmarshal(raw, &envelope) != nil || !nativeObject(envelope[key]) {
			return "", errors.New("算力站没有返回" + label)
		}
		obj := envelope[key]
		var wire T
		if !tableWireFields(obj, key) || json.Unmarshal(obj, &wire) != nil || !reflect.DeepEqual(&wire, value) {
			return "", errors.New("算力站返回的" + invalid + "不正确")
		}
	}
	if value == nil {
		return "", errors.New("算力站没有返回" + label)
	}
	text, ok := render(value)
	if !ok {
		return "", errors.New("算力站返回的" + invalid + "不正确")
	}
	return text, nil
}

func tableWireFields(raw json.RawMessage, key string) bool {
	keys := []string{"rows", "columns"}
	if key == "query" {
		keys = append(keys, "preview")
	}
	fields, ok := exactPCFields(raw, keys...)
	if !ok || fields["rows"] == nil || string(fields["rows"]) == "null" {
		return false
	}
	var cols []json.RawMessage
	if json.Unmarshal(fields["columns"], &cols) != nil || len(cols) < 1 || len(cols) > 64 {
		return false
	}
	for _, col := range cols {
		if key == "stats" {
			f, ok := exactPCFields(col, "name", "type", "distinct", "nulls", "min", "max", "avg")
			if !ok || f["distinct"] == nil || string(f["distinct"]) == "null" {
				return false
			}
		} else if string(col) == "null" {
			return false
		}
	}
	return true
}

// Python's printable first JSON-quotes strings, then escapes all remaining
// nonprintable code points. Non-BMP escapes use a UTF-16 surrogate pair.
func tableQuoted(s string) string {
	var encoded, out strings.Builder
	enc := json.NewEncoder(&encoded)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s)
	for _, r := range strings.TrimSuffix(encoded.String(), "\n") {
		if unicode.IsPrint(r) {
			out.WriteRune(r)
		} else if r <= 0xffff {
			fmt.Fprintf(&out, "\\u%04x", r)
		} else {
			hi, lo := utf16.EncodeRune(r)
			fmt.Fprintf(&out, "\\u%04x\\u%04x", hi, lo)
		}
	}
	return out.String()
}

func tableStringOK(s string, limit int) bool {
	return utf8.ValidString(s) && utf8.RuneCountInString(s) <= limit
}

func tableHeader(cols []string, allowEmpty bool) (string, bool) {
	if len(cols) < 1 || len(cols) > 64 {
		return "", false
	}
	names := make([]string, len(cols))
	for i, col := range cols {
		if !allowEmpty && col == "" || !tableStringOK(col, 128) {
			return "", false
		}
		names[i] = tableQuoted(col)
	}
	return "[" + strings.Join(names, ", ") + "]", true
}

func tableOverviewText(v *station.CSVOverview) (string, bool) {
	header, ok := tableHeader(v.Columns, true)
	if !ok || v.Rows < 0 || v.Rows > 32<<20 {
		return "", false
	}
	return fmt.Sprintf("数据行数：%d\n列名：%s", v.Rows, header), true
}

var tableColumnType = regexp.MustCompile("^[A-Z][A-Z0-9_ (),]{0,31}$")

func tableStatsText(v *station.CSVStats) (string, bool) {
	if v.Rows < 0 || v.Rows > 32<<20 || len(v.Columns) < 1 || len(v.Columns) > 64 {
		return "", false
	}
	var out strings.Builder
	fmt.Fprintf(&out, "数据行数：%d", v.Rows)
	for _, col := range v.Columns {
		if col.Name == "" || !tableStringOK(col.Name, 128) || !tableColumnType.MatchString(col.Type) ||
			col.Distinct < 0 || col.Distinct > 32<<20 {
			return "", false
		}
		fmt.Fprintf(&out, "\n  %s（%s）：不同值约 %d", tableQuoted(col.Name), col.Type, col.Distinct)
		for i, p := range []*string{col.Nulls, col.Min, col.Max, col.Avg} {
			if p == nil {
				continue
			}
			if !tableStringOK(*p, 64) {
				return "", false
			}
			cell := tableQuoted(*p)
			if i == 0 {
				fmt.Fprintf(&out, "，空值 %s%%", cell[1:len(cell)-1])
			} else {
				fmt.Fprintf(&out, "，%s %s", [...]string{"", "最小", "最大", "平均"}[i], cell)
			}
		}
	}
	return out.String(), true
}

func tableQueryText(v *station.CSVQuery) (string, bool) {
	header, ok := tableHeader(v.Columns, false)
	if !ok || v.Rows < 0 || v.Preview == nil || int64(len(v.Preview)) != min(20, v.Rows) {
		return "", false
	}
	var out strings.Builder
	fmt.Fprintf(&out, "结果行数：%d\n列名：%s", v.Rows, header)
	for _, row := range v.Preview {
		if len(row) != len(v.Columns) {
			return "", false
		}
		out.WriteByte('\n')
		for _, cell := range row {
			switch {
			case cell == nil:
				out.WriteString("  NULL")
			case !tableStringOK(*cell, 64):
				return "", false
			default:
				out.WriteString("  ")
				out.WriteString(tableQuoted(*cell))
			}
		}
	}
	if int64(len(v.Preview)) < v.Rows {
		fmt.Fprintf(&out, "\n（只显示前 %d 行，全部结果在上面的 CSV 里，需要时用 pc get 取回）", len(v.Preview))
	}
	return out.String(), true
}

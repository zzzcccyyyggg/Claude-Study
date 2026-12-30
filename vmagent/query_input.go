package vmagent

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"io"
	"path"
	"slices"
	"strings"
	"unicode/utf8"
)

var errQuery = fileFailure("query", "当前离线查询支持选列、分组统计、等值连接和 LIMIT")

const (
	queryRows   = 100000
	queryFields = 1000000
)

type relation struct {
	columns []string
	rows    [][]string
}

func (r relation) field(name string) (int, error) {
	i := slices.IndexFunc(r.columns, func(s string) bool { return strings.EqualFold(s, name) })
	if i < 0 {
		return -1, errQuery
	}
	return i, nil
}
func (r *relation) add(row []string) error {
	n := len(r.rows) + 1
	if len(row) != len(r.columns) || n > queryRows || len(row)*n > queryFields {
		return errTooLarge
	}
	r.rows = append(r.rows, row)
	return nil
}
func (r relation) headerOK() bool {
	if len(r.columns) < 1 || len(r.columns) > 64 {
		return false
	}
	seen := map[string]bool{}
	for _, s := range r.columns {
		k := strings.ToUpper(s)
		if s == "" || utf8.RuneCountInString(s) > 128 || seen[k] || strings.ContainsRune(s, 0) {
			return false
		}
		seen[k] = true
	}
	return true
}
func (r *relation) readJSON(ctx context.Context, data []byte, array bool) error {
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	if array {
		t, e := d.Token()
		if e != nil || t != json.Delim('[') {
			return errTable
		}
	}
	for !array || d.More() {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		t, e := d.Token()
		if !array && e == io.EOF {
			break
		}
		if e != nil || t != json.Delim('{') {
			return errTable
		}
		vals := map[string]string{}
		for d.More() {
			k, e := d.Token()
			if e != nil {
				return errTable
			}
			name, ok := k.(string)
			if !ok || len(vals) >= 64 {
				return errTable
			}
			if _, exists := vals[name]; exists {
				return errTable
			}
			if len(r.rows) == 0 {
				r.columns = append(r.columns, name)
			}
			v, e := d.Token()
			if e != nil {
				return errTable
			}
			switch x := v.(type) {
			case nil:
				vals[name] = ""
			case string:
				vals[name] = x
			case bool:
				if x {
					vals[name] = "true"
				} else {
					vals[name] = "false"
				}
			case json.Number:
				vals[name] = x.String()
			default:
				return errTable
			}
		}
		t, e = d.Token()
		if e != nil || t != json.Delim('}') || len(r.columns) != len(vals) || len(r.rows) == 0 && !r.headerOK() {
			return errTable
		}
		row := make([]string, len(r.columns))
		for i, key := range r.columns {
			v, ok := vals[key]
			if !ok {
				return errTable
			}
			row[i] = v
		}
		if e = r.add(row); e != nil {
			return e
		}
	}
	if array {
		if t, e := d.Token(); e != nil || t != json.Delim(']') {
			return errTable
		}
		if _, e := d.Token(); e != io.EOF {
			return errTable
		}
	}
	if !r.headerOK() {
		return errTable
	}
	return nil
}
func (f *FolderService) loadTable(ctx context.Context, name string) (r relation, err error) {
	ext := strings.ToLower(path.Ext(name))
	if ext == ".parquet" {
		return r, fileFailure("unsupported", "离线查询未接入 Parquet 解码器")
	}
	in, st, e := f.input(name, 32<<20)
	if e != nil {
		return r, e
	}
	b, e := io.ReadAll(io.LimitReader(in, st.Size()+1))
	if check := checkedClose(in, st); check != nil {
		return r, check
	}
	if e != nil || int64(len(b)) != st.Size() {
		return r, errTable
	}
	return parseQueryTable(ctx, b, ext)
}
func parseQueryTable(ctx context.Context, b []byte, ext string) (r relation, err error) {
	if !utf8.Valid(b) || bytes.IndexByte(b, 0) >= 0 {
		return r, errTable
	}
	b = bytes.TrimPrefix(b, []byte("\xef\xbb\xbf"))
	switch ext {
	case ".json", ".jsonl", ".ndjson":
		// All three suffixes use the same records reader. Infer the
		// container from its first token, keeping the existing validation
		// of object fields, cardinality, trailing tokens and scalar values.
		b = bytes.TrimLeft(b, " \t\r\n")
		err = r.readJSON(ctx, b, len(b) > 0 && b[0] == '[')
		return r, err
	case ".csv":
	default:
		return r, errTable
	}
	reader := csv.NewReader(bytes.NewReader(b))
	var e error
	r.columns, e = reader.Read()
	if e != nil || !r.headerOK() {
		return r, errTable
	}
	for {
		if ctx.Err() != nil {
			return r, ctx.Err()
		}
		row, e := reader.Read()
		if e == io.EOF {
			return r, nil
		}
		if e != nil {
			return r, errTable
		}
		if e = r.add(row); e != nil {
			return r, e
		}
	}
}
func (r relation) join(ctx context.Context, b relation, key string) (out relation, err error) {
	left, e := r.field(key)
	if e != nil {
		return out, e
	}
	right, e := b.field(key)
	if e != nil {
		return out, e
	}
	out.columns = slices.Clone(r.columns)
	for j, v := range b.columns {
		if j != right {
			out.columns = append(out.columns, v)
		}
	}
	if !out.headerOK() {
		return out, errQuery
	}
	index := map[string][][]string{}
	for _, v := range b.rows {
		if v[right] != "" {
			index[v[right]] = append(index[v[right]], v)
		}
	}
	for _, v := range r.rows {
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		for _, match := range index[v[left]] {
			row := make([]string, 0, len(out.columns))
			row = append(row, v...)
			row = append(row, match[:right]...)
			row = append(row, match[right+1:]...)
			if e = out.add(row); e != nil {
				return out, e
			}
		}
	}
	return out, nil
}

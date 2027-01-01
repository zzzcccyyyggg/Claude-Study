package vmagent

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"io"
	"path"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

var errQuery = fileFailure("query", "当前离线查询支持选列、分组统计、等值连接和 LIMIT")

const (
	queryRows       = 100000
	queryFields     = 1000000
	queryInputBytes = 32 << 20
)

// Probe every declared input before choosing tables. A repeated position
// references the same file, but distinct names must pass independently.
// Only the selected sources are subsequently read and decoded.
func (f *FolderService) probeQueryInputs(ctx context.Context, inputs []string) error {
	for i, name := range inputs {
		if err := ctx.Err(); err != nil {
			return err
		}
		if slices.Contains(inputs[:i], name) {
			continue
		}
		fd, st, err := f.input(name, queryInputBytes)
		if err != nil {
			return err
		}
		if err = checkedClose(fd, st); err != nil {
			return err
		}
		if st.Size() <= 0 {
			return fileFailure("query", "查询输入文件不能为空")
		}
	}
	return ctx.Err()
}

func querySources(inputs []string, m []string) ([]string, error) {
	var names []string
	for i, raw := range m[2:4] {
		if i == 1 && raw == "" {
			break
		}
		n := 1
		if raw != "" {
			n, _ = strconv.Atoi(raw)
		}
		if n < 1 || n > len(inputs) {
			return nil, errQuery
		}
		names = append(names, inputs[n-1])
	}
	return names, nil
}

type relation struct {
	columns []string
	rows    [][]string
	// Blank CSV fields and JSON null keep their existing zero value.
	// Only JSON text equal to "" needs an extra flag, in row-major order.
	emptyText []bool
}

type queryCell struct {
	text  string
	valid bool
}

func (r relation) cell(i, j int) queryCell {
	text := r.rows[i][j]
	at := i*len(r.columns) + j
	return queryCell{text, text != "" || at < len(r.emptyText) && r.emptyText[at]}
}

// The same queryFields bound covers both the data and the optional flags.
func (r *relation) addCells(cells []queryCell) error {
	row := make([]string, len(cells))
	if err := r.add(row); err != nil {
		return err
	}
	for j, c := range cells {
		row[j] = c.text
		if c.valid && c.text == "" {
			at := (len(r.rows)-1)*len(row) + j
			r.emptyText = append(r.emptyText, make([]bool, at+1-len(r.emptyText))...)
			r.emptyText[at] = true
		}
	}
	return nil
}

func (r relation) field(name string) (int, error) {
	i := -1
	for pos, s := range r.columns {
		if !strings.EqualFold(s, name) {
			continue
		}
		// An unqualified name must have a unique source.
		if i >= 0 {
			return -1, errQuery
		}
		i = pos
	}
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
	if len(r.columns) > 64 {
		return false
	}
	for _, name := range r.columns {
		if utf8.RuneCountInString(name) > 128 {
			return false
		}
	}
	return queryResultNamesOK(r.columns)
}

// The validated query limits aliases to the SQL byte budget. Distinctness
// applies to full names, before clipping the receipt to 128 characters.
func queryResultNamesOK(names []string) bool {
	if len(names) < 1 || len(names) > 64 {
		return false
	}
	seen := map[string]bool{}
	for _, s := range names {
		k := strings.ToUpper(s)
		if s == "" || seen[k] || strings.ContainsRune(s, 0) {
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
		vals := map[string]queryCell{}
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
				vals[name] = queryCell{}
			case string:
				// A JSON escape can introduce NUL after the raw input check.
				// Such a value would produce a CSV our table reader rejects.
				if strings.IndexByte(x, 0) >= 0 {
					return errTable
				}
				vals[name] = queryCell{x, true}
			case bool:
				vals[name] = queryCell{strconv.FormatBool(x), true}
			case json.Number:
				vals[name] = queryCell{x.String(), true}
			default:
				return errTable
			}
		}
		t, e = d.Token()
		if e != nil || t != json.Delim('}') || len(r.columns) != len(vals) || len(r.rows) == 0 && !r.headerOK() {
			return errTable
		}
		row := make([]queryCell, len(r.columns))
		for i, key := range r.columns {
			v, ok := vals[key]
			if !ok {
				return errTable
			}
			row[i] = v
		}
		if e = r.addCells(row); e != nil {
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
	in, st, e := f.input(name, queryInputBytes)
	if e != nil {
		return r, e
	}
	// Keep the offline fallback responsive while reading a large table. The
	// helper retains the limit+1 growth check and checks cancellation at each
	// bounded read boundary.
	b, e := readContextLimited(ctx, in, queryInputBytes)
	check := checkedClose(in, st)
	// Cancellation is an intentional control result. Preserve it even if the
	// post-read file identity check reports a concurrent change while closing.
	if errors.Is(e, context.Canceled) || errors.Is(e, context.DeadlineExceeded) {
		return r, e
	}
	if check != nil {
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
	if !r.headerOK() || !b.headerOK() {
		return out, errQuery
	}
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
	// USING merges only the key. The remaining names may overlap, or
	// the intermediate row may be wider than the 64-column result.
	// Validate names at lookup and final projection, and keep charging
	// the complete intermediate width against queryFields in add.
	index := map[string][]int{}
	for i := range b.rows {
		if v := b.cell(i, right); v.valid {
			index[v.text] = append(index[v.text], i)
		}
	}
	row := make([]queryCell, len(out.columns))
	for i := range r.rows {
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		v := r.cell(i, left)
		if !v.valid {
			continue
		}
		for _, match := range index[v.text] {
			for j := range r.columns {
				row[j] = r.cell(i, j)
			}
			pos := len(r.columns)
			for j := range b.columns {
				if j != right {
					row[pos] = b.cell(match, j)
					pos++
				}
			}
			if e = out.addCells(row); e != nil {
				return out, e
			}
		}
	}
	return out, nil
}

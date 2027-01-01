package vmagent

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
	"wscompute/station"
)

// The CLI reads only compiled statements on stdin. Its init file is an empty
// private file. No SQL fragment, path, header or alias from an input is copied
// into a statement. In particular, a data value cannot become a CLI command.
const duckLimits = `SET threads=1;
SET memory_limit='256MB';
SET temp_directory='';
SET autoinstall_known_extensions=false;
SET autoload_known_extensions=false;
SET allowed_paths=[`
const duckLock = `];
SET enable_external_access=false;
SET lock_configuration=true;
`
const duckCSVOptions = `, header=true, delim=',', quote='"', escape='"', comment='', compression='none', parallel=false, sample_size=-1)`

func (w *taskDir) duck(ctx context.Context, script string) ([]byte, error) {
	out, diag, err := w.execute(ctx, "duckdb.exe", []string{"-batch", "-bail", "-json", "-init", "empty.sql", ":memory:"}, strings.NewReader(script), time.Minute)
	if err == errToolRun && bytes.Contains(diag, []byte("result limit exceeded")) {
		return nil, errTooLarge
	}
	return out, err
}

type duckInput struct {
	file, view string
	rows       int
}

func (w *taskDir) duckInput(ctx context.Context, name, logical string) (duckInput, error) {
	d := duckInput{rows: -1}
	ext := strings.ToLower(path.Ext(logical))
	if ext == ".parquet" {
		d.file = name + ".parquet"
		d.view = "read_parquet('" + d.file + "')"
		_, err := w.copyIn(ctx, logical, d.file, queryInputBytes)
		return d, err
	}
	b, err := w.readSmall(ctx, logical, queryInputBytes)
	if err != nil {
		return d, err
	}
	r, err := parseQueryTable(ctx, b, ext)
	if err != nil {
		return d, err
	}
	d.rows = len(r.rows)
	switch ext {
	case ".csv":
		d.file = name + ".csv"
		d.view = "read_csv('" + d.file + "'" + duckCSVOptions
	case ".json", ".ndjson", ".jsonl":
		d.file = name + ".json"
		d.view = "read_json('" + d.file + "', records='true', compression='none', maximum_object_size=33554432, sample_size=-1)"
	default:
		return d, errTable
	}
	return d, w.root.WriteFile(d.file, b, 0600)
}

var duckType = regexp.MustCompile(`^[A-Z][A-Z0-9_ (),]{0,31}$`)

// Use the validated input snapshot, including the actual CSV header. DuckDB
// assigns its own labels for repeated or missing names in this task.
func (f *FolderService) desktopStats(ctx context.Context, data []byte, rows int64, width int) (*station.CSVStats, error) {
	w, err := f.workspace()
	if err != nil {
		return nil, err
	}
	defer w.close()
	if err = w.root.WriteFile("empty.sql", nil, 0600); err != nil {
		return nil, err
	}
	if err = w.root.WriteFile("input.csv", data, 0600); err != nil {
		return nil, err
	}
	raw, err := w.duck(ctx, duckLimits+"'input.csv'"+duckLock+"CREATE TEMP VIEW t AS SELECT * FROM read_csv('input.csv'"+duckCSVOptions+`;
SELECT left(column_name,129) AS name, column_type AS type, count AS rows,
       CAST(null_percentage AS VARCHAR) AS nulls, approx_unique AS distinct,
       left(min,64) AS min, left(max,64) AS max, left(CAST(avg AS VARCHAR),64) AS avg
FROM (SUMMARIZE t) LIMIT 65;
`)
	if err != nil {
		return nil, err
	}
	var values []struct {
		station.CSVColumnStats
		Rows *int64 `json:"rows"`
	}
	if json.Unmarshal(raw, &values) != nil || len(values) != width {
		return nil, errTable
	}
	out := &station.CSVStats{Rows: rows}
	for _, v := range values {
		if v.Rows == nil || *v.Rows != rows || v.Name == "" || utf8.RuneCountInString(v.Name) > 128 || !duckType.MatchString(v.Type) || v.Distinct < 0 || v.Distinct > 32<<20 {
			return nil, errTable
		}
		for _, s := range []*string{v.Nulls, v.Min, v.Max, v.Avg} {
			if s != nil && utf8.RuneCountInString(*s) > 64 {
				return nil, errTable
			}
		}
		out.Columns = append(out.Columns, v.CSVColumnStats)
	}
	return out, nil
}

func (w *taskDir) duckSchema(ctx context.Context, inputs []duckInput) (string, []relation, error) {
	var paths, views, describe []string
	for i, d := range inputs {
		name := []string{"a", "b"}[i]
		if i == 0 || d.file != inputs[0].file {
			paths = append(paths, "'"+d.file+"'")
		}
		views = append(views, "CREATE TEMP VIEW "+name+" AS SELECT * FROM "+d.view+";\n")
		describe = append(describe, fmt.Sprintf("SELECT count(*) AS n, (SELECT list(column_name) FROM (SELECT column_name FROM (DESCRIBE %s) LIMIT 65)) AS cols FROM (SELECT 1 FROM %s LIMIT %d)", name, name, queryRows+1))
	}
	base := duckLimits + strings.Join(paths, ",")
	view := strings.Join(views, "")
	raw, err := w.duck(ctx, base+duckLock+view+strings.Join(describe, " UNION ALL ")+";\n")
	if err != nil {
		return "", nil, err
	}
	var schema []struct {
		N       int      `json:"n"`
		Columns []string `json:"cols"`
	}
	if json.Unmarshal(raw, &schema) != nil || len(schema) != len(inputs) {
		return "", nil, errTable
	}
	tables := make([]relation, len(inputs))
	for i, t := range schema {
		tables[i].columns = t.Columns
		if !tables[i].headerOK() || t.N < 0 || inputs[i].rows >= 0 && t.N != inputs[i].rows {
			return "", nil, errTable
		}
		if t.N > queryRows || t.N*len(t.Columns) > queryFields {
			return "", nil, errTooLarge
		}
	}
	return base + ",'output.csv'" + duckLock + view, tables, nil
}

func duckFields(prefix string, n int) []string {
	names := make([]string, n)
	for i := range names {
		names[i] = prefix + strconv.Itoa(i)
	}
	return names
}

// Resolve every identifier to an ordinal first. Only numeric ordinals,
// enumerated operations and a bounded integer limit enter the generated SQL.
const queryOutputBytes = 32 << 20

// The header is written by Go. Only its encoded byte count goes into the plan.
func queryHeader(names []string) ([]byte, error) {
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	if err := w.Write(names); err != nil {
		return nil, err
	}
	w.Flush()
	return buf.Bytes(), w.Error()
}

// Match the pinned COPY writer. Empty strings are quoted, NULL is not.
// A quote, comma, comment marker, CR or LF forces quoting of the entire value.
// The argument is an internal ordinal, never a string supplied by the user.
func duckCSVSize(i int) string {
	v := "v" + strconv.Itoa(i) + "::VARCHAR"
	return fmt.Sprintf(`CASE WHEN %[1]s IS NULL THEN 0
  WHEN %[1]s = '' OR regexp_matches(%[1]s, '[",#\r\n]') THEN strlen(replace(%[1]s, chr(34), chr(34)||chr(34))) + 2
  ELSE strlen(%[1]s) END`, v)
}

func duckPlan(ctx context.Context, tables []relation, m []string) (string, []string, error) {
	r := tables[0]
	fields := duckFields("l", len(r.columns))
	source := "a AS x(" + strings.Join(fields, ",") + ")"
	if len(tables) == 2 {
		b := tables[1]
		i, err := r.field(m[4])
		if err != nil {
			return "", nil, err
		}
		j, err := b.field(m[4])
		if err != nil {
			return "", nil, err
		}
		r, err = r.join(ctx, b, m[4])
		if err != nil {
			return "", nil, err
		}
		right := duckFields("r", len(b.columns))
		source += " JOIN b AS y(" + strings.Join(right, ",") + ") ON " + fields[i] + "=" + right[j]
		fields = append(fields, right[:j]...)
		fields = append(fields, right[j+1:]...)
	}
	cols, key, _, err := r.selections(m[1], m[5])
	if err != nil {
		return "", nil, err
	}
	names := make([]string, len(cols))
	items := make([]string, len(cols))
	sizes := make([]string, len(cols))
	for i, c := range cols {
		names[i] = c.name
		value := "*"
		if c.field >= 0 {
			value = fields[c.field]
		}
		switch c.op {
		case "":
		case "count", "sum", "avg", "min", "max":
			value = c.op + "(" + value + ")"
		default:
			return "", nil, errQuery
		}
		alias := "v" + strconv.Itoa(i)
		items[i] = value + " AS " + alias
		sizes[i] = duckCSVSize(i)
	}
	if !queryResultNamesOK(names) {
		return "", nil, errQuery
	}
	header, err := queryHeader(names)
	if err != nil {
		return "", nil, err
	}
	var sql strings.Builder
	if len(tables) == 2 {
		// Even a grouped or limited projection must not hide an excessive join.
		bound := min(queryRows, queryFields/len(fields))
		fmt.Fprintf(&sql, "CREATE TEMP TABLE j AS SELECT %s FROM %s LIMIT %d;\n", strings.Join(fields, ","), source, bound+1)
		fmt.Fprintf(&sql, "CREATE TEMP TABLE jlimit AS SELECT IF(count(*)>%d,error('result limit exceeded'),1) FROM j;\n", bound)
		source = "j"
	}
	fmt.Fprintf(&sql, "CREATE TEMP TABLE r AS SELECT %s FROM %s", strings.Join(items, ","), source)
	if key >= 0 {
		sql.WriteString(" GROUP BY " + fields[key])
	}
	if m[6] != "" {
		limit, err := strconv.Atoi(m[6])
		if err != nil || limit < 0 {
			return "", nil, errQuery
		}
		fmt.Fprintf(&sql, " LIMIT %d", min(limit, queryRows))
	}
	fmt.Fprintf(&sql, ";\nCREATE TEMP TABLE rlimit AS SELECT IF(count(*)>%d OR sum(%s+%d)>%d,error('result limit exceeded'),1) FROM r;\n", min(queryRows, queryFields/len(names)), strings.Join(sizes, "+"), len(names), queryOutputBytes-len(header))
	sql.WriteString(`COPY r TO 'output.csv' (HEADER false, DELIMITER ',');
SELECT count(*) AS n FROM r;
WITH s AS (SELECT left(COLUMNS(*)::VARCHAR,64) FROM r LIMIT 20) SELECT [*COLUMNS(*)] AS v FROM s;
`)
	return sql.String(), names, nil
}

func duckPreview(raw []byte, names []string) (*station.CSVQuery, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	var sizes []struct {
		N int64 `json:"n"`
	}
	if dec.Decode(&sizes) != nil || len(sizes) != 1 || sizes[0].N < 0 || sizes[0].N > queryRows || sizes[0].N*int64(len(names)) > queryFields {
		return nil, errTable
	}
	q := &station.CSVQuery{Rows: sizes[0].N, Columns: queryPreviewNames(names), Preview: [][]*string{}}
	var preview []struct {
		Values []*string `json:"v"`
	}
	if e := dec.Decode(&preview); e != nil && (e != io.EOF || q.Rows != 0) {
		return nil, errTable
	}
	if int64(len(preview)) != min(q.Rows, 20) || dec.Decode(new(any)) != io.EOF {
		return nil, errTable
	}
	for _, row := range preview {
		if len(row.Values) != len(names) {
			return nil, errTable
		}
		for _, v := range row.Values {
			if v != nil && (utf8.RuneCountInString(*v) > 64 || strings.IndexByte(*v, 0) >= 0) {
				return nil, errTable
			}
		}
		q.Preview = append(q.Preview, row.Values)
	}
	return q, nil
}

func (f *FolderService) desktopQuery(ctx context.Context, id string, files []string, m []string) (out station.TaskResult, err error) {
	if ctx.Err() != nil {
		return out, ctx.Err()
	}
	namesIn, err := querySources(files, m)
	if err != nil {
		return out, err
	}
	w, err := f.workspace()
	if err != nil {
		return out, err
	}
	defer w.close()
	if err = w.root.WriteFile("empty.sql", nil, 0600); err != nil {
		return out, err
	}
	var inputs []duckInput
	for i, logical := range namesIn {
		if i == 1 && logical == namesIn[0] {
			inputs = append(inputs, inputs[0])
			continue
		}
		d, err := w.duckInput(ctx, []string{"a", "b"}[i], logical)
		if err != nil {
			return out, err
		}
		inputs = append(inputs, d)
	}
	base, tables, err := w.duckSchema(ctx, inputs)
	if err != nil {
		return out, err
	}
	sql, names, err := duckPlan(ctx, tables, m)
	if err != nil {
		return out, err
	}
	raw, err := w.duck(ctx, base+sql)
	if err != nil {
		return out, err
	}
	preview, err := duckPreview(raw, names)
	if err != nil {
		return out, err
	}
	src, st, err := openCopySource(w.root, "output.csv")
	if err != nil {
		return out, err
	}
	defer src.Close()
	header, err := queryHeader(names)
	if err != nil {
		return out, err
	}
	if st.Size() > int64(queryOutputBytes-len(header)) {
		return out, errTooLarge
	}
	if (st.Size() == 0) != (preview.Rows == 0) {
		return out, errTable
	}
	out, err = f.stageResult(ctx, "成果/query-"+id+".csv", queryOutputBytes, func(dst io.Writer) error {
		if _, e := dst.Write(header); e != nil {
			return e
		}
		_, e := io.CopyN(dst, src, st.Size())
		return e
	})
	if err == nil {
		out.Query = preview
	}
	return out, err
}

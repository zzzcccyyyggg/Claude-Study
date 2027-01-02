package vmagent

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"encoding/csv"
	"encoding/xml"
	"fmt"
	"hash/maphash"
	"io"
	"math"
	"math/big"
	"math/bits"
	"os"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
	"wscompute/station"
)

// checkTableInputs runs under the queue lock, after TaskRequest.Validate.
// Only inspect metadata below the existing folder root. Never take the file
// lane here: a publishing worker can already hold it while waiting for the
// queue lock. The worker reopens and verifies each input when it actually runs.
func (f *FolderService) checkTableInputs(q station.TaskRequest) error {
	inputs := q.Args
	var invalid error
	switch q.Task {
	case "表格概览", "表格统计", "表格转Excel":
		invalid = fileFailure("badcsv", "表格任务只接受带表头的 UTF-8 逗号分隔 CSV，文件不能为空且不能超过 32 MiB")
	case "表格查询":
		inputs = inputs[:len(inputs)-1] // the last argument is the query
		invalid = fileFailure("badtable", "查询接受 1 至 8 份 CSV、Parquet 或 JSON 文件，每份须在 32 MiB 以内且不能为空")
	default:
		return nil
	}
	for _, name := range inputs {
		dir, leaf, err := f.parent(name, false)
		var info os.FileInfo
		if err == nil {
			info, err = dir.Lstat(leaf)
			dir.Close()
		}
		if os.IsNotExist(err) {
			return fileFailure("notfound", "没有这个文件或文件夹")
		}
		if err != nil {
			return err
		}
		if !info.IsDir() && !info.Mode().IsRegular() {
			return errFolderSpecial
		}
		if info.IsDir() || info.Size() <= 0 || info.Size() > queryInputBytes {
			return invalid
		}
	}
	return nil
}

func (f *FolderService) table(ctx context.Context, id string, q station.TaskRequest) (out station.TaskResult, err error) {
	in, st, err := f.input(q.Args[0], queryInputBytes)
	if err != nil {
		return out, err
	}
	data, e := readContextLimited(ctx, in, queryInputBytes)
	if ce := checkedClose(in, st); ce != nil {
		return out, ce
	}
	if ce := ctx.Err(); ce != nil {
		return out, ce
	}
	if e != nil || int64(len(data)) != st.Size() || !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return out, errTable
	}
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	r := csv.NewReader(bytes.NewReader(data))
	cols, e := r.Read()
	if e != nil || len(cols) == 0 || len(cols) > 64 {
		return out, errTable
	}
	used := map[string]bool{}
	for i, name := range cols {
		if utf8.RuneCountInString(name) > 128 {
			return out, errTable
		}
		// Overview reads the first record as data. It retains repeated
		// names and rejects a missing name instead of inventing one.
		if q.Task == "表格概览" {
			if name == "" {
				return out, errTable
			}
			continue
		}
		if name == "" {
			name = "column" + strconv.Itoa(i)
		}
		key := name
		for k := 1; used[strings.ToLower(key)]; k++ {
			key = fmt.Sprintf("%s_%d", name, k)
		}
		if utf8.RuneCountInString(key) > 128 {
			return out, errTable
		}
		used[strings.ToLower(key)] = true
		cols[i] = key
	}
	r.ReuseRecord = true
	excel := q.Task == "表格转Excel"
	var numeric []bool
	body := data[r.InputOffset():]
	if excel {
		numeric = make([]bool, len(cols))
		for i := range numeric {
			numeric[i] = true
		}
	}
	stats := make([]column, len(cols))
	rows := int64(0)
	for {
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		record, e := r.Read()
		if e == io.EOF {
			break
		}
		if e != nil {
			return out, errTable
		}
		rows++
		if excel {
			if rows >= sheetRows {
				return out, errTooLarge
			}
			for i, v := range record {
				if utf8.RuneCountInString(v) > sheetTextLimit {
					return out, errTooLarge
				}
				if numeric[i] && v != "" && !inferSheetNumber(v) {
					numeric[i] = false
				}
			}
		} else if q.Task == "表格统计" && f.tools == nil {
			for i, v := range record {
				stats[i].add(v)
			}
		}
	}
	if q.Task == "表格概览" {
		out.CSV = &station.CSVOverview{Rows: rows, Columns: cols}
		return out, nil
	}
	if excel {
		// The type decision needs every record. Re-read the same snapshot,
		// not the mutable source path, without retaining all decoded rows.
		records := csv.NewReader(bytes.NewReader(body))
		records.FieldsPerRecord = len(cols)
		records.ReuseRecord = true
		return f.stageResult(ctx, "成果/sheet-"+id+".xlsx", archiveLimit, func(w io.Writer) error {
			return writeSheet(ctx, w, cols, records, numeric)
		})
	}
	if f.tools != nil && q.Task == "表格统计" {
		out.Stats, err = f.desktopStats(ctx, data, rows, len(cols))
		return out, err
	}
	out.Stats = &station.CSVStats{Rows: rows}
	for i, col := range stats {
		out.Stats.Columns = append(out.Stats.Columns, col.summary(cols[i], rows))
	}
	return out, nil
}

// Exact small-cardinality sets transition to a bounded 1024-register
// estimator. This is an independent approximation of the DuckDB summary.
type cardinality struct {
	seed   maphash.Seed
	keys   map[uint64]struct{}
	regs   [1024]uint8
	approx bool
}

func (c *cardinality) update(h uint64) {
	idx := h >> 54
	c.regs[idx] = max(c.regs[idx], uint8(bits.LeadingZeros64(h<<10|512)+1))
}
func (c *cardinality) add(s string) {
	if c.seed == (maphash.Seed{}) {
		c.seed = maphash.MakeSeed()
		c.keys = make(map[uint64]struct{})
	}
	h := maphash.String(c.seed, s)
	if c.approx {
		c.update(h)
		return
	}
	c.keys[h] = struct{}{}
	if len(c.keys) > 4096 {
		for k := range c.keys {
			c.update(k)
		}
		c.keys = nil
		c.approx = true
	}
}
func (c *cardinality) count(n int64) int64 {
	if !c.approx {
		return int64(len(c.keys))
	}
	sum := 0.0
	for _, v := range c.regs {
		sum += math.Ldexp(1, -int(v))
	}
	return min(n, int64(math.Round(0.7213/(1+1.079/1024)*1024*1024/sum)))
}

type column struct {
	card           cardinality
	n              int64
	typ            string
	lo, hi         string
	daySum         int64
	min, max, sum  float64
	intMin, intMax int64
	intSum         big.Int
}

func (c *column) add(s string) {
	if s == "" {
		return
	}
	if c.n == 0 || s < c.lo {
		c.lo = s
	}
	if c.n == 0 || s > c.hi {
		c.hi = s
	}
	c.card.add(s)
	c.n++
	if c.typ == "VARCHAR" || c.addDateOrBool(s) {
		return
	}
	value, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) {
		c.typ = "VARCHAR"
		return
	}
	if c.typ == "" {
		c.typ = "BIGINT"
	}
	if c.typ == "BIGINT" {
		if n, err := strconv.ParseInt(s, 10, 64); err != nil {
			c.typ = "DOUBLE"
		} else {
			if c.n == 1 || n < c.intMin {
				c.intMin = n
			}
			if c.n == 1 || n > c.intMax {
				c.intMax = n
			}
			c.intSum.Add(&c.intSum, big.NewInt(n))
		}
	}
	if c.n == 1 || value < c.min {
		c.min = value
	}
	if c.n == 1 || value > c.max {
		c.max = value
	}
	c.sum += value
}
func smallValue(s string) *string {
	if len(s) > 64 {
		var i int
		for k := range s {
			if i == 64 {
				s = s[:k]
				break
			}
			i++
		}
	}
	return &s
}
func numValue(x float64) *string { return smallValue(strconv.FormatFloat(x, 'g', -1, 64)) }
func (c *column) summary(name string, rows int64) station.CSVColumnStats {
	col := station.CSVColumnStats{Name: name, Type: c.typ, Distinct: c.card.count(c.n)}
	if rows > 0 {
		col.Nulls = smallValue(fmt.Sprintf("%.2f", 100*float64(rows-c.n)/float64(rows)))
	}
	switch c.typ {
	case "":
		col.Type = "VARCHAR"
	case "VARCHAR", "DATE", "BOOLEAN":
		col.Min = smallValue(c.lo)
		col.Max = smallValue(c.hi)
		if c.typ == "DATE" {
			col.Avg = smallValue(c.meanDate())
		}
	case "BIGINT":
		col.Min = smallValue(strconv.FormatInt(c.intMin, 10))
		col.Max = smallValue(strconv.FormatInt(c.intMax, 10))
		avg, _ := new(big.Rat).SetFrac(&c.intSum, big.NewInt(c.n)).Float64()
		col.Avg = numValue(avg)
	default:
		col.Min = numValue(c.min)
		col.Max = numValue(c.max)
		col.Avg = numValue(c.sum / float64(c.n))
	}
	return col
}

const (
	sheetRows      = 1 << 20 // includes the header
	sheetTextLimit = 32767
)

// Check the emitted lexical form separately from the column type. Only
// bounded decimal literals may enter <v> without XML escaping.
var sheetNumber = regexp.MustCompile(`^-?[0-9]{1,300}(\.[0-9]{1,300})?([eE][-+]?[0-9]{1,3})?$`)

// The offline reader has no DESCRIBE stage. Preserve identifiers with
// leading zeroes and unknown or non-finite forms as text for the whole column.
func inferSheetNumber(v string) bool {
	s := strings.TrimPrefix(v, "-")
	if len(s) > 1 && s[0] == '0' && s[1] >= '0' && s[1] <= '9' {
		return false
	}
	if !sheetNumber.MatchString(v) {
		return false
	}
	n, err := strconv.ParseFloat(v, 64)
	return err == nil && !math.IsInf(n, 0) && !math.IsNaN(n)
}

func writeSheet(ctx context.Context, w io.Writer, cols []string, r *csv.Reader, numeric []bool) error {
	z := zip.NewWriter(w)
	const relns = "http://schemas.openxmlformats.org/officeDocument/2006/relationships"
	const ns = "http://schemas.openxmlformats.org/spreadsheetml/2006/main"
	const head = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`
	const rel = `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="` + relns
	for _, v := range [][2]string{
		{"[Content_Types].xml", `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/><Override PartName="/xl/worksheets/sheet1.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/></Types>`},
		{"_rels/.rels", rel + `/officeDocument" Target="xl/workbook.xml"/></Relationships>`},
		{"xl/workbook.xml", `<workbook xmlns="` + ns + `" xmlns:r="` + relns + `"><sheets><sheet name="Sheet1" sheetId="1" r:id="rId1"/></sheets></workbook>`},
		{"xl/_rels/workbook.xml.rels", rel + `/worksheet" Target="worksheets/sheet1.xml"/></Relationships>`},
	} {
		dst, e := z.Create(v[0])
		if e != nil {
			return e
		}
		if _, e = io.WriteString(dst, head+v[1]); e != nil {
			return e
		}
	}
	sheet, e := z.Create("xl/worksheets/sheet1.xml")
	if e != nil {
		return e
	}
	b := bufio.NewWriterSize(sheet, 64<<10)
	b.WriteString(head + `<worksheet xmlns="` + ns + `"><sheetData>`)
	// Inline strings ensure text beginning with '=' is never a formula.
	for row := 1; ; row++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if row > sheetRows {
			return errTooLarge
		}
		fmt.Fprintf(b, `<row r="%d">`, row)
		for i, val := range cols {
			if val == "" {
				continue
			}
			if utf8.RuneCountInString(val) > sheetTextLimit {
				return errTooLarge
			}
			ref := string(rune('A' + i%26))
			if i >= 26 {
				ref = string(rune('A'+i/26-1)) + ref
			}
			if row > 1 && numeric[i] && sheetNumber.MatchString(val) {
				fmt.Fprintf(b, `<c r="%s%d"><v>%s</v></c>`, ref, row, val)
				continue
			}
			fmt.Fprintf(b, `<c r="%s%d" t="inlineStr"><is><t xml:space="preserve">`, ref, row)
			if e = xml.EscapeText(b, []byte(val)); e != nil {
				return e
			}
			b.WriteString("</t></is></c>")
		}
		b.WriteString("</row>")
		cols, e = r.Read()
		if e == io.EOF {
			break
		}
		if e != nil {
			return errTable
		}
	}
	b.WriteString("</sheetData></worksheet>")
	if e = b.Flush(); e != nil {
		return e
	}
	return z.Close()
}

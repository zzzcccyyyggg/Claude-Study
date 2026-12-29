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
	"math/bits"
	"strconv"
	"strings"
	"unicode/utf8"
	"wscompute/station"
)

func (f *FolderService) table(ctx context.Context, id string, q station.TaskRequest) (out station.TaskResult, err error) {
	in, st, err := f.input(q.Args[0], 32<<20)
	if err != nil {
		return out, err
	}
	data, e := io.ReadAll(io.LimitReader(in, (32<<20)+1))
	if ce := checkedClose(in, st); ce != nil {
		return out, ce
	}
	if e != nil || int64(len(data)) != st.Size() || !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return out, errTable
	}
	r := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))))
	cols, e := r.Read()
	if e != nil || len(cols) == 0 || len(cols) > 64 {
		return out, errTable
	}
	used := map[string]bool{}
	for i, name := range cols {
		if utf8.RuneCountInString(name) > 128 {
			return out, errTable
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
	if q.Task == "表格转Excel" {
		return f.stageResult(ctx, "成果/sheet-"+id+".xlsx", archiveLimit, func(w io.Writer) error { return writeSheet(ctx, w, cols, r) })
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
		if q.Task == "表格统计" {
			for i, v := range record {
				stats[i].add(v)
			}
		}
	}
	if q.Task == "表格概览" {
		out.CSV = &station.CSVOverview{Rows: rows, Columns: cols}
		return out, nil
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
	card          cardinality
	n             int64
	typ           string
	lo, hi        string
	min, max, sum float64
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
	if c.typ == "VARCHAR" {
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
	if _, err := strconv.ParseInt(s, 10, 64); err != nil {
		c.typ = "DOUBLE"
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
	case "VARCHAR":
		col.Min = smallValue(c.lo)
		col.Max = smallValue(c.hi)
	default:
		col.Min = numValue(c.min)
		col.Max = numValue(c.max)
		col.Avg = numValue(c.sum / float64(c.n))
	}
	return col
}

func writeSheet(ctx context.Context, w io.Writer, cols []string, r *csv.Reader) error {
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
		if row > 1048576 {
			return errTooLarge
		}
		fmt.Fprintf(b, `<row r="%d">`, row)
		for i, val := range cols {
			if utf8.RuneCountInString(val) > 32767 {
				return errTooLarge
			}
			ref := string(rune('A' + i%26))
			if i >= 26 {
				ref = string(rune('A'+i/26-1)) + ref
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

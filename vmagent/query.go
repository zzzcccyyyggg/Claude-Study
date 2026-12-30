package vmagent

import (
	"context"
	"encoding/csv"
	"io"
	"math"
	"math/big"
	"regexp"
	"strconv"
	"strings"
	"wscompute/station"
)

// Both backends use this grammar. Only declared inputs may be selected.
// The optional desktop backend never passes the input statement to a tool.
const qName = `[\pL_][\pL\pN_]*`

var selectRE = regexp.MustCompile(`(?is)^\s*select\s+([^;]+?)\s+from\s+表([1-8]?)(?:\s+(?:inner\s+)?join\s+表([1-8])\s+using\s*\(\s*(` + qName + `)\s*\))?(?:\s+group\s+by\s+(` + qName + `|[1-9][0-9]?))?(?:\s+limit\s+([0-9]{1,9}))?\s*;?\s*$`)
var itemRE = regexp.MustCompile(`(?i)^(?:(count|sum|avg|min|max)\s*\(\s*(\*|` + qName + `)\s*\)|(` + qName + `))(?:\s+as\s+(` + qName + `))?$`)

type selection struct {
	field    int
	op, name string
}

func (r relation) selections(list, group string) ([]selection, int, bool, error) {
	cols := []selection{}
	aggregated := false
	if strings.TrimSpace(list) == "*" {
		for i, s := range r.columns {
			cols = append(cols, selection{i, "", s})
		}
	} else {
		for _, s := range strings.Split(list, ",") {
			m := itemRE.FindStringSubmatch(strings.TrimSpace(s))
			if m == nil || len(cols) >= 64 {
				return nil, 0, false, errQuery
			}
			op, field, name := strings.ToLower(m[1]), m[2], m[4]
			if op == "" {
				field = m[3]
			} else {
				aggregated = true
			}
			i := -1
			if field == "*" {
				if op != "count" {
					return nil, 0, false, errQuery
				}
			} else {
				var e error
				i, e = r.field(field)
				if e != nil {
					return nil, 0, false, e
				}
				field = r.columns[i]
			}
			if name == "" {
				name = field
				if op != "" {
					name = op + "(" + field + ")"
				}
			}
			cols = append(cols, selection{i, op, name})
		}
	}
	key := -1
	if group != "" {
		if pos, e := strconv.Atoi(group); e == nil {
			if pos < 1 || pos > len(cols) || cols[pos-1].op != "" {
				return nil, 0, false, errQuery
			}
			key = cols[pos-1].field
		} else {
			var e error
			key, e = r.field(group)
			if e != nil {
				return nil, 0, false, e
			}
		}
		aggregated = true
	}
	for _, c := range cols {
		if aggregated && c.op == "" && c.field != key {
			return nil, 0, false, errQuery
		}
	}
	return cols, key, aggregated, nil
}

type subtotal struct {
	n             int
	sum, min, max float64
	intSum        *big.Int
}

func (a *subtotal) add(v string, op string) error {
	if v == "" {
		return nil
	}
	a.n++
	if op == "count" {
		return nil
	}
	n, e := strconv.ParseFloat(v, 64)
	if e != nil || math.IsNaN(n) || math.IsInf(n, 0) {
		return errQuery
	}
	// Keep the running float total for mixed or fractional groups. Only
	// all-integer SUM uses the exact total, which can exceed int64.
	if op == "sum" && (a.n == 1 || a.intSum != nil) {
		vInt, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			a.intSum = nil
		} else if a.n == 1 {
			a.intSum = big.NewInt(vInt)
		} else {
			a.intSum.Add(a.intSum, big.NewInt(vInt))
		}
	}
	a.sum += n
	if a.n == 1 || n < a.min {
		a.min = n
	}
	if a.n == 1 || n > a.max {
		a.max = n
	}
	return nil
}
func (a subtotal) value(op string) string {
	if op == "count" {
		return strconv.Itoa(a.n)
	}
	if a.n == 0 {
		return ""
	}
	var v float64
	switch op {
	case "sum":
		if a.intSum != nil {
			return a.intSum.String()
		}
		v = a.sum
	case "avg":
		v = a.sum / float64(a.n)
	case "min":
		v = a.min
	case "max":
		v = a.max
	}
	return strconv.FormatFloat(v, 'f', -1, 64)
}
func (r relation) project(ctx context.Context, list, group string, limit int) (out relation, err error) {
	cols, key, agg, e := r.selections(list, group)
	if e != nil {
		return out, e
	}
	for _, c := range cols {
		out.columns = append(out.columns, c.name)
	}
	if !out.headerOK() {
		return out, errQuery
	}
	if limit == 0 {
		return out, nil
	}
	if !agg {
		for _, row := range r.rows[:min(limit, len(r.rows))] {
			if ctx.Err() != nil {
				return out, ctx.Err()
			}
			next := make([]string, len(cols))
			for i, c := range cols {
				next[i] = row[c.field]
			}
			if e = out.add(next); e != nil {
				return out, e
			}
		}
		return out, nil
	}
	totals := map[string][]subtotal{}
	order := []string{}
	if key < 0 {
		totals[""] = make([]subtotal, len(cols))
		order = append(order, "")
	}
	for _, row := range r.rows {
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		k := ""
		if key >= 0 {
			k = row[key]
		}
		sums, found := totals[k]
		if !found {
			if len(order) >= limit {
				continue
			}
			if (len(order)+1)*len(cols) > queryFields {
				return out, errTooLarge
			}
			sums = make([]subtotal, len(cols))
			totals[k] = sums
			order = append(order, k)
		}
		for i, c := range cols {
			if c.op == "" {
				continue
			}
			v := "1"
			if c.field >= 0 {
				v = row[c.field]
			}
			if e = sums[i].add(v, c.op); e != nil {
				return out, e
			}
		}
	}
	for _, k := range order {
		row := make([]string, len(cols))
		for i, c := range cols {
			if c.op == "" {
				row[i] = k
			} else {
				row[i] = totals[k][i].value(c.op)
			}
		}
		if e = out.add(row); e != nil {
			return out, e
		}
	}
	return out, nil
}
func (f *FolderService) query(ctx context.Context, id string, args []string) (out station.TaskResult, err error) {
	if len(args) < 2 {
		return out, errQuery
	}
	m := selectRE.FindStringSubmatch(args[len(args)-1])
	if m == nil {
		return out, errQuery
	}
	if f.tools != nil {
		if (station.TaskRequest{Task: "表格查询", Args: args}).Validate() != nil {
			return out, errQuery
		}
		return f.desktopQuery(ctx, id, args[:len(args)-1], m)
	}
	inputs := args[:len(args)-1]
	load := func(idx string) (relation, error) {
		n := 1
		if idx != "" {
			n, _ = strconv.Atoi(idx)
		}
		if n < 1 || n > len(inputs) {
			return relation{}, errQuery
		}
		return f.loadTable(ctx, inputs[n-1])
	}
	r, e := load(m[2])
	if e != nil {
		return out, e
	}
	if m[3] != "" {
		other, e := load(m[3])
		if e != nil {
			return out, e
		}
		r, e = r.join(ctx, other, m[4])
		if e != nil {
			return out, e
		}
	}
	limit := queryRows
	if m[6] != "" {
		limit, _ = strconv.Atoi(m[6])
	}
	result, e := r.project(ctx, m[1], m[5], limit)
	if e != nil {
		return out, e
	}
	preview := &station.CSVQuery{Rows: int64(len(result.rows)), Columns: result.columns, Preview: [][]*string{}}
	for _, row := range result.rows[:min(20, len(result.rows))] {
		values := make([]*string, len(row))
		for i, s := range row {
			if s != "" {
				values[i] = smallValue(s)
			}
		}
		preview.Preview = append(preview.Preview, values)
	}
	out, e = f.stageResult(ctx, "成果/query-"+id+".csv", 32<<20, func(w io.Writer) error {
		z := csv.NewWriter(w)
		if err := z.Write(result.columns); err != nil {
			return err
		}
		return z.WriteAll(result.rows)
	})
	if e == nil {
		out.Query = preview
	}
	return out, e
}

package vmagent

import (
	"context"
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

// Each subtotal belongs to one operator in one group. Keep a floating
// result from the first row in case a later value requires mixed arithmetic.
type subtotal struct {
	n        int
	mixed    bool
	floating float64
	extreme  int64 // exact integer, or winning row index for a text extremum
	intSum   *big.Int
}

func (a *subtotal) add(v string, op string) error {
	// project omits NULL. An explicit empty string counts, but cannot
	// enter a numeric aggregate.
	a.n++
	if op == "count" {
		return nil
	}
	n, e := strconv.ParseFloat(v, 64)
	if e != nil || math.IsNaN(n) || math.IsInf(n, 0) {
		return errQuery
	}
	var integer int64
	if !a.mixed {
		integer, e = strconv.ParseInt(v, 10, 64)
		if e != nil {
			a.mixed = true
			a.intSum = nil
		}
	}
	switch op {
	case "min":
		if a.n == 1 || n < a.floating {
			a.floating = n
		}
		if !a.mixed && (a.n == 1 || integer < a.extreme) {
			a.extreme = integer
		}
	case "max":
		if a.n == 1 || n > a.floating {
			a.floating = n
		}
		if !a.mixed && (a.n == 1 || integer > a.extreme) {
			a.extreme = integer
		}
	case "sum", "avg":
		a.floating += n
		if !a.mixed {
			if a.intSum == nil {
				a.intSum = big.NewInt(integer)
			} else {
				a.intSum.Add(a.intSum, big.NewInt(integer))
			}
		}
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
	v := a.floating
	switch op {
	case "sum":
		if a.intSum != nil {
			return a.intSum.String()
		}
	case "avg":
		if a.intSum != nil {
			// As in table statistics, round once, after division. The sum
			// itself can exceed int64 or include cancelling opposite signs.
			v, _ = new(big.Rat).SetFrac(a.intSum, big.NewInt(int64(a.n))).Float64()
		} else {
			v /= float64(a.n)
		}
	case "min", "max":
		if !a.mixed {
			return strconv.FormatInt(a.extreme, 10)
		}
	}
	return strconv.FormatFloat(v, 'f', -1, 64)
}
func (r relation) project(ctx context.Context, list, group string, limit int, sources ...relation) (out relation, err error) {
	cols, key, agg, e := r.selections(list, group)
	if e != nil {
		return out, e
	}
	for _, c := range cols {
		out.columns = append(out.columns, c.name)
	}
	if !queryResultNamesOK(out.columns) {
		return out, errQuery
	}
	if limit == 0 {
		return out, nil
	}
	row := make([]queryCell, len(cols))
	if !agg {
		for n := range min(limit, len(r.rows)) {
			if ctx.Err() != nil {
				return out, ctx.Err()
			}
			for i, c := range cols {
				row[i] = r.cell(n, c.field)
			}
			if e = out.addCells(row); e != nil {
				return out, e
			}
		}
		return out, nil
	}
	text, e := r.textExtrema(ctx, cols, sources)
	if e != nil {
		return out, e
	}
	totals := map[queryCell][]subtotal{}
	order := []queryCell{}
	if key < 0 {
		totals[queryCell{}] = make([]subtotal, len(cols))
		order = append(order, queryCell{})
	}
	for n := range r.rows {
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		var k queryCell
		if key >= 0 {
			k = r.cell(n, key)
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
				cell := r.cell(n, c.field)
				if !cell.valid {
					continue
				}
				if text[i] {
					sums[i].addText(r, n, c)
					continue
				}
				v = cell.text
			}
			if e = sums[i].add(v, c.op); e != nil {
				return out, e
			}
		}
	}
	for _, k := range order {
		for i, c := range cols {
			switch {
			case c.op == "":
				row[i] = k
			case text[i]:
				a := totals[k][i]
				row[i] = queryCell{}
				if a.n > 0 {
					row[i] = r.cell(int(a.extreme), c.field)
				}
			default:
				v := totals[k][i].value(c.op)
				row[i] = queryCell{v, v != ""}
			}
		}
		if e = out.addCells(row); e != nil {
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
	if (station.TaskRequest{Task: "表格查询", Args: args}).Validate() != nil {
		return out, errQuery
	}
	inputs := args[:len(args)-1]
	if err := f.probeQueryInputs(ctx, inputs); err != nil {
		return out, err
	}
	if f.tools != nil {
		return f.desktopQuery(ctx, id, inputs, m)
	}
	names, e := querySources(inputs, m)
	if e != nil {
		return out, e
	}
	r, e := f.loadTable(ctx, names[0])
	if e != nil {
		return out, e
	}
	var sources []relation
	if len(names) == 2 {
		other := r
		if names[1] != names[0] {
			other, e = f.loadTable(ctx, names[1])
			if e != nil {
				return out, e
			}
		}
		sources = []relation{r, other}
		r, e = r.join(ctx, other, m[4])
		if e != nil {
			return out, e
		}
	}
	limit := queryRows
	if m[6] != "" {
		limit, _ = strconv.Atoi(m[6])
	}
	result, e := r.project(ctx, m[1], m[5], limit, sources...)
	if e != nil {
		return out, e
	}
	preview := &station.CSVQuery{Rows: int64(len(result.rows)), Columns: queryPreviewNames(result.columns), Preview: [][]*string{}}
	for n := range min(20, len(result.rows)) {
		values := make([]*string, len(result.columns))
		for i := range result.columns {
			if c := result.cell(n, i); c.valid {
				values[i] = smallValue(c.text)
			}
		}
		preview.Preview = append(preview.Preview, values)
	}
	out, e = f.stageResult(ctx, "成果/query-"+id+".csv", queryOutputBytes, func(w io.Writer) error {
		return result.writeQueryCSV(ctx, w)
	})
	if e == nil {
		out.Query = preview
	}
	return out, e
}

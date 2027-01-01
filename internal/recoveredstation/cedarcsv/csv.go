// Package cedarcsv implements bounded, fixed CSV computations for Cedar tasks.
package cedarcsv

import (
	"bufio"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"io"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	MaxRows        = 250000
	MaxColumns     = 64
	MaxGroups      = 128
	MaxRecordBytes = 64 * 1024
	MaxFieldBytes  = 8 * 1024
	MaxResultBytes = 32 * 1024
)

// Statistics contains population statistics for one group. The empty group is
// used when Summary is called without a grouping column.
type Statistics struct {
	Group string  `json:"group"`
	Count int     `json:"count"`
	Sum   float64 `json:"sum"`
	Min   float64 `json:"min"`
	Max   float64 `json:"max"`
	Mean  float64 `json:"mean"`
}

// Result contains statistics ordered by the group value, using byte order.
type Result struct {
	Rows   int          `json:"rows"`
	Column string       `json:"column"`
	Group  string       `json:"group,omitempty"`
	Groups []Statistics `json:"groups"`
}

type table struct {
	ctx    context.Context
	reader *csv.Reader
	width  int
	rows   int
	offset int64
}

func open(ctx context.Context, r io.Reader) (*table, map[string]int, error) {
	if ctx == nil || r == nil {
		return nil, nil, errors.New("CSV context and input are required")
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	input := bufio.NewReader(r)
	if prefix, _ := input.Peek(3); string(prefix) == "\xef\xbb\xbf" {
		_, _ = input.Discard(3)
	}
	t := &table{ctx: ctx, reader: csv.NewReader(&boundedRecords{r: input})}
	t.reader.ReuseRecord = true
	t.reader.FieldsPerRecord = -1
	header, err := t.read()
	if err != nil {
		if errors.Is(err, io.EOF) {
			err = errors.New("CSV header is required")
		}
		return nil, nil, err
	}
	header[0] = strings.TrimPrefix(header[0], "\uFEFF")
	columns := make(map[string]int, len(header))
	for i, name := range header {
		name = strings.TrimSpace(name)
		if name == "" || len(name) > 128 {
			return nil, nil, errors.New("CSV column name is empty or too long")
		}
		if _, exists := columns[name]; exists {
			return nil, nil, errors.New("CSV column names must be unique")
		}
		columns[name] = i
	}
	t.width = len(header)
	t.reader.FieldsPerRecord = t.width
	return t, columns, nil
}

func (t *table) read() ([]string, error) {
	if err := t.ctx.Err(); err != nil {
		return nil, err
	}
	row, err := t.reader.Read()
	offset := t.reader.InputOffset()
	if offset-t.offset > MaxRecordBytes {
		return nil, errors.New("CSV record exceeds 64 KiB")
	}
	t.offset = offset
	if errors.Is(err, io.EOF) {
		return nil, io.EOF
	}
	if err != nil {
		return nil, errors.New("CSV record is invalid")
	}
	if len(row) == 0 || len(row) > MaxColumns {
		return nil, errors.New("CSV requires 1 to 64 columns")
	}
	for _, value := range row {
		if len(value) > MaxFieldBytes || !utf8.ValidString(value) || strings.IndexByte(value, 0) >= 0 {
			return nil, errors.New("CSV field is too long or contains invalid text")
		}
	}
	if t.width != 0 {
		t.rows++
		if t.rows > MaxRows {
			return nil, errors.New("CSV exceeds 250000 data rows")
		}
	}
	if err := t.ctx.Err(); err != nil {
		return nil, err
	}
	return row, nil
}

func number(value string) (float64, error) {
	n, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
	if err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
		return 0, errors.New("CSV numeric field must be finite")
	}
	return n, nil
}

type accumulator struct {
	Statistics
	compensation float64
}

// Summary computes count, sum, minimum, maximum, and mean for a numeric column.
// Input may have a UTF-8 BOM. Column names are trimmed and must be unique.
// Group values are kept exactly as provided. Blank numeric values are rejected.
// The caller must bound the entire file to 16 MiB and authorize its source.
func Summary(ctx context.Context, r io.Reader, column, group string) (any, error) {
	column, group = strings.TrimSpace(column), strings.TrimSpace(group)
	t, columns, err := open(ctx, r)
	if err != nil {
		return nil, err
	}
	index, exists := columns[column]
	if !exists {
		return nil, errors.New("CSV numeric column does not exist")
	}
	groupIndex := -1
	if group != "" {
		var exists bool
		groupIndex, exists = columns[group]
		if !exists {
			return nil, errors.New("CSV group column does not exist")
		}
	}
	groups := make(map[string]*accumulator)
	for {
		row, err := t.read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		n, err := number(row[index])
		if err != nil {
			return nil, err
		}
		key := ""
		if groupIndex >= 0 {
			key = row[groupIndex]
		}
		a := groups[key]
		if a == nil {
			if len(groups) == MaxGroups {
				return nil, errors.New("CSV exceeds 128 groups")
			}
			a = &accumulator{Statistics: Statistics{Group: key, Min: n, Max: n}}
			groups[key] = a
		}
		a.Count++
		a.Min = math.Min(a.Min, n)
		a.Max = math.Max(a.Max, n)
		// Compensated summation reduces rounding loss for long input tables.
		y := n - a.compensation
		sum := a.Sum + y
		a.compensation = (sum - a.Sum) - y
		if math.IsInf(sum, 0) || math.IsNaN(sum) || math.IsInf(a.compensation, 0) {
			return nil, errors.New("CSV numeric sum exceeds supported range")
		}
		a.Sum = sum
	}
	if t.rows == 0 {
		return nil, errors.New("CSV data rows are required")
	}
	keys := make([]string, 0, len(groups))
	for key := range groups {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	result := Result{Rows: t.rows, Column: column, Group: group, Groups: make([]Statistics, 0, len(groups))}
	for _, key := range keys {
		a := groups[key]
		a.Mean = a.Sum / float64(a.Count)
		result.Groups = append(result.Groups, a.Statistics)
	}
	encoded, err := json.Marshal(result)
	if err != nil || len(encoded) > MaxResultBytes {
		return nil, errors.New("CSV result exceeds 32 KiB")
	}
	return result, nil
}

// Prices reads strictly positive finite prices in increasing date order.
// A date column is mandatory and must contain unique YYYY-MM-DD values.
// The caller must bound the entire file to 16 MiB and authorize its source.
func Prices(ctx context.Context, r io.Reader, column string) ([]float64, error) {
	column = strings.TrimSpace(column)
	t, columns, err := open(ctx, r)
	if err != nil {
		return nil, err
	}
	priceIndex, exists := columns[column]
	if !exists || column == "date" {
		return nil, errors.New("CSV price column does not exist or is invalid")
	}
	dateIndex, exists := columns["date"]
	if !exists {
		return nil, errors.New("CSV date column is required")
	}
	prices := make([]float64, 0)
	var previous time.Time
	for {
		row, err := t.read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		date, err := time.Parse("2006-01-02", row[dateIndex])
		if err != nil || len(row[dateIndex]) != 10 || (len(prices) > 0 && !date.After(previous)) {
			return nil, errors.New("CSV dates must be valid, unique, increasing YYYY-MM-DD values")
		}
		previous = date
		n, err := number(row[priceIndex])
		if err != nil || n <= 0 {
			return nil, errors.New("CSV prices must be positive and finite")
		}
		prices = append(prices, n)
	}
	if len(prices) == 0 {
		return nil, errors.New("CSV data rows are required")
	}
	return prices, nil
}

// Bound records before encoding/csv allocates a field index for each comma.
type boundedRecords struct {
	r      io.Reader
	quoted bool
	size   int
}

func (b *boundedRecords) Read(p []byte) (int, error) {
	n, err := b.r.Read(p)
	for i, c := range p[:n] {
		b.size++
		if b.size > MaxRecordBytes {
			return i, errors.New("record too long")
		}
		// Adjacent escaped quotes toggle twice, also across read boundaries.
		if c == '"' {
			b.quoted = !b.quoted
		}
		if c == '\n' && !b.quoted {
			b.size = 0
		}
	}
	return n, err
}

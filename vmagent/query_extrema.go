package vmagent

import (
	"context"
	"errors"
	"strconv"
)

// Determine the comparison once per selected input column. GROUP BY, LIMIT
// and unmatched rows of a join must not change the source column's type.
// Other operators keep their existing rules, including strict numeric sums.
func (r relation) textExtrema(ctx context.Context, cols []selection, sources []relation) ([]bool, error) {
	if len(sources) == 0 {
		sources = []relation{r}
	}
	result := make([]bool, len(cols))
	seen := make(map[int]bool)
	for i, c := range cols {
		if c.op != "min" && c.op != "max" {
			continue
		}
		if text, ok := seen[c.field]; ok {
			result[i] = text
			continue
		}
		// selections has rejected ambiguous names. The USING key is
		// projected from the left input, so resolve it there first.
		for _, src := range sources {
			j, err := src.field(r.columns[c.field])
			if err != nil {
				continue
			}
			for n := range src.rows {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				cell := src.cell(n, j)
				if !cell.valid {
					continue
				}
				// An actual empty string is text. Overflow and non-finite
				// numbers stay on the checked numeric path unless another
				// cell establishes that the column is textual.
				if _, err := strconv.ParseFloat(cell.text, 64); errors.Is(err, strconv.ErrSyntax) {
					result[i] = true
					break
				}
			}
			break
		}
		seen[c.field] = result[i]
	}
	return result, nil
}

// Retain the original cell, including a valid empty string. A row index
// avoids copying strings or enlarging every numeric subtotal for a join.
func (a *subtotal) addText(r relation, n int, c selection) {
	if a.n == 0 {
		a.extreme = int64(n)
	} else {
		value, best := r.rows[n][c.field], r.rows[a.extreme][c.field]
		if c.op == "min" && value < best || c.op == "max" && value > best {
			a.extreme = int64(n)
		}
	}
	a.n++
}

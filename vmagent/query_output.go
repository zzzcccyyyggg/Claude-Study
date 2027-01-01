package vmagent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/csv"
	"io"
	"slices"
	"unicode/utf8"
)

// COPY writes the full header. Only the separate DESCRIBE result is clipped.
func queryPreviewNames(names []string) []string {
	out := slices.Clone(names)
	for i, name := range out {
		if utf8.RuneCountInString(name) > 128 {
			out[i] = string([]rune(name)[:128])
		}
	}
	return out
}

func (r relation) writeQueryCSV(ctx context.Context, w io.Writer) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	z := csv.NewWriter(w)
	if err := z.Write(r.columns); err != nil {
		return err
	}
	if len(r.emptyText) == 0 {
		return z.WriteAll(r.rows)
	}
	z.Flush()
	if err := z.Error(); err != nil {
		return err
	}

	// encoding/csv always leaves empty fields unquoted. For query results
	// containing explicit empty strings, quote those cells and keep NULL
	// bare. Delegate all other escaping to the same encoder, buffering at
	// most one field even when a join repeats a large input many times.
	dst := bufio.NewWriter(w)
	var scratch bytes.Buffer
	field := csv.NewWriter(&scratch)
	for i, row := range r.rows {
		if err := ctx.Err(); err != nil {
			return err
		}
		for j, value := range row {
			if j > 0 {
				if err := dst.WriteByte(','); err != nil {
					return err
				}
			}
			if value == "" {
				if r.cell(i, j).valid {
					if _, err := dst.WriteString(`""`); err != nil {
						return err
					}
				}
				continue
			}
			scratch.Reset()
			if err := field.Write(row[j : j+1]); err != nil {
				return err
			}
			field.Flush()
			// Remove only the encoder's final LF, never an embedded one.
			if _, err := dst.Write(scratch.Bytes()[:scratch.Len()-1]); err != nil {
				return err
			}
		}
		if err := dst.WriteByte('\n'); err != nil {
			return err
		}
	}
	return dst.Flush()
}

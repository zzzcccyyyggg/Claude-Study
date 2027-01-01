package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"unicode/utf8"
	"wscompute/station"
)

func folderPath(raw string) (string, error) {
	if strings.HasPrefix(raw, "-") {
		return "", errors.New("算力站路径无效")
	}
	p, err := station.CleanRel(raw)
	if err != nil {
		return "", errors.New("算力站路径无效")
	}
	return p, nil
}

func printJSON(v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	// encoding/json escapes C0 controls. Escape DEL, C1 and direction
	// controls as well, preserving the original values on JSON decoding.
	var out strings.Builder
	raw := string(data)
	start := 0
	for i, r := range raw {
		if unsafePCChar(r) {
			out.WriteString(raw[start:i])
			fmt.Fprintf(&out, "\\u%04x", r)
			start = i + utf8.RuneLen(r)
		}
	}
	out.WriteString(raw[start:])
	_, err = fmt.Fprintln(os.Stdout, out.String())
	return err
}

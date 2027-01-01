//go:build !windows

package main

import (
	"context"
	"fmt"
	"io"
)

func sandboxRun(ctx context.Context, lang, dir, file string, stdout, stderr io.Writer) (int, error) {
	return -1, fmt.Errorf("Windows sandbox is unavailable on this platform")
}

//go:build !windows

package main

import (
	"context"
	"errors"
)

func verifyBroker() error { return errors.New("Windows required") }
func windowsMemory(context.Context) (int64, int64, error) {
	return 0, 0, errors.New("Windows required")
}

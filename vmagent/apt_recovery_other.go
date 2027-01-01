//go:build !linux

package vmagent

import (
	"context"
	"errors"
	"os"
)

func recoverOfflineAPT(context.Context, *os.Root) (aptState, error) {
	return aptState{}, errors.ErrUnsupported
}

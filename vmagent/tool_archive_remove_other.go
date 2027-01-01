//go:build !linux

package vmagent

import (
	"context"
	"errors"
	"os"
)

func lockArchiveTools(context.Context, *os.Root) (func(), error) {
	return nil, errors.ErrUnsupported
}

func (*LinuxToolchainRunner) removeArchive(context.Context, *os.Root, string) (string, int) {
	return "移除归档工具需要 Linux 客机", 1
}

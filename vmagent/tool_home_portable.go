//go:build !linux && !windows

package vmagent

import "os"

func toolFileHandleOK(*os.File) bool { return true }

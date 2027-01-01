//go:build !linux && !darwin && !freebsd && !openbsd && !netbsd && !dragonfly && !windows

package main

import "os"

const transferNoFollow = 0

func transferLink(info os.FileInfo) bool { return info.Mode()&os.ModeSymlink != 0 }
func ownedTransferFile(*os.File) bool    { return false }
func lockPartial(*os.File) error         { return os.ErrInvalid }

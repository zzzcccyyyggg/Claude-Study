//go:build linux

package main

import "os"

func vmConnectRunningAsRoot() bool { return os.Geteuid() == 0 }

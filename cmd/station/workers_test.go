package main

import (
	"os"
	"testing"
)

func TestMain(m *testing.M) {
	runCheckWorker()
	if len(os.Args) == 2 && (os.Args[1] == "-offline-workspace-worker" || os.Args[1] == "-offline-pc-receiver" || os.Args[1] == "-offline-xfer-worker" || os.Args[1] == "-offline-assistant-worker" || os.Args[1] == "-offline-vm-station-worker" || os.Args[1] == "-offline-station-worker") {
		if run() != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

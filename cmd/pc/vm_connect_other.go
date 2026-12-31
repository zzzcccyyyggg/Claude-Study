//go:build !linux

package main

func vmConnectRunningAsRoot() bool { return false }

//go:build !linux

package main

import "os/exec"

func configurePcAgentCommand(*exec.Cmd) {}

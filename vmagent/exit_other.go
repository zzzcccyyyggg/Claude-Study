//go:build !linux

package vmagent

import "os"

func exitOf(s *os.ProcessState) (int, string) {
	if s == nil {
		return -1, "unknown"
	}
	code := s.ExitCode()
	if code < 0 || code > 255 {
		return -1, "unknown"
	}
	return code, ""
}

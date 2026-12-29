package vmagent

import (
	"os"
	"syscall"
)

func exitOf(s *os.ProcessState) (int, string) {
	if s != nil {
		if st, ok := s.Sys().(syscall.WaitStatus); ok {
			if st.Exited() {
				return st.ExitStatus(), ""
			}
			if st.Signaled() {
				return -1, st.Signal().String()
			}
		}
	}
	return -1, "unknown"
}

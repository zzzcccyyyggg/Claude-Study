package xfer

import (
	"slices"
	"strconv"
	"time"
)

const (
	serverLimit = 600 * time.Second
	logLimit    = 256 << 10
)

type auditLog struct {
	current, previous []byte
}

// AuditLog returns copies of this receiver's two in-memory log generations.
// No paths, request parameters, file names, bodies or digests are recorded.
func (s *Server) AuditLog() (current, previous []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.audit.current), slices.Clone(s.audit.previous)
}

func (s *Server) record(verb string, code Error, size int) {
	result := "ok"
	if code != "" {
		result = string(serverError(code))
	}
	line := s.now().Format("2006-01-02T15:04:05") + " " + verb + " " + result + " " + strconv.Itoa(size) + "\n"
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.audit.current) > logLimit {
		s.audit.previous, s.audit.current = s.audit.current, nil
	}
	s.audit.current = append(s.audit.current, line...)
}

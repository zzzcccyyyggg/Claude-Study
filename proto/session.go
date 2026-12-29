package proto

import "time"

func (s *Session) RTT() time.Duration {
	s.rmu.Lock()
	defer s.rmu.Unlock()
	return s.srtt
}

// A pong corresponds to the oldest outstanding sample.
func (s *Session) gotPong(now time.Time) {
	s.rmu.Lock()
	defer s.rmu.Unlock()
	if len(s.pings) == 0 {
		return
	}
	sample := now.Sub(s.pings[0])
	s.pings = s.pings[1:]
	if s.srtt == 0 {
		s.srtt = sample
	} else {
		s.srtt = (7*s.srtt + sample) / 8
	}
}

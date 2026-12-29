package gate

import "time"

func (w *requestWindow) allow() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.take(time.Now())
}
func (w *requestWindow) take(now time.Time) bool {
	t := w.stamps[w.next]
	if !t.IsZero() && now.Sub(t) < time.Second {
		return false
	}
	w.stamps[w.next] = now
	w.next = (w.next + 1) % len(w.stamps)
	return true
}

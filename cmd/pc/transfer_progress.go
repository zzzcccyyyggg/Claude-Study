package main

import (
	"fmt"
	"os"
	"sync"
	"time"
)

type transferProgress struct {
	mu                       sync.Mutex
	verb                     string
	total, done, start, wire int64
	since, last              time.Time
}

func transferSize(n int64) string {
	if n < 0 {
		return "?"
	}
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	v := float64(n)
	for _, unit := range []string{"KB", "MB", "GB", "TB"} {
		v /= 1024
		if v < 1024 || unit == "TB" {
			return fmt.Sprintf("%.1f %s", v, unit)
		}
	}
	return "?"
}
func (p blockPlan) pending(verb string, done []bool) ([]int, *transferProgress) {
	now := time.Now()
	progress := &transferProgress{verb: verb, total: p.size, since: now, last: now}
	missing := make([]int, 0, len(done))
	for i, ok := range done {
		if ok {
			progress.start += int64(p.length(i))
		} else {
			missing = append(missing, i)
		}
	}
	progress.done = progress.start
	return missing, progress
}
func (p *transferProgress) add(n, wire int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.done += int64(n)
	p.wire += int64(wire)
	now := time.Now()
	if now.Sub(p.last) < 5*time.Second {
		return
	}
	p.last = now
	rate := int64(float64(p.done-p.start) / max(now.Sub(p.since).Seconds(), 0.001))
	fmt.Fprintf(os.Stderr, "已%s %s / %s（%d%%），%s/秒\n", p.verb, transferSize(p.done), transferSize(p.total), p.done*100/max(p.total, 1), transferSize(rate))
}

// Elapsed throughput covers this invocation only. Resumed bytes are
// reported in the progress line but not counted as new traffic.
func (p *transferProgress) summary(now time.Time) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	secs := max(now.Sub(p.since).Seconds(), 0.001)
	moved := p.done - p.start
	s := fmt.Sprintf("%s，用了 %.1f 秒（%s/秒）", transferSize(moved), secs, transferSize(int64(float64(moved)/secs)))
	if p.wire > 0 && p.wire*100 < moved*95 {
		s += "，压缩后线路上只走了 " + transferSize(p.wire)
	}
	return s
}

func (p *transferProgress) checking(done int64) {
	if time.Since(p.last) < 5*time.Second || done < 0 || done > p.total {
		return
	}
	p.last = time.Now()
	fmt.Fprintf(os.Stderr, "电脑上正在核对整个文件：%d%%\n", done*100/max(p.total, 1))
}

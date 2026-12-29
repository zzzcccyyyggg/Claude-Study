package wxbridge

import (
	"strings"
	"testing"
	"time"
)

func drainStep(t *testing.T, p *DrainPacer, now time.Time, kind, observed string, fails int, want string) DrainResult {
	t.Helper()
	d, err := p.Step(now, kind, observed, fails)
	if err != nil || d.Status != want || d.Kind != kind || d.Retry != (want == "retry") || d.Done != (want != "wait" && want != "retry") || !d.Next.Equal(p.Next(now)) {
		t.Fatalf("got %#v (%v), wanted %s", d, err, want)
	}
	return d
}

func TestDrainPartsAndNoNoticeLoop(t *testing.T) {
	var p DrainPacer
	first := drainStep(t, &p, epoch, "text", "sent", 0, "sent")
	if !first.Paced || first.Note != "" || !first.Next.Equal(epoch.Add(1500*time.Millisecond)) {
		t.Fatal(first)
	}
	d := drainStep(t, &p, first.Next, "text", "not-pasted", 0, "retry")
	if d.Failures != 1 || d.Notice || d.KeepText || d.Note != "" {
		t.Fatal(d)
	}
	w := drainStep(t, &p, d.Next.Add(-time.Nanosecond), "text", "sent", d.Failures, "wait")
	if w.Paced || w.Failures != 1 || w.Reason != "paced" || !w.Next.Equal(d.Next) {
		t.Fatal(w)
	}
	d = drainStep(t, &p, w.Next, "text", "not-sent", w.Failures, "failed")
	if !d.KeepText || d.Failures != 0 || !d.Notice || d.Note != "send-failed" || !strings.Contains(d.NoticeText(""), "输入框") {
		t.Fatal(d)
	}
	third := drainStep(t, &p, d.Next, "text", "unsure", 0, "unsure")
	if third.Note != "send-unsure" || third.KeepText || third.Notice || third.Retry {
		t.Fatal(third)
	}
	for _, kind := range []string{"ack", "notice"} {
		d := drainStep(t, &p, third.Next, kind, "error", 1, "failed")
		if d.Notice || d.NoticeText("a") != "" || d.Paced || d.KeepText || d.DropStaged {
			t.Fatal(d)
		}
	}
}

func TestDrainFileLifecycle(t *testing.T) {
	for _, obs := range []string{"sent", "unsure", "failed", "error", "missing", "switch", "not-pasted", "not-sent"} {
		t.Run(obs, func(t *testing.T) {
			var p DrainPacer
			now := epoch
			prior := 0
			if obs != "sent" && obs != "unsure" && obs != "missing" {
				d := drainStep(t, &p, now, "file", obs, prior, "retry")
				if d.Paced == (obs == "switch") || d.DropStaged || d.Notice || d.Failures != 1 || d.Note != "" {
					t.Fatal(d)
				}
				prior, now = d.Failures, d.Next
			}
			want := "failed"
			if obs == "sent" || obs == "unsure" {
				want = obs
			}
			d := drainStep(t, &p, now, "file", obs, prior, want)
			if d.Failures != 0 || d.Notice != (obs != "sent") || !d.DropStaged || d.KeepText || d.Paced == (obs == "switch") {
				t.Fatal(d)
			}
			if d.Notice {
				if !strings.Contains(d.NoticeText("日报.txt"), "/取 日报.txt") {
					t.Fatal(d)
				}
				for _, name := range []string{"../a.txt", "token-data.txt", "a.pem", "密码为模拟示例.txt"} {
					if strings.Contains(d.NoticeText(name), name) {
						t.Fatal("unsafe name echoed")
					}
				}
			}
		})
	}
}

func TestDrainGatesAndInvalidObservations(t *testing.T) {
	var p DrainPacer
	for _, state := range []string{"running", "not-ready", "paused", "stopped"} {
		d, err := p.StepWhen(epoch, state, true, "text", "sent", 1)
		if err != nil || d.Status != "wait" || d.Failures != 1 || d.Paced || d.Done {
			t.Fatal(d, err)
		}
	}
	for _, item := range []struct {
		kind, code string
		prior      int
	}{
		{"file", "maybe", 0}, {"text", "missing", 0}, {"anything", "sent", 1}, {"file", "sent", -1}, {"text", "sent", 2}, {"", "unsure", 0},
	} {
		if _, err := p.Step(epoch, item.kind, item.code, item.prior); err == nil || p != (DrainPacer{}) {
			t.Fatal(item)
		}
	}
	for _, why := range []string{"not-listed", "no-recipient"} {
		dropped := drainStep(t, &p, epoch, "file", why, 1, "dropped")
		if dropped.Note != "send-dropped" || dropped.Failures != 1 || dropped.DropStaged || dropped.Paced || dropped.Notice {
			t.Fatal(dropped)
		}
	}
	d, err := p.StepWhen(epoch, "not-ready", false, "text", "sent", 1)
	if err != nil || d.Status != "sent" || d.Failures != 0 || !d.Paced {
		t.Fatal(d, err)
	}
}

func TestDrainSlidingMinute(t *testing.T) {
	var p DrainPacer
	now := epoch
	for cycle := 0; cycle < 3; cycle++ {
		start := now
		for i := 0; i < 15; i++ {
			kind := []string{"file", "notice", "text", "ack"}[i%4]
			d := drainStep(t, &p, start.Add(time.Duration(i)*1500*time.Millisecond), kind, "sent", 0, "sent")
			now = d.Next
		}
		if !now.Equal(start.Add(time.Minute)) {
			t.Fatalf("wrong deadline: %v", now)
		}
		saved := p
		early := drainStep(t, &p, now.Add(-time.Nanosecond), "file", "missing", 1, "wait")
		if early.Failures != 1 || p != saved || early.Notice || early.DropStaged {
			t.Fatal(early)
		}
	}
	if after := now.Add(2 * time.Minute); !p.Next(after).Equal(after) {
		t.Fatal("stale throttle")
	}
}

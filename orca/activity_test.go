package orca

import (
	"slices"
	"sync"
	"testing"
	"time"
)

func TestActivityBounds(t *testing.T) {
	var l ActivityLedger
	at := func(s int64) time.Time { return time.Unix(s, 250_000_000) }
	check := func(offset, ns, now int64, want bool) {
		t.Helper()
		got := l.ActiveAt("甲", at(offset).UnixNano()+ns, at(now))
		if got != want {
			t.Fatalf("offset %d s + %d ns, now %d: got %v", offset, ns, now, got)
		}
	}
	l.End("甲", "a", at(50))
	check(100, 0, 100, false)
	l.Start("甲", "a", at(100))
	check(95, -1, 100, false)
	check(95, 0, 100, true)
	check(169, 0, 109, true)
	check(169, 1, 109, false)
	check(169, 1, 110, true)
	l.End("甲", "a", at(115))
	l.End("甲", "a", at(150))
	check(175, 0, 500, true)
	check(175, 1, 500, false)
	// Here file times just below and at the nominal boundary round
	// down to the same float. The new turn clock retains exactly .25.
	now := at(1700000000)
	bound := at(1699999995).UnixNano()
	l.Start("乙", "b", now)
	if l.ActiveAt("乙", bound-1, now) || l.ActiveAt("乙", bound, now) || !l.ActiveAt("乙", bound+1, now) {
		t.Fatal("file vs wall clock at lead boundary")
	}
	old := LegacyActivityLedger()
	old.Start("乙", "b", now)
	if !old.ActiveAt("乙", bound-1, now) || old.ActiveAt("乙", bound-1000, now) {
		t.Fatal("legacy epoch rounding")
	}
}

func TestActivityOverlapAndRevoke(t *testing.T) {
	var l ActivityLedger
	at := func(s int64) time.Time { return time.Unix(s, 0) }
	contacts := []string{"乙", "甲", "丙"}
	assertOwners := func(when int64, peers []string, want ...string) {
		t.Helper()
		if got := l.Owners(peers, at(when).UnixNano(), at(900)); !slices.Equal(got, want) {
			t.Fatalf("time %d, contacts %v: got %v, want %v", when, peers, got, want)
		}
	}
	assertOwners(12, nil)
	one := contacts[1:2]
	single := l.Owners(one, at(12).UnixNano(), at(900))
	single[0] = "改"
	assertOwners(12, one, "甲")
	assertOwners(12, contacts)
	l.Start("甲", "a", at(100))
	l.Start("甲", "b", at(110))
	l.Start("项目组", "a", at(120))
	l.Start("乙", "a", at(130))
	l.End("甲", "a", at(140))
	assertOwners(110, contacts, "甲")
	assertOwners(135, contacts, "乙", "甲")
	assertOwners(201, contacts, "乙", "甲")
	l.RevokeTarget("甲", "b")
	assertOwners(201, contacts, "乙")
	assertOwners(199, contacts, "乙", "甲")
	l.Revoke("乙")
	assertOwners(199, contacts, "甲")
	assertOwners(201, contacts)
	if !l.ActiveAt("项目组", at(201).UnixNano(), at(900)) {
		t.Fatal("group history should be independent")
	}
}

func TestActivityRestart(t *testing.T) {
	var l ActivityLedger
	at := func(s int64) time.Time { return time.Unix(s, 0) }
	active := func(s int64) bool { return l.ActiveAt("甲", at(s).UnixNano(), at(1000)) }
	l.Start("甲", "a", at(100))
	l.Start("甲", "a", at(105))
	if turns := l.peers["甲"]; len(turns) != 2 || !turns[0].closed || turns[0].end != 105 || turns[1].closed {
		t.Fatal(turns)
	}
	l.Restart("甲", []string{"a"}, []string{"other"}, at(110))
	if !active(170) || active(171) {
		t.Fatal("interrupted turn did not close at restart")
	}
	l.Start("甲", "b", at(300))
	l.Start("甲", "c", at(500))
	l.Restart("甲", []string{"a", "c", "d"}, []string{"a", "c", "d"}, at(600))
	if !active(102) || active(400) || !active(900) {
		t.Fatal("restart did not preserve sent turns or prune removed targets")
	}
	l.End("甲", "c", at(700))
	if active(761) {
		t.Fatal("closed or missing interval was reopened")
	}
	l.Restart("甲", nil, nil, at(1100))
	if len(l.peers) != 0 {
		t.Fatal(l.peers)
	}
}

func TestActivityKeepPerPeer(t *testing.T) {
	var l ActivityLedger
	at := func(s int64) time.Time { return time.Unix(s, 0) }
	l.Start("乙", "a", at(99))
	l.Start("甲", "a", at(100))
	for i := int64(2); i <= 51; i++ {
		l.Start("甲", "b", at(i*100))
		l.End("甲", "b", at(i*100+1))
	}
	if len(l.peers["甲"]) != 50 || !l.ActiveAt("乙", at(100).UnixNano(), at(5200)) ||
		l.ActiveAt("甲", at(100).UnixNano(), at(5200)) || !l.ActiveAt("甲", at(200).UnixNano(), at(5200)) {
		t.Fatal("turns are capped by peer in append order, including unfinished turns")
	}
}

func TestActivityConcurrent(t *testing.T) {
	var l ActivityLedger
	var wg sync.WaitGroup
	peers := []string{"甲", "乙", "丙"}
	tm := time.Unix(1234, 0)
	for _, p := range peers {
		wg.Go(func() {
			for range 100 {
				l.Start(p, "t", tm)
				l.Restart(p, []string{"t"}, []string{"t"}, tm)
				l.Owners(peers, tm.UnixNano(), tm)
				l.End(p, "t", tm)
				l.RevokeTarget(p, "t")
			}
			l.Start(p, "t", tm)
		})
	}
	wg.Wait()
	if got := l.Owners(peers, tm.UnixNano(), tm); !slices.Equal(got, peers) {
		t.Fatal(got)
	}
}

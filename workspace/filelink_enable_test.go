package workspace

import "testing"

func TestFileLinkEnablePreservesReadiness(t *testing.T) {
	m := New()
	w := create(t, m, CreateRequest{})
	c := pair(t, m, w, "A")
	check := func(want Xfer, allowed bool) {
		t.Helper()
		got, ok := m.Get(c.ID)
		if !ok || *got.Xfer != want || !got.Link.Paired || !got.Link.Enabled {
			t.Fatalf("file state %+v, expected %+v, message state %+v", got.Xfer, want, got.Link)
		}
		if err := m.AuthorizeFiles(c.ID, w.ID); (err == nil) != allowed {
			t.Fatalf("AuthorizeFiles returned %v, want allowed=%t", err, allowed)
		}
	}
	open, ready := Xfer{Enabled: true}, Xfer{Enabled: true, Keyed: true}
	for i := 0; i < 2; i++ {
		must(t, m.EnableFileLink(c.ID))
		check(open, false)
	}
	must(t, m.SetFileLink(c.ID, ready))
	must(t, m.EnableFileLink(c.ID))
	check(ready, true)
	for _, id := range []string{w.ID, c.ID} {
		must(t, m.Stop(id))
		must(t, m.EnableFileLink(c.ID))
		check(ready, false)
		must(t, m.Start(id))
		check(ready, true)
	}
	// A full observation replaces the existing readiness flag.
	must(t, m.SetFileLink(c.ID, open))
	check(open, false)
	must(t, m.SetFileLink(c.ID, ready))
	must(t, m.SetFileLink(c.ID, Xfer{}))
	check(Xfer{}, false)
	must(t, m.EnableFileLink(c.ID))
	check(open, false)
	must(t, m.Authorize(c.ID, w.ID))
}

func TestFileLinkEnableChecksBindingAndComponent(t *testing.T) {
	m := New()
	w := create(t, m, CreateRequest{})
	c := pair(t, m, w, "A")
	refuse := func(id string, want error, state Xfer) {
		t.Helper()
		if err := m.EnableFileLink(id); err != want {
			t.Fatalf("EnableFileLink(%q) returned %v, want %v", id, err, want)
		}
		got, ok := m.Get(c.ID)
		if !ok || *got.Xfer != state {
			t.Fatalf("rejected update changed file state to %+v, want %+v", got.Xfer, state)
		}
		if m.AuthorizeFiles(c.ID, w.ID) == nil {
			t.Fatal("refused operation left a usable file channel")
		}
	}
	refuse("ws08", ErrNotFound, Xfer{})
	refuse(w.ID, ErrDenied, Xfer{})
	must(t, m.SetComponent(w.ID, "files", false))
	refuse(c.ID, ErrDenied, Xfer{})
	must(t, m.SetComponent(w.ID, "files", true))
	must(t, m.EnableFileLink(c.ID))
	ready := Xfer{Enabled: true, Keyed: true}
	must(t, m.SetFileLink(c.ID, ready))
	m.SetFeatures(Features{})
	refuse(c.ID, ErrDenied, ready)
	m.SetFeatures(Features{Comm: true, Private: true, Group: true})
	must(t, m.SetComponent(w.ID, "files", false))
	refuse(c.ID, ErrDenied, ready)
	must(t, m.SetFileLink(c.ID, Xfer{}))
	refuse(c.ID, ErrDenied, Xfer{})
	must(t, m.SetComponent(w.ID, "files", true))
	must(t, m.EnableFileLink(c.ID))
	must(t, m.Destroy(w.ID, false))
	if replacement := create(t, m, CreateRequest{}); replacement.ID != w.ID {
		t.Fatalf("expected reuse of %s, got %s", w.ID, replacement.ID)
	}
	refuse(c.ID, ErrDenied, Xfer{})
}

func TestFileLinkEnableConcurrentRemoval(t *testing.T) {
	m := New()
	w := create(t, m, CreateRequest{})
	c := pair(t, m, w, "A")
	for i := 0; i < 32; i++ {
		must(t, m.EnableFileLink(c.ID))
		must(t, m.SetFileLink(c.ID, Xfer{Enabled: true, Keyed: true}))
		start := make(chan struct{})
		result := make(chan error, 2)
		go func() { <-start; result <- m.EnableFileLink(c.ID) }()
		go func() { <-start; result <- m.SetFileLink(c.ID, Xfer{}) }()
		close(start)
		must(t, <-result)
		must(t, <-result)
		// Either order is valid. Neither can bring the old observation back.
		got, _ := m.Get(c.ID)
		if got.Xfer.Keyed || m.AuthorizeFiles(c.ID, w.ID) == nil {
			t.Fatal("revoked file readiness restored by a concurrent add")
		}
	}
}

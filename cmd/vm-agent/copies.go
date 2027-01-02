package main

import (
	"context"
	"strconv"
	"sync"
	"time"
	"wscompute/mux"
)

func (d *desktop) nativeAccess(allow bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.nativeRevoked = !allow
	if !allow {
		for _, cancel := range d.copies {
			cancel()
		}
	}
}

func (d *desktop) acceptCopies(parent context.Context, ms *mux.Session, wg *sync.WaitGroup) {
	for {
		st, e := ms.Accept(parent)
		if e != nil {
			return
		}
		d.mu.Lock()
		if d.nativeRevoked || d.files == nil || d.power.State() != "running" || len(d.copies) >= 16 {
			d.mu.Unlock()
			st.Refuse("file transfer unavailable")
			continue
		}
		ctx, cancel := context.WithCancel(parent)
		key := "file-" + strconv.FormatUint(uint64(st.ID()), 10)
		d.copies[key] = cancel
		d.power.Touch(time.Now())
		d.mu.Unlock()
		wg.Add(1)
		go func() {
			defer wg.Done()
			stop := context.AfterFunc(ctx, func() { st.Close() })
			err := d.area.ServeGuestFile(ctx, st.Target(), st)
			stop()
			st.Close()
			cancel()
			d.mu.Lock()
			delete(d.copies, key)
			d.power.Touch(time.Now())
			if err == nil && parent.Err() == nil && d.publishLocked(d.power.State()) != nil {
				d.session.Close()
			}
			d.mu.Unlock()
		}()
	}
}

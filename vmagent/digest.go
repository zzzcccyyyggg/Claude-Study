package vmagent

import (
	"bytes"
	"crypto/sha256"
	"fmt"
)

// Track partial SHA-256 and the ten bytes needed for a marker split between blocks.
func (d *syncDigest) Write(p []byte) (int, error) {
	if d.sum == nil {
		d.sum = sha256.New()
	}
	if len(d.header) < 10 {
		d.header = append(d.header, p[:min(len(p), 10-len(d.header))]...)
	}
	d.check = bytes.Equal(d.header, []byte("-----BEGIN"))
	if d.check && !d.private {
		prefix := append(d.tail, p[:min(10, len(p))]...)
		d.private = bytes.Contains(prefix, []byte("PRIVATE KEY")) || bytes.Contains(p, []byte("PRIVATE KEY"))
	}
	if len(p) >= 10 {
		d.tail = append(d.tail[:0], p[len(p)-10:]...)
	} else {
		d.tail = append(d.tail, p...)
		if len(d.tail) > 10 {
			d.tail = d.tail[len(d.tail)-10:]
		}
	}
	n, err := d.sum.Write(p)
	d.n += int64(n)
	return n, err
}
func (d *syncDigest) digest() string {
	if d.sum == nil {
		d.sum = sha256.New()
	}
	return fmt.Sprintf("%x", d.sum.Sum(nil))
}

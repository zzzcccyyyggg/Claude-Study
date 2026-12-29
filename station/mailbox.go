package station

import "wscompute/vmproto"

// DesktopMailbox is a one-entry in-memory test sink. No browser, DNS lookup,
// remote desktop, request to the URL or host-side service is involved.
type DesktopMailbox struct {
	Enabled bool
	Pending string
}

func (b *DesktopMailbox) Deliver(q vmproto.DesktopOpen) bool {
	if !b.Enabled || q.Validate() != nil {
		return false
	}
	b.Pending = q.URL
	return true
}
func (b *DesktopMailbox) Reset() { b.Pending = "" }

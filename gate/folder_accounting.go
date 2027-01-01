package gate

import (
	"net"
	"sync/atomic"
	"time"
)

// Only ordinary PC folder lanes use this meter. The first admitted lane
// fixes started under transfers.mu. All lanes contribute to one direction.
type folderMeter struct {
	started time.Time
	bytes   atomic.Int64
}

// The offline gate terminates the PC framing itself. Count bytes on the PC
// side after xfer.pc, including data frames and compressed payloads. The VM
// fixture's internal slices are a different protocol and never enter this sum.
type folderLaneMeter struct {
	net.Conn
	meter    *folderMeter
	download bool
}

func (c *folderLaneMeter) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if !c.download {
		c.meter.bytes.Add(int64(n))
	}
	return n, err
}

func (c *folderLaneMeter) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	if c.download {
		c.meter.bytes.Add(int64(n))
	}
	return n, err
}

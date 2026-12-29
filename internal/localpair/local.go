// Package localpair accepts one already-open, anonymous Unix socket from the
// test supervisor. There is no path lookup, listener, TCP or outgoing dial.
package localpair

import (
	"errors"
	"net"
	"os"
	"strconv"
)

func FromFD(value string) (net.Conn, error) {
	n, err := strconv.Atoi(value)
	if err != nil || n < 3 {
		return nil, errors.New("invalid local descriptor")
	}
	file := os.NewFile(uintptr(n), "qa-pair")
	if file == nil {
		return nil, errors.New("missing local descriptor")
	}
	defer file.Close()
	c, err := net.FileConn(file)
	if err != nil {
		return nil, err
	}
	local, ok := c.(*net.UnixConn)
	if !ok || local.LocalAddr().Network() != "unix" || local.RemoteAddr() == nil {
		c.Close()
		return nil, errors.New("expected a local socket pair")
	}
	return local, nil
}

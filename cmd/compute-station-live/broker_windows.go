package main

import (
	"context"
	"errors"
	"os"
	"os/user"
	"strings"
	"syscall"
	"unsafe"
)

func verifyBroker() error {
	u, e := user.Current()
	host, h := os.Hostname()
	if e != nil || h != nil || !strings.EqualFold(u.Username, host+"\\D30Station") {
		return errors.New("local D30Station account required")
	}
	groups, e := u.GroupIds()
	if e != nil {
		return e
	}
	for _, sid := range groups {
		if sid == "S-1-5-32-544" {
			return errors.New("administrator membership forbidden")
		}
	}
	t, e := syscall.OpenCurrentProcessToken()
	if e != nil {
		return e
	}
	defer t.Close()
	var elevated, n uint32
	if syscall.GetTokenInformation(t, 20, (*byte)(unsafe.Pointer(&elevated)), 4, &n) != nil || elevated != 0 {
		return errors.New("non-elevated station token required")
	}
	self, e := syscall.GetCurrentProcess()
	if e != nil {
		return e
	}
	if ok, _, e := modKernel32.NewProc("SetPriorityClass").Call(uintptr(self), 0x4000); ok == 0 {
		return e
	}
	return nil
}
func windowsMemory(context.Context) (int64, int64, error) {
	var m struct {
		Length, Load uint32
		Total, Avail uint64
		Other        [5]uint64
	}
	m.Length = uint32(unsafe.Sizeof(m))
	ok, _, e := modKernel32.NewProc("GlobalMemoryStatusEx").Call(uintptr(unsafe.Pointer(&m)))
	if ok == 0 {
		return 0, 0, e
	}
	return int64(m.Total), int64(m.Avail), nil
}

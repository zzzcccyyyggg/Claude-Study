//go:build !linux

package main

import "net"

func quickAckProxy(net.Conn) {}

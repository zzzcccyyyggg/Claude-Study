// Command workspace-proxy forwards one loopback TCP port to one IPv4 target.
// It is a direct Go reconstruction of the deployed workspace-mgr helper.
package main

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

const proxyConnectTimeout = 10 * time.Second

var errProxyUsage = errors.New("workspace-proxy: invalid arguments")

type proxyEndpoint struct {
	host string
	port int
}

func parseProxyPort(text string) (int, error) {
	if text == "" || strings.TrimSpace(text) != text {
		return 0, errProxyUsage
	}
	n, err := strconv.Atoi(text)
	if err != nil || n < 1 || n > 65535 || strconv.Itoa(n) != text {
		return 0, errProxyUsage
	}
	return n, nil
}

func parseProxyIPv4(text string) error {
	parts := strings.Split(text, ".")
	if len(parts) != 4 {
		return errProxyUsage
	}
	for _, part := range parts {
		if part == "" || strings.TrimSpace(part) != part {
			return errProxyUsage
		}
		n, err := strconv.Atoi(part)
		if err != nil || n < 0 || n > 255 || strconv.Itoa(n) != part {
			return errProxyUsage
		}
	}
	return nil
}

func parseProxyListen(text string) (proxyEndpoint, error) {
	host, portText, ok := strings.Cut(text, ":")
	if !ok || strings.Contains(portText, ":") || (host != "127.0.0.1" && host != "127.0.0.2") {
		return proxyEndpoint{}, errProxyUsage
	}
	port, err := parseProxyPort(portText)
	if err != nil {
		return proxyEndpoint{}, err
	}
	return proxyEndpoint{host: host, port: port}, nil
}

func parseProxyTarget(text string) (proxyEndpoint, error) {
	host, portText, ok := strings.Cut(text, ":")
	if !ok || strings.Contains(portText, ":") || parseProxyIPv4(host) != nil {
		return proxyEndpoint{}, errProxyUsage
	}
	port, err := parseProxyPort(portText)
	if err != nil {
		return proxyEndpoint{}, err
	}
	return proxyEndpoint{host: host, port: port}, nil
}

func parseProxyArgs(args []string) (proxyEndpoint, proxyEndpoint, error) {
	if len(args) != 4 || args[0] != "--listen" || args[2] != "--target" {
		return proxyEndpoint{}, proxyEndpoint{}, errProxyUsage
	}
	listen, err := parseProxyListen(args[1])
	if err != nil {
		return proxyEndpoint{}, proxyEndpoint{}, err
	}
	target, err := parseProxyTarget(args[3])
	if err != nil {
		return proxyEndpoint{}, proxyEndpoint{}, err
	}
	return listen, target, nil
}

func tuneProxySocket(conn *net.TCPConn) {
	_ = conn.SetNoDelay(true)
	_ = conn.SetKeepAlive(true)
}

func closeWriteProxy(conn net.Conn) {
	if half, ok := conn.(interface{ CloseWrite() error }); ok {
		_ = half.CloseWrite()
		return
	}
	_ = conn.Close()
}

func pipeProxy(left, right net.Conn) {
	buffer := make([]byte, 65536)
	for {
		quickAckProxy(left)
		n, err := left.Read(buffer)
		if n > 0 {
			if writeProxyFull(right, buffer[:n]) != nil {
				break
			}
		}
		if err != nil || n == 0 {
			break
		}
	}
	closeWriteProxy(right)
}

func writeProxyFull(dst net.Conn, data []byte) error {
	for len(data) > 0 {
		n, err := dst.Write(data)
		if n > 0 {
			data = data[n:]
		}
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
	}
	return nil
}

func handleProxy(client *net.TCPConn, target proxyEndpoint) {
	remote, err := net.DialTimeout("tcp4", net.JoinHostPort(target.host, strconv.Itoa(target.port)), proxyConnectTimeout)
	if err != nil {
		_ = client.Close()
		return
	}
	server, ok := remote.(*net.TCPConn)
	if !ok {
		_ = client.Close()
		_ = remote.Close()
		return
	}
	defer client.Close()
	defer server.Close()
	tuneProxySocket(client)
	tuneProxySocket(server)
	var back sync.WaitGroup
	back.Add(1)
	go func() {
		defer back.Done()
		pipeProxy(server, client)
	}()
	pipeProxy(client, server)
	back.Wait()
}

func serveProxy(listener *net.TCPListener, target proxyEndpoint) error {
	for {
		client, err := listener.AcceptTCP()
		if err != nil {
			return err
		}
		go handleProxy(client, target)
	}
}

func runProxy(args []string) error {
	listen, target, err := parseProxyArgs(args)
	if err != nil {
		return err
	}
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.ParseIP(listen.host), Port: listen.port})
	if err != nil {
		return err
	}
	defer listener.Close()
	return serveProxy(listener, target)
}

func main() {
	if err := runProxy(os.Args[1:]); err != nil {
		if errors.Is(err, errProxyUsage) {
			fmt.Fprintln(os.Stderr, "workspace-proxy: usage --listen 127.0.0.1:PORT --target IPV4:PORT")
			os.Exit(2)
		}
		os.Exit(1)
	}
}

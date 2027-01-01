package vmagent

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ProxyHTTPConfig contains only the listener lifecycle recovered from the
// guest binary. The request handler is deliberately supplied by the caller so
// that authorization, target parsing, CONNECT tunnelling and revocation stay
// explicit integration points.
type ProxyHTTPConfig struct {
	ListenAddr          string
	Handler             http.Handler
	Listen              func(network, address string) (net.Listener, error)
	ReadHeaderTimeout   time.Duration
	IdleTimeout         time.Duration
	MaxHeaderBytes      int
	GracefulStopTimeout time.Duration
}

var (
	ErrProxyHTTPHandlerNil = errors.New("vmagent: nil proxy http handler")
	ErrProxyHTTPAddress    = errors.New("vmagent: proxy http address must be IPv4 loopback")
	ErrProxyHTTPPort       = errors.New("vmagent: invalid proxy http port")
)

const (
	defaultProxyHTTPAddr       = "127.0.0.1:3128"
	defaultProxyHTTPHeaderWait = 10 * time.Second
	defaultProxyHTTPIdle       = 30 * time.Second
	defaultProxyHTTPHeaders    = 32 << 10
	defaultProxyHTTPGrace      = 10 * time.Minute
)

// ProxyHTTPServer is an explicitly started guest-proxy HTTP lifecycle. It does
// not start by itself and it never supplies a handler or a dialer implicitly.
type ProxyHTTPServer struct {
	server   *http.Server
	listener net.Listener
	done     chan error
	cancel   context.CancelFunc
	graceful time.Duration
	stop     sync.Once
	mu       sync.Mutex
	stopErr  error
}

// StartProxyHTTP starts the recovered guest listener lifecycle. The default
// address is 127.0.0.1:3128, matching the IDA evidence. Only an IPv4 loopback
// address is accepted, and a handler is mandatory. Call Wait or Done to
// observe the Serve result, and Close to perform graceful shutdown.
func StartProxyHTTP(ctx context.Context, cfg ProxyHTTPConfig) (*ProxyHTTPServer, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if cfg.Handler == nil {
		return nil, ErrProxyHTTPHandlerNil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if cfg.ListenAddr == "" {
		cfg.ListenAddr = defaultProxyHTTPAddr
	}
	if err := validateProxyHTTPAddr(cfg.ListenAddr); err != nil {
		return nil, err
	}
	if cfg.ReadHeaderTimeout <= 0 {
		cfg.ReadHeaderTimeout = defaultProxyHTTPHeaderWait
	}
	if cfg.IdleTimeout <= 0 {
		cfg.IdleTimeout = defaultProxyHTTPIdle
	}
	if cfg.MaxHeaderBytes <= 0 {
		cfg.MaxHeaderBytes = defaultProxyHTTPHeaders
	}
	if cfg.GracefulStopTimeout <= 0 {
		cfg.GracefulStopTimeout = defaultProxyHTTPGrace
	}
	listen := cfg.Listen
	if listen == nil {
		listen = net.Listen
	}
	ln, err := listen("tcp4", cfg.ListenAddr)
	if err != nil {
		return nil, err
	}
	if err := validateProxyHTTPListener(ln); err != nil {
		_ = ln.Close()
		return nil, err
	}
	server := &http.Server{
		Handler:           cfg.Handler,
		ReadHeaderTimeout: cfg.ReadHeaderTimeout,
		IdleTimeout:       cfg.IdleTimeout,
		MaxHeaderBytes:    cfg.MaxHeaderBytes,
	}
	serveCtx, cancel := context.WithCancel(context.Background())
	p := &ProxyHTTPServer{server: server, listener: ln, done: make(chan error, 1), cancel: cancel, graceful: cfg.GracefulStopTimeout}
	go func() {
		select {
		case <-ctx.Done():
			_ = p.Close()
		case <-serveCtx.Done():
		}
	}()
	go func() {
		err := server.Serve(ln)
		if errors.Is(err, http.ErrServerClosed) {
			err = nil
		}
		cancel()
		p.done <- err
		close(p.done)
	}()
	return p, nil
}

// Addr returns the bound local address.
func (p *ProxyHTTPServer) Addr() net.Addr {
	if p == nil || p.listener == nil {
		return nil
	}
	return p.listener.Addr()
}

// Done is closed after the HTTP server exits. Its optional value is the
// serving error, with a normal graceful shutdown represented by nil.
func (p *ProxyHTTPServer) Done() <-chan error {
	if p == nil {
		return nil
	}
	return p.done
}

// Wait waits for the HTTP server to exit.
func (p *ProxyHTTPServer) Wait() error {
	if p == nil || p.done == nil {
		return nil
	}
	err, ok := <-p.done
	if !ok {
		return nil
	}
	return err
}

// Close performs one graceful shutdown using the configured upper bound. The
// handler remains responsible for closing any injected mux streams.
func (p *ProxyHTTPServer) Close() error {
	if p == nil {
		return nil
	}
	p.stop.Do(func() {
		p.cancel()
		ctx, cancel := context.WithTimeout(context.Background(), p.graceful)
		defer cancel()
		p.mu.Lock()
		p.stopErr = p.server.Shutdown(ctx)
		p.mu.Unlock()
	})
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.stopErr
}

func validateProxyHTTPAddr(addr string) error {
	host, rawPort, err := net.SplitHostPort(addr)
	if err != nil || host == "" {
		return ErrProxyHTTPAddress
	}
	if err := validateProxyHTTPHost(host); err != nil {
		return err
	}
	port, err := strconv.Atoi(rawPort)
	if err != nil || port < 0 || port > 65535 || strings.TrimSpace(rawPort) != rawPort {
		return ErrProxyHTTPPort
	}
	return nil
}

func validateProxyHTTPListener(ln net.Listener) error {
	if ln == nil || ln.Addr() == nil {
		return ErrProxyHTTPAddress
	}
	host, _, err := net.SplitHostPort(ln.Addr().String())
	if err != nil || host == "" {
		return ErrProxyHTTPAddress
	}
	return validateProxyHTTPHost(host)
}

func validateProxyHTTPHost(host string) error {
	ip := net.ParseIP(host)
	if ip == nil || ip.To4() == nil || !ip.IsLoopback() {
		return ErrProxyHTTPAddress
	}
	return nil
}

package vmagent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"wscompute/vmproto"
)

// Keep guest proxy selection independent of HTTP_PROXY on the host. Merely
// constructing the transport performs no DNS lookup or socket operation.
func toolTransport() *http.Transport {
	guest := &url.URL{Scheme: "http", Host: net.JoinHostPort(ToolProxyHost, ToolProxyPort)}
	return &http.Transport{
		Proxy:                 http.ProxyURL(guest),
		DialContext:           (&net.Dialer{Timeout: 20 * time.Second}).DialContext,
		TLSHandshakeTimeout:   20 * time.Second,
		ResponseHeaderTimeout: 45 * time.Second,
		DisableCompression:    true,
	}
}

func checkToolRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 8 || req == nil || req.URL == nil || req.URL.Scheme != "https" || req.URL.Host == "" || req.URL.User != nil {
		return errors.New("工具下载重定向无效")
	}
	return nil
}

func toolHTTPClient(in *http.Client) *http.Client {
	client := &http.Client{Timeout: 20 * time.Minute}
	if in != nil {
		client.Transport = in.Transport
		if in.Timeout > 0 {
			client.Timeout = in.Timeout
		}
	}
	if client.Transport == nil {
		client.Transport = toolTransport()
	}
	client.CheckRedirect = checkToolRedirect
	if in != nil && in.CheckRedirect != nil {
		extra := in.CheckRedirect
		client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
			if err := checkToolRedirect(req, via); err != nil {
				return err
			}
			return extra(req, via)
		}
	}
	return client
}

// downloadToolArchive is called only after matching the whole pin to the
// embedded catalog. Tests use an in-memory transport. Successful callers
// own the temporary file, all failed transfers remove it.
func downloadToolArchive(ctx context.Context, root *os.Root, client *http.Client, pin vmproto.ToolchainPin) (string, error) {
	if ctx == nil || root == nil || client == nil {
		return "", os.ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, pin.URL, nil)
	if err != nil || req.URL.Scheme != "https" || req.URL.Host == "" || req.URL.User != nil || !validHash(pin.SHA256) {
		return "", errors.New("工具链的固定下载地址无效")
	}
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", errors.New("工具下载失败，请检查隔离区的出网连接")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("下载 %s 返回 HTTP %d", pin.ID, resp.StatusCode)
	}
	if resp.ContentLength > toolArchiveLimit {
		return "", errors.New("工具压缩包过大")
	}
	tmp := resultTemp()
	f, err := root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	size, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(resp.Body, toolArchiveLimit+1))
	err = errors.Join(err, f.Close())
	if err == nil {
		switch {
		case ctx.Err() != nil:
			err = ctx.Err()
		case size > toolArchiveLimit:
			err = errors.New("工具压缩包过大")
		case !strings.EqualFold(hex.EncodeToString(h.Sum(nil)), pin.SHA256):
			err = errors.New("工具压缩包 SHA-256 校验失败")
		}
	}
	if err != nil {
		_ = root.Remove(tmp)
		return "", err
	}
	return tmp, nil
}

package main

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

//go:embed owner/index.html owner/owner.css owner/owner.js
var ownerAssets embed.FS

const ownerDemoLinks = `<nav class="owner-links" aria-label="电脑端设置演示">
<div><b>电脑端设置演示</b><span> 仅操作临时样例，不改变工作区里的站点。</span></div>
<a href="/owner/windows/" target="_blank" rel="noopener noreferrer">Windows 设置 ↗</a>
<a href="/owner/mac/" target="_blank" rel="noopener noreferrer">macOS 设置 ↗</a>
</nav>`

// An owner page never receives a zoneSession, a workspace path or a toolset.
// Each platform owns a single disposable panel, created on its first API call.
type ownerHTTP struct {
	host, base string
	mac        bool
	mu         sync.Mutex
	panel      *operatorPanel
	closed     bool
}

func newOwnerHTTP(host, base string, mac bool) *ownerHTTP {
	return &ownerHTTP{host: host, base: base, mac: mac}
}

func (p *localPanel) mountOwners() {
	p.owners = []*ownerHTTP{
		newOwnerHTTP(p.host, "/owner/windows/", false),
		newOwnerHTTP(p.host, "/owner/mac/", true),
	}
}

func (p *localPanel) closeOwners() {
	for _, page := range p.owners {
		page.close()
	}
}

func (h *ownerHTTP) close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.closed = true
	if p := h.panel; p != nil {
		p.detach()
		p.closeDisk() // A clear may have replaced the initial disk.
		h.panel = nil
	}
}

func serveOwner(args []string) error {
	if len(args) > 1 || len(args) == 1 && args[0] != "mac" {
		return errors.New("usage: station -offline-owner [mac]")
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer ln.Close()
	app := newOwnerHTTP(ln.Addr().String(), "/", len(args) == 1)
	defer app.close()
	ctx, cancel := localPanelContext()
	defer cancel()
	return serveLocalPanelHTTP(ctx, ln, app)
}

// This is a closed list of page actions. In particular there is no general
// operatorRequest endpoint and no route to a viewer session or a fixture.
func ownerMethods(path string) string {
	switch path {
	case "", "index.html", "owner.css", "owner.js",
		"api/state", "api/vm/tools":
		return "GET"
	case "api/vm/config":
		return "GET, POST"
	case "api/connection", "api/settings", "api/pair",
		"api/update/check", "api/install-update", "api/vm/start",
		"api/vm/stop", "api/vm/restart", "api/vm/tools/remove",
		"api/vm/verify", "api/vm/import-package", "api/vm/prepare-desktop",
		"api/vm/clear", "api/vm/reset-system", "api/vm/viewer",
		"demo/reconnect", "demo/paired":
		return "POST"
	}
	return ""
}

func (h *ownerHTTP) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	headers := localPageHeaders(w)
	path, ok := strings.CutPrefix(r.URL.Path, h.base)
	if !ok || r.Host != h.host || r.URL.RawPath != "" || r.URL.IsAbs() ||
		r.URL.RawQuery != "" || r.URL.ForceQuery || r.RequestURI != r.URL.Path {
		http.Error(w, "无效的本机请求", http.StatusForbidden)
		return
	}
	origins := r.Header.Values("Origin")
	if r.Method == http.MethodPost || len(origins) > 0 {
		if len(origins) != 1 || origins[0] != "http://"+h.host {
			http.Error(w, "只接受本机页面请求", http.StatusForbidden)
			return
		}
	}
	allowed := ownerMethods(path)
	if allowed == "" {
		http.NotFound(w, r)
		return
	}
	if r.Method != "GET" && r.Method != "POST" || allowed != "GET, POST" && allowed != r.Method {
		headers.Set("Allow", allowed)
		http.Error(w, "请求方式不正确", http.StatusMethodNotAllowed)
		return
	}
	q := operatorRequest{Method: r.Method, Path: "/" + path}
	if r.Method == http.MethodGet {
		if r.ContentLength != 0 || len(r.TransferEncoding) != 0 {
			http.Error(w, "读取状态时不应提交参数", http.StatusBadRequest)
			return
		}
		if !strings.HasPrefix(path, "api/") {
			if path == "" {
				path = "index.html"
			}
			body, err := ownerAssets.ReadFile("owner/" + path)
			if err != nil {
				http.NotFound(w, r)
				return
			}
			kind := map[string]string{"index.html": "text/html", "owner.css": "text/css", "owner.js": "text/javascript"}
			headers.Set("Content-Type", kind[path]+"; charset=utf-8")
			_, _ = w.Write(body)
			return
		}
	} else if !ownerPost(w, r, &q) {
		return
	}
	answer, err := h.call(r.Context(), q)
	if err != nil {
		http.Error(w, "无法访问本机演示会话", http.StatusInternalServerError)
		return
	}
	for _, key := range []string{"Content-Type", "X-VM-Confirm", "Allow"} {
		if value := answer.Header[key]; value != "" {
			headers.Set(key, value)
		}
	}
	if answer.Status == http.StatusNoContent {
		w.WriteHeader(answer.Status)
		return
	}
	var data []byte
	switch value := answer.Body.(type) {
	case json.RawMessage:
		data = value
	case string:
		headers.Set("Content-Type", "text/plain; charset=utf-8")
		data = []byte(value)
	default:
		http.Error(w, "无效的本机演示结果", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(answer.Status)
	_, _ = w.Write(data)
}

const ownerBodyLimit = 4096

func ownerPost(w http.ResponseWriter, r *http.Request, q *operatorRequest) bool {
	if v := r.Header.Values("X-Study-Owner"); len(v) != 1 || v[0] != "1" {
		http.Error(w, "只接受本机设置页面请求", http.StatusForbidden)
		return false
	}
	kind, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || len(r.Header.Values("Content-Type")) != 1 || kind != "application/json" ||
		len(params) != 0 && !(len(params) == 1 && strings.EqualFold(params["charset"], "utf-8")) ||
		len(r.Header.Values("Content-Encoding")) != 0 {
		http.Error(w, "只接受 JSON 请求", http.StatusUnsupportedMediaType)
		return false
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, ownerBodyLimit+1))
	if len(body) > ownerBodyLimit {
		http.Error(w, "设置请求过长", http.StatusRequestEntityTooLarge)
		return false
	}
	var fields map[string]json.RawMessage
	if err == nil && utf8.Valid(body) && json.Unmarshal(body, &fields) == nil && fields != nil &&
		nativeUnique(json.NewDecoder(bytes.NewReader(body)), 0, true) {
		switch q.Path {
		case "/api/pair":
			apply := string(fields["apply"])
			if len(fields) == 1 && (apply == "false" || apply == "true") {
				q.Path += "?name=qa-owner.lcs"
				if apply == "true" {
					q.Path += "&apply=1"
				}
				q.Binary = []byte(`{"fixture":"offline-v1","pairId":"qa-owner","zone":"qa_demo","label":"演示隔离区","expires":"9999-12-31T23:59:59Z"}`)
				return true
			}
		case "/api/vm/import-package":
			if len(fields) == 0 {
				q.Path += "?name=qa-guest.zip"
				q.Sample = "qa-guest.zip"
				return true
			}
		case "/demo/reconnect", "/demo/paired", "/api/update/check":
			if len(fields) == 0 {
				q.Body = body
				return true
			}
		default:
			// Ordinary actions retain the field and state checks in operatorPanel.
			q.Body = body
			return true
		}
	}
	http.Error(w, "无效的设置参数", http.StatusBadRequest)
	return false
}

func (h *ownerHTTP) call(ctx context.Context, q operatorRequest) (operatorReply, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return operatorReply{Status: 503, Body: "演示会话已结束"}, nil
	}
	if err := ctx.Err(); err != nil {
		return operatorReply{}, err
	}
	now := time.Now()
	if h.panel == nil {
		p := newPanel(now, nil)
		if h.mac {
			p.update.Platform = "darwin"
			p.pairing.Mac = true
		}
		if err := p.replaceDisk(true); err != nil {
			return operatorReply{}, err
		}
		h.panel = p
	}
	p := h.panel
	switch q.Path {
	case "/demo/reconnect":
		// Read and complete the same pending event under this session's lock.
		// Neither the pending identity nor the simulated tiers are supplied by
		// the browser, and the transient nonce never leaves the panel.
		reply, err := p.call(ctx, now, operatorRequest{Method: "FIXTURE", Path: "connection.request"})
		if err != nil || reply.Status != 200 {
			return reply, err
		}
		pending, ok := reply.Body.(operatorReconnect)
		if !ok {
			return operatorReply{}, errors.New("invalid pending reconnect")
		}
		body, err := json.Marshal(map[string]any{"epoch": pending.Epoch, "nonce": pending.Nonce, "allowed": []string{"task", "native"}})
		if err != nil {
			return operatorReply{}, err
		}
		q = operatorRequest{Method: "FIXTURE", Path: "connection.confirm", Body: body}
	case "/demo/paired":
		q = operatorRequest{Method: "FIXTURE", Path: "pair.complete", Body: json.RawMessage(`{"pairId":"qa-owner","ok":true}`)}
	default:
		return p.call(ctx, now, q)
	}
	reply, err := p.call(ctx, now, q)
	if err != nil || reply.Status != 200 {
		return reply, err
	}
	return p.call(ctx, now, operatorRequest{Method: "GET", Path: "/api/state"})
}

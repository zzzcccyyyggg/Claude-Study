package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
)

// Exercise the handlers in memory. No TCP listener or browser process.
const ownerTestHost = "127.0.0.1:32970"

func ownerTestRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for _, key := range []string{"TEMP", "TMP", "TMPDIR"} {
		t.Setenv(key, root)
	}
	return root
}

func ownerTestRequest(method, path, body string) *http.Request {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Host = ownerTestHost
	if method == "POST" {
		r.Header.Set("Origin", "http://"+ownerTestHost)
		r.Header.Set("Content-Type", "application/json; charset=utf-8")
		r.Header.Set("X-Study-Owner", "1")
	}
	return r
}

func ownerTestSend(h http.Handler, r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func ownerTestAPI(t *testing.T, h http.Handler, base string) func(string, string, int) map[string]any {
	t.Helper()
	return func(path, body string, code int) map[string]any {
		t.Helper()
		method := "GET"
		if body != "" {
			method = "POST"
		}
		w := ownerTestSend(h, ownerTestRequest(method, base+path, body))
		kind := w.Header().Get("Content-Type")
		if w.Code != code {
			t.Fatalf("%s %s%s: got %d, want %d: %s", method, base, path, w.Code, code, w.Body)
		}
		if code == 204 {
			if w.Body.Len() != 0 || kind != "" {
				t.Fatalf("%s: 204 has a body or content type", path)
			}
			return nil
		}
		if code != 200 {
			if kind != "text/plain; charset=utf-8" || w.Body.Len() == 0 {
				t.Fatalf("%s: expected a plain text error: %q %s", path, kind, w.Body)
			}
			return nil
		}
		var result map[string]any
		if kind != "application/json" || json.Unmarshal(w.Body.Bytes(), &result) != nil || result == nil ||
			result["body"] != nil || result["headers"] != nil || result["nonce"] != nil || result["epoch"] != nil {
			t.Fatalf("%s: unexpected response: %q %s", path, kind, w.Body)
		}
		return result
	}
}

func TestOwnerHTTPSettingsAndPower(t *testing.T) {
	ownerTestRoot(t)
	h := newOwnerHTTP(ownerTestHost, "/", false)
	defer h.close()
	call := ownerTestAPI(t, h, "/")
	home := call("api/state", "", 200)
	if home["vm_state"] != "off" || home["platform"] != "windows" || home["version"] != "1.6.7" ||
		home["disk_token"] != nil || home["settings"] == nil || home["can_switch"] != true {
		t.Fatal(home)
	}
	call("api/vm/tools", "", 409)
	call("api/vm/viewer", "{}", 409)
	// A healthy installation passes even before importing the sample.
	call("api/vm/verify", `{"local_only":true}`, 200)
	if call("api/vm/import-package", "{}", 200)["ok"] != true || call("api/vm/verify", `{"local_only":true}`, 200)["ok"] != true {
		t.Fatal("built-in inert archive not accepted")
	}
	call("api/settings", `{"tiers":["task","native"],"paused":false,"update_disabled":false,"max_jobs":4,"cpu_percent":50,"memory_mb":4096,"folder_gb":100}`, 200)
	if call("api/vm/start", "{}", 200)["vm_state"] != "running" {
		t.Fatal("start did not return the updated home")
	}
	call("api/vm/prepare-desktop", "{}", 200)
	call("api/vm/config", `{"memory_mb":3072}`, 200)
	call("api/vm/restart", `{"confirm":true}`, 200)
	if home := call("api/state", "", 200); home["vm_desktop"] != "attached" || home["vm_memory_mb"] != float64(3072) {
		t.Fatal(home)
	}
	if url, _ := call("api/vm/viewer", "{}", 200)["url"].(string); !strings.HasPrefix(url, "about:blank#") {
		t.Fatal("unexpected viewer target")
	}
	call("api/vm/viewer", "{}", 409)
	h.panel.view.Activity.Jobs = 1
	for _, path := range []string{"/api/vm/stop", "/api/vm/restart"} {
		w := ownerTestSend(h, ownerTestRequest("POST", path, "{}"))
		if w.Code != 409 || w.Header().Get("X-VM-Confirm") != "required" ||
			w.Body.String() != "正在使用虚拟机的任务、文件传输或网页连接会中断。" {
			t.Fatalf("missing confirmation on %s: %d %s", path, w.Code, w.Body)
		}
	}
	if call("api/vm/stop", `{"confirm":true}`, 200)["vm_state"] != "off" {
		t.Fatal("confirmed shutdown did not return home")
	}
	config := call("api/vm/config", "", 200)
	call("api/vm/reset-system", fmt.Sprintf(`{"confirm":true,"disk_token":%q}`, config["disk_token"]), 200)
	if call("api/state", "", 200)["vm_state"] != "running" {
		t.Fatal("reset did not start VM")
	}
}

func TestOwnerHTTPDemoIsolationAndCleanup(t *testing.T) {
	root := ownerTestRoot(t)
	count := func(want int) {
		t.Helper()
		found, err := os.ReadDir(root)
		if err != nil || len(found) != want {
			t.Fatalf("temporary disks: got %v, want %d (%v)", found, want, err)
		}
		for _, entry := range found {
			if !entry.IsDir() || !strings.HasPrefix(entry.Name(), "wscompute-panel-") {
				t.Fatalf("unexpected output %q", entry.Name())
			}
		}
	}
	// A normal panel has no pages. The demo handlers use no zone state.
	app := &localPanel{host: ownerTestHost}
	if w := ownerTestSend(app, ownerTestRequest("GET", "/owner/windows/", "")); w.Code == 200 {
		t.Fatal("ordinary panel exposed the owner page")
	}
	app.mountOwners()
	defer app.closeOwners()
	count(0)
	win := ownerTestAPI(t, app, "/owner/windows/")
	mac := ownerTestAPI(t, app, "/owner/mac/")
	if win("api/state", "", 200)["platform"] != "windows" {
		t.Fatal("wrong Windows page")
	}
	count(1)
	if mac("api/state", "", 200)["platform"] != "darwin" {
		t.Fatal("wrong macOS page")
	}
	count(2)
	win("api/update/check", "{}", 200)
	if win("api/state", "", 200)["update_ready"] != "1.6.8" || mac("api/state", "", 200)["update_ready"] != nil {
		t.Fatal("update state leaked")
	}
	win("api/install-update", `{"version":"1.6.8"}`, 404)
	mac("api/install-update", `{"version":"1.6.8"}`, 409)
	mac("api/update/check", "{}", 200)
	mac("api/install-update", `{"version":"1.6.8"}`, 204)
	win("api/vm/start", "{}", 200)
	win("api/vm/tools/remove", `{"kind":"apt","name":"jq"}`, 200)
	if mac("api/state", "", 200)["vm_state"] != "off" {
		t.Fatal("power state leaked")
	}
	mac("api/vm/start", "{}", 200)
	if len(win("api/vm/tools", "", 200)["tools"].([]any)) != 1 || len(mac("api/vm/tools", "", 200)["tools"].([]any)) != 2 {
		t.Fatal("tool receipts not independent")
	}
	win("api/vm/stop", "{}", 200)
	clear := fmt.Sprintf(`{"confirm":true,"disk_token":%q}`, win("api/vm/config", "", 200)["disk_token"])
	mac("api/vm/stop", "{}", 200)
	mac("api/vm/clear", clear, 409)
	win("api/vm/clear", clear, 200)
	win("api/vm/clear", clear, 409)
	count(2)
	win("api/vm/start", "{}", 200)
	mac("api/vm/start", "{}", 200)
	if len(win("api/vm/tools", "", 200)["tools"].([]any)) != 0 || len(mac("api/vm/tools", "", 200)["tools"].([]any)) != 2 {
		t.Fatal("clearing one disk affected the wrong tools")
	}
	app.closeOwners()
	win("api/state", "", 503)
	mac("api/state", "", 503)
	count(0)
}

func TestOwnerHTTPPendingEvents(t *testing.T) {
	ownerTestRoot(t)
	for _, mac := range []bool{false, true} {
		h := newOwnerHTTP(ownerTestHost, "/", mac)
		defer h.close()
		call := ownerTestAPI(t, h, "/")
		call("demo/reconnect", "{}", 409)
		call("demo/paired", "{}", 409)
		call("api/connection", `{"disconnected":true}`, 200)
		call("demo/reconnect", "{}", 409)
		call("api/connection", `{"disconnected":false}`, 200)
		call("api/vm/start", "{}", 409)
		home := call("demo/reconnect", "{}", 200)
		status := home["status"].(map[string]any)
		if status["online"] != true || fmt.Sprint(status["effective"]) != "[task native]" || home["settings"] == nil {
			t.Fatal(home)
		}
		call("demo/reconnect", "{}", 409)
		preview := call("api/pair", `{"apply":false}`, 200)
		if preview["pairId"] != "qa-owner" || preview["zone"] != "qa_demo" || preview["forever"] != true ||
			preview["label"] != "演示隔离区" || preview["expires"] != "9999-12-31T23:59:59Z" {
			t.Fatal(preview)
		}
		call("demo/paired", "{}", 409)
		call("api/pair", `{"apply":true}`, 200)
		call("api/pair", `{"apply":true}`, 409)
		if pair := call("api/state", "", 200)["pair"].(map[string]any); pair["pending"] != true {
			t.Fatal(pair)
		}
		call("api/connection", `{"disconnected":true}`, 200)
		if pair := call("demo/paired", "{}", 200)["pair"].(map[string]any); pair["code"] != "stale" || pair["ok"] != false {
			t.Fatal(pair)
		}
		call("api/connection", `{"disconnected":false}`, 200)
		call("api/pair", `{"apply":true}`, 200)
		home = call("demo/paired", "{}", 200)
		status = home["status"].(map[string]any)
		if home["pair"].(map[string]any)["ok"] != true || status["online"] != false || home["label"] != "演示隔离区" ||
			fmt.Sprint(status["effective"]) != "[]" || home["settings"] == nil {
			t.Fatal(home)
		}
		call("demo/paired", "{}", 409)
		call("demo/reconnect", "{}", 409)
		call("api/vm/start", "{}", 409)
	}
}

func TestOwnerHTTPConcurrentReceipt(t *testing.T) {
	ownerTestRoot(t)
	h := newOwnerHTTP(ownerTestHost, "/", false)
	defer h.close()
	call := ownerTestAPI(t, h, "/")
	call("api/connection", `{"disconnected":true}`, 200)
	call("api/connection", `{"disconnected":false}`, 200)
	start := make(chan struct{})
	const attempts = 12
	results := make(chan int, attempts)
	var wg sync.WaitGroup
	for range attempts {
		wg.Go(func() {
			<-start
			results <- ownerTestSend(h, ownerTestRequest("POST", "/demo/reconnect", "{}")).Code
		})
	}
	close(start)
	wg.Wait()
	close(results)
	counts := map[int]int{}
	for code := range results {
		counts[code]++
	}
	if counts[200] != 1 || counts[409] != attempts-1 {
		t.Fatal(counts)
	}
}

func TestOwnerHTTPStaticAndRoutes(t *testing.T) {
	ownerTestRoot(t)
	for _, base := range []string{"/", "/owner/windows/", "/owner/mac/"} {
		h := newOwnerHTTP(ownerTestHost, base, base == "/owner/mac/")
		defer h.close()
		for path, kind := range map[string]string{"": "text/html", "index.html": "text/html", "owner.css": "text/css", "owner.js": "text/javascript"} {
			w := ownerTestSend(h, ownerTestRequest("GET", base+path, ""))
			head := w.Header()
			csp := head.Get("Content-Security-Policy")
			if w.Code != 200 || head.Get("Content-Type") != kind+"; charset=utf-8" || head.Get("X-Frame-Options") != "DENY" ||
				head.Get("X-Content-Type-Options") != "nosniff" || head.Get("Referrer-Policy") != "no-referrer" ||
				head.Get("Cache-Control") != "no-store" || strings.Contains(csp, "unsafe-") {
				t.Fatal(base, path, head)
			}
			for _, directive := range []string{"default-src 'none'", "script-src 'self'", "style-src 'self'", "connect-src 'self'", "frame-ancestors 'none'", "base-uri 'none'", "form-action 'none'"} {
				if !strings.Contains(csp, directive) {
					t.Fatalf("missing %s on %s%s", directive, base, path)
				}
			}
		}
		for _, x := range []struct {
			method, path, body string
			code               int
			allow              string
		}{
			{"HEAD", "owner.js", "", 405, "GET"},
			{"DELETE", "api/vm/config", "", 405, "GET, POST"},
			{"GET", "api/vm/start", "", 405, "POST"},
			{"POST", "api/state", "{}", 405, "GET"},
			{"POST", "index.html", "{}", 405, "GET"},
			{"OPTIONS", "demo/paired", "", 405, "POST"},
			{"GET", "api/state", "{}", 400, ""},
			{"GET", "api/state?", "", 403, ""},
			{"GET", "api/st%61te", "", 403, ""},
			{"GET", "api%2Fstate", "", 403, ""},
			{"POST", "api/pair?name=x.lcs", "{}", 403, ""},
			{"POST", "api/vm/import-package?name=x.zip", "{}", 403, ""},
			{"GET", "../owner.js", "", 404, ""},
			{"GET", "/api/state", "", 404, ""},
			{"GET", "api/state/", "", 404, ""},
			{"POST", "pair.complete", "{}", 404, ""},
			{"POST", "connection.confirm", "{}", 404, ""},
			{"POST", "claim", "{}", 404, ""},
			{"POST", "api/event", "{}", 404, ""},
			{"POST", "api/vm/exec", "{}", 404, ""},
			{"POST", "demo/request", "{}", 404, ""},
		} {
			w := ownerTestSend(h, ownerTestRequest(x.method, base+x.path, x.body))
			if w.Code != x.code || w.Header().Get("Allow") != x.allow || w.Header().Get("Access-Control-Allow-Origin") != "" {
				t.Errorf("%s %s%s: %d %v", x.method, base, x.path, w.Code, w.Header())
			}
		}
		if h.panel != nil {
			t.Fatal("static and invalid routes created a disk")
		}
	}
}

func TestOwnerHTTPPostBoundary(t *testing.T) {
	ownerTestRoot(t)
	h := newOwnerHTTP(ownerTestHost, "/", false)
	defer h.close()
	for _, method := range []string{"GET", "POST"} {
		path := "/api/state"
		if method == "POST" {
			path = "/api/vm/start"
		}
		for _, bad := range []string{"host", "origin", "two origins", "absolute URL"} {
			r := ownerTestRequest(method, path, "")
			switch bad {
			case "host":
				r.Host = "localhost:32970"
			case "origin":
				r.Header.Set("Origin", "null")
			case "two origins":
				r.Header.Set("Origin", "http://"+ownerTestHost)
				r.Header.Add("Origin", "http://"+ownerTestHost)
			case "absolute URL":
				r = ownerTestRequest(method, "http://"+ownerTestHost+path, "")
			}
			if got := ownerTestSend(h, r); got.Code != 403 {
				t.Fatal(method, bad, got.Code)
			}
		}
	}
	for _, x := range []struct {
		header, value string
		extra         bool
		code          int
	}{
		{"Origin", "", false, 403},
		{"X-Study-Owner", "", false, 403},
		{"X-Study-Owner", "1", true, 403},
		{"X-Study-Owner", "0", false, 403},
		{"Content-Type", "", false, 415},
		{"Content-Type", "application/octet-stream", false, 415},
		{"Content-Type", "application/json; charset=utf-16", false, 415},
		{"Content-Type", "application/json", true, 415},
		{"Content-Encoding", "gzip", false, 415},
	} {
		r := ownerTestRequest("POST", "/api/vm/start", "{}")
		if x.value == "" {
			r.Header.Del(x.header)
		} else if x.extra {
			r.Header.Add(x.header, x.value)
		} else {
			r.Header.Set(x.header, x.value)
		}
		r.Header.Set("X-Local-Panel", "1")
		if got := ownerTestSend(h, r); got.Code != x.code {
			t.Fatal(x, got.Code)
		}
	}
	for path, bodies := range map[string][]string{
		"api/vm/start":          {"", "null", "[]", "{}{}", "{\"x\":\"\xff\"}"},
		"api/pair":              {"{}", `{"apply":null}`, `{"Apply":true}`, `{"apply":"true"}`, `{"apply":false,"apply":true}`, `{"apply":true,"name":"qa-owner.lcs"}`},
		"api/vm/import-package": {`{"binary":"eA=="}`, `{"sample":"qa-guest.zip"}`, `{"name":"qa-guest.zip"}`},
		"api/update/check":      {`{"version":"1.6.8"}`},
		"demo/paired":           {`{"ok":true}`, `{"pairId":"qa-owner"}`},
		"demo/reconnect":        {`{"allowed":["task"]}`, `{"method":"FIXTURE","path":"connection.confirm"}`},
	} {
		for _, body := range bodies {
			w := ownerTestSend(h, ownerTestRequest("POST", "/"+path, body))
			if w.Code != 400 {
				t.Fatal(path, body, w.Code)
			}
		}
	}
	r := ownerTestRequest("POST", "/api/vm/start", "{}"+strings.Repeat(" ", ownerBodyLimit-1))
	r.ContentLength = -1
	if w := ownerTestSend(h, r); w.Code != 413 || h.panel != nil {
		t.Fatalf("invalid request initialized the panel or bypassed size limit: %d", w.Code)
	}
	r = ownerTestRequest("POST", "/api/vm/start", "{}"+strings.Repeat(" ", ownerBodyLimit-2))
	r.Header.Set("Content-Type", "application/json")
	if w := ownerTestSend(h, r); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	call := ownerTestAPI(t, h, "/")
	call("api/vm/tools/remove", `{"kind":"fixed","name":"go@1.26","path":"outside"}`, 400)
	call("api/vm/config", `{"shell":true}`, 400)
	call("api/connection", `{"disconnected":true,"allowed":["native"]}`, 400)
	if call("api/state", "", 200)["vm_state"] != "running" {
		t.Fatal("invalid command changed owner state")
	}
}

func TestOwnerHTTPDemoLinks(t *testing.T) {
	ownerTestRoot(t)
	app := &localPanel{host: ownerTestHost, z: new(zoneSession)}
	for _, demo := range []bool{false, true} {
		if demo {
			app.mountOwners()
			defer app.closeOwners()
		}
		for _, path := range []string{"/", "/index.html"} {
			w := ownerTestSend(app, ownerTestRequest("GET", path, ""))
			if w.Code != 200 {
				t.Fatal(w.Code)
			}
			for _, platform := range []string{"windows", "mac"} {
				link := `href="/owner/` + platform + `/" target="_blank" rel="noopener noreferrer"`
				if strings.Contains(w.Body.String(), link) != demo {
					t.Fatalf("demo %t, link %s", demo, link)
				}
			}
		}
	}
	for _, page := range app.owners {
		for _, path := range []string{"", "owner.js", "owner.css"} {
			w := ownerTestSend(app, ownerTestRequest("GET", page.base+path, ""))
			body := w.Body.String()
			if w.Code != 200 || len(strings.TrimSpace(body)) == 0 {
				t.Fatalf("missing asset %s%s", page.base, path)
			}
			if path == "" {
				for _, asset := range []string{`src="owner.js"`, `href="owner.css"`, `id="configPower"`, `id="powerVM"`, `id="statusTitle"`} {
					if strings.Count(body, asset) != 1 {
						t.Errorf("page needs a single %s", asset)
					}
				}
			}
		}
		if page.panel != nil {
			t.Fatal("loading the settings page allocated a disk")
		}
	}
}

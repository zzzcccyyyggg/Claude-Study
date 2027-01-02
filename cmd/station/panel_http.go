package main

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"wscompute/station"
	"wscompute/workspace"
)

//go:embed panel/index.html panel/panel.js panel/panel.css
var panelAssets embed.FS

type localPanel struct {
	bridgeCache     map[string]*panelHeartbeat
	enqueueBridge   func(func())
	computeCache    panelComputeCache
	memoryCache     map[string]panelMemory
	storeFailed     bool
	ocr             *localOCR
	owners          []*ownerHTTP
	mu              sync.Mutex
	host            string
	z               *zoneSession
	firstAllocation map[string]uint32
	targets         map[string]panelTarget
	stationEdits    map[stationEditKey]stationEditTag
}

// A number such as ws02 may be allocated again. The header distinguishes
// allocations without changing the zone event wire format or stored history.
// Called with p.mu held, before the current request can replace the route.
func (p *localPanel) allocationHeader() string {
	if p.z.zoneRoute == nil || p.z.comm == "" {
		return ""
	}
	if p.firstAllocation == nil {
		p.firstAllocation = make(map[string]uint32)
	}
	if _, ok := p.firstAllocation[p.z.comm]; !ok {
		p.firstAllocation[p.z.comm] = p.z.allocation
	}
	return strconv.FormatUint(uint64(p.z.allocation), 10)
}

func servePanel(demo bool) error {
	return servePanelWithOCR(demo, nil)
}

func servePanelWithOCR(demo bool, ocr *localOCR) error {
	return servePanelTools(demo, ocr, stationToolset{})
}

func servePanelTools(demo bool, ocr *localOCR, tools stationToolset) error {
	var z *zoneSession
	var err error
	if demo {
		z, err = newZones()
		if err != nil {
			return err
		}
	} else {
		z = newZoneHost(workspace.New())
	}
	// A synthetic release catalog gives the browser the same update path
	// without ever checking the machine or contacting a package source.
	if demo {
		if _, e := z.cleanup.Apply("scan", []byte(panelStorageSample), z.manager.List()); e != nil {
			z.close()
			return e
		}
		installed, latest := "1.4.249", "1.4.297"
		if _, e := z.orcaRuntime.Apply("status", workspace.OrcaRuntimeInput{
			Installed: &installed, Latest: &latest, SHA256: strings.Repeat("a", 64), Now: z.now.Unix(),
		}, z.manager.List()); e != nil {
			z.close()
			return e
		}
	}
	z.tools = tools
	return servePanelSessionMode(z, ocr, demo && ocr == nil)
}

func servePanelSession(z *zoneSession, ocr *localOCR) error {
	return servePanelSessionMode(z, ocr, false)
}

func servePanelSessionMode(z *zoneSession, ocr *localOCR, owners bool) error {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		z.close()
		return err
	}
	defer ln.Close()
	z.processes = true
	app := &localPanel{host: ln.Addr().String(), z: z, ocr: ocr}
	if owners {
		app.mountOwners()
		defer app.closeOwners()
	}
	ctx, cancel := localPanelContext()
	defer cancel()
	stopPoll := app.startStationPoll(ctx)
	err = serveLocalPanelHTTP(ctx, ln, app)
	stopPoll()
	app.stopComputeCache()
	z.close()
	return err
}

func localPanelContext() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
}

func serveLocalPanelHTTP(ctx context.Context, ln net.Listener, app http.Handler) error {
	srv := &http.Server{Handler: app, ReadHeaderTimeout: 4 * time.Second, ReadTimeout: 10 * time.Second, IdleTimeout: 45 * time.Second, WriteTimeout: 130 * time.Second, MaxHeaderBytes: 16384}
	stop := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = srv.Shutdown(context.Background())
		case <-stop:
		}
	}()
	fmt.Println("http://" + ln.Addr().String() + "/")
	err := srv.Serve(ln)
	close(stop)
	_ = srv.Shutdown(context.Background())
	if err == http.ErrServerClosed {
		return nil
	}
	return err
}

func localPageHeaders(w http.ResponseWriter) http.Header {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; img-src 'self' data:; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	return h
}

func (p *localPanel) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	for _, page := range p.owners {
		if strings.HasPrefix(r.URL.Path, page.base) {
			page.ServeHTTP(w, r)
			return
		}
	}
	h := localPageHeaders(w)
	apiPath := r.URL.Path
	if r.URL.RawQuery != "" && r.Method == http.MethodGet && apiPath == "/api/client-script" {
		apiPath += "?" + r.URL.RawQuery
	}
	if r.Host != p.host || r.URL.RawQuery != "" && apiPath == r.URL.Path || r.URL.RawPath != "" || r.URL.IsAbs() {
		http.Error(w, "Invalid request", http.StatusForbidden)
		return
	}
	h.Set("Content-Type", "application/json; charset=utf-8")
	reply := func(code int, msg any) {
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(msg)
	}
	reject := func(code int, reason string) { reply(code, row{"error": row{"code": reason}}) }
	if r.Method != http.MethodPost && r.Method != http.MethodGet {
		reject(405, "METHOD")
		return
	}
	// A local GET may omit Origin. If present, require a single exact match
	// for the document, assets, and JSON routes alike.
	origins := r.Header.Values("Origin")
	if r.Method == http.MethodPost || len(origins) != 0 {
		if len(origins) != 1 || origins[0] != "http://"+p.host {
			reject(403, "LOCAL_REQUEST_REQUIRED")
			return
		}
	}
	var editKey stationEditKey
	var editLabel string
	var desktopOnline *zoneInput
	if values := r.Header.Values(stationEditHeader); len(values) != 0 {
		route := desktopRoute.FindStringSubmatch(apiPath)
		if len(values) != 1 || !stationEditFormat.MatchString(values[0]) || r.Method != http.MethodPost {
			reject(400, "BAD_REQUEST")
			return
		}
		editLabel = values[0]
		switch {
		case route != nil && route[3] != "state":
			editKey = stationEditKey{route[1], int(route[2][0] - '0')}
		case apiPath == "/lab/event":
			desktopOnline = new(zoneInput)
		default:
			reject(400, "BAD_REQUEST")
			return
		}
	}
	observations := r.Header.Values(stationActivityHeader)
	if len(observations) > 0 && (editLabel == "" || len(observations) != 1 || !stationActivityFormat.MatchString(observations[0])) {
		reject(400, "BAD_REQUEST")
		return
	}
	if r.Method == http.MethodGet {
		path := r.URL.Path
		if path == "/" {
			path = "/index.html"
		}
		if path == "/index.html" || path == "/panel.css" || path == "/panel.js" {
			data, e := panelAssets.ReadFile("panel" + path)
			if e != nil {
				http.NotFound(w, r)
				return
			}
			types := map[string]string{"/index.html": "text/html", "/panel.css": "text/css", "/panel.js": "text/javascript"}
			h.Set("Content-Type", types[path]+"; charset=utf-8")
			if path == "/index.html" && p.z.store != nil {
				data = persistentPage(data)
			} else if path == "/index.html" && len(p.owners) != 0 {
				data = []byte(strings.Replace(string(data), "<!--owner-demo-->", ownerDemoLinks, 1))
			}
			_, _ = w.Write(data)
			return
		}
	}
	if r.Header.Get("X-Local-Panel") != "1" || r.Method == http.MethodPost && r.Header.Get("Content-Type") != "application/json" {
		reject(403, "LOCAL_REQUEST_REQUIRED")
		return
	}
	var body []byte
	comm := r.Header.Values("X-Local-Comm")
	if r.Method == "POST" {
		limit := int64(64 << 10)
		if (r.URL.Path == "/lab/event" || r.URL.Path == "/lab/recognize") && len(comm) == 1 && comm[0] != "" {
			limit = 3 << 20 // one PNG plus its OCR observations
		}
		raw, e := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
		// Only the workspace port action accepts a POST without JSON.
		// Preserve normal host, origin, method and content-type checks.
		_, autoPort := panelPortTarget(r.Method, apiPath)
		if e != nil || !json.Valid(raw) && !(autoPort && len(raw) == 0) {
			reject(400, "BAD_REQUEST")
			return
		}
		body = raw
	}
	if desktopOnline != nil {
		var mark struct {
			Op   string `json:"op"`
			ID   string `json:"id"`
			Slot int    `json:"slot"`
		}
		if station.DecodeStrict(body, &mark) != nil || mark.Op != "stations" || mark.ID == "" || mark.Slot < 1 || mark.Slot > 3 {
			reject(400, "BAD_REQUEST")
			return
		}
		editKey = stationEditKey{mark.ID, mark.Slot}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.storeFailed {
		reject(503, "STORE_FAILED")
		return
	}
	// A round trip through another communication area also invalidates
	// an old form, even when the user selects the original area again.
	route := p.z.zoneRoute
	defer func() {
		if p.z.zoneRoute != route {
			clear(p.stationEdits)
		}
	}()
	if editLabel != "" {
		expected := p.currentStationEdit(editKey, editLabel)
		if expected == nil {
			reject(409, "STALE_STATION")
			return
		}
		if len(observations) > 0 {
			d, err := p.z.manager.DesktopStation(editKey.work, editKey.slot)
			if err != nil || p.stationActivity(d) != observations[0] {
				reject(409, "STALE_ACTIVITY")
				return
			}
		}
		if desktopOnline != nil {
			var ok bool
			*desktopOnline, ok = p.onlineEvent(editKey)
			if !ok {
				reject(409, "STALE_STATION")
				return
			}
		} else {
			r = r.WithContext(context.WithValue(r.Context(), stationEditContext{}, expected))
		}
	}
	// Older clients send the original JSON alone. A marked request must
	// match before perform can journal an event or allocate a new area.
	if labels := r.Header.Values(panelTargetHeader); len(labels) != 0 {
		if r.Method != http.MethodPost || apiPath != "/api/workspaces" {
			reject(400, "BAD_REQUEST")
			return
		}
		draft, err := workspace.ParsePanelCreate(body)
		if err != nil || draft.Request.Role != workspace.Comm {
			reject(400, "BAD_REQUEST")
			return
		}
		if len(labels) != 1 || !p.currentTarget(draft.Request.Target, labels[0]) {
			reject(409, "STALE_TARGET")
			return
		}
	}
	if r.Method == http.MethodPost && apiPath == "/lab/memory" {
		result, status, code := p.observeMemory(body)
		if code != "" {
			reject(status, code)
			return
		}
		reply(status, result)
		return
	}
	if r.Method == http.MethodPost && len(p.memoryCache) != 0 {
		// Even a partially failed operation may have stopped a workspace.
		defer p.pruneMemory()
	}
	allocation := p.allocationHeader()
	if apiPath == "/lab/download" && r.Method == http.MethodPost {
		// A filename or a recycled workspace ID cannot identify a recipient.
		tokens := r.Header.Values("X-Local-Allocation")
		if len(comm) != 1 || comm[0] == "" || allocation == "" || comm[0] != p.z.comm || len(tokens) != 1 || tokens[0] != allocation {
			reject(409, "STALE_ROUTE")
			return
		}
		var q panelDownloadRequest
		if station.DecodeStrict(body, &q) != nil || q.Peer == "" {
			reject(400, "BAD_REQUEST")
			return
		}
		data, ok := p.download(q)
		if !ok {
			reject(409, "PRECONDITION")
			return
		}
		reply(200, data)
		return
	}
	checkSelection := func(query bool) bool {
		if len(comm) != 1 || comm[0] == "" || comm[0] != p.z.comm {
			reject(409, "PRECONDITION")
			return false
		}
		// Legacy clients may read the current layout or use an ID that has
		// never been recycled. After reuse, a write or scan must be bound.
		values := r.Header.Values("X-Local-Allocation")
		if len(values) == 0 && (query || p.firstAllocation[p.z.comm] == p.z.allocation) {
			return true
		}
		if len(values) != 1 || values[0] != allocation {
			reject(409, "STALE_ALLOCATION")
			return false
		}
		return true
	}
	if r.URL.Path == "/lab/recognize" && r.Method == "POST" && p.ocr != nil {
		if !checkSelection(false) {
			return
		}
		result, code := p.recognize(r.Context(), body)
		if code != "" {
			reject(422, code)
			return
		}
		reply(200, result)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/api/") {
		result, ok := p.perform(r.Context(), zoneInput{Op: "panel-api", API: &panelRequest{Method: r.Method, Path: apiPath, Body: body}}, reject)
		if !ok {
			return
		}
		status := result["status"].(int)
		if result["ok"] == true {
			if d, ok := result["data"].(workspace.DesktopStation); ok {
				p.projectStationEdit(h, d, r.Method == http.MethodPost, editLabel != "")
			}
			if r.Method == http.MethodGet {
				result["data"] = p.projectWorkspaceRead(apiPath, result["data"])
				if apiPath == "/api/workspaces" {
					p.projectTargets(h)
				}
			}
			if r.Method == http.MethodGet && apiPath == "/api/host/clean" {
				scan, ok := result["data"].(workspace.HostCleanScan)
				if !ok {
					reject(500, "STEP_FAILED")
					return
				}
				result["data"] = panelStorageRead(scan)
			}
			p.projectCompute(r.Method, apiPath, result)
			p.projectHeartbeats(r.Method, apiPath, result["data"])
			if result["heartbeat_error"] != nil {
				w.Header().Set("X-Local-Heartbeat", "WRITE_FAILED")
			}
			if r.Method == http.MethodGet {
				p.projectMemory(apiPath, result["data"])
			}
			// The HTTP demo has no background service. Only after the update
			// has been admitted do we advance its local worker. The browser
			// fetches the final job state independently, including failures.
			if r.URL.Path == "/api/orca-runtime/update" && r.Method == "POST" {
				if _, ok := p.perform(r.Context(), zoneInput{Op: "admin", Admin: &adminInput{Argv: []string{"orca-runtime", "run"}}}, reject); !ok {
					return
				}
			}
			reply(status, result["data"])
		} else {
			reject(status, result["code"].(string))
		}
		return
	}
	if r.Method != "POST" || r.URL.Path != "/lab/event" {
		reject(404, "NOT_FOUND")
		return
	}
	var event zoneInput
	if desktopOnline != nil {
		event = *desktopOnline
	} else if station.DecodeStrict(body, &event) != nil || len(body) > 64<<10 && event.Op != "observe" || !browserEvent(event) {
		reject(400, "INVALID_EVENT")
		return
	}
	switch event.Op {
	case "calibrate", "calibration", "observe":
		if !checkSelection(event.Op == "calibration") {
			return
		}
	case "status", "stations", "use-comm":
		// Host queries and explicit choices never infer the current chat.
	default:
		// Another tab can switch the shared host between two async requests.
		// Check before touching either a queued reply or the simulated clock.
		tokens := r.Header.Values("X-Local-Allocation")
		if len(comm) > 0 || len(tokens) > 0 || len(p.z.routes) > 1 || p.z.comm != "" && p.firstAllocation[p.z.comm] != p.z.allocation {
			if len(comm) != 1 || comm[0] != p.z.comm || allocation == "" || len(tokens) != 1 || tokens[0] != allocation {
				reject(409, "STALE_ROUTE")
				return
			}
		}
	}
	// The selected station can change in a second tab even when the
	// communication allocation stays the same. Compare under p.mu. This
	// optional precondition cannot select a destination or grant access.
	if slots := r.Header.Values("X-Local-Station"); len(slots) != 0 {
		if len(slots) != 1 || p.z.zoneRoute == nil {
			reject(409, "STALE_ROUTE")
			return
		}
		active, err := p.z.manager.SelectStation(p.z.work, 0)
		if err != nil || active.Slot < 1 || strconv.Itoa(active.Slot) != slots[0] {
			reject(409, "STALE_ROUTE")
			return
		}
	}
	// This explicit button advances one normal cycle. It cannot inject a
	// screenshot, a receipt, a target change, or a clock value.
	if event.Op == "bridge-poll" {
		if p.z.wechat == nil {
			reject(409, "PRECONDITION")
			return
		}
		event = zoneInput{Op: "bridge-tick", Tick: &bridgeTickInput{ElapsedMS: 10000}}
	}
	data, ok := p.perform(r.Context(), event, reject)
	if !ok {
		return
	}
	if event.Op == "status" {
		if trial := p.z.panelPendingTrial(); trial != nil {
			data["trial"] = trial
		}
	}
	if event.Op == "calibration" && p.ocr != nil {
		data["ocr"] = true
	}
	if allocation != "" && (event.Op == "status" || event.Op == "calibration") {
		h.Set("X-Local-Allocation", allocation)
	}
	reply(200, data)
}

// Do not expose the full stdin API to the browser. It gets an isolated
// desktop, ordinary chat fixtures and four fixed operations on test data.
const panelJoin = "SELECT 区域, sum(件数) AS 合计 FROM 表1 JOIN 表2 USING (门店) GROUP BY 区域"

var sampleReport = regexp.MustCompile("^report-[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$")

func browserEvent(q zoneInput) bool {
	switch q.Op {
	case "calibration":
		return reflect.DeepEqual(q, zoneInput{Op: q.Op})
	case "calibrate":
		return q.Calibration != nil && q.Calibration.Window != nil && len(q.Calibration.Tracks) == 5 &&
			reflect.DeepEqual(q, zoneInput{Op: q.Op, Calibration: q.Calibration})
	case "observe":
		p := q.Panel
		if q.ID == "" || p == nil || p.Title != "" || len(p.Header) == 0 || len(p.PNG) == 0 || len(p.PNG) > 2<<20 ||
			!reflect.DeepEqual(q, zoneInput{Op: q.Op, ID: q.ID, Panel: p}) {
			return false
		}
		for _, e := range p.Evidence {
			if e.Fetch != nil {
				return false
			}
		}
		return true
	}
	if q.Panel != nil || q.Calibration != nil || q.Seen != nil || q.Days != 0 {
		return false
	}
	if q.Op == "assistant" {
		return q.ID != "" && q.Assistant != nil && reflect.DeepEqual(q, zoneInput{Op: "assistant", ID: q.ID, Assistant: &assistantInput{UseResult: q.Assistant.UseResult}})
	}
	if q.Op == "jobs" || q.Op == "runtime-status" {
		return reflect.DeepEqual(q, zoneInput{Op: q.Op})
	}
	if q.Op == "wait" {
		return slotJobID.MatchString(q.ID) && reflect.DeepEqual(q, zoneInput{Op: "wait", ID: q.ID})
	}
	if q.Op == "compute" {
		if q.Task == "表格查询" {
			// The browser can request one built-in example. Neither a query
			// editor nor a path to a local database is part of the HTTP API.
			return q.ID != "" && reflect.DeepEqual(q, zoneInput{
				Op: "compute", ID: q.ID, Task: "表格查询", Mode: "background", Params: []string{panelJoin},
			})
		}
		return q.ID != "" && (q.Task == "自检" || q.Task == "ZIP打包" || q.Task == "文件校验") && (q.Mode == "" || q.Mode == "background") && reflect.DeepEqual(q, zoneInput{Op: q.Op, ID: q.ID, Task: q.Task, Mode: q.Mode})
	}
	if q.Assistant != nil || q.Tick != nil || q.Output != nil && q.Op != "workspace-output" {
		return false
	}
	switch q.Op {
	case "mode-poll", "mode-status", "bridge-status", "bridge-poll":
		return reflect.DeepEqual(q, zoneInput{Op: q.Op})
	case "workspace-output":
		return q.Output != nil && q.Output.Action == "put" && q.Output.Name == "示例报告.txt" && q.Output.Fault == "" && sampleReport.Match(q.Output.Data)
	case "status", "use-comm", "stations", "select", "peek", "dispatch-peek", "ack", "advance":
		return true
	case "drain":
		return q.ID != "" && q.Mode == "" && q.Index >= 0 && q.Index < 16 && len(q.Delivery) == 1
	case "verify-delivery":
		return q.ID != "" && len(q.Delivery) > 0 && len(q.Delivery) <= 16
	case "message":
		return q.Mode == "" && q.Message != nil && q.Message.Fetch == nil && len(q.Message.Text) <= 4096
	case "act":
		return len(q.Params) == 0 && q.Answer == "" && (q.Task == "自检" || q.Task == "ZIP打包" || q.Task == "文件校验")
	}
	return false
}

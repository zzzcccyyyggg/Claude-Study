package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"wscompute/proto"
	"wscompute/workspace"
	"wscompute/wxbridge"
)

const (
	editFirst  = panelCollectionPath + desktopOne
	editSecond = panelCollectionPath + "/ws01/stations/2/"
)

func editFixture(t *testing.T) *localPanel {
	t.Helper()
	p := newPanelComputeFixture(t, false).p
	p.z.history = &zoneHistory{Version: 1, QueueClock: true, Epoch: p.z.now}
	return p
}

func editRequest(t *testing.T, path, body string, labels ...string) *http.Request {
	t.Helper()
	method := "POST"
	if body == "" {
		method = "GET"
	}
	r := panelFixtureRequest(t, method, path, body)
	for _, label := range labels {
		r.Header.Add(stationEditHeader, label)
	}
	return r
}

// Compare the response byte for byte with the pre-existing station DTO.
// Neither the edit label nor activity may get into JSON or the replay log.
func stationEditReply(t *testing.T, p *localPanel, r *http.Request, activity string) (workspace.DesktopStation, string) {
	t.Helper()
	out := panelRecord(t, p, r, 200)
	h := out.Header()
	label := h.Get(stationEditHeader)
	if len(h.Values(stationEditHeader)) != 1 || !stationEditFormat.MatchString(label) || len(h.Values(stationActivityHeader)) != 1 || h.Get(stationActivityHeader) != activity {
		t.Fatalf("station headers on %s: %v", r.URL, h)
	}
	match := desktopRoute.FindStringSubmatch(r.URL.Path)
	expected, err := p.z.manager.DesktopStation(match[1], int(match[2][0]-'0'))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(expected)
	if err != nil || !bytes.Equal(out.Body.Bytes(), append(raw, '\n')) || bytes.Contains(raw, []byte(label)) {
		t.Fatalf("station response did not match the saved preferences for %s: %.400s", r.URL, out.Body.Bytes())
	}
	return expected, label
}

func rejectStation(t *testing.T, p *localPanel, r *http.Request, status int, code string) {
	t.Helper()
	before := panelTargetHistory(t, p)
	out := panelRecord(t, p, r, status)
	if out.Body.String() != `{"error":{"code":"`+code+`"}}`+"\n" || out.Header().Get(stationEditHeader) != "" || out.Header().Get(stationActivityHeader) != "" {
		t.Fatalf("unexpected error for %s: %.260s", r.URL, out.Body.Bytes())
	}
	if !bytes.Equal(before, panelTargetHistory(t, p)) {
		t.Fatal("rejected request changed history")
	}
}

func TestPanelStationEditHTTP(t *testing.T) {
	p := editFixture(t)
	before := panelTargetHistory(t, p)
	get := func(base string) string {
		t.Helper()
		_, label := stationEditReply(t, p, editRequest(t, base+"state", ""), "unknown")
		return label
	}
	first, second := get(editFirst), get(editSecond)
	if second == first || get(editSecond) != second || len(p.z.slots) != 0 || !bytes.Equal(before, panelTargetHistory(t, p)) {
		t.Fatal("reading another tab invalidated a form or changed state")
	}
	for _, labels := range [][]string{{""}, {second + "A"}, {second[:25]}, {"1" + second[1:]}, {"a" + second[1:]}, {second, second}, {second + "," + second}} {
		rejectStation(t, p, editRequest(t, editSecond+"settings", ownerChoice, labels...), 400, "BAD_REQUEST")
	}
	for _, r := range []*http.Request{
		editRequest(t, editSecond+"state", "", second), editRequest(t, editSecond+"state", "{}", second),
		editRequest(t, panelEventPath, `{"op":"select","slot":2}`, second),
		editRequest(t, editSecond+"settings", `{"tiers":[]}`, second),
		editRequest(t, editSecond+"connection", `{"disconnected":null}`, second),
	} {
		rejectStation(t, p, r, 400, "BAD_REQUEST")
	}
	for _, path := range []string{editFirst + "settings", panelCollectionPath + "/ws02/stations/2/settings", panelCollectionPath + "/ws01/stations/3/settings"} {
		rejectStation(t, p, editRequest(t, path, ownerChoice, second), 409, "STALE_STATION")
	}
	rejectStation(t, p, editRequest(t, panelCollectionPath+"/ws01/stations/3/state", ""), 409, "PRECONDITION")
	if get(editSecond) != second || len(p.z.slots) != 0 {
		t.Fatal("failure consumed the original form")
	}
	denied := strings.Replace(ownerChoice, `["task"]`, `[]`, 1)
	d, changed := stationEditReply(t, p, editRequest(t, editSecond+"settings", denied, second), "unknown")
	if !d.Configured || len(d.Settings.Tiers) != 0 || changed == second || get(editFirst) != first || get(editSecond) != changed || p.z.manager.CanCollectStationJob("ws02", "ws01", 2) {
		t.Fatal("settings did not apply exclusively to slot two")
	}
	rejectStation(t, p, editRequest(t, editSecond+"settings", ownerChoice, second), 409, "STALE_STATION")
	rejectStation(t, p, editRequest(t, editSecond+"connection", `{"disconnected":true}`, second), 409, "STALE_STATION")
	for _, pause := range []bool{true, false} {
		body := denied
		if pause {
			body = strings.Replace(denied, `"paused":false`, `"paused":true`, 1)
		}
		d, changed = stationEditReply(t, p, editRequest(t, editSecond+"settings", body, changed), "unknown")
		if d.Settings.Paused != pause || len(d.Settings.Tiers) != 0 || p.z.manager.CanCollectStationJob("ws02", "ws01", 2) {
			t.Fatal("pause or resume restored a denied local grant")
		}
	}
	legacy := panelRecord(t, p, editRequest(t, editSecond+"settings", denied), 200)
	if legacy.Header().Get(stationEditHeader) != "" || legacy.Header().Get(stationActivityHeader) != "" {
		t.Fatal("legacy POST exposed new headers")
	}
	rejectStation(t, p, editRequest(t, editSecond+"settings", ownerChoice, changed), 409, "STALE_STATION")
	beforeDisconnect := get(editSecond)
	d, off := stationEditReply(t, p, editRequest(t, editSecond+"connection", `{"disconnected":true}`, beforeDisconnect), "unknown")
	if !d.Settings.Disconnected || d.Status.Online || !d.Status.Paired || off == beforeDisconnect {
		t.Fatal("disconnect removed the pair or kept the station online")
	}
	rejectStation(t, p, editRequest(t, editSecond+"connection", `{"disconnected":false}`, beforeDisconnect), 409, "STALE_STATION")
	d, again := stationEditReply(t, p, editRequest(t, editSecond+"connection", `{"disconnected":false}`, off), "unknown")
	if d.Settings.Disconnected || d.Status.Online || !d.Status.Paired || again == off || get(editFirst) != first || len(p.z.history.Events) != 6 || len(p.z.slots) != 0 {
		t.Fatalf("reconnect fabricated status or changed another slot: %+v, events %d", d, len(p.z.history.Events))
	}
}

func TestPanelStationEditConcurrent(t *testing.T) {
	p := editFixture(t)
	_, label := stationEditReply(t, p, editRequest(t, editSecond+"state", ""), "unknown")
	responses := make(chan *httptest.ResponseRecorder, 2)
	start := make(chan struct{})
	for range 2 {
		req := editRequest(t, editSecond+"settings", ownerChoice, label)
		go func() {
			<-start
			out := httptest.NewRecorder()
			p.ServeHTTP(out, req)
			responses <- out
		}()
	}
	close(start)
	winners := 0
	for range 2 {
		out := <-responses
		switch out.Code {
		case 200:
			if next := out.Header().Get(stationEditHeader); next == label || !stationEditFormat.MatchString(next) {
				t.Fatal("successful write did not rotate the label")
			}
			winners++
		case 409:
			if out.Body.String() != `{"error":{"code":"STALE_STATION"}}`+"\n" {
				t.Fatalf("wrong rejection %s", out.Body.String())
			}
		default:
			t.Fatalf("unexpected result %d", out.Code)
		}
	}
	if winners != 1 || len(p.z.history.Events) != 1 {
		t.Fatalf("winners %d, events %d", winners, len(p.z.history.Events))
	}
}

func TestPanelStationEditReselection(t *testing.T) {
	p := editFixture(t)
	event := func(body string) {
		t.Helper()
		panelJSON(t, p, panelFixtureRequest(t, "POST", panelEventPath, body), 200, "", nil)
	}
	sameButStale := func(change func()) {
		t.Helper()
		d, old := stationEditReply(t, p, editRequest(t, editSecond+"state", ""), "unknown")
		change()
		// No intervening GET to refresh a cache before the delayed POST.
		rejectStation(t, p, editRequest(t, editSecond+"settings", ownerChoice, old), 409, "STALE_STATION")
		other, fresh := stationEditReply(t, p, editRequest(t, editSecond+"state", ""), "unknown")
		a, _ := json.Marshal(d)
		b, _ := json.Marshal(other)
		if old == fresh || !bytes.Equal(a, b) {
			t.Fatalf("invalid same-state fixture %s vs %s", a, b)
		}
	}
	sameButStale(func() { event(`{"op":"select","slot":2}`); event(`{"op":"select","slot":1}`) })
	sameButStale(func() {
		event(`{"op":"stations","id":"ws01","mode":"single","stations":[{"slot":1,"label":"一号","online":true}]}`)
		event(`{"op":"stations","id":"ws01","mode":"single","stations":[{"slot":1,"label":"一号","online":true},{"slot":2,"label":"二号","online":true}]}`)
	})
	other, err := p.z.manager.Create(workspace.CreateRequest{Role: workspace.Comm, Target: "ws01", Contact: "另一主控"})
	if err != nil {
		t.Fatal(err)
	}
	sameButStale(func() {
		event(`{"op":"use-comm","id":"` + other.ID + `"}`)
		event(`{"op":"use-comm","id":"ws02"}`)
	})
}

func TestPanelStationEditReallocation(t *testing.T) {
	f := newPanelComputeFixture(t, true)
	p := f.p
	p.z.history = &zoneHistory{Version: 1, QueueClock: true, Epoch: p.z.now, Empty: true}
	create := func() {
		t.Helper()
		f.call("POST", "", `{"name":"普通工作区"}`, 202)
		panelJSON(t, p, panelFixtureRequest(t, "POST", panelEventPath, `{"op":"stations","id":"ws01","mode":"single","stations":[{"slot":1,"label":"同名","online":true}]}`), 200, "", nil)
	}
	create()
	_, old := stationEditReply(t, p, editRequest(t, editFirst+"state", ""), "unknown")
	f.call("POST", "/ws01/destroy", `{"name":"普通工作区","deleteHome":true}`, 200)
	create()
	rejectStation(t, p, editRequest(t, editFirst+"settings", ownerChoice, old), 409, "STALE_STATION")
	d, next := stationEditReply(t, p, editRequest(t, editFirst+"state", ""), "unknown")
	if next == old || d.Configured {
		t.Fatal("replacement retained a previous station form")
	}
}

func TestPanelStationEditActivity(t *testing.T) {
	p := editFixture(t)
	before, now := panelTargetHistory(t, p), p.z.now
	_, label := stationEditReply(t, p, editRequest(t, editSecond+"state", ""), "unknown")
	if len(p.z.slots) != 0 {
		t.Fatal("reading the state created a worker")
	}
	sample := func(queued int) *localSlot {
		s := newSlot()
		s.gateway.State.Station = &proto.StationStatus{Tiers: []string{"task"}, Queue: queued, Workload: &proto.Workload{MaxJobs: 4, CPUPercent: 50, MemoryMB: 1024}}
		return s
	}
	s := sample(0)
	// These samples have no worker or process. Remove them before z.close.
	p.z.slots[1] = sample(15)
	p.z.slots[2] = s
	defer func() {
		delete(p.z.slots, 1)
		delete(p.z.slots, 2)
		for _, id := range []string{"other", "shared", "unrelated"} {
			delete(p.z.routes, id)
		}
	}()
	read := func(activity string) {
		t.Helper()
		_, current := stationEditReply(t, p, editRequest(t, editSecond+"state", ""), activity)
		if label != current || s.checks != nil || !p.z.now.Equal(now) || !bytes.Equal(before, panelTargetHistory(t, p)) {
			t.Fatal("activity changed the form or session")
		}
	}
	read("0,0,0")
	st := s.gateway.State.Station
	st.Queue = 3
	st.Workload.Running = []proto.ActiveJob{{ID: strings.Repeat("a", 26), State: "running", Task: "自检"}, {ID: strings.Repeat("b", 26), State: "cancelling", Task: "自检"}}
	read("1,3,1")
	p.z.routes["shared"] = &zoneRoute{work: "ws01", slots: map[int]*localSlot{2: s}}
	p.z.routes["unrelated"] = &zoneRoute{work: "ws03", slots: map[int]*localSlot{2: sample(10)}}
	read("1,3,1")
	extra := sample(1)
	p.z.routes["other"] = &zoneRoute{work: "ws01", slots: map[int]*localSlot{2: extra}}
	read("1,4,1")
	extra.gateway.State.Station.Paused = true
	read("unknown")
	extra.gateway.State.Station.Paused = false
	extra.proxy = &slotProxy{}
	read("unknown")
	extra.proxy = nil
	extra.vmEnabled = true
	read("unknown")
	extra.vmEnabled = false
	for _, q := range []int{-1, 63, 99} {
		st.Queue = q
		read("unknown")
	}
	st.Queue = 1
	st.Workload = nil
	read("unknown")
	s.gateway.State.Station = nil
	read("unknown")
}

func TestPanelStationEditBadge(t *testing.T) {
	f := newPanelComputeFixture(t, false)
	p := f.p
	p.z.history = &zoneHistory{Version: 1, QueueClock: true, Epoch: p.z.now}
	if f.badge() != nil {
		t.Fatal("expected a deferred refresh")
	}
	before := p.computeCache.entries["ws01"]
	_, label := stationEditReply(t, p, editRequest(t, editSecond+"state", ""), "unknown")
	rejectStation(t, p, editRequest(t, editFirst+"settings", ownerChoice, label), 409, "STALE_STATION")
	if before == nil || before != p.computeCache.entries["ws01"] {
		t.Fatal("read or rejection changed the badge cache")
	}
	stationEditReply(t, p, editRequest(t, editSecond+"connection", `{"disconnected":true}`, label), "unknown")
	f.run(1)
	if p.computeCache.entries["ws01"] != nil || f.badge() != nil {
		t.Fatal("old refresh repopulated the cache after disconnect")
	}
	f.run(1)
	if b := f.badge(); b["onlineCount"] != float64(1) || b["pairedCount"] != float64(2) || len(p.z.history.Events) != 1 {
		t.Fatal("incorrect station count after edit", b)
	}
}

func TestPanelStationEditReopen(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "session")
	open := func() (*localPanel, func()) {
		t.Helper()
		store, err := wxbridge.OpenStore(dir)
		if err != nil {
			t.Fatal(err)
		}
		z, err := loadStoredHost(t.Context(), store, store.Created(), false)
		if err != nil {
			store.Close()
			t.Fatal(err)
		}
		z.store = store
		return &localPanel{z: z, host: panelFixtureHost}, func() { z.close(); store.Close() }
	}
	persisted := func(p *localPanel) []byte {
		t.Helper()
		data, err := p.z.store.ReadBytes("session.json")
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	var label string
	var saved []byte
	func() {
		p, closePanel := open()
		defer closePanel()
		before := persisted(p)
		_, old := stationEditReply(t, p, editRequest(t, editSecond+"state", ""), "unknown")
		rejectStation(t, p, editRequest(t, editFirst+"settings", ownerChoice, old), 409, "STALE_STATION")
		if !bytes.Equal(before, persisted(p)) {
			t.Fatal("read or stale request wrote persistent storage")
		}
		_, label = stationEditReply(t, p, editRequest(t, editSecond+"settings", ownerChoice, old), "unknown")
		saved = persisted(p)
		if len(p.z.history.Events) != 1 || bytes.Equal(before, saved) {
			t.Fatal("missing station write")
		}
		for _, data := range [][]byte{saved, panelTargetHistory(t, p)} {
			if bytes.Contains(data, []byte(label)) || bytes.Contains(data, []byte(old)) || bytes.Contains(data, []byte(stationEditHeader)) {
				t.Fatal("an edit label entered the saved history")
			}
		}
	}()
	p, closePanel := open()
	defer closePanel()
	d, fresh := stationEditReply(t, p, editRequest(t, editSecond+"state", ""), "unknown")
	if fresh == label || !d.Configured || d.Settings.CPUPercent != 30 || d.Settings.MemoryMB != 1536 || len(p.z.history.Events) != 1 {
		t.Fatal("replay lost settings or reused a form")
	}
	rejectStation(t, p, editRequest(t, editSecond+"connection", `{"disconnected":true}`, label), 409, "STALE_STATION")
	if !bytes.Equal(saved, persisted(p)) {
		t.Fatal("opening or rejecting the stale edit changed the saved state")
	}
}

func TestPanelStationEditObservation(t *testing.T) {
	p := editFixture(t)
	_, label := stationEditReply(t, p, editRequest(t, editSecond+"state", ""), "unknown")
	send := func(labels []string, activity ...string) *http.Request {
		r := editRequest(t, editSecond+"settings", ownerChoice, labels...)
		for _, v := range activity {
			r.Header.Add(stationActivityHeader, v)
		}
		return r
	}
	for _, values := range [][]string{{""}, {"?"}, {"0,-1,0"}, {"1,1"}, {"unknown", "unknown"}, {"unknown,0,0"}, {"1,0,1000000"}} {
		rejectStation(t, p, send([]string{label}, values...), 400, "BAD_REQUEST")
	}
	rejectStation(t, p, send(nil, "unknown"), 400, "BAD_REQUEST")
	rejectStation(t, p, send([]string{label}, "0,0,0"), 409, "STALE_ACTIVITY")
	s := newSlot()
	p.z.slots[2] = s
	defer delete(p.z.slots, 2)
	s.gateway.State.Station = &proto.StationStatus{Tiers: []string{"task"}, Queue: 0, Workload: &proto.Workload{MaxJobs: 4, CPUPercent: 50, MemoryMB: 1024}}
	_, idle := stationEditReply(t, p, editRequest(t, editSecond+"state", ""), "0,0,0")
	if idle != label {
		t.Fatal("newly observed activity changed the edit label")
	}
	s.gateway.State.Station.Queue = 1
	rejectStation(t, p, send([]string{idle}, "0,0,0"), 409, "STALE_ACTIVITY")
	rejectStation(t, p, send([]string{idle}, "unknown"), 409, "STALE_ACTIVITY")
	delete(p.z.slots, 2)
	_, next := stationEditReply(t, p, send([]string{label}, "unknown"), "unknown")
	if next == label || len(p.z.history.Events) != 1 {
		t.Fatal("activity guard was lost or attempts were recorded")
	}
}

func TestPanelStationEditReconnect(t *testing.T) {
	p := editFixture(t)
	online := `{"op":"stations","id":"ws01","slot":2}`
	signal := func(label string) *http.Request {
		r := editRequest(t, panelEventPath, online, label)
		r.Header.Set(stationActivityHeader, "unknown")
		return r
	}
	read := func() (workspace.DesktopStation, string) {
		return stationEditReply(t, p, editRequest(t, editSecond+"state", ""), "unknown")
	}
	_, label := read()
	rejectStation(t, p, signal(label), 409, "STALE_STATION")
	_, off := stationEditReply(t, p, editRequest(t, editSecond+"connection", `{"disconnected":true}`, label), "unknown")
	rejectStation(t, p, signal(off), 409, "STALE_STATION")
	_, again := stationEditReply(t, p, editRequest(t, editSecond+"connection", `{"disconnected":false}`, off), "unknown")
	rejectStation(t, p, signal(off), 409, "STALE_STATION")
	for _, bad := range []string{`{"op":"stations","id":"ws01","slot":0}`, `{"op":"stations","id":"ws01","slot":4}`,
		`{"op":"stations","id":"ws01","slot":2,"stations":[]}`, `{"op":"select","id":"ws01","slot":2}`} {
		rejectStation(t, p, editRequest(t, panelEventPath, bad, again), 400, "BAD_REQUEST")
	}
	_, other := stationEditReply(t, p, editRequest(t, editFirst+"state", ""), "unknown")
	rejectStation(t, p, signal(other), 409, "STALE_STATION")
	_, changed := stationEditReply(t, p, editRequest(t, editFirst+"settings", ownerChoice, other), "unknown")
	before, key := stationEditReply(t, p, editRequest(t, editFirst+"state", ""), "unknown")
	if key != changed {
		t.Fatal("other form invalidated")
	}
	panelRecord(t, p, signal(again), 200)
	d, next := read()
	if d.Settings.Disconnected || !d.Status.Online || next == again || len(p.z.history.Events) != 4 {
		t.Fatalf("reconnect failed: %+v", d)
	}
	after, _ := stationEditReply(t, p, editRequest(t, editFirst+"state", ""), "unknown")
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("a different station changed: before=%+v after=%+v", before, after)
	}
	rejectStation(t, p, signal(again), 409, "STALE_STATION")
	raw := panelTargetHistory(t, p)
	if bytes.Contains(raw, []byte(again)) || bytes.Contains(raw, []byte(stationActivityHeader)) ||
		!bytes.Contains(raw, []byte(`"stations":[`)) {
		t.Fatalf("did not store a normal inventory event")
	}
}

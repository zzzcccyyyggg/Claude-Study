package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"os/user"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"wscompute/internal/recoveredstation/proto"
	"wscompute/pcagent"
)

var computeUser = regexp.MustCompile(`^ws0[1-8]c$`)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "compute-gate:", err)
		os.Exit(1)
	}
}

func run() error {
	pairFlag := flag.String("pair", "", "expected pairing ID")
	flag.Parse()
	var hasPairFlag bool
	flag.Visit(func(f *flag.Flag) { hasPairFlag = hasPairFlag || f.Name == "pair" })
	if flag.NArg() != 0 {
		return errors.New("unexpected arguments")
	}
	cur, err := user.Current()
	if err != nil {
		return errors.New("cannot identify current compute account")
	}
	username := cur.Username
	if !computeUser.MatchString(username) {
		return errors.New("invalid compute account")
	}
	ws := strings.TrimSuffix(username, "c")
	var node string
	pairID, err := authenticatedMode(&node, os.Getenv("SSH_USER_AUTH"), filepath.Join("/etc/workspace-compute/keys", username))
	if err != nil {
		return err
	}
	if hasPairFlag && (pairID == "" || *pairFlag != pairID) {
		return errors.New("pairing flag does not match the authenticated key")
	}
	mode := "station"
	if pairID != "" {
		mode = "pair"
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		_ = os.Stdin.Close()
	}()
	hello, err := proto.ReadFrame(os.Stdin)
	var stationHello struct {
		Role string `json:"role"`
	}
	if err != nil && ctx.Err() != nil {
		return nil
	}
	if err != nil || hello.T != "hello" ||
		(mode == "pair" && (json.Unmarshal(hello.Body, &stationHello) != nil || stationHello.Role != "station")) {
		return errors.New("expected station hello")
	}
	body, _ := proto.JSON(struct {
		Role string `json:"role"`
		V    int    `json:"v"`
		WS   string `json:"ws"`
		Mode string `json:"mode"`
	}{"gate", 1, ws, mode})
	if err := proto.WriteFrame(os.Stdout, proto.Frame{T: "hello", Body: body}); err != nil {
		return err
	}
	dir := filepath.Join("/run/workspace-compute", ws)
	if mode == "pair" {
		return pair(ctx, ws, dir, pairID)
	}
	return station(ctx, ws, node, dir, filepath.Join("/var/lib/workspace-compute", ws, "policy.json"))
}

func authenticatedMode(node *string, authPath, keysPath string) (string, error) {
	auth, err := os.ReadFile(authPath)
	if err != nil {
		return "", errors.New("SSH authentication information unavailable")
	}
	var key string
	for _, line := range strings.Split(string(auth), "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 3 && fields[0] == "publickey" && fields[1] == "ssh-ed25519" {
			if key != "" && key != fields[2] {
				return "", errors.New("ambiguous SSH authentication information")
			}
			key = fields[2]
		}
	}
	if key == "" {
		return "", errors.New("expected SSH ed25519 authentication")
	}
	// sshd normally supplies a canonical key here, but keep the live gateway
	// boundary explicit before comparing it with the root-owned key file. This
	// also prevents a malformed token from matching a permissive text fixture.
	if _, err := pcagent.Ed25519PublicKeyFingerprint("ssh-ed25519 " + key); err != nil {
		return "", errors.New("invalid SSH ed25519 authentication")
	}

	keys, err := os.Open(keysPath)
	if err != nil {
		return "", errors.New("authorized compute keys unavailable")
	}
	defer keys.Close()
	scanner := bufio.NewScanner(keys)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		kind, rest := keyField(line)
		if kind != "ssh-ed25519" {
			// OpenSSH permits one leading options field with quoted spaces.
			kind, rest = keyField(rest)
		}
		token, comment := keyField(rest)
		if kind != "ssh-ed25519" || token != key {
			continue
		}
		switch {
		case comment == "compute-station:pine", comment == "compute-station:cedar":
			*node = strings.TrimPrefix(comment, "compute-station:")
			return "", nil
		case comment == "compute-station":
			return "", nil
		case strings.HasPrefix(comment, "compute-pair-") && len(comment) > len("compute-pair-"):
			return strings.TrimPrefix(comment, "compute-pair-"), nil
		default:
			return "", errors.New("invalid compute key comment")
		}
	}
	return "", errors.New("authenticated key has no compute authorization")
}

func keyField(s string) (string, string) {
	quoted := false
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			if quoted && i+1 < len(s) {
				i++
			}
		case '"':
			quoted = !quoted
		case ' ', '\t':
			if !quoted {
				return s[:i], strings.TrimSpace(s[i:])
			}
		}
	}
	return s, ""
}

func validStationStatus(info proto.StationStatus) bool {
	if info.UsedMB < 0 || info.LimitMB < 0 || info.LimitMB > 0 && info.UsedMB > info.LimitMB {
		return false
	}
	seen := make(map[string]struct{}, len(info.Tiers))
	for _, tier := range info.Tiers {
		switch tier {
		case "task", "script", "native":
		default:
			return false
		}
		if _, ok := seen[tier]; ok {
			return false
		}
		seen[tier] = struct{}{}
	}
	return true
}

func pair(ctx context.Context, ws, dir, pairID string) error {
	req, err := proto.ReadFrame(os.Stdin)
	var body struct {
		Pub string `json:"pub"`
	}
	if err != nil || req.T != "pair" || json.Unmarshal(req.Body, &body) != nil || strings.TrimSpace(body.Pub) == "" {
		return errors.New("invalid pair request")
	}
	fail := func(code string) error {
		if err := proto.WriteFrame(os.Stdout, proto.ErrorFrame(req.ID, code, "")); err != nil {
			return err
		}
		return errors.New("pair registration failed")
	}

	// The register service has a single request slot for each workspace.
	lock, err := net.ListenUnix("unix", &net.UnixAddr{Name: "@workspace-compute-pair-" + ws, Net: "unix"})
	if err != nil {
		return fail("busy")
	}
	defer lock.Close()
	random := make([]byte, 16)
	if _, err := rand.Read(random); err != nil {
		return fail("internal")
	}
	nonce := hex.EncodeToString(random)
	resultPath := filepath.Join(dir, "pair-result.json")
	if err := os.Remove(resultPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fail("internal")
	}
	request, _ := proto.JSON(struct {
		V      int    `json:"v"`
		PairID string `json:"pairId"`
		Nonce  string `json:"nonce"`
		Pub    string `json:"pub"`
	}{1, pairID, nonce, body.Pub})
	// A previous register operation may still be consuming its request.
	requestPath := filepath.Join(dir, "pair-request.json")
	if _, err := os.Lstat(requestPath); !errors.Is(err, os.ErrNotExist) {
		return fail("busy")
	}
	tmp, err := os.CreateTemp(dir, ".pair-request-*")
	if err != nil {
		return fail("internal")
	}
	defer os.Remove(tmp.Name())
	_, writeErr := tmp.Write(request)
	closeErr := tmp.Close()
	if writeErr != nil || closeErr != nil || os.Rename(tmp.Name(), requestPath) != nil {
		return fail("internal")
	}

	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	timeout := time.NewTimer(12 * time.Second)
	defer timeout.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-timeout.C:
			return fail("timeout")
		case <-ticker.C:
			var result struct {
				V           int    `json:"v"`
				Nonce       string `json:"nonce"`
				OK          *bool  `json:"ok"`
				Fingerprint string `json:"fingerprint"`
				Code        string `json:"code"`
			}
			data, err := os.ReadFile(resultPath)
			if err != nil || json.Unmarshal(data, &result) != nil || result.V != 1 ||
				result.Nonce != nonce || result.OK == nil {
				continue
			}
			if os.Remove(resultPath) != nil {
				return fail("internal")
			}
			if !*result.OK {
				return fail(result.Code)
			}
			reply, _ := proto.JSON(struct {
				OK          bool   `json:"ok"`
				Fingerprint string `json:"fingerprint"`
			}{true, result.Fingerprint})
			return proto.WriteFrame(os.Stdout, proto.Frame{T: "reply", ID: req.ID, Body: reply})
		}
	}
}

type transfer struct {
	Op    string `json:"op"`
	Bytes int64  `json:"bytes"`
	At    string `json:"at"`
	Kind  string `json:"kind"`
	MS    int64  `json:"ms"`
}

type gate struct {
	node      string
	lastReply time.Time
	ctx       context.Context
	cancel    context.CancelFunc
	policy    string
	since     string

	output chan outgoing
	mu     sync.Mutex
	info   proto.StationStatus
	rtt    int64
	pingAt time.Time
	pingID string
	xfer   *transfer
	nextID uint64
	calls  map[string]chan proto.Frame
}

type outgoing struct {
	rpcID string
	ping  string
	bytes []byte
}

func station(parent context.Context, ws, node, dir, policy string) error {
	path := filepath.Join(dir, "gate.sock")
	if node != "" {
		path = filepath.Join(dir, node+".sock")
	}
	if info, err := os.Lstat(path); err == nil {
		if info.Mode()&os.ModeSocket == 0 {
			return errors.New("gate socket path is occupied")
		}
		probe, err := net.DialTimeout("unix", path, time.Second)
		if err == nil {
			probe.Close()
			return errors.New("a station is already online")
		}
		if !errors.Is(err, syscall.ECONNREFUSED) && !errors.Is(err, os.ErrNotExist) {
			return errors.New("cannot check existing gate socket")
		}
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return err
	}
	listener.SetUnlinkOnClose(false)
	defer listener.Close()
	socket, err := os.Lstat(path)
	if err != nil {
		_ = os.Remove(path)
		return err
	}
	defer func() {
		if current, err := os.Lstat(path); err == nil && os.SameFile(current, socket) {
			_ = os.Remove(path)
		}
	}()
	group, err := user.LookupGroup(ws)
	if err != nil {
		return errors.New("workspace socket group unavailable")
	}
	gid, err := strconv.Atoi(group.Gid)
	if err != nil {
		return errors.New("invalid workspace socket group")
	}
	if err := os.Chown(path, -1, gid); err != nil {
		return err
	}
	if err := os.Chmod(path, 0660); err != nil {
		return err
	}

	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	g := &gate{node: node, lastReply: time.Now(),
		ctx: ctx, cancel: cancel, policy: policy, since: time.Now().UTC().Format(time.RFC3339),
		calls: make(map[string]chan proto.Frame), output: make(chan outgoing, 64),
	}
	go func() {
		<-ctx.Done()
		_ = listener.Close()
	}()
	go g.readStation(os.Stdin)
	go g.writeStation(os.Stdout)
	go g.ping()
	connSlots := make(chan struct{}, 32)
	for {
		conn, err := listener.Accept()
		if ctx.Err() != nil {
			return nil
		}
		if err != nil {
			return err
		}
		select {
		case connSlots <- struct{}{}:
			go func(c net.Conn) {
				defer func() { <-connSlots }()
				g.serve(c)
			}(conn)
		default:
			_ = conn.SetWriteDeadline(time.Now().Add(time.Second))
			_ = proto.WriteFrame(conn, proto.ErrorFrame(nil, "busy", "too many concurrent socket connections"))
			_ = conn.Close()
		}
	}
}

func (g *gate) readStation(r io.Reader) {
	defer g.cancel()
	for g.ctx.Err() == nil {
		frame, err := proto.ReadFrame(r)
		if err != nil {
			return
		}
		g.mu.Lock()
		switch frame.T {
		case "station.status":
			var info struct {
				proto.StationStatus
				Name        string `json:"name"`
				StationName string `json:"station_name"`
			}
			if json.Unmarshal(frame.Body, &info) == nil && validStationStatus(info.StationStatus) {
				if info.Station == "" {
					info.Station = info.Name
				}
				if info.Station == "" {
					info.Station = info.StationName
				}
				// The gateway binds names to verified keys, independent of the client label.
				switch g.node {
				case "pine":
					info.Station = "Pine"
				case "cedar":
					info.Station = "Cedar"
				}
				g.info = info.StationStatus
			}
		case "pong":
			id, _ := frame.ID.(string)
			if !g.pingAt.IsZero() && (frame.ID == nil || id == g.pingID) {
				g.lastReply = time.Now()
				g.rtt = max(1, time.Since(g.pingAt).Milliseconds())
				g.pingAt = time.Time{}
			}
		case "reply", "error":
			if id, ok := frame.ID.(string); ok {
				if call := g.calls[id]; call != nil {
					select {
					case call <- frame:
					default:
					}
				}
			}
		}
		g.mu.Unlock()
	}
}

func (g *gate) writeStation(w io.Writer) {
	for {
		select {
		case <-g.ctx.Done():
			return
		case item := <-g.output:
			g.mu.Lock()
			active := item.rpcID == "" || g.calls[item.rpcID] != nil
			if item.ping != "" {
				g.pingAt, g.pingID = time.Now(), item.ping
			}
			g.mu.Unlock()
			if active && g.ctx.Err() == nil {
				if n, err := w.Write(item.bytes); err != nil || n != len(item.bytes) {
					g.cancel()
					return
				}
			}
		}
	}
}

func (g *gate) ping() {
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-g.ctx.Done():
			return
		case at := <-ticker.C:
			g.mu.Lock()
			stale := g.node != "" && time.Since(g.lastReply) > 55*time.Second
			g.mu.Unlock()
			if stale {
				g.cancel()
				return
			}
			id := "ping-" + strconv.FormatInt(at.UnixNano(), 10)
			data, _ := proto.Encode(proto.Frame{T: "ping", ID: id})
			select {
			case g.output <- outgoing{ping: id, bytes: data}:
			default:
			}
		}
	}
}

func effective(policy string, tiers []string) []string {
	var p struct {
		Server []string `json:"server"`
		Set    []string `json:"set"`
	}
	result := make([]string, 0, 3)
	raw, err := os.ReadFile(policy)
	if err != nil || json.Unmarshal(raw, &p) != nil {
		return result
	}
	for _, tier := range []string{"task", "script", "native"} {
		if slices.Contains(p.Server, tier) && slices.Contains(p.Set, tier) && slices.Contains(tiers, tier) {
			result = append(result, tier)
		}
	}
	return result
}

func (g *gate) serve(conn net.Conn) {
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	req, err := proto.ReadFrame(conn)
	if err != nil {
		return
	}
	reply := g.request(req)
	_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_ = proto.WriteFrame(conn, reply)
}

func (g *gate) request(req proto.Frame) proto.Frame {
	g.mu.Lock()
	info, rtt, last, queue := g.info, g.rtt, g.xfer, len(g.calls)
	g.mu.Unlock()
	tiers := effective(g.policy, info.Tiers)
	switch req.T {
	case "status":
		body, _ := proto.JSON(struct {
			Online    bool      `json:"online"`
			Effective []string  `json:"effective"`
			Station   string    `json:"station"`
			Paused    bool      `json:"paused"`
			Version   string    `json:"version"`
			Queue     int       `json:"queue"`
			UsedMB    int64     `json:"used_mb"`
			LimitMB   int64     `json:"limit_mb"`
			RTT       int64     `json:"rtt_ms"`
			Since     string    `json:"since"`
			Last      *transfer `json:"last_xfer,omitempty"`
		}{true, tiers, info.Station, info.Paused, info.Version, queue, info.UsedMB, info.LimitMB, rtt, g.since, last})
		return proto.Frame{T: "reply", ID: req.ID, Body: body}
	case "rpc":
		var body struct {
			Op string `json:"op"`
		}
		if json.Unmarshal(req.Body, &body) != nil {
			return proto.ErrorFrame(req.ID, "bad_request", "")
		}
		tier := proto.Tier(body.Op)
		if tier == "" {
			return proto.ErrorFrame(req.ID, "unsupported_op", "unsupported op")
		}
		if info.Paused {
			return proto.ErrorFrame(req.ID, "paused", "station is paused")
		}
		if !slices.Contains(tiers, tier) {
			return proto.ErrorFrame(req.ID, "tier_denied", "required tier is not enabled")
		}
		return g.forward(req, body.Op)
	default:
		return proto.ErrorFrame(req.ID, "bad_request", "expected status or rpc")
	}
}

func (g *gate) forward(req proto.Frame, op string) proto.Frame {
	start := time.Now()
	call := make(chan proto.Frame, 1)
	g.mu.Lock()
	if len(g.calls) >= 64 {
		g.mu.Unlock()
		return proto.ErrorFrame(req.ID, "busy", "station queue is full")
	}
	g.nextID++
	id := strconv.FormatUint(g.nextID, 10)
	g.calls[id] = call
	g.mu.Unlock()
	defer func() {
		g.mu.Lock()
		delete(g.calls, id)
		g.mu.Unlock()
	}()

	timeout := time.NewTimer(120 * time.Second)
	defer timeout.Stop()
	data, err := proto.Encode(proto.Frame{T: "rpc", ID: id, Body: req.Body})
	if err != nil {
		return proto.ErrorFrame(req.ID, "bad_request", err.Error())
	}
	select {
	case g.output <- outgoing{rpcID: id, bytes: data}:
	default:
		return proto.ErrorFrame(req.ID, "busy", "station queue is full")
	}
	select {
	case <-g.ctx.Done():
		return proto.ErrorFrame(req.ID, "offline", "station disconnected")
	case <-timeout.C:
		return proto.ErrorFrame(req.ID, "timeout", "")
	case reply := <-call:
		if reply.T == "reply" && (op == "read" || op == "write") {
			var result struct {
				Data    []byte `json:"data"`
				Written int64  `json:"bytes_written"`
			}
			if json.Unmarshal(reply.Body, &result) == nil {
				n, kind := result.Written, "put"
				if op == "read" {
					n, kind = int64(len(result.Data)), "get"
				}
				// compute.py persists the kind and duration of each transfer.
				g.mu.Lock()
				g.xfer = &transfer{
					Op: op, Bytes: n, At: time.Now().UTC().Format(time.RFC3339),
					Kind: kind, MS: max(1, time.Since(start).Milliseconds()),
				}
				g.mu.Unlock()
			}
		}
		reply.ID = req.ID
		return reply
	}
}

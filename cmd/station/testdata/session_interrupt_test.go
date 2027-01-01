// Built only through scripts/wechat_session_interrupt.py's temporary overlay.
package main

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"wscompute/wxbridge"
)

const sessionProbeChild = "WSCOMPUTE_SESSION_INTERRUPT_CHILD"

type sessionProbeWriter func([]byte) (int, error)

func (w sessionProbeWriter) Write(data []byte) (int, error) { return w(data) }

// The child operates only on the private, already initialized fixture
// adjacent to the challenge. Never accept a store path from the pipe.
func runSessionProbeChild(t *testing.T, phase, token string) {
	t.Helper()
	challenge, err := os.ReadFile("challenge")
	if err != nil || len(token) != 32 || string(challenge) != phase+" "+token {
		t.Fatal("missing or invalid session test challenge")
	}
	reader := bufio.NewReader(os.Stdin)
	signal := func(state string) {
		if _, err := fmt.Fprintf(os.Stdout, "%s %s %d %s\n", state, phase, os.Getpid(), token); err != nil {
			t.Fatal(err)
		}
	}
	signal("ready")
	line, err := reader.ReadBytes('\n')
	var goAhead struct {
		Token   string
		Request zoneInput
	}
	if err != nil || json.Unmarshal(line, &goAhead) != nil || goAhead.Token != token {
		t.Fatal("parent did not authorize a fixed test event")
	}
	q := goAhead.Request
	stop := func() {
		signal("blocked")
		// The parent keeps this pipe open until it has verified the exact
		// bytes and the holder's lock, or closes it to abort the fixture.
		_, _ = reader.ReadByte()
		t.Fatal("test barrier released without interruption")
	}
	var output sessionProbeWriter
	if phase == "incoming" {
		if !reflect.DeepEqual(q, inflightGroupInput()) {
			t.Fatal("unexpected test message")
		}
		seenMarker := false
		wxbridge.SessionTestBeforeRename = func(raw []byte) {
			var rec savedZones
			if json.Unmarshal(raw, &rec) != nil || rec.Checksum != rec.checksum() || rec.Pending != "" {
				t.Fatal("invalid staged session")
			}
			if !seenMarker {
				if rec.Incoming == nil || rec.Incoming.ID != q.Message.ID {
					t.Fatal("expected a pre-handler commit first")
				}
				seenMarker = true
				return
			}
			if rec.Incoming != nil {
				t.Fatal("second save did not clear the marker")
			}
			stop()
		}
		output = func([]byte) (int, error) { return 0, errors.New("premature reply") }
	} else {
		if phase != "ack" || !strings.HasPrefix(q.ID, "out-") || !reflect.DeepEqual(q, zoneInput{Op: "ack", ID: q.ID}) {
			t.Fatal("unexpected receipt")
		}
		output = func(p []byte) (int, error) {
			var response row
			if json.Unmarshal(p, &response) != nil || response["action"] != "ack" || response["id"] != q.ID {
				return 0, errors.New("wrong reply at commit barrier")
			}
			stop()
			return 0, io.ErrClosedPipe
		}
	}
	err = runStored(t.Context(), bytes.NewReader(nativeJSON(q)), output, "state")
	t.Fatal("operation returned before the parent interruption", err)
}

func sessionProbeRead(t *testing.T, file string) []byte {
	t.Helper()
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func sessionEnvelope(t *testing.T, raw []byte) savedZones {
	t.Helper()
	var value savedZones
	if json.Unmarshal(raw, &value) != nil || value.Version != 2 || value.Pending != "" ||
		value.Checksum != value.checksum() || !bytes.Equal(nativeJSON(value), raw) {
		t.Fatal("noncanonical or incomplete session")
	}
	return value
}

func sessionProbeTemp(t *testing.T, dir string) string {
	t.Helper()
	_, marker, ok := strings.Cut(string(sessionProbeRead(t, filepath.Join(dir, ".wxbridge-store"))), "\n")
	if _, err := hex.DecodeString(marker); !ok || len(marker) != 32 || err != nil {
		t.Fatal("invalid test store identity")
	}
	return filepath.Join(dir, ".pending-"+marker)
}

// Validate the cut using disk state independently of the child's signal.
// At the incoming barrier both envelopes are complete, but only the older
// one owns session.json. At the ack barrier the new commit is visible.
func checkSessionCut(t *testing.T, dir, phase string, before []byte, q zoneInput) (committed, staged []byte) {
	t.Helper()
	previous := sessionEnvelope(t, before)
	committed = sessionProbeRead(t, filepath.Join(dir, "session.json"))
	current := sessionEnvelope(t, committed)
	var final savedZones
	tmp := sessionProbeTemp(t, dir)
	if phase == "incoming" {
		if previous.Incoming != nil || current.Incoming == nil || current.Incoming.ID != q.Message.ID ||
			current.Incoming.Mark.Peer != "项目组" || current.Incoming.Mark.Sender != "张三" ||
			!bytes.Equal(previous.Snapshot, current.Snapshot) {
			t.Fatal("the committed pre-handler envelope was not intact")
		}
		staged = sessionProbeRead(t, tmp)
		final = sessionEnvelope(t, staged)
	} else {
		if _, err := os.Lstat(tmp); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("acknowledgment still had a pending file")
		}
		final = current
	}
	if final.Incoming != nil || bytes.Equal(previous.Snapshot, final.Snapshot) {
		t.Fatal("did not stage or commit the expected transition")
	}
	z, err := restoreZones(t.Context(), final.Snapshot)
	if err != nil {
		t.Fatal(err)
	}
	defer z.close()
	events := z.history.Events
	if len(events) == 0 || !reflect.DeepEqual(events[len(events)-1].Request, q) {
		t.Fatal("last event did not match the interrupted operation")
	}
	if phase == "incoming" {
		requests := z.queue.Pending()
		if len(requests) != 1 || z.turns[requests[0].ID].member != "张三" {
			t.Fatal("the staged group request was not complete")
		}
	} else if next, ok := z.nextReply(); !ok || next.ID == q.ID {
		t.Fatal("wrong remaining queue head")
	}
	return committed, staged
}

func interruptSessionWriter(t *testing.T, root, phase string, q zoneInput) {
	t.Helper()
	dir := filepath.Join(root, "state")
	before := sessionProbeRead(t, filepath.Join(dir, "session.json"))
	var nonce [16]byte
	rand.Read(nonce[:])
	token := hex.EncodeToString(nonce[:])
	if err := os.WriteFile(filepath.Join(root, "challenge"), []byte(phase+" "+token), 0600); err != nil {
		t.Fatal(err)
	}
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	command := exec.Command(binary, "-test.run=^"+t.Name()+"$", "-test.count=1", "-test.timeout=45s")
	command.Dir = root
	command.Env = append(os.Environ(), sessionProbeChild+"="+token, "TMPDIR="+root, "TEMP="+root, "TMP="+root)
	stdin, err := command.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := command.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	waited := false
	defer func() {
		stdin.Close()
		stdout.Close()
		if !waited {
			_ = command.Wait()
		}
	}()
	in := bufio.NewReader(stdout)
	await := func(state string) {
		t.Helper()
		response := make(chan string, 1)
		go func() { line, _ := in.ReadString('\n'); response <- line }()
		want := fmt.Sprintf("%s %s %d %s\n", state, phase, command.Process.Pid, token)
		select {
		case line := <-response:
			if line != want {
				t.Fatalf("invalid child handshake at %s", state)
			}
		case <-time.After(15 * time.Second):
			t.Fatalf("child did not reach %s", state)
		}
	}
	await("ready")
	if err := json.NewEncoder(stdin).Encode(row{"Token": token, "Request": q}); err != nil {
		t.Fatal(err)
	}
	await("blocked")
	if store, err := wxbridge.OpenStore(dir); !errors.Is(err, wxbridge.ErrStoreBusy) {
		if store != nil {
			store.Close()
		}
		t.Fatal("second writer was not excluded")
	}
	committed, staged := checkSessionCut(t, dir, phase, before, q)
	// This is the only kill target. The PID in the handshake is compared
	// with our own process handle, never used to look up another process.
	if err := command.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	rest, readErr := io.ReadAll(in)
	err = command.Wait()
	waited = true
	var exit *exec.ExitError
	if !errors.As(err, &exit) || command.ProcessState.Success() || readErr != nil || len(rest) != 0 {
		t.Fatal("child did not stop at the validated boundary")
	}
	disk, tmp := checkSessionCut(t, dir, phase, before, q)
	if !bytes.Equal(disk, committed) || !bytes.Equal(tmp, staged) {
		t.Fatal("interruption changed the validated bytes")
	}
}

// Open, process one request and close every time, so each assertion also
// checks that the previous operation survives a fresh cold start.
func sessionRequest(t *testing.T, dir string, q zoneInput, action string) row {
	t.Helper()
	var out bytes.Buffer
	if err := runStored(t.Context(), bytes.NewReader(nativeJSON(q)), &out, dir); err != nil {
		t.Fatal(err)
	}
	var v row
	if json.Unmarshal(out.Bytes(), &v) != nil || v["action"] != action {
		t.Fatalf("unexpected response to %s, wanted %s", q.Op, action)
	}
	return v
}

func TestSessionInterruptIncomingBeforeRename(t *testing.T) {
	const phase = "incoming"
	if token := os.Getenv(sessionProbeChild); token != "" {
		runSessionProbeChild(t, phase, token)
		return
	}
	root := t.TempDir()
	dir := filepath.Join(root, "state")
	sessionRequest(t, dir, zoneInput{Op: "status"}, "status")
	q := inflightGroupInput()
	interruptSessionWriter(t, root, phase, q)
	status := sessionRequest(t, dir, zoneInput{Op: "status"}, "status")
	if status["pending"] != float64(0) || status["notices"] != float64(1) {
		t.Fatal("uncommitted work survived, or the recovery notice was lost")
	}
	if _, err := os.Lstat(sessionProbeTemp(t, dir)); !errors.Is(err, os.ErrNotExist) ||
		sessionEnvelope(t, sessionProbeRead(t, filepath.Join(dir, "session.json"))).Incoming != nil {
		t.Fatal("restart retained the temporary file or incoming marker")
	}
	if sessionRequest(t, dir, q, "drop")["reason"] != "duplicate" {
		t.Fatal("reaccepted interrupted group input")
	}
	peek := zoneInput{Op: "dispatch-peek"}
	n := sessionRequest(t, dir, peek, "notice")
	if n["to"] != "主控" || n["kind"] != "restarted" || n["request"] != "" ||
		!strings.Contains(n["parts"].([]any)[0].(string), "[群「项目组」]") ||
		!reflect.DeepEqual(n, sessionRequest(t, dir, peek, "notice")) {
		t.Fatal("wrong or duplicated recovery receipt")
	}
	ack := zoneInput{Op: "ack", ID: n["id"].(string)}
	sessionRequest(t, dir, ack, "ack")
	sessionRequest(t, dir, ack, "error")
	sessionRequest(t, dir, peek, "error")
	if sessionRequest(t, dir, q, "drop")["reason"] != "duplicate" {
		t.Fatal("lost message identity after recovery")
	}
	sessionRequest(t, dir, peek, "error")
	t.Log("session-interrupt incoming verified")
}

func TestSessionInterruptCommittedAck(t *testing.T) {
	const phase = "ack"
	if token := os.Getenv(sessionProbeChild); token != "" {
		runSessionProbeChild(t, phase, token)
		return
	}
	root := t.TempDir()
	dir := filepath.Join(root, "state")
	request := func(q zoneInput, want string) row { return sessionRequest(t, dir, q, want) }
	private := request(collectionMsg("first"), "forward")["id"].(string)
	request(zoneInput{Op: "act", ID: private, Answer: "第一份结果"}, "completed")
	group := request(inflightGroupInput(), "forward")["id"].(string)
	request(zoneInput{Op: "act", ID: group, Answer: "第二份结果"}, "completed")
	peek := zoneInput{Op: "dispatch-peek"}
	first := request(peek, "outbox")
	if first["to"] != "主控" || first["request"] != private {
		t.Fatal("wrong initial recipient")
	}
	ack := zoneInput{Op: "ack", ID: first["id"].(string)}
	interruptSessionWriter(t, root, phase, ack)
	committed := sessionProbeRead(t, filepath.Join(dir, "session.json"))
	request(ack, "error")
	if !bytes.Equal(committed, sessionProbeRead(t, filepath.Join(dir, "session.json"))) {
		t.Fatal("stale confirmation changed the session")
	}
	next := request(peek, "outbox")
	if next["to"] != "项目组" || next["request"] != group || next["id"] == ack.ID ||
		next["parts"].([]any)[0] != "张三：第二份结果" || !reflect.DeepEqual(next, request(peek, "outbox")) {
		t.Fatal("recovered the wrong recipient or duplicated a confirmation")
	}
	request(ack, "error")
	confirm := zoneInput{Op: "ack", ID: next["id"].(string)}
	request(confirm, "ack")
	request(peek, "error")
	request(confirm, "error")
	request(peek, "error")
	t.Log("session-interrupt ack verified")
}

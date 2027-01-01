package station

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// QEMUConfig contains the files that an already-prepared one-shot Linux guest
// needs. It deliberately has no free-form argument field. The command builder
// below is the boundary used by a future guest adapter and mirrors the fixed
// QEMU invocation observed in the local Station Lab reconstruction.
type QEMUConfig struct {
	Executable  string
	FirmwareDir string
	WorkDir     string
	Kernel      string
	Initrd      string
	SerialFile  string
	ReplyFile   string
	MemoryMB    int
	CPUs        int
}

// QEMUCommand is a reviewed process description. Its accessors return only
// copies or immutable scalar values, so callers cannot mutate the argv vector.
type QEMUCommand struct {
	dir        string
	path       string
	args       []string
	serialFile string
	replyFile  string
}

// QEMUResult is the bounded result emitted by the Station Lab guest over the
// fixed virtio-serial file backend. Guest is intentionally a small, reviewed
// platform record rather than a free-form command response.
type QEMUResult struct {
	Data    []byte
	Summary string
	Guest   QEMUGuestInfo
}

type QEMUGuestInfo struct {
	OS      string `json:"os"`
	Kernel  string `json:"kernel"`
	Machine string `json:"machine"`
	Python  string `json:"python"`
	PID     int    `json:"pid"`
}

const (
	qemuMaxResult   = 28 << 20
	qemuHeaderLimit = 8 << 10
)

var (
	errQEMUReply      = errors.New("invalid QEMU guest reply")
	errQEMUGuest      = errors.New("QEMU guest task failed")
	errQEMUTimeout    = errors.New("QEMU guest timeout")
	errQEMUReplySize  = errors.New("QEMU guest result size mismatch")
	errQEMUReplyHash  = errors.New("QEMU guest result digest mismatch")
	errQEMUReplyExtra = errors.New("QEMU guest result exceeds limit")
)

type qemuReplyHeader struct {
	Guest   QEMUGuestInfo `json:"guest"`
	Summary string        `json:"summary"`
	SHA     string        `json:"sha"`
	Size    int64         `json:"size"`
	Error   string        `json:"error"`
}

const qemuReplyPortName = "org.stationlab.reply"
const qemuKernelAppend = "console=ttyS0 quiet loglevel=3 panic=-1 rdinit=/init"

var errQEMUConfig = errors.New("invalid QEMU guest configuration")

func validQEMUPath(raw string) bool {
	return raw != "" && filepath.IsAbs(raw) && filepath.Clean(raw) == raw && !strings.ContainsAny(raw, "\x00\r\n")
}

func validQEMUFileBackendPath(raw string) bool {
	return validQEMUPath(raw) && !strings.ContainsRune(raw, ',')
}

func validQEMUExecutable(raw string) bool {
	if !validQEMUPath(raw) {
		return false
	}
	base := strings.ToLower(filepath.Base(raw))
	return base == "qemu-system-x86_64" || base == "qemu-system-x86_64.exe"
}

// BuildQEMUCommand returns a no-network, no-display QEMU command for a
// single-use guest. It does not inspect, create or modify any path. The
// caller remains responsible for building the initramfs and copying firmware
// into the explicit work directory before starting the command.
func BuildQEMUCommand(cfg QEMUConfig) (QEMUCommand, error) {
	if !validQEMUExecutable(cfg.Executable) || !validQEMUPath(cfg.FirmwareDir) || !validQEMUPath(cfg.WorkDir) ||
		!validQEMUPath(cfg.Kernel) || !validQEMUPath(cfg.Initrd) || !validQEMUFileBackendPath(cfg.SerialFile) || !validQEMUFileBackendPath(cfg.ReplyFile) {
		return QEMUCommand{}, errQEMUConfig
	}
	if cfg.MemoryMB < 128 || cfg.MemoryMB > 65536 || cfg.CPUs < 1 || cfg.CPUs > 64 {
		return QEMUCommand{}, errQEMUConfig
	}
	args := []string{
		"-L", cfg.FirmwareDir,
		"-nodefaults", "-no-user-config", "-display", "none",
		"-monitor", "none", "-no-reboot", "-machine", "pc,accel=tcg", "-cpu", "max",
		"-smp", strconv.Itoa(cfg.CPUs), "-m", strconv.Itoa(cfg.MemoryMB),
		"-nic", "none", "-serial", "file:" + cfg.SerialFile,
		"-chardev", "file,id=reply,path=" + cfg.ReplyFile,
		"-device", "virtio-serial-pci,id=slio",
		"-device", "virtserialport,chardev=reply,name=" + qemuReplyPortName,
		"-kernel", cfg.Kernel, "-initrd", cfg.Initrd,
		"-append", qemuKernelAppend,
	}
	return QEMUCommand{dir: cfg.WorkDir, path: cfg.Executable, args: args, serialFile: cfg.SerialFile, replyFile: cfg.ReplyFile}, nil
}

// Args returns a copy of the reviewed argument vector.
func (q QEMUCommand) Args() []string { return append([]string(nil), q.args...) }

// Directory returns the reviewed working directory.
func (q QEMUCommand) Directory() string { return q.dir }

// Executable returns the reviewed executable path.
func (q QEMUCommand) Executable() string { return q.path }

// Command materializes the fixed process without inheriting caller settings.
// It does not start the process. A caller can attach bounded stdout/stderr and
// call Start or Run after its own guest policy has been checked.
func (q QEMUCommand) Command(ctx context.Context) (*exec.Cmd, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if !validQEMUExecutable(q.path) || !validQEMUPath(q.dir) || len(q.args) == 0 {
		return nil, errQEMUConfig
	}
	cmd := exec.CommandContext(ctx, q.path, q.args...)
	cmd.Dir = q.dir
	cmd.Env = []string{"LC_ALL=C", "PATH=/usr/sbin:/usr/bin:/sbin:/bin"}
	cmd.Stdin = nil
	return cmd, nil
}

// Run starts the already-prepared guest and waits for one bounded result.
// Callers must create the kernel, initramfs, firmware and working directory
// before invoking it. The method does not create files, invoke a shell or
// establish a network device. A timeout is mandatory so a broken guest cannot
// retain a station slot indefinitely.
func (q QEMUCommand) Run(ctx context.Context, timeout time.Duration) (QEMUResult, error) {
	if timeout <= 0 || timeout > 10*time.Minute || !validQEMUFileBackendPath(q.replyFile) {
		return QEMUResult{}, errQEMUConfig
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return QEMUResult{}, err
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd, err := q.Command(runCtx)
	if err != nil {
		return QEMUResult{}, err
	}
	if err := cmd.Start(); err != nil {
		return QEMUResult{}, err
	}
	waitErr := cmd.Wait()
	if err := runCtx.Err(); err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return QEMUResult{}, errQEMUTimeout
		}
		return QEMUResult{}, err
	}
	if waitErr != nil {
		return QEMUResult{}, waitErr
	}
	return readQEMUReply(q.replyFile)
}

func readQEMUReply(name string) (QEMUResult, error) {
	if !validQEMUFileBackendPath(name) {
		return QEMUResult{}, errQEMUConfig
	}
	f, err := os.Open(name)
	if err != nil {
		return QEMUResult{}, err
	}
	defer f.Close()
	br := bufio.NewReaderSize(f, qemuHeaderLimit)
	headerBytes, err := readQEMUHeader(br)
	if err != nil {
		return QEMUResult{}, err
	}
	var header qemuReplyHeader
	dec := json.NewDecoder(strings.NewReader(string(headerBytes)))
	if err := dec.Decode(&header); err != nil {
		return QEMUResult{}, fmt.Errorf("%w: header JSON: %v", errQEMUReply, err)
	}
	if header.Error != "" {
		return QEMUResult{}, fmt.Errorf("%w: %s", errQEMUGuest, truncateQEMUError(header.Error))
	}
	if header.Guest.OS != "Linux" || header.Guest.PID != 1 || header.Size < 0 || header.Size > qemuMaxResult || len(header.SHA) != sha256.Size*2 {
		return QEMUResult{}, errQEMUReply
	}
	if _, err := hex.DecodeString(header.SHA); err != nil || strings.ToLower(header.SHA) != header.SHA {
		return QEMUResult{}, errQEMUReply
	}
	data, err := io.ReadAll(io.LimitReader(br, qemuMaxResult+1))
	if err != nil {
		return QEMUResult{}, err
	}
	if int64(len(data)) > qemuMaxResult {
		return QEMUResult{}, errQEMUReplyExtra
	}
	if int64(len(data)) != header.Size {
		return QEMUResult{}, errQEMUReplySize
	}
	hash := sha256.Sum256(data)
	if hex.EncodeToString(hash[:]) != header.SHA {
		return QEMUResult{}, errQEMUReplyHash
	}
	return QEMUResult{Data: data, Summary: header.Summary, Guest: header.Guest}, nil
}

func readQEMUHeader(br *bufio.Reader) ([]byte, error) {
	line := make([]byte, 0, qemuHeaderLimit)
	for len(line) <= qemuHeaderLimit {
		b, err := br.ReadByte()
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil, fmt.Errorf("%w: missing newline", errQEMUReply)
			}
			return nil, err
		}
		if b == '\n' {
			if len(line) == 0 {
				return nil, errQEMUReply
			}
			return line, nil
		}
		line = append(line, b)
	}
	return nil, errQEMUReply
}

func truncateQEMUError(s string) string {
	const max = 160
	if len(s) <= max {
		return s
	}
	return s[:max]
}

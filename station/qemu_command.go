package station

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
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

// QEMUCommand is a reviewed process description. Args excludes Executable and
// contains only fixed switches plus validated paths and resource numbers.
type QEMUCommand struct {
	Dir  string
	Path string
	Args []string
}

const qemuReplyPortName = "org.stationlab.reply"
const qemuKernelAppend = "console=ttyS0 quiet loglevel=3 panic=-1 rdinit=/init"

var errQEMUConfig = errors.New("invalid QEMU guest configuration")

func validQEMUPath(raw string) bool {
	return raw != "" && filepath.IsAbs(raw) && filepath.Clean(raw) == raw && !strings.ContainsAny(raw, "\x00\r\n")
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
		!validQEMUPath(cfg.Kernel) || !validQEMUPath(cfg.Initrd) || !validQEMUPath(cfg.SerialFile) || !validQEMUPath(cfg.ReplyFile) {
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
	return QEMUCommand{Dir: cfg.WorkDir, Path: cfg.Executable, Args: args}, nil
}

// Command materializes the fixed process without inheriting caller settings.
// It does not start the process. A caller can attach bounded stdout/stderr and
// call Start or Run after its own guest policy has been checked.
func (q QEMUCommand) Command(ctx context.Context) (*exec.Cmd, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if !validQEMUExecutable(q.Path) || !validQEMUPath(q.Dir) || len(q.Args) == 0 {
		return nil, errQEMUConfig
	}
	cmd := exec.CommandContext(ctx, q.Path, q.Args...)
	cmd.Dir = q.Dir
	cmd.Env = []string{"LC_ALL=C", "PATH=/usr/sbin:/usr/bin:/sbin:/bin"}
	cmd.Stdin = nil
	return cmd, nil
}

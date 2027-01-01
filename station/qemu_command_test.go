package station

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func qemuFixtureConfig(t *testing.T) QEMUConfig {
	root := t.TempDir()
	return QEMUConfig{
		Executable:  filepath.Join(root, "qemu-system-x86_64.exe"),
		FirmwareDir: filepath.Join(root, "firmware"),
		WorkDir:     filepath.Join(root, "work"),
		Kernel:      filepath.Join(root, "work", "kernel"),
		Initrd:      filepath.Join(root, "work", "task.cpio"),
		SerialFile:  filepath.Join(root, "work", "console.txt"),
		ReplyFile:   filepath.Join(root, "work", "reply.bin"),
		MemoryMB:    512,
		CPUs:        1,
	}
}

func TestBuildQEMUCommandUsesFixedOfflineGuestArguments(t *testing.T) {
	cfg := qemuFixtureConfig(t)
	got, err := BuildQEMUCommand(cfg)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"-L", cfg.FirmwareDir,
		"-nodefaults", "-no-user-config", "-display", "none",
		"-monitor", "none", "-no-reboot", "-machine", "pc,accel=tcg", "-cpu", "max",
		"-smp", "1", "-m", "512", "-nic", "none", "-serial", "file:" + cfg.SerialFile,
		"-chardev", "file,id=reply,path=" + cfg.ReplyFile,
		"-device", "virtio-serial-pci,id=slio",
		"-device", "virtserialport,chardev=reply,name=org.stationlab.reply",
		"-kernel", cfg.Kernel, "-initrd", cfg.Initrd,
		"-append", "console=ttyS0 quiet loglevel=3 panic=-1 rdinit=/init",
	}
	if got.Directory() != cfg.WorkDir || got.Executable() != cfg.Executable || !reflect.DeepEqual(got.Args(), want) {
		t.Fatalf("command dir=%q path=%q args=%#v want dir=%q path=%q args=%#v", got.Directory(), got.Executable(), got.Args(), cfg.WorkDir, cfg.Executable, want)
	}
	args := got.Args()
	args[0] = "-bad"
	if got.Args()[0] != "-L" {
		t.Fatal("QEMU command exposed mutable arguments")
	}
}

func TestBuildQEMUCommandRejectsInjectionAndUnsafeResources(t *testing.T) {
	base := qemuFixtureConfig(t)
	cases := []QEMUConfig{
		func() QEMUConfig {
			x := base
			x.Executable = filepath.Join(filepath.Dir(x.Executable), "qemu-system-x86_64.exe;bad")
			return x
		}(),
		func() QEMUConfig { x := base; x.Initrd += "\n"; return x }(),
		func() QEMUConfig {
			x := base
			x.ReplyFile = filepath.Join(filepath.Dir(x.ReplyFile), "reply,unsafe.bin")
			return x
		}(),
		func() QEMUConfig { x := base; x.MemoryMB = 127; return x }(),
		func() QEMUConfig { x := base; x.CPUs = 65; return x }(),
		func() QEMUConfig { x := base; x.WorkDir = "."; return x }(),
	}
	for i, cfg := range cases {
		if _, err := BuildQEMUCommand(cfg); err == nil {
			t.Fatalf("case %d accepted unsafe QEMU config", i)
		}
	}
}

func TestQEMUCommandUsesCleanEnvironmentAndContext(t *testing.T) {
	cfg := qemuFixtureConfig(t)
	q, err := BuildQEMUCommand(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cmd, err := q.Command(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if cmd.Dir != cfg.WorkDir || cmd.Stdin != nil || !reflect.DeepEqual(cmd.Env, []string{"LC_ALL=C", "PATH=/usr/sbin:/usr/bin:/sbin:/bin"}) {
		t.Fatalf("cmd dir=%q stdin=%v env=%#v", cmd.Dir, cmd.Stdin, cmd.Env)
	}
}

func TestReadQEMUReplyValidatesHeaderAndPayload(t *testing.T) {
	root := t.TempDir()
	reply := filepath.Join(root, "reply.bin")
	data := []byte("guest result")
	hash := sha256.Sum256(data)
	header := `{"guest":{"os":"Linux","kernel":"6.1","machine":"x86_64","python":"3.12","pid":1},"summary":"ok","sha":"` + hex.EncodeToString(hash[:]) + `","size":12}`
	if err := os.WriteFile(reply, append(append([]byte(header), '\n'), data...), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := readQEMUReply(reply)
	if err != nil {
		t.Fatal(err)
	}
	if string(got.Data) != string(data) || got.Summary != "ok" || got.Guest.OS != "Linux" || got.Guest.PID != 1 {
		t.Fatalf("reply = %#v", got)
	}
}

func TestReadQEMUReplyRejectsMismatchAndGuestError(t *testing.T) {
	root := t.TempDir()
	write := func(t *testing.T, header string, data []byte) error {
		t.Helper()
		return os.WriteFile(filepath.Join(root, "reply.bin"), append(append([]byte(header), '\n'), data...), 0o600)
	}
	data := []byte("payload")
	hash := sha256.Sum256(data)
	valid := `{"guest":{"os":"Linux","pid":1},"summary":"ok","sha":"` + hex.EncodeToString(hash[:]) + `","size":7}`
	if err := write(t, valid, []byte("changed")); err != nil {
		t.Fatal(err)
	}
	if _, err := readQEMUReply(filepath.Join(root, "reply.bin")); !errors.Is(err, errQEMUReplyHash) {
		t.Fatalf("hash error = %v", err)
	}
	errorHeader := `{"guest":{"os":"Linux","pid":1},"error":"tool failed"}`
	if err := write(t, errorHeader, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := readQEMUReply(filepath.Join(root, "reply.bin")); !errors.Is(err, errQEMUGuest) || !strings.Contains(err.Error(), "tool failed") {
		t.Fatalf("guest error = %v", err)
	}
}

func TestReadQEMUReplyRejectsOversizedHeader(t *testing.T) {
	root := t.TempDir()
	line := strings.Repeat("x", qemuHeaderLimit+1) + "\n"
	name := filepath.Join(root, "reply.bin")
	if err := os.WriteFile(name, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readQEMUReply(name); !errors.Is(err, errQEMUReply) {
		t.Fatalf("oversized header error = %v", err)
	}
}

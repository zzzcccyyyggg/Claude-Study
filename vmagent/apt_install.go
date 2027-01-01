package vmagent

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"wscompute/vmproto"
)

// The original manager reads dpkg's control paragraphs, never the output of
// a localized command. Foreign architectures must not satisfy a native request.
func aptPackageStatus(src io.Reader, arch string) (map[string]string, error) {
	scanner := bufio.NewScanner(src)
	scanner.Buffer(make([]byte, 64<<10), 4<<20)
	entries := make(map[string]string)
	var name, architecture, status string
	finish := func() {
		if (architecture == "all" || architecture == arch) && vmproto.ValidAptPackage(name) {
			entries[name] = status
		}
		name, architecture, status = "", "", ""
	}
	for scanner.Scan() {
		line := scanner.Text()
		switch {
		case line == "":
			finish()
		case strings.HasPrefix(line, "Package: "):
			name = strings.TrimPrefix(line, "Package: ")
		case strings.HasPrefix(line, "Architecture: "):
			architecture = strings.TrimPrefix(line, "Architecture: ")
		case strings.HasPrefix(line, "Status: "):
			status = strings.TrimPrefix(line, "Status: ")
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	finish()
	return entries, nil
}

func guestAPTStatus() (map[string]string, error) {
	f, err := os.Open("/var/lib/dpkg/status")
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return aptPackageStatus(f, runtime.GOARCH)
}

type aptCommand func(context.Context, []string, []string) error

// A failed installation may have completed some requested packages. Retain
// only verified package names, never terminal output or environment data.
type aptInstallError struct {
	cause     error
	installed []string
}

func (e *aptInstallError) Error() string { return e.cause.Error() }
func (e *aptInstallError) Unwrap() error { return e.cause }

// installAPT receives an explicitly opened guest runtime root. A test may
// inject a synthetic status file and a recorder in place of both processes.
func installAPT(ctx context.Context, root *os.Root, packages []string,
	status func() (map[string]string, error), run aptCommand) (err error) {
	if ctx == nil || run == nil || status == nil {
		return os.ErrInvalid
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	requested := slices.Clone(packages)
	if err = (vmproto.ToolchainRequest{Op: "apt", Packages: requested}).Validate(); err != nil {
		return err
	}
	before, err := status()
	if err != nil {
		return fmt.Errorf("读取 Debian 软件包状态失败: %w", err)
	}
	pending := make([]string, 0, len(requested))
	for _, name := range requested {
		if !strings.HasSuffix(before[name], " ok installed") {
			pending = append(pending, name)
		}
	}
	if err = ctx.Err(); err != nil || len(pending) == 0 {
		return err
	}
	policy, cleanup, err := PrepareAPTPolicy(root)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, cleanup()) }()
	if err = ctx.Err(); err != nil {
		return err
	}
	runErr := run(ctx, []string{"update"}, slices.Clone(policy.Env))
	if runErr != nil {
		runErr = fmt.Errorf("无法取得并验证 Debian 软件源索引: %w", runErr)
	} else {
		if err = ctx.Err(); err != nil {
			return err
		}
		args := []string{"install", "-y", "--no-install-recommends", "--no-remove", "--"}
		for _, name := range pending {
			args = append(args, "?exact-name("+name+")")
		}
		if runErr = run(ctx, args, slices.Clone(policy.Env)); runErr != nil {
			runErr = fmt.Errorf("Debian 软件包安装未完成: %w", runErr)
		}
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	after, readErr := status()
	if readErr != nil {
		return errors.Join(runErr, fmt.Errorf("读取 Debian 软件包状态失败: %w", readErr))
	}
	installed := make([]string, 0, len(requested))
	for _, name := range requested {
		if strings.HasSuffix(after[name], " ok installed") {
			installed = append(installed, name)
		}
	}
	if len(installed) != len(requested) && runErr == nil {
		runErr = errors.New("指定的 Debian 二进制包未安装，请核对包名和软件源")
	}
	if runErr != nil {
		return &aptInstallError{runErr, installed}
	}
	return ctx.Err()
}

// InstallApt is opt-in and belongs inside the disposable Linux guest only.
// The default replay has no runner. Never fall back to host APT defaults
// when the expected runtime directory or policy is unavailable.
func (r *LinuxToolchainRunner) InstallApt(ctx context.Context, packages []string) error {
	if runtime.GOOS != "linux" {
		return errors.New("real apt installation requires a Linux guest")
	}
	if r == nil || ctx == nil || !filepath.IsAbs(r.AptPath) || filepath.Clean(r.AptPath) != r.AptPath {
		return os.ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := (vmproto.ToolchainRequest{Op: "apt", Packages: packages}).Validate(); err != nil {
		return err
	}
	st, err := os.Lstat(APTPolicyRuntimeDir)
	if err != nil {
		return err
	}
	if !st.IsDir() {
		return os.ErrPermission
	}
	root, err := os.OpenRoot(APTPolicyRuntimeDir)
	if err != nil {
		return err
	}
	defer root.Close()
	if opened, e := root.Stat("."); e != nil || !os.SameFile(st, opened) {
		return os.ErrPermission
	}
	return installAPT(ctx, root, packages, guestAPTStatus, func(ctx context.Context, args, env []string) error {
		cmd := exec.CommandContext(ctx, r.AptPath, args...)
		cmd.Dir = "/"
		cmd.Env = env
		return cmd.Run()
	})
}

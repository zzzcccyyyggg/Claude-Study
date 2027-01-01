//go:build windows

package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"unsafe"
)

// Runtime directories are provisioned read-only by the installer. Never search
// PATH, consult user profiles, inherit the broker environment, or fall back.
const sandboxRuntimeRoot = `D:\DevTools\compute-station\runtimes`

var (
	sbKernel        = syscall.NewLazyDLL("kernel32.dll")
	sbUser          = syscall.NewLazyDLL("userenv.dll")
	sbAdvapi        = syscall.NewLazyDLL("advapi32.dll")
	sbInitAttrs     = sbKernel.NewProc("InitializeProcThreadAttributeList")
	sbUpdateAttrs   = sbKernel.NewProc("UpdateProcThreadAttribute")
	sbDeleteAttrs   = sbKernel.NewProc("DeleteProcThreadAttributeList")
	sbCreateProcess = sbKernel.NewProc("CreateProcessW")
	sbCreateProfile = sbUser.NewProc("CreateAppContainerProfile")
	sbDeleteProfile = sbUser.NewProc("DeleteAppContainerProfile")
	sbFreeSid       = sbAdvapi.NewProc("FreeSid")
	sbGetSecurity   = sbAdvapi.NewProc("GetNamedSecurityInfoW")
	sbSetSecurity   = sbAdvapi.NewProc("SetNamedSecurityInfoW")
	sbSetEntries    = sbAdvapi.NewProc("SetEntriesInAclW")
	sbLocalFree     = sbKernel.NewProc("LocalFree")
	sbGetToken      = sbAdvapi.NewProc("GetTokenInformation")
	sbOpenToken     = sbAdvapi.NewProc("OpenProcessToken")
	sbEqualSid      = sbAdvapi.NewProc("EqualSid")
	sbInJob         = sbKernel.NewProc("IsProcessInJob")
)

type sbStartup struct {
	Startup syscall.StartupInfo
	Attrs   uintptr
}
type sbCapabilities struct {
	Sid          uintptr
	Capabilities uintptr
	Count        uint32
	Reserved     uint32
}
type sbTrustee struct {
	Multiple  uintptr
	Operation uint32
	Form      uint32
	Type      uint32
	Name      uintptr
}
type sbExplicitAccess struct {
	Permissions uint32
	Mode        uint32
	Inheritance uint32
	Trustee     sbTrustee
}

func sbError(name string, err error) error { return fmt.Errorf("sandbox %s: %w", name, err) }
func sbUTF(s string) *uint16               { p, _ := syscall.UTF16PtrFromString(s); return p }

// Grant only the unique job SID to the already created, private job directory.
func sbGrantDirectory(path string, sid uintptr) error {
	var old, desc, acl uintptr
	name := sbUTF(path)
	code, _, _ := sbGetSecurity.Call(uintptr(unsafe.Pointer(name)), 1, 4, 0, 0, uintptr(unsafe.Pointer(&old)), 0, uintptr(unsafe.Pointer(&desc)))
	if code != 0 {
		return sbError("read directory ACL", syscall.Errno(code))
	}
	defer sbLocalFree.Call(desc)
	ea := sbExplicitAccess{Permissions: 0x1301bf, Mode: 1, Inheritance: 3, Trustee: sbTrustee{Form: 0, Type: 5, Name: sid}}
	code, _, _ = sbSetEntries.Call(1, uintptr(unsafe.Pointer(&ea)), old, uintptr(unsafe.Pointer(&acl)))
	if code != 0 {
		return sbError("build directory ACL", syscall.Errno(code))
	}
	defer sbLocalFree.Call(acl)
	code, _, _ = sbSetSecurity.Call(uintptr(unsafe.Pointer(name)), 1, 4, 0, 0, acl, 0)
	runtime.KeepAlive(name)
	if code != 0 {
		return sbError("set directory ACL", syscall.Errno(code))
	}
	return nil
}

func sbCreateJob() (syscall.Handle, error) {
	job, err := createKillJob()
	if err != nil {
		return 0, err
	}
	fail := func(err error) (syscall.Handle, error) { syscall.CloseHandle(job); return 0, err }
	var info jobObjectExtendedLimitInfo
	// Job-wide committed memory, aggregate process count, and low scheduling priority.
	info.BasicLimitInformation.LimitFlags = 0x2000 | 0x200 | 0x8 | 0x20
	info.BasicLimitInformation.ActiveProcessLimit = 8
	info.BasicLimitInformation.PriorityClass = 0x4000
	info.JobMemoryLimit = 1024 * 1024 * 1024
	ok, _, e := procSetInfoJobObject.Call(uintptr(job), 9, uintptr(unsafe.Pointer(&info)), unsafe.Sizeof(info))
	if ok == 0 {
		return fail(sbError("job limits", e))
	}
	cpu := struct{ Flags, Rate uint32 }{5, 1000} // ENABLE | HARD_CAP, 10% of total CPU.
	ok, _, e = procSetInfoJobObject.Call(uintptr(job), 15, uintptr(unsafe.Pointer(&cpu)), unsafe.Sizeof(cpu))
	if ok == 0 {
		return fail(sbError("CPU hard cap", e))
	}
	return job, nil
}

func sbVerifyToken(process syscall.Handle, sid uintptr, job syscall.Handle) error {
	var token syscall.Handle
	ok, _, e := sbOpenToken.Call(uintptr(process), 8, uintptr(unsafe.Pointer(&token)))
	if ok == 0 {
		return sbError("open child token", e)
	}
	defer syscall.CloseHandle(token)
	for _, check := range []struct {
		class uint32
		want  uint32
	}{{29, 1}} {
		var value, length uint32
		ok, _, e = sbGetToken.Call(uintptr(token), uintptr(check.class), uintptr(unsafe.Pointer(&value)), 4, uintptr(unsafe.Pointer(&length)))
		if ok == 0 || value != check.want {
			return fmt.Errorf("sandbox token class %d verification failed (%v)", check.class, e)
		}
	}
	var sidBuffer [1024]byte
	var length uint32
	ok, _, e = sbGetToken.Call(uintptr(token), 31, uintptr(unsafe.Pointer(&sidBuffer[0])), uintptr(len(sidBuffer)), uintptr(unsafe.Pointer(&length)))
	if ok == 0 {
		return sbError("AppContainer SID", e)
	}
	equal, _, _ := sbEqualSid.Call(*(*uintptr)(unsafe.Pointer(&sidBuffer[0])), sid)
	if equal == 0 {
		return fmt.Errorf("sandbox child has unexpected AppContainer SID")
	}
	var member uint32
	ok, _, e = sbInJob.Call(uintptr(process), uintptr(job), uintptr(unsafe.Pointer(&member)))
	if ok == 0 || member != 1 {
		return sbError("job membership verification", e)
	}
	return nil
}

func sandboxRun(ctx context.Context, lang, dir, file string, stdout, stderr io.Writer) (int, error) {
	return sandboxRunWithRuntime(ctx, lang, dir, file, sandboxRuntimeRoot, stdout, stderr)
}

func sandboxRunWithRuntime(ctx context.Context, lang, dir, file, runtimeRoot string, stdout, stderr io.Writer) (int, error) {
	return sandboxRunWithPolicy(ctx, lang, dir, file, runtimeRoot, stdout, stderr, true)
}
func sandboxRunWithPolicy(ctx context.Context, lang, dir, file, runtimeRoot string, stdout, stderr io.Writer, lpac bool) (exitCode int, retErr error) {
	if err := ctx.Err(); err != nil {
		return -1, err
	}
	// This private method exists for synthetic tests. Production only calls sandboxRun.
	var exe string
	var args []string
	switch lang {
	case "python":
		exe = filepath.Join(runtimeRoot, "python", "python.exe")
		args = []string{"-I", "-B", file}
	case "node":
		exe = filepath.Join(runtimeRoot, "node", "node.exe")
		args = []string{"--preserve-symlinks", "--preserve-symlinks-main", file}
	case "powershell":
		exe = filepath.Join(runtimeRoot, "powershell", "pwsh.exe")
		args = []string{"-NoLogo", "-NoProfile", "-NonInteractive", "-File", file}
	default:
		return -1, fmt.Errorf("sandbox unsupported runtime")
	}
	for _, p := range []string{dir, file, exe} {
		if !filepath.IsAbs(p) || strings.ContainsRune(p, 0) {
			return -1, fmt.Errorf("sandbox requires absolute paths")
		}
		fi, err := os.Lstat(p)
		if err != nil || fi.Mode()&os.ModeSymlink != 0 {
			return -1, fmt.Errorf("sandbox invalid path")
		}
	}
	if filepath.Clean(filepath.Dir(file)) != filepath.Clean(dir) {
		return -1, fmt.Errorf("sandbox script must be directly in job directory")
	}
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return -1, err
	}
	profile := sbUTF("D30.job." + hex.EncodeToString(random[:]))
	var sid uintptr
	hr, _, _ := sbCreateProfile.Call(uintptr(unsafe.Pointer(profile)), uintptr(unsafe.Pointer(profile)), uintptr(unsafe.Pointer(profile)), 0, 0, uintptr(unsafe.Pointer(&sid)))
	if int32(hr) < 0 {
		return -1, fmt.Errorf("sandbox profile creation HRESULT 0x%x", uint32(hr))
	}
	defer sbFreeSid.Call(sid)
	defer func() {
		hr, _, _ := sbDeleteProfile.Call(uintptr(unsafe.Pointer(profile)))
		if int32(hr) < 0 && retErr == nil {
			retErr = fmt.Errorf("sandbox profile cleanup HRESULT 0x%x", uint32(hr))
		}
	}()
	if err := sbGrantDirectory(dir, sid); err != nil {
		return -1, err
	}
	job, err := sbCreateJob()
	if err != nil {
		return -1, err
	}
	defer syscall.CloseHandle(job)
	defer procTerminateJobObject.Call(uintptr(job), 1)

	// Only these three anonymous pipe handles enter the child.
	sa := syscall.SecurityAttributes{Length: uint32(unsafe.Sizeof(syscall.SecurityAttributes{})), InheritHandle: 1}
	var inR, inW, outR, outW, errR, errW syscall.Handle
	handles := []*syscall.Handle{&inR, &inW, &outR, &outW, &errR, &errW}
	defer func() {
		for _, h := range handles {
			if *h != 0 {
				syscall.CloseHandle(*h)
			}
		}
	}()
	for _, pair := range [][2]*syscall.Handle{{&inR, &inW}, {&outR, &outW}, {&errR, &errW}} {
		if err := syscall.CreatePipe(pair[0], pair[1], &sa, 0); err != nil {
			return -1, sbError("create pipe", err)
		}
	}
	for _, h := range []syscall.Handle{inW, outR, errR} {
		if err := syscall.SetHandleInformation(h, 1, 0); err != nil {
			return -1, err
		}
	}
	syscall.CloseHandle(inW)
	inW = 0 // stdin EOF

	var attrSize uintptr
	sbInitAttrs.Call(0, 4, 0, uintptr(unsafe.Pointer(&attrSize)))
	if attrSize == 0 {
		return -1, fmt.Errorf("sandbox attribute sizing failed")
	}
	attrs := make([]byte, attrSize)
	attrPtr := uintptr(unsafe.Pointer(&attrs[0]))
	ok, _, e := sbInitAttrs.Call(attrPtr, 4, 0, uintptr(unsafe.Pointer(&attrSize)))
	if ok == 0 {
		return -1, sbError("attributes", e)
	}
	defer func() { sbDeleteAttrs.Call(uintptr(unsafe.Pointer(&attrs[0]))) }()
	caps := sbCapabilities{Sid: sid}
	childHandles := []syscall.Handle{inR, outW, errW}
	policy := uint32(0)
	if lpac {
		policy = 1
	}
	for _, v := range []struct{ kind, ptr, size uintptr }{
		{0x20009, uintptr(unsafe.Pointer(&caps)), unsafe.Sizeof(caps)},
		{0x2000d, uintptr(unsafe.Pointer(&job)), unsafe.Sizeof(job)},
		{0x20002, uintptr(unsafe.Pointer(&childHandles[0])), uintptr(len(childHandles)) * unsafe.Sizeof(childHandles[0])},
		{0x2000f, uintptr(unsafe.Pointer(&policy)), unsafe.Sizeof(policy)},
	} {
		ok, _, e = sbUpdateAttrs.Call(attrPtr, 0, v.kind, v.ptr, v.size, 0, 0)
		if ok == 0 {
			return -1, sbError("set mandatory process attribute", e)
		}
	}
	si := sbStartup{Attrs: attrPtr}
	si.Startup.Cb = uint32(unsafe.Sizeof(si))
	si.Startup.Flags = 0x100
	si.Startup.StdInput = inR
	si.Startup.StdOutput = outW
	si.Startup.StdErr = errW
	var pi syscall.ProcessInformation
	words := []string{syscall.EscapeArg(exe)}
	for _, arg := range args {
		words = append(words, syscall.EscapeArg(arg))
	}
	command := sbUTF(strings.Join(words, " "))
	windows := os.Getenv("SystemRoot")
	if windows == "" {
		windows = `C:\Windows`
	}
	env := []string{"SystemRoot=" + windows, "WINDIR=" + windows, "PATH=" + filepath.Dir(exe) + ";" + filepath.Join(windows, "System32"), "TEMP=" + dir, "TMP=" + dir, "HOME=" + dir, "USERPROFILE=" + dir, "LOCALAPPDATA=" + dir, "APPDATA=" + dir, "PYTHONIOENCODING=utf-8", "DOTNET_CLI_TELEMETRY_OPTOUT=1", "POWERSHELL_TELEMETRY_OPTOUT=1", "DOTNET_PROCESSOR_COUNT=2"}
	var envBlock []uint16
	// StringToUTF16 rejects embedded NUL, so construct the environment explicitly.
	envBlock = nil
	for _, entry := range env {
		u, err := syscall.UTF16FromString(entry)
		if err != nil {
			return -1, err
		}
		envBlock = append(envBlock, u...)
	}
	envBlock = append(envBlock, 0)
	ok, _, e = sbCreateProcess.Call(uintptr(unsafe.Pointer(sbUTF(exe))), uintptr(unsafe.Pointer(command)), 0, 0, 1, 0x80000|0x8000000|0x400|0x4|0x4000, uintptr(unsafe.Pointer(&envBlock[0])), uintptr(unsafe.Pointer(sbUTF(dir))), uintptr(unsafe.Pointer(&si)), uintptr(unsafe.Pointer(&pi)))
	runtime.KeepAlive(attrs)
	runtime.KeepAlive(caps)
	runtime.KeepAlive(childHandles)
	runtime.KeepAlive(policy)
	runtime.KeepAlive(envBlock)
	if ok == 0 {
		return -1, sbError("CreateProcess", e)
	}
	defer syscall.CloseHandle(pi.Process)
	defer syscall.CloseHandle(pi.Thread)
	defer func() {
		procTerminateJobObject.Call(uintptr(job), 1)
		syscall.WaitForSingleObject(pi.Process, syscall.INFINITE)
	}()
	for _, h := range []*syscall.Handle{&inR, &outW, &errW} {
		syscall.CloseHandle(*h)
		*h = 0
	}
	if err := sbVerifyToken(pi.Process, sid, job); err != nil {
		return -1, err
	}
	var copies sync.WaitGroup
	for _, p := range []struct {
		h *syscall.Handle
		w io.Writer
	}{{&outR, stdout}, {&errR, stderr}} {
		f := os.NewFile(uintptr(*p.h), "sandbox-pipe")
		*p.h = 0
		copies.Add(1)
		go func(f *os.File, w io.Writer) { defer copies.Done(); defer f.Close(); io.Copy(w, f) }(f, p.w)
	}
	if err := ctx.Err(); err != nil {
		procTerminateJobObject.Call(uintptr(job), 1)
		copies.Wait()
		return -1, err
	}
	count, _, e := procResumeThread.Call(uintptr(pi.Thread))
	if uint32(count) == ^uint32(0) {
		procTerminateJobObject.Call(uintptr(job), 1)
		copies.Wait()
		return -1, sbError("ResumeThread", e)
	}
	done := make(chan struct{})
	watchDone := make(chan struct{})
	go func() {
		defer close(watchDone)
		select {
		case <-ctx.Done():
			procTerminateJobObject.Call(uintptr(job), 1)
		case <-done:
		}
	}()
	_, waitErr := syscall.WaitForSingleObject(pi.Process, syscall.INFINITE)
	close(done)
	<-watchDone
	procTerminateJobObject.Call(uintptr(job), 1)
	copies.Wait()
	if waitErr != nil {
		return -1, sbError("wait", waitErr)
	}
	var exit uint32
	if err := syscall.GetExitCodeProcess(pi.Process, &exit); err != nil {
		return -1, err
	}
	if ctx.Err() != nil {
		return int(exit), ctx.Err()
	}
	if exit != 0 {
		return int(exit), fmt.Errorf("sandbox process exited with code %d", exit)
	}
	return 0, nil
}

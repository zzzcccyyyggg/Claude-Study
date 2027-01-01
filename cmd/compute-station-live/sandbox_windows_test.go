//go:build windows

package main

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Opt in explicitly. All fixtures are synthetic and remain on D:.
func TestSandboxSynthetic(t *testing.T) {
	if os.Getenv("D30_SANDBOX_TEST") != "1" {
		t.Skip("requires opt-in and test runtime provisioning")
	}
	base := `D:\DevCache\D30Lab`
	runtimeRoot := filepath.Join(base, "runtime")
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	loopbackPort := listener.Addr().(*net.TCPAddr).Port
	outside := filepath.Join(base, "outside-canary.txt")
	if err := os.WriteFile(outside, []byte("SYNTHETIC_ONLY"), 0600); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name, lang, ext, code, want string
		timeout                     time.Duration
		fail                        bool
	}{
		{"python", "python", ".py", "print(sum(range(1,101)))", "5050", 15 * time.Second, false},
		{"node", "node", ".js", "console.log(Array.from({length:100},(_,i)=>i+1).reduce((a,b)=>a+b,0))", "5050", 15 * time.Second, false},
		{"powershell", "powershell", ".ps1", "(1..100 | Measure-Object -Sum).Sum", "5050", 25 * time.Second, false},
		{"files-network-child-env", "python", ".py", fmt.Sprintf(`import os,socket,subprocess,sys,json
open('inside.txt','w').write('ok')
assert open('inside.txt').read()=='ok'
for mode in ['r','w']:
 try: open(%q,mode); raise AssertionError('outside access allowed')
 except PermissionError: pass
for host,port in [('127.0.0.1',%d),('1.1.1.1',443),('192.168.1.1',443)]:
 s=socket.socket();s.settimeout(.5)
 try: s.connect((host,port));raise AssertionError('network allowed')
 except OSError as e: print('network-denied',host,getattr(e,'winerror',None))
 finally:s.close()
assert 'D30_TEST_SECRET' not in os.environ
child='import os;\ntry: open('+repr(%q)+'); raise AssertionError("child outside allowed")\nexcept PermissionError: print("child-denied")'
print(subprocess.check_output([sys.executable,'-I','-c',child]).decode())
print('isolation-ok')`, outside, loopbackPort, outside), "isolation-ok", 20 * time.Second, false},
		{"timeout", "python", ".py", "import time; print('started',flush=True); time.sleep(30)", "", 2 * time.Second, true},
		{"memory", "python", ".py", "print('started',flush=True); a=bytearray(1400*1024*1024); print('memory-limit-failed')", "", 15 * time.Second, true},
		{"cpu", "python", ".py", `import subprocess,sys,time,os
code="import time; t=time.monotonic();c=time.process_time();\nwhile time.monotonic()-t<4: pass\nprint(time.process_time()-c)"
t=time.monotonic()
ps=[subprocess.Popen([sys.executable,'-I','-c',code],stdout=subprocess.PIPE) for _ in range(4)]
total=sum(float(p.communicate()[0]) for p in ps)
wall=time.monotonic()-t
ratio=total/wall/os.cpu_count()
print('CPU aggregate seconds',total,'wall',wall,'machine fraction',ratio)
assert ratio<.16
print('cpu-cap-ok')`, "cpu-cap-ok", 15 * time.Second, false},
		{"process-count", "python", ".py", `import subprocess,sys,time
ps=[]
for i in range(12):
 try: ps.append(subprocess.Popen([sys.executable,'-I','-c','import time;time.sleep(20)']))
 except OSError: pass
time.sleep(.4)
alive=sum(p.poll() is None for p in ps)
print('live children',alive)
assert 1<=alive<=7
print('process-cap-ok')`, "process-cap-ok", 10 * time.Second, false},
	}
	os.Setenv("D30_TEST_SECRET", "SYNTHETIC_SECRET")
	defer os.Unsetenv("D30_TEST_SECRET")
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir, err := os.MkdirTemp(base, "job-")
			if err != nil {
				t.Fatal(err)
			}
			defer os.RemoveAll(dir)
			file := filepath.Join(dir, "test"+tc.ext)
			if err := os.WriteFile(file, []byte(tc.code), 0600); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), tc.timeout)
			defer cancel()
			var out, errout bytes.Buffer
			start := time.Now()
			exit, err := sandboxRunWithPolicy(ctx, tc.lang, dir, file, runtimeRoot, &out, &errout, os.Getenv("D30_SANDBOX_LPAC") == "1")
			t.Logf("exit=%d error=%v duration=%s stdout=%q stderr=%q", exit, err, time.Since(start), out.String(), errout.String())
			if tc.fail {
				if err == nil {
					t.Fatal("expected resource limit to reject computation")
				}
				if exit == -1 || !strings.Contains(out.String(), "started") {
					t.Fatal("runtime did not start, resource limit untested")
				}
			} else if err != nil || !strings.Contains(out.String(), tc.want) {
				t.Fatal("sandbox behavior failed")
			}
		})
	}
}

func TestSandboxStopDescendants(t *testing.T) {
	if os.Getenv("D30_SANDBOX_TEST") != "1" {
		t.Skip("requires opt-in")
	}
	base := `D:\DevCache\D30Lab`
	dir, err := os.MkdirTemp(base, "stop-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	marker := filepath.Join(dir, "orphan.txt")
	code := fmt.Sprintf("import subprocess,sys,time\nchild='import time;time.sleep(4);open('+repr(%q)+',\"w\").write(\"orphan\")'\nsubprocess.Popen([sys.executable,'-I','-c',child]);print('started',flush=True);time.sleep(30)", marker)
	file := filepath.Join(dir, "stop.py")
	if err := os.WriteFile(file, []byte(code), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { time.Sleep(1500 * time.Millisecond); cancel() }()
	var out, errout bytes.Buffer
	_, err = sandboxRunWithPolicy(ctx, "python", dir, file, filepath.Join(base, "runtime"), &out, &errout, false)
	if err != context.Canceled || !strings.Contains(out.String(), "started") {
		t.Fatalf("cancel not exercised %v %q %q", err, out.String(), errout.String())
	}
	time.Sleep(3 * time.Second)
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("descendant survived cancellation")
	}
	t.Log("explicit cancellation terminated parent and delayed-writing descendant")
}

func TestSandboxKnownAAPPermission(t *testing.T) {
	if os.Getenv("D30_SANDBOX_TEST") != "1" {
		t.Skip("requires opt-in")
	}
	// Provision this synthetic file only with AAP RX in the test setup. A standard
	// AppContainer can read it. This is a recorded security boundary limitation.
	base := `D:\DevCache\D30Lab`
	outside := filepath.Join(base, "aap-readable.txt")
	if _, err := os.Stat(outside); err != nil {
		t.Skip("AAP fixture not provisioned")
	}
	dir, err := os.MkdirTemp(base, "aap-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	file := filepath.Join(dir, "test.py")
	if err := os.WriteFile(file, []byte(fmt.Sprintf("print(open(%q).read())", outside)), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var out, errout bytes.Buffer
	_, err = sandboxRunWithPolicy(ctx, "python", dir, file, filepath.Join(base, "runtime"), &out, &errout, false)
	if err != nil || !strings.Contains(out.String(), "SYNTHETIC_AAP") {
		t.Fatalf("AAP boundary probe unexpected %v %q %q", err, out.String(), errout.String())
	}
	t.Log("LIMITATION VERIFIED: standard AppContainer reads outside files explicitly granted ALL APPLICATION PACKAGES")
}

func TestSandboxPrivateProfileStorage(t *testing.T) {
	if os.Getenv("D30_SANDBOX_TEST") != "1" {
		t.Skip("requires opt-in")
	}
	base := `D:\DevCache\D30Lab`
	dir, err := os.MkdirTemp(base, "profile-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	file := filepath.Join(dir, "test.py")
	code := `import ctypes as c,ctypes.wintypes as w,os
a=c.WinDLL('advapi32',use_last_error=True);k=c.WinDLL('kernel32',use_last_error=True);u=c.WinDLL('userenv',use_last_error=True)
k.GetCurrentProcess.restype=w.HANDLE
a.OpenProcessToken.argtypes=[w.HANDLE,w.DWORD,c.POINTER(w.HANDLE)]
a.GetTokenInformation.argtypes=[w.HANDLE,c.c_int,c.c_void_p,w.DWORD,c.POINTER(w.DWORD)]
token=w.HANDLE()
assert a.OpenProcessToken(k.GetCurrentProcess(),8,c.byref(token))
buf=c.create_string_buffer(1024);needed=w.DWORD()
assert a.GetTokenInformation(token,31,buf,1024,c.byref(needed))
sid=c.cast(buf,c.POINTER(c.c_void_p))[0]
sidstr=w.LPWSTR()
a.ConvertSidToStringSidW.argtypes=[c.c_void_p,c.POINTER(w.LPWSTR)]
assert a.ConvertSidToStringSidW(sid,c.byref(sidstr))
path=w.LPWSTR()
assert u.GetAppContainerFolderPath(sidstr,c.byref(path))==0
target=os.path.join(path.value,'synthetic-only.txt')
open(target,'w').write('SYNTHETIC_PROFILE_ONLY')
assert open(target).read()=='SYNTHETIC_PROFILE_ONLY'
print('private-profile-write-allowed',os.path.splitdrive(target)[0])
os.remove(target)
`
	if err := os.WriteFile(file, []byte(code), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var out, errout bytes.Buffer
	_, err = sandboxRunWithPolicy(ctx, "python", dir, file, filepath.Join(base, "runtime"), &out, &errout, false)
	if err != nil || !strings.Contains(out.String(), "private-profile-write-allowed") {
		t.Fatalf("private profile boundary probe unexpected %v %q %q", err, out.String(), errout.String())
	}
	t.Logf("LIMITATION VERIFIED: %s", strings.TrimSpace(out.String()))
}

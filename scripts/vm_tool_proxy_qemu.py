"""Exercise vm-agent --configure-tool-proxies in RAM without a NIC or shared directories.

By default only the rebuilt helper runs. An explicitly supplied original must
match the pinned installed guest ELF. Both run only as non-root guest users.
"""

from __future__ import annotations

import argparse
import base64
import hashlib
import json
from pathlib import Path
import subprocess
import sys

sys.dont_write_bytecode = True
sys.path.insert(0, str(Path(__file__).resolve().parent))
from qemu_lab import ROOT, find_runtime, run_guest


ORIGINAL = "187ec6eb33b6f85371c5b75d4effefee4e0ea1a1beda59c2091c8b84f25485f0"
MARK = "VM_TOOL_PROXY "
CORPUS = ROOT / "vmagent/testdata/tool_proxy.json"

GUEST = r'''import hashlib, json, os, stat, subprocess
from pathlib import Path

HOME = Path("/home/dev")
MAVEN = HOME / ".m2/settings.xml"
GRADLE = HOME / ".gradle/gradle.properties"
FILES = MAVEN, GRADLE
PROGRAMS = ["vm-agent"] + (["original"] if Path("/lab/original").exists() else [])
CASES = json.loads(Path("/lab/inputs.json").read_bytes())

def check(ok, detail):
    if not ok:
        raise RuntimeError(detail)

def directory(p):
    p.mkdir(parents=True, exist_ok=True)
    p.chmod(0o700)
    os.chown(p, 1000, 1000)

def write(p, data, uid=1000, mode=0o644):
    directory(p.parent)
    p.write_bytes(data)
    p.chmod(mode)
    os.chown(p, uid, 1000)

def clear():
    for p in FILES:
        if p.parent.is_symlink():
            p.parent.unlink()
            continue
        if p.parent.is_dir():
            for item in p.parent.iterdir():
                check(item == p, "unexpected staging file")
                p.unlink()
            p.parent.rmdir()

def run(prog, expected, label, uid=1000, gid=1000, groups=(1000,)):
    proc = subprocess.run(["/lab/" + prog, "--configure-tool-proxies"],
        stdin=subprocess.DEVNULL, capture_output=True, cwd="/tmp", user=uid, group=gid,
        extra_groups=list(groups), umask=0o022, timeout=10,
        env={"HOME":"/tmp/ignored","PATH":"/usr/bin:/bin","GOMAXPROCS":"1"})
    check(proc.returncode == expected and not proc.stdout and not proc.stderr,
          (prog, label, "status", proc.returncode, expected, len(proc.stdout), len(proc.stderr)))

def metadata(p):
    s = p.lstat()
    check(stat.S_ISREG(s.st_mode) and s.st_nlink == 1 and s.st_uid == 1000, "unexpected file identity")
    return (s.st_ino, s.st_mtime_ns, stat.S_IMODE(s.st_mode))

def exercise(prog, case):
    clear()
    content = [bytes.fromhex(v) if v is not None else None for v in case["data"]]
    for p, data in zip(FILES, content):
        if data is not None:
            write(p, data)
    original = [metadata(p) if p.exists() else None for p in FILES]
    for phase, status in enumerate(case["status"]):
        run(prog, status, (case["name"], phase))
        after = [metadata(p) for p in FILES]
        actual = [p.read_bytes() for p in FILES]
        for i, p in enumerate(FILES):
            check(hashlib.sha256(actual[i]).hexdigest() == case["sha256"][i],
                  (prog, case["name"], phase, i, "bytes"))
            if phase == 0 and actual[i] != content[i]:
                check(after[i][2] == 0o600, (prog, case["name"], i, "mode"))
            else:
                check(original[i] == after[i], (prog, case["name"], phase, i, "unexpected rewrite"))
            check(stat.S_IMODE(p.parent.stat().st_mode) == 0o700, (prog, p.name, "directory"))
        original = after
    return actual

def guards(prog):
    clear()
    for key, opts in (("uid",dict(uid=1001)), ("gid",dict(gid=1001)), ("group",dict(groups=[1000,1001]))):
        run(prog, 64, key, **opts)
        check(not any(HOME.iterdir()), "bad identity wrote files")
    run(prog, 0, "no extra groups", groups=[])
    for key in ("readonly","owner","hardlink","symlink","parent","fifo","oversize","growth"):
        clear()
        directory(GRADLE.parent)
        other = HOME / "other"
        if key == "parent":
            GRADLE.parent.rmdir()
            directory(other)
            GRADLE.parent.symlink_to(other)
        elif key == "symlink":
            GRADLE.symlink_to(other)
        elif key == "fifo":
            os.mkfifo(GRADLE)
            os.chown(GRADLE,1000,1000)
        else:
            data = b"x" * ((1<<20) + (key == "oversize")) if key in ("oversize","growth") else b"user=example\n"
            write(GRADLE, data, 1001 if key == "owner" else 1000, 0o444 if key == "readonly" else 0o644)
            if key == "hardlink":
                os.link(GRADLE, other)
        before = None if key == "parent" else GRADLE.lstat()
        run(prog, 2, key)
        check(MAVEN.is_file(), (prog, key, "independent update"))
        if key == "parent":
            check(GRADLE.parent.is_symlink() and not list(other.iterdir()), "redirected write")
            other.rmdir()
        else:
            after = GRADLE.lstat()
            check(before.st_ino == after.st_ino and before.st_mtime_ns == after.st_mtime_ns,
                  (prog, key, "unexpected replacement"))
            if key == "symlink":
                check(not other.exists(), "followed symlink")
            elif key == "hardlink":
                other.unlink()
    clear()
    HOME.rmdir()
    run(prog, 3, "missing home")
    directory(HOME)
    return 13

check(os.listdir("/sys/class/net") == ["lo"], "unexpected NIC")
directory(HOME)
for case in CASES:
    outcomes = [exercise(prog, case) for prog in PROGRAMS]
    check(all(v == outcomes[0] for v in outcomes), "different helper outputs")
counts = {prog: guards(prog) for prog in PROGRAMS}
check(not Path("/tmp/ignored").exists(), "HOME variable redirected writes")
print("VM_TOOL_PROXY " + json.dumps(dict(programs=PROGRAMS,cases=len(CASES),guards=counts,
      invocations=len(PROGRAMS)*2*len(CASES)+sum(counts.values()),no_nic=True,
      non_root=True,stable_second_pass=True,original_compared=len(PROGRAMS)==2)),flush=True)
'''.encode()


def inputs() -> bytes:
    cases = json.loads(CORPUS.read_bytes())
    if len(cases) != 121 or len({case["name"] for case in cases}) != len(cases):
        raise ValueError("unexpected tool proxy case list")
    for case in cases:
        data = []
        for name in ("maven", "gradle"):
            if name in case:
                data.append(case.pop(name).encode().hex())
            elif name + "_b64" in case:
                data.append(base64.b64decode(case.pop(name + "_b64"), validate=True).hex())
            else:
                data.append(None)
        case["data"] = data
    return json.dumps(cases, separators=(",", ":")).encode()


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--runtime", help="directory containing QEMU, kernel, firmware and base.cpio.gz")
    parser.add_argument("--go", default="go")
    parser.add_argument("--original", type=Path, help="local installed guest vm-agent ELF with the expected SHA-256")
    args = parser.parse_args()
    original = {}
    if args.original:
        data = args.original.read_bytes()
        if hashlib.sha256(data).hexdigest() != ORIGINAL:
            raise ValueError("original vm-agent digest mismatch")
        original["original"] = data
    runtime = find_runtime(args.runtime)
    if runtime is None:
        print(json.dumps({"skipped": True, "reason": "QEMU Linux runtime not found"}))
        return 1 if args.original or args.runtime else 0
    result = run_guest(runtime, args.go, ("vm-agent",), GUEST, MARK, files={"inputs.json": inputs()},
                       executables=original, timeout=420)
    if original:
        result["original_sha256"] = ORIGINAL
    print(json.dumps(result, indent=2))
    return 0 if (result["original_compared"] == bool(original) and result["cases"] == 121 and
                 result["stable_second_pass"] and result["no_nic"] and result["non_root"]) else 1


if __name__ == "__main__":
    try:
        raise SystemExit(main())
    except (OSError, subprocess.SubprocessError, RuntimeError, ValueError) as exc:
        raise SystemExit(f"vm-agent QEMU check failed: {exc}") from None

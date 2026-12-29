"""Build the local station and round-trip a generated file over anonymous pipes."""

import base64
import hashlib
import io
import itertools
import json
import os
from pathlib import Path
import shutil
import struct
import subprocess
import tempfile
import threading
import time
import zipfile

ROOT = Path(__file__).resolve().parents[1]


def build(binary):
    env = dict(os.environ)
    for key in ("GOOS", "GOARCH"):
        env.pop(key, None)
    env.update(
        CGO_ENABLED="0", GOENV="off", GOWORK="off", GOTOOLCHAIN="local",
        GOPROXY="off", GONOPROXY="none", GOSUMDB="off", GOVCS="*:off",
        GOTELEMETRY="off", GOFLAGS="-buildvcs=false -trimpath -mod=readonly",
    )
    go = shutil.which("go")
    if not go:
        raise RuntimeError("Go 1.26+ must be available on PATH.")
    print("Building cmd/station offline...", flush=True)
    subprocess.run([go, "build", "-o", binary, "./cmd/station"], cwd=ROOT, env=env, check=True)


def exercise(proc):
    # proto.Msg uses a four-byte big-endian length followed by UTF-8 JSON.
    def send(message):
        data = json.dumps(message, ensure_ascii=False).encode("utf-8")
        proc.stdin.write(struct.pack(">I", len(data)) + data)
        proc.stdin.flush()

    def receive(expected, number=0):
        while True:
            header = proc.stdout.read(4)
            if len(header) != 4:
                raise RuntimeError(f"Station closed while waiting for {expected}")
            size, = struct.unpack(">I", header)
            if not 0 < size <= 1 << 20:
                raise RuntimeError(f"Invalid frame size {size}")
            data = proc.stdout.read(size)
            if len(data) != size:
                raise RuntimeError("Incomplete station frame")
            msg = json.loads(data)
            # Status updates may arrive before a file or job reply.
            if msg["t"] == "ping":
                send({"t": "pong"})
                continue
            if msg["t"] == "station.status" and expected == "reply":
                continue
            if msg["t"] != expected or msg.get("id", 0) != number:
                raise RuntimeError(f"Expected {expected} #{number}, got {ascii(msg)}")
            return msg["body"]

    ids = itertools.count(1)

    def call(kind, **body):
        number = next(ids)
        send({"t": kind, "id": number, "body": body})
        return receive("reply", number)

    def task(name, *args):
        job = call("run", task=name, args=args)
        job_id = job["id"]
        while job["state"] in ("queued", "running"):
            time.sleep(0.025)
            job = call("wait", id=job_id)
        if job["id"] != job_id or job["task"] != name or job["state"] != "done":
            raise RuntimeError(f"Unexpected job result {ascii(job)}")
        return job

    send({"t": "hello", "body": {"role": "gate", "min": 1, "max": 1}})
    peer = receive("hello")
    if peer["role"] != "station" or not peer["min"] <= 1 <= peer["max"]:
        raise RuntimeError("Incompatible station")
    status = receive("station.status")
    if "task" not in status["tiers"]:
        raise RuntimeError("Task tier unavailable")
    print(f"Connected to {status['version']} over stdio (protocol 1).")

    path = "素材/demo.txt"
    sample = "Hello from Python!\n离线文件往返测试\n".encode("utf-8")
    digest = hashlib.sha256(sample).hexdigest()
    put = call("put", path=path, size=len(sample), sha256=digest,
               data=base64.b64encode(sample).decode("ascii"))
    if not put.get("done"):
        raise RuntimeError("Upload did not finish")
    print(f"Uploaded demo.txt ({len(sample)} bytes).")
    checksum = task("文件校验", path, digest)["checksum"]
    if checksum["bytes"] != len(sample) or checksum["sha256"] != digest:
        raise RuntimeError("Station checksum differs from the input")
    print(f"Station verified SHA-256 {digest}")

    output = task("ZIP打包", path)["output"]
    reply = call("get", path=output["path"], max=65536)
    archive = base64.b64decode(reply["data"], validate=True)
    if not (len(archive) == output["bytes"] == reply["size"]
            and hashlib.sha256(archive).hexdigest() == reply["sha256"]):
        raise RuntimeError("Downloaded ZIP size or checksum mismatch")
    with zipfile.ZipFile(io.BytesIO(archive)) as z:
        if z.namelist() != ["demo.txt"] or z.read("demo.txt") != sample:
            raise RuntimeError("ZIP contents differ from the input")
    print(f"Downloaded ZIP ({len(archive)} bytes). Contents match the original.")


def main():
    with tempfile.TemporaryDirectory(prefix="station-demo-") as tmp:
        root = Path(tmp).resolve()
        binary = root / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        command = [binary, "-offline-stdio", root / "share", "-"]
        with subprocess.Popen(command, cwd=root, stdin=subprocess.PIPE, stdout=subprocess.PIPE) as proc:
            # A watchdog also covers blocked pipe reads on Windows.
            timer = threading.Timer(30, proc.kill)
            timer.start()
            try:
                exercise(proc)
                proc.stdin.close()
                if proc.wait(timeout=5):
                    raise RuntimeError(f"Station exited with code {proc.returncode}")
            finally:
                timer.cancel()
                if proc.poll() is None:
                    proc.kill()
    print("Demo passed. Temporary files removed.")


if __name__ == "__main__":
    try:
        main()
    except (OSError, RuntimeError, ValueError, KeyError, subprocess.SubprocessError,
            zipfile.BadZipFile) as exc:
        raise SystemExit(f"Demo failed: {exc}") from None

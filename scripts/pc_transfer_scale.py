"""Exercise durable PC transfers in separate offline processes.

Default: 48 MiB + 137 bytes. --full: exactly 8 GiB. --via-vm also tests
station to guest and guest to station via the mux. This deliberately cuts
disposable test processes after durable operations, without any host install,
shared socket, credentials, or external network. All data is synthetic.
"""

from __future__ import annotations

import argparse
import hashlib
import json
import os
from pathlib import Path
import random
import secrets
import shutil
import subprocess
import tempfile
import time


ROOT = Path(__file__).resolve().parents[1]
BLOCK = 8 << 20
REMOTE = "素材/scale.bin"
OLD = b"old target must survive interruption\n"


def require(ok, reason):
    if not ok:
        raise RuntimeError(reason)


def digest(path, size):
    require(path.stat().st_size == size, "file size mismatch")
    h = hashlib.sha256()
    with path.open("rb") as stream:
        while data := stream.read(1 << 20):
            h.update(data)
    return h.hexdigest()


def generate(path, size):
    # Alternate compression-friendly and opaque data. Write every byte.
    rng = random.Random(20270102)
    h = hashlib.sha256()
    with path.open("xb") as stream:
        for i, off in enumerate(range(0, size, BLOCK)):
            n = min(size - off, BLOCK)
            if i % 4 == 1:
                data = rng.randbytes(n)
            else:
                pattern = rng.randbytes(1024)
                data = (pattern * ((n + 1023) // 1024))[:n]
            require(stream.write(data) == n, "short fixture write")
            h.update(data)
        stream.flush()
        os.fsync(stream.fileno())
    return h.hexdigest()


def checkpoint(path, size, remote=REMOTE, *, complete=False):
    record = json.loads(path.read_bytes())
    require(record["path"] == remote and record["size"] == size and record["chunk"] == BLOCK,
            "unexpected transfer record")
    blocks = (size + BLOCK - 1) // BLOCK
    count, end = 0, -1
    for first, last in record["done"]:
        require(end < first <= last < blocks, "invalid transfer ranges")
        end = last
        count += last - first + 1
    require((count == blocks) if complete else (0 < count < blocks), "wrong number of durable blocks")
    return record["done"], count


def run(work, size, via_vm):
    require(shutil.disk_usage(work).free >= (6 if via_vm else 4) * size + (1 << 30), "insufficient free space for disk exercise")
    overlay = work / "overlay.json"
    program = work / ("transfer.test.exe" if os.name == "nt" else "transfer.test")
    overlay.write_text(json.dumps({"Replace": {
        str(ROOT / "cmd/pc/zz_scale_overlay_test.go"):
        str(ROOT / "cmd/pc/testdata/transfer_scale_test.go")
    }}), encoding="utf-8")
    env = dict(os.environ, GOPROXY="off", GOSUMDB="off", GOWORK="off", GOTOOLCHAIN="local",
               GOFLAGS="", GOTELEMETRY="off", GOVCS="*:off", PC_SCALE_GUEST=str(int(via_vm)), PC_SCALE_FIXTURE=secrets.token_hex(16))
    subprocess.run(["go", "test", "-c", "-overlay", str(overlay), "-o", str(program), "./cmd/pc"],
                   cwd=ROOT, env=env, check=True, timeout=300)
    (work / ".fixture").write_bytes(env["PC_SCALE_FIXTURE"].encode("ascii"))
    source = work / "source.bin"
    target = work / "result.bin"
    target.write_bytes(OLD)
    station = work / "station/.pc/offline-station" / REMOTE
    parts = work / "station/.pc/offline-parts"
    part = work / "result.bin.传输中"
    side = work / "result.bin.传输中.json"
    reference = generate(source, size)
    print(f"bytes={size} sha256={reference}", flush=True)

    def phase(name, code=0, done=()):
        t0 = time.monotonic()
        print(f"start={name}", flush=True)
        result = subprocess.run([str(program), "-test.v", "-test.run=^TestPCDiskTransferFixture$",
                                 "-test.timeout=55m"], cwd=work, timeout=3600,
                                env=dict(env, PC_SCALE_PHASE=name, PC_SCALE_DONE=json.dumps(done)))
        require(result.returncode == code, f"{name}: exit {result.returncode}, expected {code}")
        print(f"phase={name} exit={code} elapsed={time.monotonic()-t0:.1f}s", flush=True)

    phase("put-cut", 86)
    require(not station.exists(), "partial upload became visible")
    records = list(parts.glob("*.json"))
    require(len(records) == len(list(parts.glob("*.part"))) == 1, "wrong station staging files")
    saved, put_blocks = checkpoint(records[0], size)
    phase("put-commit", 87, saved)
    require(digest(station, size) == reference and not any(parts.iterdir()), "commit was not durable")
    phase("put-again")
    download = REMOTE
    if via_vm:
        guest = work / "guest/work/scale.bin"
        download = "成果/scale.bin"
        result = work / "station/.pc/offline-station" / download
        phase("vm-put")
        require(digest(guest, size) == reference and not result.exists(), "guest copy mismatch")
        phase("vm-get")
        require(digest(result, size) == reference, "VM result digest mismatch")
        require(list(result.parent.iterdir()) == [result], "extra VM copy result")
    phase("get-cut", 88)
    require(part.exists() and target.read_bytes() == OLD, "first download replaced the destination")
    saved, get_blocks = checkpoint(side, size, download)
    phase("get-sum", 89, saved)
    require(part.stat().st_size == size and target.read_bytes() == OLD, "download visible without checksum")
    saved, total = checkpoint(side, size, download, complete=True)
    phase("get-again", done=saved)
    require(not part.exists() and not side.exists(), "stale download record")
    require(digest(target, size) == reference == digest(source, size) == digest(station, size),
            "source, station and downloaded copy differ")
    print(json.dumps({"bytes": size, "sha256": reference, "processes": 8 if via_vm else 6,
                      "via_vm_mux": via_vm, "planned_interruptions": 4,
                      "blocks": total, "upload_blocks_reused": put_blocks, "download_blocks_reused": get_blocks,
                      "duplicate_upload_writes": 0, "final_download_reads": 0,
                      "final_checksums": 1, "all_digests_equal": True}, sort_keys=True), flush=True)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--full", action="store_true", help="use 8 GiB, requires 33 GiB free in the temporary directory")
    parser.add_argument("--via-vm", action="store_true",
                        help="also pass through a separate guest directory over mux (49 GiB free with --full)")
    args = parser.parse_args()
    with tempfile.TemporaryDirectory(prefix="pc-transfer-") as tmp:
        run(Path(tmp).resolve(), 8 << 30 if args.full else 6 * BLOCK + 137, args.via_vm)


if __name__ == "__main__":
    main()

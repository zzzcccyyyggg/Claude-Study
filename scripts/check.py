"""Run offline checks from any directory. Requires Python 3.10+ and Go 1.26+."""

import argparse
import os
import shutil
from pathlib import Path
import subprocess
import sys
import tempfile

ROOT = Path(__file__).resolve().parents[1]
PACKAGES = "cmd gate internal mux pcagent policy proto station vmagent vmproto workspace wxbridge orca xfer".split()
PORTABLE = ("compute-gate", "compute-gate-live", "compute-station", "compute-station-live",
            "pc", "station", "vm-agent", "workspace-ctl", "workspace-proxy", "wxbridge")
TARGETS = {
    ("windows", "amd64"): PORTABLE,
    ("linux", "amd64"): (*PORTABLE, "pc-agent"),
    ("linux", "arm64"): (*PORTABLE, "pc-agent"),
}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--quick", action="store_true", help="Skip cross-builds.")
    parser.add_argument("--require-panel", action="store_true",
                        help="Require Node.js for the embedded panel JavaScript tests.")
    args = parser.parse_args()
    if not shutil.which("node"):
        if args.require_panel:
            raise SystemExit("Node.js is required for the panel tests. Add node to PATH.")
        print("Node.js unavailable: embedded JavaScript tests will be skipped.", file=sys.stderr, flush=True)
    env = dict(os.environ)
    for key in ("GOOS", "GOARCH", "WSCOMPUTE_PDF_TEST_TOOLS", "WSCOMPUTE_DOC_TOOLS"):
        env.pop(key, None)
    env.update(
        CGO_ENABLED="0", GOENV="off", GOWORK="off", GOTOOLCHAIN="local",
        GOPROXY="off", GONOPROXY="none", GOSUMDB="off", GOVCS="*:off",
        GOTELEMETRY="off", GOFLAGS="-buildvcs=false -trimpath -mod=readonly",
    )

    def run(*command, capture=False, **target):
        print("+", *target.values(), *command, flush=True)
        return subprocess.run(
            command, cwd=ROOT, env=env | target, check=True,
            stdout=subprocess.PIPE if capture else None,
        ).stdout

    run(sys.executable, "-I", "-B", "-X", "utf8", "scripts/verify_scenarios.py", "--json")
    if shutil.which("node"):
        run("node", "--check", "cmd/station/owner/owner.js")
    pending = run("gofmt", "-l", *PACKAGES, "scripts/testdata/orca", capture=True)
    if pending:
        raise SystemExit("Run gofmt on these files\n" + os.fsdecode(pending))
    run(sys.executable, "-B", "scripts/orca_tool_test.py")
    run(sys.executable, "-I", "-B", "-X", "utf8", "scripts/offline_lab_test.py")
    run(sys.executable, "-I", "-B", "-X", "utf8", "scripts/panel_evidence_test.py")
    run(sys.executable, "-I", "-B", "-X", "utf8", "scripts/panel_examples.py", "--json")
    run(sys.executable, "-I", "-B", "-X", "utf8", "scripts/wechat_source_compare.py")
    run(sys.executable, "-I", "-B", "-X", "utf8", "scripts/pc_source_compare.py")
    run(sys.executable, "-I", "-B", "-X", "utf8", "scripts/pc_fixed_receipt_compare.py")
    run(sys.executable, "-I", "-B", "-X", "utf8", "scripts/pc_vm_compare.py")
    run(sys.executable, "-I", "-B", "-X", "utf8", "scripts/pc_routing_compare.py")
    run(sys.executable, "-I", "-B", "-X", "utf8", "scripts/pc_toolchain_compare.py")
    run(sys.executable, "-I", "-B", "-X", "utf8", "scripts/wechat_reply_window.py")
    run(sys.executable, "-I", "-B", "-X", "utf8", "scripts/wechat_failure_compare.py")
    run(sys.executable, "-I", "-B", "-X", "utf8", "scripts/wechat_archive_collision.py")
    run(sys.executable, "-I", "-B", "-X", "utf8", "scripts/wechat_session_interrupt.py")
    run(sys.executable, "-I", "-B", "-X", "utf8", "scripts/wechat_alignment_compare.py")
    run(sys.executable, "-I", "-B", "-X", "utf8", "scripts/wechat_confirmation_clock.py")
    run(sys.executable, "-I", "-B", "-X", "utf8", "scripts/wechat_group_clock.py")
    run(sys.executable, "-I", "-B", "-X", "utf8", "scripts/wechat_notice_clock.py")
    run(sys.executable, "-I", "-B", "-X", "utf8", "scripts/wechat_answer_compare.py")
    run(sys.executable, "-I", "-B", "-X", "utf8", "scripts/wechat_unsent_notices.py")
    run(sys.executable, "-I", "-B", "-X", "utf8", "scripts/assistant_archive_budget.py")
    run(sys.executable, "-I", "-B", "-X", "utf8", "scripts/wechat_missing_output.py")
    run(sys.executable, "-I", "-B", "-X", "utf8", "scripts/assistant_query_cells.py")
    run(sys.executable, "-I", "-B", "-X", "utf8", "scripts/wechat_model_hints.py")
    run(sys.executable, "-I", "-B", "-X", "utf8", "scripts/wechat_hint_transfer.py")
    run(sys.executable, "-I", "-B", "-X", "utf8", "scripts/assistant_file_results.py")
    run(sys.executable, "-I", "-B", "-X", "utf8", "scripts/wechat_comm_profiles.py")
    run(sys.executable, "-I", "-B", "-X", "utf8", "scripts/assistant_query_extrema.py")
    run(sys.executable, "-I", "-B", "-X", "utf8", "scripts/workspace_agent_status_compare.py", "--json")
    run(sys.executable, "-I", "-B", "-X", "utf8", "scripts/workspace_compute_status_compare.py", "--roundtrip", "--json")
    run(sys.executable, "-I", "-B", "-X", "utf8", "scripts/workspace_record_status_compare.py", "--roundtrip", "--json")
    run(sys.executable, "-I", "-B", "-X", "utf8", "scripts/workspace_status_facts_compare.py", "--json")
    run(sys.executable, "-I", "-B", "-X", "utf8", "scripts/workspace_files_list_compare.py", "--roundtrip", "--json")
    run(sys.executable, "-I", "-B", "-X", "utf8", "scripts/workspace_file_unit_compare.py", "--json")
    run(sys.executable, "-I", "-B", "-X", "utf8", "scripts/workspace_core_unit_compare.py", "--json")
    run(sys.executable, "-I", "-B", "-X", "utf8", "scripts/workspace_comm_status_compare.py", "--json")
    run(sys.executable, "-I", "-B", "-X", "utf8", "scripts/workspace_contacts_compare.py", "--roundtrip", "--json")
    run(sys.executable, "-I", "-B", "-X", "utf8", "scripts/wechat_watch_reload.py")
    run(sys.executable, "-I", "-B", "-X", "utf8", "scripts/wechat_group_restart.py")
    run(sys.executable, "-I", "-B", "-X", "utf8", "scripts/wechat_group_mention.py")
    run(sys.executable, "-I", "-B", "-X", "utf8", "scripts/workspace_desktop_status_compare.py", "--json")
    run(sys.executable, "-I", "-B", "-X", "utf8", "scripts/workspace_file_service_compare.py", "--json")
    run(sys.executable, "-I", "-B", "-X", "utf8", "scripts/workspace_file_service_replay.py")
    run(sys.executable, "-I", "-B", "-X", "utf8", "scripts/wechat_group_delivery.py")
    run(sys.executable, "-I", "-B", "-X", "utf8", "scripts/assistant_table_calendar.py")
    run(sys.executable, "-I", "-B", "-X", "utf8", "scripts/workspace_port_group_compare.py", "--roundtrip", "--json")
    run(sys.executable, "-I", "-B", "-X", "utf8", "scripts/wechat_echo_compare.py")
    run(sys.executable, "-I", "-B", "-X", "utf8", "scripts/assistant_table_receipts.py")
    run(sys.executable, "-I", "-B", "-X", "utf8", "scripts/wechat_private_notices.py")
    run(sys.executable, "-I", "-B", "-X", "utf8", "scripts/wechat_paused_outputs.py")
    run(sys.executable, "-I", "-B", "-X", "utf8", "scripts/wechat_recovery_hints.py")
    run(sys.executable, "-I", "-B", "-X", "utf8", "scripts/owner_http_smoke.py", "--json")
    run(sys.executable, "-I", "-B", "-X", "utf8", "scripts/assistant_vm_capacity.py")
    run(sys.executable, "-I", "-B", "-X", "utf8", "scripts/assistant_lost_jobs.py")
    run(sys.executable, "-I", "-B", "-X", "utf8", "scripts/wechat_missing_channel.py")
    run(sys.executable, "-I", "-B", "-X", "utf8", "scripts/workspace_host_status_compare.py", "--roundtrip", "--json")
    run(sys.executable, "-I", "-B", "-X", "utf8", "scripts/workspace_retired_summary_compare.py", "--roundtrip", "--json")
    run(sys.executable, "-I", "-B", "-X", "utf8", "scripts/workspace_component_compare.py", "--roundtrip", "--json")
    run(sys.executable, "-I", "-B", "-X", "utf8", "scripts/workspace_task_policy_compare.py", "--roundtrip", "--json")
    run(sys.executable, "-I", "-B", "-X", "utf8", "scripts/workspace_compute_limits_compare.py", "--roundtrip", "--json")
    run(sys.executable, "-I", "-B", "-X", "utf8", "scripts/workspace_installed_profile_compare.py", "--roundtrip", "--json")
    run("go", "test", "-count=1", "./...")
    run("go", "vet", "./...", "./scripts/testdata/orca", "./wxbridge/testdata/source_compare")
    if not args.quick:
        run(sys.executable, "-I", "-B", "-X", "utf8", "scripts/pc_transfer_scale.py", "--via-vm")
        with tempfile.TemporaryDirectory(prefix="wscompute-build-") as tmp:
            for (system, arch), names in TARGETS.items():
                output = Path(tmp) / f"{system}-{arch}"
                output.mkdir()
                run("go", "build", "-o", str(output), *(f"./cmd/{n}" for n in names),
                    GOOS=system, GOARCH=arch)
                suffix = ".exe" if system == "windows" else ""
                if {p.name for p in output.iterdir() if p.is_file() and p.stat().st_size} != {n + suffix for n in names}:
                    raise SystemExit(f"Incomplete build for {system}/{arch}")
    print("Checks passed.")


if __name__ == "__main__":
    try:
        main()
    except (OSError, subprocess.CalledProcessError) as exc:
        raise SystemExit(str(exc)) from None

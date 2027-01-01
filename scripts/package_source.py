"""Create a reproducible source-only archive and its SHA-256 under dist/."""

import hashlib
from pathlib import Path
import stat
import tempfile
import zipfile

ROOT = Path(__file__).absolute().parents[1]
DIST = ROOT / "dist"
ARCHIVE = "Claude-Study-source.zip"
CHECKSUM = ARCHIVE + ".sha256"
GO_DIRS = set("cmd gate internal mux pcagent policy proto station vmagent vmproto workspace wxbridge orca xfer".split())
CATALOG = {"vmproto/catalog/amd64.json", "vmproto/catalog/arm64.json"}
XIMAGE = {
    "third_party/ximage/LICENSE",
    "third_party/ximage/PATENTS",
    "third_party/ximage/README.md",
    "third_party/ximage/SHA256SUMS",
    "third_party/ximage/bmp/reader.go",
    "third_party/ximage/go.mod",
    "third_party/ximage/internal/safemath/safemath.go",
    "third_party/ximage/riff/riff.go",
    "third_party/ximage/vp8/decode.go",
    "third_party/ximage/vp8/filter.go",
    "third_party/ximage/vp8/idct.go",
    "third_party/ximage/vp8/partition.go",
    "third_party/ximage/vp8/pred.go",
    "third_party/ximage/vp8/predfunc.go",
    "third_party/ximage/vp8/quant.go",
    "third_party/ximage/vp8/reconstruct.go",
    "third_party/ximage/vp8/token.go",
    "third_party/ximage/vp8l/decode.go",
    "third_party/ximage/vp8l/huffman.go",
    "third_party/ximage/vp8l/transform.go",
    "third_party/ximage/webp/decode.go",
    "third_party/ximage/webp/doc.go",
}
XIMAGE_DIRS = {p.as_posix() for n in XIMAGE for p in Path(n).parents}
REQUIRED = CATALOG | XIMAGE | {
    "cmd/station/zones_filelink_fault_test.go", "workspace/filelink_fault_test.go",
    "workspace/filelink_fault.go", "cmd/station/zones_table_transfer.go",
    "cmd/station/zones_table_transfer_test.go", "vmagent/query_integer_test.go",
    "vmagent/query_inputs_test.go", "vmagent/query_inputs_windows_test.go",
    "scripts/assistant_limits.py", "docs/ASSISTANT-LIMITS.md",
    "cmd/station/zones_native_large_test.go",
    "cmd/station/zones_output_budget.go",
    "cmd/station/zones_output_budget_test.go",
    "cmd/station/zones_output_capacity_test.go",
    "orca/screen_redact_long_test.go",
    "scripts/assistant_directory.py",
    "docs/ASSISTANT-DIRECTORY.md",
    "cmd/station/zones_station_seen.go",
    "cmd/station/zones_station_seen_test.go",
    "cmd/station/zones_send_count_test.go",
    "scripts/assistant_pending.py",
    "docs/ASSISTANT-PENDING.md",
    "cmd/station/zones_compute_badge_test.go",
    "cmd/station/zones_deferred_transfer.go",
    "cmd/station/zones_deferred_transfer_test.go",
    "cmd/station/zones_station_poll.go",
    "cmd/station/zones_station_poll_test.go",
    "scripts/assistant_poll.py",
    "docs/ASSISTANT-POLL.md",
    "cmd/station/zones_station_registration_test.go",
    "cmd/station/zones_dispatch_queue_full_test.go",
    "scripts/assistant_refusal.py",
    "docs/ASSISTANT-REFUSAL.md",
    "scripts/assistant_recipient.py", "docs/ASSISTANT-RECIPIENT.md",
    "scripts/assistant_command_reply.py", "docs/ASSISTANT-COMMAND-REPLY.md",
    "scripts/assistant_claim_retry.py", "cmd/station/zones_native_claim_retry.go",
    "cmd/station/zones_native_claim_retry_test.go",
    "scripts/assistant_media_archive.py", "docs/ASSISTANT-MEDIA-ARCHIVE.md",
    "cmd/station/zones_media_copy_test.go", "cmd/station/zones_roster_sync_test.go",
    "cmd/station/zones_pc_archive_paths_test.go", "workspace/roster_sync_test.go",
    "wxbridge/media_retry.go", "wxbridge/media_retry_test.go",
    "scripts/assistant_get_series.py", "docs/ASSISTANT-GET-SERIES.md",
    "scripts/assistant_get_tree.py", "docs/ASSISTANT-GET-TREE.md",
    "scripts/assistant_put_tree.py", "docs/ASSISTANT-PUT-TREE.md",
    "scripts/assistant_role.py", "docs/COMM-ROLE.md",
    "workspace/role_control.go", "workspace/role_control_test.go",
    "workspace/role_files.go", "workspace/role_files_test.go",
    "cmd/station/zones_host_roles.go", "cmd/station/zones_host_roles_test.go",
    "wxbridge/host_role_test.go",
    "scripts/assistant_filelink.py", "docs/ASSISTANT-FILELINK.md",
    "workspace/filelink.go", "workspace/filelink_test.go",
    "workspace/link_reconcile.go", "workspace/link_reconcile_test.go",
    "cmd/station/zones_filelink_observe_test.go",
    "scripts/assistant_orcalink.py", "docs/ASSISTANT-ORCALINK.md",
    "workspace/orcalink.go", "workspace/orcalink_test.go",
    "workspace/forwarder.go", "workspace/forwarder_test.go",
    "cmd/station/zones_orcalink_test.go",
    "scripts/assistant_heartbeats.py", "docs/ASSISTANT-HEARTBEATS.md",
    "workspace/bridge_home.go", "workspace/bridge_home_test.go",
    "workspace/bridge_home_linux.go", "workspace/bridge_home_linux_test.go",
    "workspace/bridge_home_other.go", "workspace/bridge_home_windows.go", "workspace/bridge_home_portable.go",
    "workspace/homefile_numbers.go", "workspace/homefile_numbers_test.go",
    "wxbridge/heartbeat_tree.go", "wxbridge/heartbeat_tree_test.go",
    "cmd/station/zones_heartbeat.go", "cmd/station/zones_heartbeat_test.go",
    "scripts/assistant_mode_tree.py", "docs/ASSISTANT-MODE-TREE.md",
    "wxbridge/mode_tree.go", "wxbridge/mode_tree_test.go", "wxbridge/mode_tree_linux_test.go",
    "cmd/station/zones_mode_tree.go", "cmd/station/zones_mode_tree_test.go",
    "scripts/assistant_pair_cancel.py", "docs/ASSISTANT-PAIR-CANCEL.md", "docs/STATION-PENDING.md",
    "workspace/station_pending.go", "workspace/station_pending_test.go", "workspace/native_station_pending.go",
    "cmd/station/zones_station_pending_test.go", "cmd/station/zones_cancel.go", "cmd/station/zones_cancel_test.go",
    "cmd/station/panel_download.go", "cmd/station/panel_download_test.go", "cmd/station/panel_download_ui_test.go",
    "scripts/assistant_register.py", "docs/ASSISTANT-REGISTER.md", "docs/STATION-REGISTRATION.md",
    "workspace/station_registration.go", "workspace/station_registration_test.go", "workspace/station_link.go",
    "cmd/station/zones_station_link.go", "cmd/station/zones_station_link_test.go", "cmd/station/zones_station_service_test.go",
    "station/registration.go", "station/registration_test.go",
    "scripts/assistant_tree_resume.py", "docs/ASSISTANT-TREE-RESUME.md",
    "scripts/assistant_host_refresh.py", "docs/ASSISTANT-HOST-REFRESH.md",
    "gate/socket_linux.go", "gate/socket_linux_test.go", "gate/socket_other.go", "docs/GATE-SOCKET.md",
    "cmd/station/zones_install.go", "cmd/station/zones_install_test.go",
    "internal/hostinstall/plan.go", "internal/hostinstall/identity.go", "internal/hostinstall/identity_test.go",
    "internal/hostinstall/acl_linux.go", "internal/hostinstall/acl_linux_test.go",
    "internal/hostinstall/install_linux.go", "internal/hostinstall/install_linux_test.go",
    "internal/hostinstall/install_other.go", "scripts/host_install.py", "docs/HOST-INSTALL.md", "docs/HOST-LIFECYCLE-AUDIT.md",
    "scripts/host_two_pending.py", "docs/HOST-TWO-PENDING.md", "docs/STATUS.md",
    "cmd/station/zones_host_refresh.go", "cmd/station/zones_host_refresh_test.go",
    "cmd/station/zones_host_contacts.go", "cmd/station/zones_host_contacts_test.go",
    "workspace/host_refresh.go", "workspace/host_refresh_test.go",
    "cmd/station/zones_pc_tree_events.go", "cmd/station/zones_pc_tree_events_test.go",
    "cmd/station/zones_pc_tree_resume.go", "cmd/station/zones_pc_tree_resume_test.go",
    "cmd/station/panel_heartbeat.go", "cmd/station/panel_heartbeat_ui_test.go",
    "cmd/station/zones_pc_put_tree.go", "cmd/station/zones_pc_put_tree_test.go",
    "cmd/station/zones_pc_tree.go", "cmd/station/zones_pc_tree_get.go",
    "cmd/station/zones_pc_tree_get_test.go", "cmd/station/zones_pc_tree_walk.go",
    "cmd/station/zones_pc_tree_walk_test.go", "cmd/station/zones_native_tree.go",
    "cmd/station/zones_native_tree_test.go",
    "cmd/station/zones_pc_series.go", "cmd/station/zones_pc_series_test.go",
    "cmd/station/zones_media_arrival_test.go", "cmd/station/zones_nested_mention_test.go",
    "wxbridge/media_arrival_test.go", "wxbridge/outbound_mentions_nested.go",
    "wxbridge/outbound_mentions_nested_test.go",
    "cmd/station/zones_reply_delivery.go", "cmd/station/zones_native_text_reply.go",
    "cmd/station/zones_reply_delivery_test.go", "cmd/station/zones_reply_revision_test.go",
    "cmd/station/panel_compute_cache.go", "cmd/station/panel_compute_cache_test.go",
    "cmd/station/panel_poll.go", "cmd/station/panel_poll_test.go",
    "cmd/station/panel_poll_timer.go", "cmd/station/panel_poll_timer_test.go",
    "cmd/station/zones_native_unaddressed_test.go",
    "wxbridge/transfer_budget.go",
    "wxbridge/transfer_budget_test.go",
    "cmd/station/panel_join_test.go", "cmd/station/zones_pc_tasks_query.go",
    "cmd/station/zones_pc_tasks_query_test.go", "station/tasks_query_test.go",
    "vmagent/desktop_query.go", "vmagent/desktop_query_windows_test.go",
    "wxbridge/table_guard_test.go", "scripts/assistant_join.py", "docs/ASSISTANT-JOIN.md",
    "cmd/station/preferences_worker.go", "cmd/station/preferences_worker_test.go",
    "cmd/station/zones_desktop.go", "cmd/station/zones_desktop_test.go",
    "cmd/station/zones_list_names_test.go", "docs/BRIDGE-NAMES.md",
    "docs/STATION-PREFERENCES.md", "gate/local_preferences.go",
    "scripts/assistant_desktop.py", "station/preferences.go",
    "station/preferences_test.go", "vmagent/preferences_test.go",
    "workspace/desktop_station.go", "workspace/desktop_station_test.go",
    "workspace/inventory_flow.go", "workspace/inventory_flow_test.go",
    "wxbridge/names.go", "wxbridge/names_test.go",
    "cmd/station/zones_targets.go", "cmd/station/zones_targets_test.go",
    "orca/target_config.go", "orca/target_config_test.go", "orca/target_binding_test.go",
    "scripts/orca_targets.py", "docs/ORCA-TARGETS.md",
    "cmd/station/zones_worktree.go", "cmd/station/zones_worktree_test.go",
    "orca/worktree.go", "orca/worktree_test.go",
    "scripts/orca_worktree.py", "docs/ORCA-WORKTREE.md",
    "cmd/station/zones_orca.go", "cmd/station/zones_orca_test.go",
    "orca/cli_process.go", "orca/cli_process_test.go", "docs/ORCA-PROCESS.md",
    "scripts/orca_tool.py", "scripts/orca_tool_test.py", "scripts/orca_handoff.py",
    "scripts/testdata/orca/tool.go", "docs/ORCA-TOOL.md",
    "scripts/orca_cli.py", "scripts/testdata/orca/main.go",
    "cmd/station/zones_collect.go", "cmd/station/zones_collect_test.go", "orca/collect_test.go",
    "cmd/station/zones_collect_recovery_test.go",
    "gate/local_upload_progress_test.go", "cmd/station/zones_upload_test.go",
    "cmd/station/zones_upload.go", "scripts/upload_resume.py",
    "scripts/vm_files.py", "docs/VM-FILES.md",
    "gate/local_vm_files.go", "gate/local_vm_files_test.go",
    "cmd/station/zones_vm_guest.go", "cmd/station/zones_vm_guest_test.go",
    "cmd/station/zones_vm_route.go", "cmd/station/zones_vm_route_test.go",
    "cmd/station/zones_vm_files.go", "cmd/station/zones_vm_files_test.go",
    "scripts/turns.py", "docs/TURNS.md", "orca/activity_native.go", "orca/activity_native_test.go",
    "cmd/station/zones_native_turns.go", "cmd/station/zones_native_turns_test.go",
    "scripts/reattach.py", "docs/REATTACH.md",
    "scripts/connection.py", "docs/BRIDGE-CONNECTION.md",
    "scripts/native_targets.py", "docs/NATIVE-TARGETS.md",
    "cmd/station/zones_native_connection.go", "cmd/station/zones_native_connection_test.go",
    "cmd/station/zones_pc_manage.go", "cmd/station/zones_assistant_manage_test.go",
    "cmd/station/zones_pc_sync.go", "cmd/station/zones_pc_sync_test.go",
    "gate/local_project.go", "cmd/station/zones_vm_sync_test.go",
    "cmd/station/zones_pc_toolchain.go", "cmd/station/zones_pc_toolchain_test.go",
    "cmd/station/zones_vm_toolchain_test.go", "vmproto/toolchain_client.go", "vmproto/toolchain_client_test.go",
    "scripts/assistant_messages.py", "docs/ASSISTANT-MESSAGES.md",
    "scripts/assistant_replies.py", "docs/ASSISTANT-REPLIES.md",
    "scripts/assistant_deferred.py", "docs/ASSISTANT-DEFERRED.md",
    "scripts/assistant_completed.py", "docs/ASSISTANT-COMPLETED.md",
    "scripts/assistant_ports.py", "docs/ASSISTANT-PORTS.md",
    "scripts/assistant_outputs.py", "docs/ASSISTANT-OUTPUTS.md",
    "cmd/station/zones_native_tail.go", "cmd/station/zones_native_tail_test.go",
    "orca/redact.go", "wxbridge/redact.go", "wxbridge/redact_test.go",
    "wxbridge/groupdiag.go", "wxbridge/groupdiag_mention.go", "wxbridge/groupdiag_report.go",
    "wxbridge/groupdiag_test.go", "wxbridge/notify.go", "wxbridge/notify_test.go",
    "scripts/assistant_tables.py", "docs/ASSISTANT-TABLES.md",
    "scripts/assistant_receipts.py", "docs/RETURNED-MENTIONS.md",
    "cmd/station/zones_pc_table.go", "cmd/station/zones_pc_table_test.go",
    "cmd/station/zones_pc_table_receipt_test.go", "cmd/station/zones_returned_mentions_test.go",
    "wxbridge/dispatch_failure.go", "cmd/station/zones_dispatch_compare_test.go", "docs/DISPATCH-COMPARE.md",
    "workspace/station_state.go", "workspace/station_state_test.go", "docs/STATION-STATE.md",
    "vmagent/table_task_test.go", "docs/TABLE-TASKS.md",
    "scripts/assistant_intake.py", "docs/ASSISTANT-INTAKE.md",
    "cmd/station/zones_native_intake.go", "cmd/station/zones_native_intake_test.go",
    "wxbridge/inbound_local.go", "wxbridge/inbound_receive_test.go", "docs/INBOUND-RECEIVE.md",
    "wxbridge/store_bridge.go", "wxbridge/store_bridge_test.go", "docs/BRIDGE-STORE.md",
    "xfer/client_test.go", "docs/XFER-CLIENT.md",
    "scripts/assistant_partial.py", "docs/ASSISTANT-PARTIAL.md",
    "cmd/station/zones_native_partial.go", "cmd/station/zones_native_partial_test.go",
    "proto/frame_reference_test.go", "docs/COMPUTE-PROTO.md",
    "workspace/pairing_loop.go", "workspace/pairing_loop_test.go", "docs/PAIRING-LOOP.md",
    "scripts/assistant_exec.py", "docs/ASSISTANT-EXEC.md", "docs/ASSISTANT-EXEC-ARGS.md",
    "cmd/station/zones_native_clock_test.go",
    "cmd/station/zones_pc_exec.go", "cmd/station/zones_pc_exec_test.go",
    "cmd/station/zones_pc_exec_args.go", "cmd/station/zones_pc_exec_args_test.go",
    "cmd/station/zones_pc_exec_output.go", "cmd/station/zones_pc_exec_wire_test.go",
    "station/local_checks.go", "station/local_checks_test.go", "gate/local_checks.go", "gate/local_checks_test.go",
    "scripts/assistant_tail.py", "docs/ASSISTANT-TAIL.md",
    "docs/BRIDGE-GROUPDIAG.md", "docs/BRIDGE-REDACT.md", "docs/BRIDGE-NOTIFY.md",
    "scripts/bridge_watch.py", "docs/BRIDGE-WATCH.md",
    "cmd/station/zones_watch.go", "cmd/station/zones_watch_test.go",
    "workspace/hoststatus.go", "workspace/hoststatus_checks.go", "workspace/hoststatus_test.go", "docs/HOST-STATUS.md",
    "wxbridge/memory_test.go", "docs/BRIDGE-MEMORY.md",
    "wxbridge/status.go", "wxbridge/status_test.go", "wxbridge/status_calibration.go", "docs/BRIDGE-STATUS.md",
    "wxbridge/watch.go", "wxbridge/watch_test.go",
    "scripts/assistant_scripts.py", "docs/ASSISTANT-SCRIPTS.md",
    "cmd/station/zones_pc_script.go", "cmd/station/zones_pc_script_args.go",
    "cmd/station/zones_pc_script_results.go", "cmd/station/zones_pc_script_test.go",
    "cmd/station/zones_pc_script_args_test.go", "cmd/station/zones_assistant_scripts_test.go",
    "cmd/station/literal_script_test.go", "gate/local_scripts_test.go",
    "station/script_reply_test.go", "vmagent/fixed_script_policy_test.go",
    "scripts/workspace_resources.py", "docs/WORKSPACE-RESOURCES.md",
    "workspace/alloc.go", "workspace/alloc_test.go", "docs/ALLOC.md",
    "workspace/memory.go", "workspace/memory_test.go", "cmd/station/zones_resources_test.go",
    "wxbridge/layout_placement.go", "wxbridge/layout_placement_test.go", "docs/WECHAT-LAYOUT.md",
    "wxbridge/fileguard_deep_test.go", "docs/FILE-GUARD.md",
    "scripts/assistant_vm_ports.py", "docs/ASSISTANT-VM-PORTS.md",
    "gate/local_ports.go", "gate/local_ports_test.go",
    "cmd/station/zones_pc_port.go", "cmd/station/zones_pc_port_route.go", "cmd/station/zones_pc_port_test.go",
    "cmd/station/zones_output_expiration_test.go", "cmd/station/zones_output_fault.go", "cmd/station/zones_output_failure_test.go", "cmd/station/zones_output_receipts_test.go",
    "wxbridge/output_text.go", "wxbridge/output_text_test.go",
    "scripts/assistant_handoff.py", "docs/ASSISTANT-HANDOFF.md",
    "scripts/assistant_policy.py", "docs/ASSISTANT-POLICY.md",
    "scripts/assistant_components.py", "docs/ASSISTANT-COMPONENTS.md", "docs/COMPONENTS.md", "docs/HOST-FEATURES.md",
    "scripts/assistant_mode.py", "docs/ASSISTANT-MODE.md", "docs/ROSTER-RELOAD.md",
    "scripts/assistant_webp.py", "docs/ASSISTANT-WEBP.md",
    "scripts/assistant_image_batch.py", "docs/ASSISTANT-IMAGE-BATCH.md",
    "cmd/station/zones_pc_image_folder_test.go",
    "cmd/station/zones_pc_images.go", "cmd/station/zones_pc_images_test.go",
    "cmd/station/zones_pc_image_args.go", "cmd/station/zones_pc_image_args_test.go",
    "scripts/assistant_multi_get.py", "docs/ASSISTANT-MULTI-GET.md",
    "scripts/assistant_toolchain.py", "docs/ASSISTANT-TOOLCHAIN.md",
    "scripts/assistant_sync.py", "docs/ASSISTANT-SYNC.md",
    "scripts/assistant_alias.py", "docs/ASSISTANT-ALIAS.md",
    "orca/chat_targets.go", "orca/chat_targets_test.go", "cmd/station/zones_chat_target.go", "cmd/station/zones_chat_target_test.go",
    "scripts/assistant_vm.py", "docs/ASSISTANT-VM.md",
    "cmd/station/zones_pc_vm.go", "cmd/station/zones_pc_tasks.go", "cmd/station/zones_assistant_vm_test.go",
    "scripts/assistant_put.py", "docs/ASSISTANT-PUT.md",
    "cmd/station/zones_pc_put.go", "cmd/station/zones_pc_prepared.go",
    "cmd/station/zones_pc_staged_folder.go", "cmd/station/zones_assistant_put_test.go",
    "scripts/assistant_folder.py", "docs/ASSISTANT-FOLDER.md",
    "cmd/station/zones_pc_folder.go", "cmd/station/zones_pc_member.go",
    "cmd/station/zones_assistant_folder_test.go",
    "scripts/assistant_stations.py", "docs/ASSISTANT-STATIONS.md",
    "cmd/station/zones_pc_stations.go", "cmd/station/zones_pc_description.go",
    "cmd/station/zones_assistant_stations_test.go", "cmd/station/zones_pc_description_test.go",
    "scripts/assistant_pc.py", "docs/ASSISTANT-PC.md",
    "cmd/station/zones_assistant_jobs_test.go",
    "cmd/station/zones_assistant_pc.go", "cmd/station/zones_assistant_pc_test.go",
    "cmd/station/zones_pc_command.go", "cmd/station/zones_pc_command_test.go",
    "cmd/station/zones_connection.go", "cmd/station/zones_connection_test.go",
    "wxbridge/connection.go", "wxbridge/connection_test.go",
    "cmd/station/zones_relay.go", "cmd/station/zones_supervisor.go",
    "cmd/station/zones_workspace_worker.go", "cmd/station/zones_supervisor_test.go",
    "cmd/station/zones_auto_jobs_test.go", "orca/snapshot_jobs_test.go",
    "scripts/three_zones.py", "scripts/integrated_route.py", "scripts/resume.py", "cmd/station/zones_pc_receiver.go", "cmd/station/zones_pc_receiver_test.go",
    "gate/download_state.go", "gate/download_state_test.go", "gate/download_worker.go",
    "gate/local_download_resume_test.go", "gate/local_upload_streams.go", "gate/local_upload_test.go",
    "scripts/staged_files.py", "scripts/offer_files.py", "scripts/pair_retry.py",
    "docs/STAGED-FILES.md", "docs/PAIR-RETRY.md",
    "cmd/station/zones_native_files.go", "cmd/station/zones_native_output.go",
    "cmd/station/zones_native_stage.go", "cmd/station/zones_native_stage_test.go",
    "cmd/station/zones_pair.go", "cmd/station/zones_pair_test.go",
    "orca/output_ledger.go", "orca/output_ledger_test.go",
    "wxbridge/native_outfiles.go", "wxbridge/native_outfiles_test.go",
    "wxbridge/native_stage.go", "wxbridge/native_stage_test.go", "wxbridge/outbound_sequence.go",
    "scripts/results.py", "gate/local_download.go", "gate/local_download_test.go",
    "scripts/host_files.py", "docs/HOST-FILES.md", "docs/WORKSPACE-STATE.md",
    "docs/NATIVE-CONTROL.md", "docs/NATIVE-STATIONS.md", "cmd/station/panel_route_test.go",
    "cmd/station/zones_host_files.go", "cmd/station/zones_host_files_test.go", "cmd/station/zones_host_restore.go",
    "workspace/host_features.go", "workspace/host_features_test.go",
    "workspace/native_state.go", "workspace/native_state_record.go", "workspace/native_state_test.go",
    "workspace/native_control.go", "workspace/native_control_test.go",
    "workspace/native_stations.go", "workspace/native_stations_decode.go", "workspace/native_stations_test.go",
    "wxbridge/host_tree.go", "wxbridge/host_tree_test.go",
    "scripts/bridge_files.py", "docs/BRIDGE-FILES.md", "docs/BRIDGE-STATUS-FILE.md", "docs/PANEL-STORE.md",
    "docs/PEER-SLOTS.md", "docs/PEER-BATCH.md", "orca/saved_turn.go",
    "cmd/station/panel_store.go", "cmd/station/panel_store_test.go",
    "cmd/station/zones_bridge_status_file.go", "cmd/station/zones_bridge_status_file_test.go",
    "cmd/station/zones_native.go", "cmd/station/zones_native_queue.go",
    "cmd/station/zones_native_snapshot.go", "cmd/station/zones_native_test.go",
    "wxbridge/bridge_tree.go", "wxbridge/bridge_tree_test.go", "wxbridge/native_peer.go",
    "wxbridge/peer_batch.go", "wxbridge/peer_batch_json.go", "wxbridge/peer_batch_test.go",
    "wxbridge/slots.go", "wxbridge/slots_test.go",
    "scripts/workers.py", "scripts/panel_ocr.py", "docs/WORKERS.md", "docs/PANEL-OCR.md",
    "docs/ORCA-CLI.md", "docs/XFER-PROCESS.md", "orca/cli_plan.go", "orca/terminal_runtime.go",
    "cmd/station/zones_assistant_process.go", "cmd/station/zones_xfer_process.go", "cmd/station/worker_lines.go",
    "cmd/station/panel_ocr.go", "xfer/pipe.go", "xfer/pipe_receiver.go",
    "docs/ARCHIVES.md", "docs/XFER-SWEEP.md", "cmd/station/panel_calibration_test.go",
    "cmd/station/zones_archive.go", "cmd/station/zones_archive_test.go", "wxbridge/archive.go",
    "wxbridge/archive_fs.go", "wxbridge/archive_test.go", "wxbridge/archive_more_test.go",
    "cmd/station/zones_xfer_sweep.go", "cmd/station/zones_xfer_sweep_test.go",
    "wxbridge/xfer_sweep.go", "wxbridge/xfer_sweep_test.go",
    "scripts/calibration.py", "scripts/startup.py", "scripts/runtime.py", "scripts/archives.py",
    "docs/CALIBRATION.md", "docs/ORCA-START.md", "docs/XFER-DISK.md", "docs/SEEN.md", "docs/RUNTIME.md",
    "wxbridge/calibration.go", "wxbridge/calibration_test.go", "wxbridge/seen_codec.go", "wxbridge/seen_test.go",
    "xfer/disk.go", "xfer/disk_test.go", "orca/startup.go", "orca/startup_test.go",
    "cmd/station/zones_process.go", "cmd/station/zones_process_test.go", "cmd/station/zones_runtime_status.go",
    "cmd/station/zones_seen.go", "cmd/station/zones_seen_test.go", "cmd/station/zones_startup_test.go",
    "cmd/station/zones_calibration.go", "cmd/station/zones_calibration_test.go",
    "scripts/jobs.py", "docs/JOBS.md", "docs/STATION-JOBS.md", "cmd/station/zones_job.go",
    "cmd/station/zones_job_test.go", "cmd/station/zones_station_jobs.go", "cmd/station/zones_station_jobs_test.go",
    "workspace/station_lookup.go", "workspace/lifecycle_observed.go", "workspace/lifecycle_observed_test.go",
    "scripts/lifecycle.py", "docs/LIFECYCLE.md", "cmd/station/zones_lifecycle.go", "cmd/station/zones_lifecycle_test.go",
    "scripts/terminal.py", "docs/TERMINAL.md", "cmd/station/zones_terminal.go", "cmd/station/zones_terminal_test.go",
    "orca/fixture_terminal.go", "orca/fixture_terminal_test.go",
    "TODO.md", "docs/SCENARIOS.md", "docs/PROJECT-STATUS.md",
    "go.mod", "README.md", "scripts/check.py", "scripts/package_source.py", "scripts/package_windows.py", "scripts/zones.py",
    "proto/pipe_test.go", "proto/connection.go",
    "scripts/inbound.py", "scripts/chunks.py", "scripts/generate_file_nfc.py",
    "docs/INBOUND.md", "docs/FILEGUARD.md", "docs/PICTURE.md", "docs/STATION-CHUNKS.md",
    "wxbridge/receive.go", "wxbridge/receive_test.go", "wxbridge/inbound.go", "wxbridge/inbound_test.go",
    "wxbridge/fileguard.go", "wxbridge/fileguard_nfc.go", "wxbridge/fileguard_nfc_table.go", "wxbridge/fileguard_test.go",
    "wxbridge/picture.go", "wxbridge/picture_webp.go", "wxbridge/picture_test.go",
    "cmd/station/zones_inbound.go", "cmd/station/zones_inbound_test.go", "cmd/station/zones_station_chunks_test.go",
    "gate/local_folder.go", "gate/local_folder_test.go",
    "scripts/assistant.py", "docs/ASSISTANT.md", "docs/MODEL.md", "docs/RELAUNCH.md",
    "cmd/station/zones_assistant.go", "cmd/station/zones_assistant_test.go", "cmd/station/zones_model.go",
    "orca/fixture.go", "orca/fixture_test.go", "orca/relaunch.go", "orca/relaunch_test.go",
    "wxbridge/model.go", "wxbridge/model_test.go",
    "scripts/cycle.py", "docs/CYCLE.md", "docs/VISITS.md", "docs/HOUSEKEEPING.md", "docs/BRIDGE-LOOP.md",
    "cmd/station/zones_cycle.go", "cmd/station/zones_cycle_test.go", "cmd/station/zones_cycle_input.go",
    "cmd/station/zones_cycle_effects.go", "wxbridge/visits.go", "wxbridge/visits_test.go",
    "wxbridge/cycle.go", "wxbridge/cycle_test.go", "wxbridge/after_send.go", "wxbridge/after_send_test.go",
    "wxbridge/housekeeping.go", "wxbridge/housekeeping_test.go",
    "scripts/delivery.py", "docs/DELIVERY.md", "docs/TIMING.md", "docs/INFLIGHT.md", "docs/DRAIN.md",
    "wxbridge/drain.go", "wxbridge/drain_test.go", "wxbridge/inflight.go", "wxbridge/inflight_test.go",
    "wxbridge/timing.go", "wxbridge/timing_summary.go", "wxbridge/timing_test.go",
    "cmd/station/zones_delivery.go", "cmd/station/zones_delivery_test.go", "cmd/station/zones_inflight.go",
    "cmd/station/zones_inflight_test.go", "cmd/station/zones_panel_test.go",
    "scripts/outputs.py", "docs/OUTPUTS.md", "docs/ACTIVITY.md", "docs/MENTIONS.md", "docs/POLLING.md",
    "cmd/station/zones_output.go", "cmd/station/zones_output_dispatch.go", "cmd/station/zones_output_test.go",
    "cmd/station/zones_output_mentions_test.go", "orca/activity.go", "orca/output.go", "wxbridge/outbound_mentions.go",
    "orca/activity_test.go", "orca/output_test.go", "wxbridge/outbound_mentions_test.go",
    "scripts/dispatch.py", "docs/DISPATCH.md", "docs/BATCH.md", "docs/CLAIMS.md", "docs/PORTGROUP.md",
    "cmd/station/zones_auto_recovery.go", "cmd/station/zones_dispatch.go", "cmd/station/zones_status.go",
    "cmd/station/zones_claim.go", "wxbridge/dispatch_routes.go", "wxbridge/file_journal.go",
    "xfer/transfer.go", "xfer/audit.go", "workspace/portgroup.go",
    "scripts/panel_examples.py", "scripts/maintenance.py", "scripts/generate_unicode.py", "wxbridge/unicode.go", "wxbridge/unicode_table.go",
    "workspace/telemetry.go", "workspace/telemetry_parse.go", "workspace/telemetry_fixture.go",
    "workspace/provision.go", "workspace/retire.go", "cmd/station/zones_telemetry.go",
    "orca/backoff.go", "docs/UNICODE.md", "docs/PROVISION.md", "docs/TELEMETRY.md",
    "scripts/generate_gb18030.py", "wxbridge/gb18030.go",
    "wxbridge/gb18030_table.go", "workspace/openports.go", "workspace/compute_settings.go",
    "workspace/locale.go", "workspace/managed.go", "workspace/orcaruntime.go", "workspace/pairing.go",
    "workspace/catalog.go", "workspace/catalog_actions.go", "workspace/catalog_view.go",
    "workspace/egress.go", "workspace/egress_apply.go", "workspace/egress_health.go",
    "workspace/hostchecks.go", "workspace/hostchecks_text.go", "workspace/access_state.go",
    "docs/CATALOG.md", "docs/EGRESS.md", "docs/HOSTCHECKS.md", "docs/LOCALACCESS.md",
    "workspace/hostclean.go", "docs/MAINTENANCE.md", "docs/MANAGED.md", "docs/GB18030.md",
    "docs/OPENPORTS.md", "docs/LOCALE.md", "docs/HOSTCLEAN.md", "docs/ORCA-RUNTIME.md",
    "docs/ACCESS.md", "docs/STATIONS.md",
    "scripts/bootstrap.py", "cmd/station/panel_http.go", "cmd/station/panel/index.html",
    "cmd/station/panel/panel.css", "cmd/station/panel/panel.js", "cmd/station/zones_collection.go",
    "docs/BOOTSTRAP.md", "docs/SETUP.md", "docs/FILES.md", "docs/FILEDIAG.md",
    "workspace/setup.go", "workspace/agents.go", "workspace/files.go", "workspace/homefile.go",
    "wxbridge/filediag.go", "wxbridge/samples.go", "wxbridge/yield.go",
    "cmd/station/zones.go", "wxbridge/bridge.go", "orca/bridge.go", "workspace/manager.go",
    "xfer/client.go", "xfer/server.go", "orca/backend.go", "wxbridge/bubbles.go",
    "cmd/station/zones_panel.go", "cmd/station/zones_store.go", "scripts/recognize.py",
    "cmd/station/zones_api.go", "cmd/station/zones_admin.go", "workspace/cli.go", "workspace/panel.go",
    "cmd/station/zones_diagnostics.go", "workspace/inventory.go", "workspace/packages.go",
    "wxbridge/chat_delivery.go", "wxbridge/diagnostics.go", "wxbridge/memory.go",
    "docs/DIAGNOSTICS.md", "docs/CHAT.md", "docs/PACKAGES.md", "docs/INVENTORY.md",
    "docs/PANEL.md", "docs/BACKEND.md", "docs/BUBBLES.md", "docs/CLI.md", "docs/STORE.md", "docs/OCR.md",
    "cmd/compute-gate/main.go", "cmd/pc-agent/main_linux.go",
    "cmd/station/main.go", "cmd/vm-agent/main.go",
    "scripts/four_process_smoke.py", "docs/FOUR-PROCESS-SMOKE.md",
    "scripts/pc_source_compare.py", "cmd/pc/testdata/source_compare_test.go",
    "scripts/wechat_source_compare.py", "wxbridge/testdata/source_compare/main.go",
    "scripts/vm_guest_tests.py", "scripts/workspace_qemu_smoke.py", "scripts/compute_station_control_compare.py",
    "scripts/qemu_lab.py", "scripts/vm_tool_proxy_qemu.py", "vmagent/testdata/tool_proxy.json",
    "scripts/pc_agent_qemu_smoke.py", "docs/PC-AGENT-LAB.md",
    "scripts/pc_keep_qemu_smoke.py", "docs/PC-AGENT-KEEP.md",
    "scripts/verify_original_deployment.py", "scripts/verify_release.py",
}
ALLOWED = REQUIRED | {".gitignore", ".gitattributes", "scripts/demo.py"}


def sources(directory):
    for path in directory.iterdir():
        rel = path.relative_to(ROOT)
        name = rel.as_posix()
        info = path.lstat()
        # Junctions can leave the source tree on Windows even without a symlink.
        attrs = getattr(info, "st_file_attributes", 0)
        if stat.S_ISLNK(info.st_mode) or (attrs and attrs & stat.FILE_ATTRIBUTE_REPARSE_POINT):
            raise SystemExit(f"Refusing link {name}")
        if name == ".git":
            continue
        hidden = any(p.startswith(".") for p in rel.parts)
        if "\\" in name or ":" in name or (hidden and name not in ALLOWED):
            raise SystemExit(f"Unexpected path {name}")
        top = rel.parts[0]
        if stat.S_ISDIR(info.st_mode):
            if name in XIMAGE_DIRS or top in GO_DIRS or top == "docs" or top == "recovered" or name in {"scripts", "dist", "scripts/testdata", "scripts/testdata/orca"}:
                yield from sources(path)
                continue
        elif stat.S_ISREG(info.st_mode):
            # `go test -c` commonly leaves a root-level *.test binary. It is
            # an ignored build artifact, never a source input, and should not
            # make an otherwise valid source package fail.
            if len(rel.parts) == 1 and path.suffix == ".test":
                continue
            if top == "dist" and path.name in {ARCHIVE, CHECKSUM, "Claude-Study-Windows-x64.zip",
                                                "Claude-Study-Windows-x64.zip.sha256"}:
                continue
            doc = top == "docs" and path.suffix == ".md"
            go = top in GO_DIRS and path.suffix == ".go" and not name.startswith("vmproto/catalog/")
            # `recovered` also contains the byte-preserved deployment tree.
            # It is source/config evidence, never a compiled artifact. Keep
            # the explicit subtree boundary so an accidental binary elsewhere
            # cannot silently enter the source archive.
            recovered = top == "recovered" and (
                path.suffix in {".py", ".md"}
                or name.startswith("recovered/original-deployment/")
            )
            if name in ALLOWED or doc or go or recovered:
                yield name
                continue
        raise SystemExit(f"Unexpected entry {name}")


def main():
    names = sorted(sources(ROOT))
    missing = REQUIRED.difference(names)
    if missing:
        raise SystemExit("Missing sources " + ", ".join(sorted(missing)))
    DIST.mkdir(exist_ok=True)
    with tempfile.TemporaryDirectory(dir=DIST) as tmp:
        out = Path(tmp) / ARCHIVE
        with zipfile.ZipFile(out, "x") as archive:
            for name in names:
                # ZipInfo fixes the timestamp to 1980-01-01 and stores raw bytes.
                entry = zipfile.ZipInfo("Claude-Study/" + name)
                entry.create_system = 3
                entry.external_attr = (stat.S_IFREG | 0o644) << 16
                archive.writestr(entry, (ROOT / name).read_bytes())
        digest = hashlib.sha256(out.read_bytes()).hexdigest()
        sidecar = Path(tmp) / CHECKSUM
        sidecar.write_bytes(f"{digest}  {ARCHIVE}\n".encode("ascii"))
        out.replace(DIST / ARCHIVE)
        sidecar.replace(DIST / CHECKSUM)
    print(f"{len(names)} files in dist/{ARCHIVE}")
    print(f"SHA-256 {digest}")


if __name__ == "__main__":
    try:
        main()
    except OSError as exc:
        raise SystemExit(str(exc)) from None

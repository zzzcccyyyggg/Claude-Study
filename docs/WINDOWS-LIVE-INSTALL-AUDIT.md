# Windows live installer audit

## Scope

This audit records the original Windows client material found under
`outputs/EnvBuilder-算力站研究/netns-egress-infra/windows-client`. The reviewed set
contains `cedar/ops` and `control-center`. The original files remain outside this
repository. Only this audit and the byte hashes in
`docs/WINDOWS-LIVE-INSTALL-HASHES.md` are committed.

The audit is evidence for reconstruction. It is not an installation guide. None of
the original `.ps1`, `.cmd`, `.py`, or `.js` files is copied into the repository,
invoked by a build, or called by the default Windows package. Do not run the
original installer without a separate host, account, SSH, and rollback review.

## Reviewed installer flow

| Area | Observed behavior | Risk boundary |
| --- | --- | --- |
| `cedar/ops/Install.cmd` | Starts `Install.ps1` through `Start-Process -Verb RunAs` | Requests an elevated administrator token |
| `cedar/ops/Install.ps1` | Validates an existing state directory, endpoint, SSH key path, SSH config, listener, and task names. Creates `D30Station` when needed. Copies the station binary, state, key, and operation scripts. Rewrites the copied config to a loopback relay. Creates ACLs and two scheduled tasks. | Changes local users, ACLs, `SeBatchLogonRight`, files, and Task Scheduler. It reads and copies an external private key. A partial failure leaves a backup and generated files even after rollback attempts. |
| `cedar/ops/Common.ps1` | Defines fixed install and state paths, admin check, private directory ACLs, station control, and a relay ownership check. | ACL changes and process termination are privileged. The relay stop path kills a process only after command-line and owner checks, but this still affects a live host. |
| `cedar/ops/BatchRight.ps1` | Adds or removes `SeBatchLogonRight` for the `D30Station` SID through LSA APIs. | Changes a Windows account privilege. The account SID check is required before the change. |
| `cedar/ops/RunRelay.ps1` | Runs the system OpenSSH client with `-N -T -L`, batch mode, strict host-key checking, no agent forwarding, no local command, and no control socket. | Opens a long-lived local TCP forward using the caller's existing SSH config and key. It depends on an external `uk-jump` alias and host-key database. |
| `cedar/ops/RunStation.ps1` | Requires the `D30Station` SID, sets `COMPUTE_STATION_STATE_DIR`, and runs `compute-station.exe run` with a workspace root, a 40 GiB limit, and the `task` tier. | Starts the live station worker under a separate local account. The worker can access the copied state and the ACL-granted workspace. |
| `cedar/ops/Start.ps1` | Requires admin, starts the relay task, waits for the loopback listener, starts the station task, and verifies the executable path and owner SID from `station.pid`. | Starts two persistent scheduled tasks and a network tunnel. A failed probe can leave one task running. |
| `cedar/ops/Pause.ps1` and `Resume.ps1` | Call the station binary's `pause` or `resume` control action with the safe state directory. | These commands operate on the installed live station. They do not provide a dry-run mode. |
| `cedar/ops/Stop.ps1` | Requires admin, asks the station to stop, stops both scheduled tasks, verifies process exit, and checks the relay listener before terminating it. | Stops local service processes and the SSH forward. The process and port checks are safety checks, not a transaction. |
| `cedar/ops/Rollback.ps1` | Requires admin, stops the station and tasks, restores the workspace SDDL from `install.json`, removes the batch-logon right when it created the account, and disables `D30Station`. | Restores selected ACL and task state. It intentionally retains the safe install directory and original-state backup. |
| `control-center/启动控制中心.cmd` and `center.py` | Starts a local Python HTTP server on `127.0.0.1` with an ephemeral port and a runtime random session token. Stores monitor settings in `%LOCALAPPDATA%\Design30Center\settings.db`. | The UI is local-only, but it reads external SSH aliases and can expose operational data to any process that obtains the local URL and token. |
| `control-center/probe.py` | Sends a fixed, read-only collector over SSH. It checks service state, selected file hashes, local HTTP ports, `workspace-ctl compute status`, fleet status, hook checks, and recent journal entries. | Uses `sudo -n` on the remote host for inspection. It depends on the remote account's existing sudo and SSH policy. It does not install or modify remote files. |
| `control-center/app.js` and `index.html` | Renders workspace, station, resource, integrity, and settings pages. The token is kept in browser session storage. The legacy manager button opens `http://127.0.0.1:6779/`. | The legacy manager is an external local service and is outside this reconstruction. |

## Literal configuration observed

The installer rejects an existing state unless these reviewed values match
exactly.

- `proxyJump` is `uk-jump`.
- `host` is `192.0.2.10`.
- `port` is `22`.
- `user` is `ws02c`.
- The default relay port is `40222`.
- The local station account is `D30Station`.
- The safe install path is `D:\DevTools\compute-station-safe`.
- The safe state path is `D:\DevCache\ComputeStationSafe\state`.
- The default workspace parameter is `D:\Projects\ComputeStation`.

`192.0.2.10` is treated as a reviewed documentation/test-net placeholder. It is
not converted to a real address and must not be interpreted as a credential or a
reachable production endpoint. The SSH key is read from the existing
`config.keyPath` and copied into the private state directory by the original
installer. No key material is present in this repository or in the evidence files.

## Credential and private-key scan

The scan covered every regular file in the two reviewed directories. It searched
for PEM and OpenSSH private-key blocks, SSH public-key lines, common access-token
formats, authorization headers, and assignments that contain password, secret, or
token values.

The scan found no private-key block, public-key line, static access token, static
password, or authorization header. Two kinds of sensitive-looking code are
runtime generation only.

- `Install.ps1` creates a cryptographically random local password for a newly
  created `D30Station` account. The byte array and temporary value are cleared in
  the script's cleanup paths. The literal suffixes in that expression are password
  complexity characters, not a reusable password.
- `control-center/center.py` creates a random URL session token with
  `secrets.token_urlsafe(32)` on every process start.

The scanner therefore rejects copying any external SSH key, state directory,
`config.json`, install manifest, or generated account password. The endpoint and
account literals above are retained only as audit evidence.

## Default package boundary

The default Windows package remains the offline experience. It builds
`cmd/station` and the offline `cmd/compute-station`, and its `pair` and `run`
paths refuse real SSH and resident worker startup. This audit does not add a
Windows installer, scheduled task, OpenSSH relay, control-center launcher, or
remote host alias to that package. A future live integration would need an
explicit opt-in command and a separate review of administrator scope, SSH
identity, endpoint, task lifetime, ACL rollback, and log redaction.

## Evidence integrity

`docs/WINDOWS-LIVE-INSTALL-HASHES.md` lists the SHA-256 and byte length for every
reviewed file in the original `cedar/ops` and `control-center` directories. The
manifest can be checked against the original evidence directory without running
any script. A hash mismatch means the source evidence changed and this audit
must be repeated.

This document and the hash manifest are descriptive evidence only. They do not
prove that the original installer is safe, complete, or suitable for a different
host.

---
status: in-progress
---

# Sandbox via Podman ("spaces")

Run terminal sessions inside **Podman containers** instead of directly on the
host. That way a session can be confined to chosen folders, capped on
resources, cut off from the network, and fully audited. A sandbox is called a
**space**: one long-lived container per space, with a persistent home folder
and optional host folders mounted in.

> Decisions to lock in:
> - **Podman, not Docker:** daemonless, rootless-capable, and on macOS it runs
>   in a `podman machine` VM. That VM is a second isolation boundary between the
>   sandbox and the Mac.
> - **Guests always get a space.** Guest users never get a host shell.
> - **Owners choose.** The owner can open either a host shell (today's
>   behaviour) or a shell in a space, per session.
> - **Deny by default:** no capabilities, no privilege escalation, read-only
>   root filesystem, and no network unless enabled for that space.

## What exists today (in the working tree)

- `agent/internal/spaces`: `Store` (`spaces.json`) and `Driver`, which turn
  spaces into Podman containers.
  - `CreateArgs`: runs as the unprivileged `space` user (uid 1000),
    `--cap-drop=ALL`, `no-new-privileges`, `--read-only`, `/tmp` as tmpfs
    (512 MB, `nosuid,nodev`), pids/memory/CPU limits, `--network none` unless
    `Limits.Network`.
  - Home: `<sandboxRoot>/<space>/home` → `/home/space` (rw). Mounts: host
    folder → `/mnt/<name>` (ro or rw).
  - `ExecArgv`: each terminal is a `podman exec -it … /bin/bash -l` on a PTY,
    tagged with `TERMCTL_SESSION` / `TERMCTL_SPACE`.
  - `Health`, `StartMachine`, `BuildImage` (image from the embedded
    `image/Containerfile`: Debian slim, setuid bits stripped, tini).
- Config (`agent/internal/config`): `sandboxRoot`, `sharedPaths` (default
  `["/Users"]`), `defaultLimits`, `podmanPath`, `podmanConnection`
  (`podman-machine-default-root`), `spaceImage`, `startMachine`.
  `sentinelImage`, `logFileReads` and `fileLogExclude` exist in the settings
  but are **currently unused** (reserved for command/file logging, §4).
- Admin API: `/v1/podman` (health, start machine, build image) and
  `/v1/spaces` CRUD + start/stop. Changing a space kills its sessions and
  removes the container (recreated on next use, home kept); deleting a space
  keeps its home folder as evidence.
- Mount validation (`spaces.Validator`): host path must be absolute, exist, be
  a folder, resolve (symlinks) under `sharedPaths`, not be `/`, `/Users` or
  `$HOME`, and must neither be inside nor contain `~/Library`, `~/.ssh`,
  `~/.gnupg`, `~/.config`, `~/.local`, `~/.aws`, `~/.kube`, `~/.docker`, the
  agent's config folder or the audit folder.
- Guests are gated by `guestsEnabled` and a consent notice, their sessions are
  always recorded, and everything is audited
  ([12-guest-access-and-audit.md](12-guest-access-and-audit.md)).

### Verified live (podman 5.8.2, `applehv` machine, rootful connection)

A guest session in a space with one read-only mount showed:

- runs as `uid=1000(space)`, `CapEff: 0000000000000000`;
- `/Users` does not exist in the container; only `/mnt/<mount>` is visible;
- writing to the read-only mount fails (`Read-only file system`);
- `sudo` is not installed; no network (`Could not resolve host`);
- files created in `~` appear in `<sandboxRoot>/<space>/home` on the host.

## To build

### 1. Sandbox sessions for the owner
- Protocol: honour the `space` field on an owner's `create_session`
  ([05-protocol.md](05-protocol.md)); today it is ignored for owners.
  If it's absent, the owner gets a host shell as today.
- Phone UI: the **+** button offers "Host shell" or "Sandbox → *space name*"
  (plus "New sandbox…"). Sandbox tabs are visibly marked (badge/colour).
- The owner can set a default ("open new terminals in sandbox X").

### 2. Ephemeral sandboxes
- "Throwaway" spaces: the home is a tmpfs or a temp folder, and the container
  is removed on the last session close or after a TTL. Same image and
  hardening as persistent spaces. This is also how Cloud Connect sandboxes
  work ([07-cloud-connect.md](07-cloud-connect.md)), so the two share one image
  and one set of hardening rules.

### 3. Folder access
- Mounts are chosen in the agent setup UI ([10-agent-setup.md](10-agent-setup.md)).
  They must be under `sharedPaths` and are resolved and canonicalised (no
  symlink escapes). Read-only is the default in the UI.
- Changing mounts or limits calls `Driver.Remove`, and the next `Ensure`
  recreates the container. The home folder is kept.

### 4. Audit inside the sandbox
- **Exists:** full session recordings of every guest session (asciicast v2,
  input and output, `recorder.go`), plus connection/auth/session/admin events
  in the hash-chained audit log. The image's `/etc/profile.d/termctl.sh` shows
  a "this session is recorded" banner and enables timestamped bash history in
  `~/.bash_history` — best effort only, the guest can edit or bypass it.
- **Not implemented:** kernel-level **command (exec) logging** and **file-access
  logging**. Nothing records processes started or files touched inside a space
  beyond what appears in the terminal recording. A possible design: a
  privileged helper in the Podman machine VM (proc connector or eBPF for exec,
  fanotify for files) attributing events via `TERMCTL_SESSION` and
  cgroup → container id (`Driver.ContainerIDs` exists for this), writing into
  the agent's audit log and honouring `logFileReads` / `fileLogExclude`.

### 5. Linux hosts
- Rootless Podman as the agent user (no VM). Check user namespaces and
  `subuid`/`subgid`, and use cgroups v2 for limits. Health reports what's
  missing.
- Optional extra hardening: SELinux label `container_t` / AppArmor profile,
  and a custom seccomp profile.

### 6. Network policy
- Per-space options: `none` (default), `egress-only` (outbound internet, no
  LAN or host), `full`. `egress-only` blocks RFC 1918 ranges, link-local and
  the host/VM gateway.

## Security notes

- Threat: a guest (or a compromised owner session) inside a space tries to
  reach the host. Boundaries: container → (macOS) Podman VM → host user. The
  default connection is `podman-machine-default-root` (rootful inside the VM);
  the space itself runs non-root with no capabilities. Evaluate rootless in the
  VM.
- `Network: true` today means full network (podman default bridge), including
  the LAN and the VM gateway — `egress-only` (§6) is not implemented.
- Mounts are the main way out of the sandbox. Every mount shows in the UI, is
  recorded in the audit log on change, and rw mounts need an explicit confirm
  (UI; the agent does not enforce a confirm today).
- Never mount the agent's config folder, audit folder or the Podman socket
  into a space. Config and audit folders are on the deny-list; the Podman
  socket is not explicitly listed (`~/.local` is denied, and `/var/folders`
  is no longer a default shared path) — add it explicitly.

## Milestones

- **P1 (done, verified live):** spaces store, driver, hardening flags, admin
  API, guest sessions in spaces, recordings.
- **P2 (agent done):** owner sandbox sessions. `create_session` with `space`
  from an owner runs in that space, is always recorded, and skips the consent
  step. The client UI is in the macOS client and iOS work.
- **P3 (agent done):** ephemeral spaces (`Space.ephemeral`). The home is a
  1 GB tmpfs, and the container is removed after its last session with a
  `space_discarded` audit entry. A shared image with Cloud Connect is not done.
- **P4:** network policy **done**, live-verified on podman 5.8.2:
  - `Limits.networkMode` is `none` / `egress` / `full`; the legacy
    `network: true` maps to `full`.
  - `egress` uses the podman network `termctl-egress` (10.89.77.0/24) and an
    nftables table `inet termctl` in the VM. It drops traffic to private,
    link-local, CGNAT, loopback and multicast ranges, and allows only DNS to
    the gateway. The rules are re-applied on every start.
  - Result: `https://example.com` returns 200; the LAN router and the Mac
    (`host.containers.internal`) time out.

  Command/file-access logging is not implemented. The record is the session
  recording, plus the reconstructed command list
  (`GET /v1/recordings/commands`).
- **P5 (partial):** on Linux the agent defaults to local podman
  (`podmanConnection: ""`, no `--connection`, rootless as the agent user). The
  agent cross-compiles for Linux. `egress` mode needs root for the firewall, so
  on local podman the agent refuses it with a clear error and prints the rules
  for an administrator (`termctl-agent egress-rules`). Not done: a health check
  for subuid/subgid and cgroups v2, custom seccomp, and AppArmor/SELinux
  profiles. Not tested on a real Linux host yet.

See also: [02-host-agent.md](02-host-agent.md) · [10-agent-setup.md](10-agent-setup.md)
· [docs/security/threat-model.md](../docs/security/threat-model.md)

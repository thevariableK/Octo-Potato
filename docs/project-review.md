# Potato project review

Reviewed commit `7d90f07`. Potato already covers the path from a Windows invite click through friend approval, local TCP and UDP forwarding, launcher setup, and tunnel reconnection. CI runs vet and race-enabled tests on Windows and Linux. The largest open product question is whether friends can complete a Fika raid across home networks. The most important code change is making interrupted invite rotation recover predictably. [README](../README.md) · [CI workflow](../.github/workflows/ci.yml)

## High priority

### Make invite rotation recoverable across interrupted writes

> **Status: addressed in PR #7.**
> - **Rotation:** writes go staging → retire backup → primary (commit) → backup → remove staging.
> - **Loading:** the primary is authoritative and repairs the backup.
>   - If the primary is lost or torn, a staged rotation is finished, but only once it has retired the old backup. Until then the backup's identity stays committed.
>   - A missing primary next to a backup asks for `-restore` or `-new`.
>   - Unreadable (locked) files are never treated as absent.
> - **Tests:** every step is covered by the crash-injection tests in `cmd/potato/keys_rotation_test.go`.

`saveKeys` replaces the primary host key, then replaces its backup. If the second write fails or the process stops between writes, the files describe different identities. A subsequent start accepts the valid primary without repairing the backup. If that primary is later damaged, recovery can restore the identity associated with the old invite. The existing revocation test covers a completed rotation. [Key persistence](../cmd/potato/keys.go) · [Key recovery tests](../cmd/potato/main_test.go)

Define the point at which rotation commits and make recovery honor it. One option is to retire the old backup before replacing the primary, then rebuild the backup from the valid primary on startup when needed. Exercise interruption after each file operation, including a failed backup write followed by damage to the primary. After the new identity commits, recovery should either return that identity or give explicit reset instructions.

**Windows recovery.** Go documents that a same-directory rename can be non-atomic on non-Unix systems. Potato syncs the temporary file and then uses `os.Rename`, so the helper's crash-safety comment promises more than the API guarantees on Windows. Include interrupted replacement of each individual file in the recovery tests. Start with disposable keys, simulate a missing or unreadable primary alongside a stale backup, restart the host, and compare the recovered identity with the last committed rotation. Preserve the current behavior for transient read errors such as a file lock. [Go file rename documentation](https://pkg.go.dev/os#Rename) · [Key reader and writer](../cmd/potato/keys.go)

### Run a raid across two home networks

> **Status: prepared in PR #9, not yet run.**
> - [field-test.md](field-test.md) turns this section into a checklist: setup, a results table and steps, including the relayed path, marked untested if it's never seen.
> - Raid results go in the README's compatibility note once two networks have been tested.

The tunnel tests exercise forwarding and friend approval through a relay. The research still lists loopback Force IP selection, latency, and UDP flow expiry during menus as open questions. A successful tunnel ping answers none of those gameplay questions. [Forwarding tests](../internal/forward/forward_test.go) · [Approval test](../internal/access/e2e_test.go) · [Research questions](research.md#5-open-questions--things-to-test-early)

Use one headless host and a friend on another network. Record the SPT and Fika versions, local launcher address, tunnel path, and reported latency. Check that the friend can log in, load into a raid, extract, wait in menus beyond the UDP idle timeout, and join a second raid. Record drop summaries from both ends and which step first failed. Repeat on a relayed path when available and label any unobserved path as untested. This gives the README a reproducible compatibility result.

### What to measure in the first field test

> **Status: prepared in PR #9.** Each question below maps to a row or step in [field-test.md](field-test.md):
> - **Address tried:** check `Player.log` for the first candidate.
> - **Fika setting:** the headless client's `BepInEx\config\com.fika.core.cfg`, `[Network]`, `Force IP = 127.0.0.1`, verified in `FikaConfig.cs`, and kept distinct from the launch script's `forceIp`.
> - **Path:** recorded at connection, at raid entry and at any stall.
> - **Idle expiry:** `join -udp-stats` logs quiet minutes as `idle`, so a 16-minute pause only counts if every minute was idle.

| Question | Evidence and suggested check |
| --- | --- |
| Which address did the friend actually try? | Fika documents that the raid host advertises its `Force IP` first, followed by adapter addresses. The joining client tries them in order. For a headless host on the same machine as Potato, set the raid plugin's `Force IP` to `127.0.0.1` and inspect the friend's `Player.log` for the first candidate and port. If login succeeds and raid join stalls, check that candidate against the friend's UDP listener and check that the headless listener accepts traffic at Potato's host-side target. [Fika raid connection guide](https://github.com/project-fika/gitbook-wiki/blob/main/faqandguides/advanced-how-fika-establishes-raid-connections.md) |
| Which Fika setting belongs in the setup guide? | The headless launch script also has a `forceIp` setting. It takes the backend URL used to start the headless client. The raid advertisement comes from the plugin's network settings in `BepInEx/config/com.fika.core.cfg`. In the setup instructions, give the filename, setting, and expected value together so a host can change the right one. [Headless setup guide](https://github.com/project-fika/gitbook-wiki/blob/main/advanced-features/headless-client/local-headless-client.md) · [Headless networking FAQ](https://github.com/project-fika/gitbook-wiki/blob/main/faqandguides/headless-client-faq-and-common-issues/README.md) |
| Was gameplay direct or relayed? | Tailcat bootstraps through DERP and can later establish a direct path. Record Potato's reported path at connection, raid entry, and any stall, together with join duration and observed latency. A relay at startup alone cannot classify the raid. For a controlled relay throughput benchmark, upstream directs users to a relay they operate. [Tailcat README](https://github.com/tailscale/tailcat/blob/main/README.md) · [Potato session reporting](../internal/session/session.go) |
| Did idle expiry affect the next raid? | The earlier research lists two minutes. The CLI explicitly sets **15 minutes** on both the host and the joining forwarder. Compare a short menu pause with a pause of at least 16 minutes, then record whether the next raid joins and receives replies. Only count the long pause as an expiry test if the UDP flow was quiet throughout. If menu traffic continues, record it as a menu-resume result. [CLI timeout and both call sites](../cmd/potato/main.go) · [Forwarder expiry logic](../internal/forward/forward.go) |

## Improvements to joining

### Detect busy local ports before waiting for approval

> **Status: addressed in PR #8.**
> - `join` reserves every listener after input validation, before the first ping. An occupied port is reported with its protocol and number, and earlier reservations are released.
> - Until the tunnel is up, early TCP connections are closed and early UDP is discarded (`cmd/potato/ports.go`).

`runJoin` waits for the host before it binds any sockets. A friend who already runs a local SPT backend can spend the approval wait on a join that will fail at TCP 6969. Reserve all requested listeners after input validation, keep them through approval, and start forwarding once the session is ready. Close every reserved socket on bind failure, cancellation, or tunnel error. Verify that an occupied port reports its protocol and number before the first ping and that a later bind failure releases earlier reservations. [Join startup](../cmd/potato/main.go)

### Handle repeated ports once per protocol

> **Status: addressed in PR #8.** `ParsePorts` keeps each port once, at its first position, for both flags and invites. TCP and UDP may still share a number.

`ParsePorts` appends every occurrence. A list such as `-tcp 6969,6969` reaches the listener loop twice, where potato can report a conflict with its own first listener. Deduplicate within each protocol while preserving first-seen order. Order matters because join currently uses the first TCP port for the launcher. Cover repeated values from both flags and invites, and keep support for TCP and UDP sharing the same numeric port. [Port parser](../internal/invite/invite.go) · [Join startup](../cmd/potato/main.go)

### Make the launcher backend explicit for multi-port hosts

> **Status: addressed in PR #8.**
> - `potato host -backend <port>` must be one of the shared TCP ports, and defaults to the first. The invite carries `backend=` only when it isn't the first port.
> - `join` points the launcher entry at it, falling back to the first port for older invites.
> - The README documents the ordering rule.

The launcher entry always points at the first forwarded TCP port. A host sharing an auxiliary service before its backend can therefore produce a working tunnel and an unusable launcher entry. Document the ordering rule alongside the port flags now. If multi-service hosting is common, add an optional backend port to the invite, validate it against the forwarded TCP list, and preserve the first-port fallback for existing invites. Verify with a host whose backend is second in the list. [Launcher entry creation](../cmd/potato/spt.go) · [Port selection](../cmd/potato/main.go)

## Distribution

> **Status: addressed in PR #9.**
> - **Download:** the README starts with getting `potato.exe` (from Releases or the CI artifact) and checking its SHA-256 in PowerShell, with no Go needed.
> - **Releases:** `.github/workflows/release.yml` publishes a version-stamped `potato.exe` and its checksum from a `v*` tag on `main`.
> - **Still to do:** running the instructions on a Windows account without Go, from download through opening an invite. That fits with the field test.

CI already builds a Windows executable and checksum. The README starts with a Go build command, while the intended friend experience starts with an executable. Add a short Windows download section identifying the CI artifact, the file to extract, and how to check its SHA-256. When the first raid-tested version is tagged, publish that same tested binary and checksum together. Check the instructions on a Windows account without a Go installation, from download through opening an invite. [Windows build job](../.github/workflows/ci.yml) · [Current setup instructions](../README.md)

# App profiles, per-share guest lists and app-linked sessions

Revision 4 · Proposed implementation plan for PR #13. The host selects an application once. A friend opens the invite, confirms the host and endpoints, and gets the next action for that application. The CLI owns the tunnel, approvals and reconnects. The companion uses the same catalog and displays the CLI's actual state. See the [product scenarios](../project-review.md#supporting-more-games-and-applications) and the [research behind this revision](app-profiles-review.md).

## Delivery and evidence

| Milestone | Deliverable | Acceptance gate |
| --- | --- | --- |
| PR 1 | Saved shares, service records, locking, listing and removal | Run two host identities against the same relay. Demonstrate independent guest lists, recorded-setting restart, concurrent-start refusal and upgrade behavior. Ship the upgrade note here. |
| PR 1b | Explicit, recoverable legacy adoption | Race a competing share creation and inject interruptions at each durable transition. Recovery preserves the identity, approvals and blocks. |
| PR 2 | Reviewed catalog, resolver, invite preview and join actions | Test old/new invite behavior and custom ports through both CLI entry points. Publish compatibility evidence per application, version and client platform. |
| PR 3 | Launch and join a directly tracked Factorio instance | Helper-process tests cover exit and cleanup. Verify the launch on a real Windows build of the game, including a custom port. |
| PR 4 | Companion app picker, session controls and CLI protocol | Two first-time users complete a share, join, failure and retry using the packaged programs. Test a mismatched executable before any session starts. |

PR 1b and PR 2 each depend on PR 1. PR 3 can exercise process lifetime while the field tests run. PR 4 integrates the fixes to companion PR #10. A failed pilot limits the corresponding profile or platform. Record untested combinations as candidates.

## PR 1 · Saved shares and access

**Selection.** A named share owns its host identity, key recovery files, guest list and versioned service record. Keep one persistent client ID per friend. Use the legacy paths for plain hosting, manual port flags and unnamed `-app custom`. A named app without `-share` uses its app ID as the share name. `-share <name>` restarts its saved settings. Keep `-key-file` and `-friends` as explicit scripted mode, incompatible with `-share` and `-app`; document that callers manage their own guest lists. Guard the adopted default path even when specified explicitly.

Store named shares in `shares/<name>/`. Names match `[a-z0-9][a-z0-9_-]{0,31}`. Reject uppercase, Windows reserved device names and invalid paths before creating files. Keep stable lock files outside removable share directories: `locks/<name>.lock` beside `shares/` for a named share, and `host.lock` in the config root for the legacy paths. Start, remove, create and adopt must use the same name lock. Operations requiring both take the legacy lock first, then the name lock. Support one active machine per identity; independent sync replicas cannot coordinate via local file locks. Qualify shared-filesystem support separately.

**Record and restart.** Persist schema version, app ID, effective target address, ordered protocol/port pairs and primary endpoint. The legacy paths keep theirs as `share.json` beside `host-key.json`. On a named share, saved values win over catalog defaults on restart. The legacy record is compared and never replayed: plain `potato host` keeps meaning the Fika defaults until that default is retired, and manual flags always state the whole port set. Acquire the lock, load and validate the record, resolve requested changes, then commit the record before accepting any peer. A write failure leaves the previous record authoritative and ends startup. Treat a malformed or newer record as a recoverable error for the operator. The first start after upgrade has no record to compare against. When it is the no-flag Fika default on the loopback target, record that as the baseline, log what was recorded and continue: nothing about that host's exposure has changed, and the companion starts the CLI with no one at a prompt. When it uses manual ports or another target and guests exist, show the proposed target and ports and require the same explicit decision as an audience change (`-keep-guests`, with a stable error code) before sharing. Either way, preserve the existing key and guest list.

| Change | Hosting decision |
| --- | --- |
| Same named app and target, updated app ports | Retain guests, persist the new ports and advise the host to resend the invite. Old links carry the earlier ports. |
| Different named app | Create another share with its own identity and guest list. |
| Target changes, or a custom share adds a protocol/port pair | With saved approvals or a start in open mode, require an explicit audience decision (`-keep-guests`) or a new share. Apply the rule even when an open share has zero saved approvals. A custom share may narrow its ports normally. |
| Custom share first bound to a named app | Apply the target and endpoint checks before binding. Show the service and retained audience. Subsequent app changes require a new share. |

`potato shares` reads records and running status without repairing keys. `potato share remove <name>` requires name confirmation, refuses while running, and deletes under the stable lock. Pending requests stay runtime-only. Keep blocked friends on the individual share. Test protocol-only and target-only changes, a corrupt record, failed persistence, read-only listing during key rotation, and same-name recreation after removal.

## PR 1b · Adopt an existing identity

`potato share adopt <name>` adopts the default legacy installation as custom. Binding to an app is a later host operation. Add an **existing-key-only** mode that can finish a valid interrupted rotation and cannot mint a key on an empty installation. Keep the explicit restore/reset decision for a missing primary with only a backup. [Current loader](../../cmd/potato/hostkeys_load.go)

1. Lock legacy and destination, resolve outstanding adoption state first, and refuse an unrelated occupied name. Read the existing identity, guest list and optional service record. Preserve the difference between an absent legacy list and a failed read.
2. Write an intent with a transaction ID, destination name, expected public identity and a digest of the guest list snapshot. Stage a recoverable key, approvals, blocks and service record with matching transaction metadata. Carry forward the first-upgrade baseline rule when no record exists.
3. Publish the staged directory under the reserved name. Reopen it and validate transaction ID, identity, guest data and service record. Only then persist the adopted marker and clean up legacy state. A matching name alone never authorizes cleanup.
4. On restart, take both locks and inspect the durable evidence. Roll back owned staging if the source is intact and publication never completed. Finish a verified publication. Preserve both locations and report a recovery error for incomplete, unrelated or conflicting evidence. Named and legacy starts must respect an outstanding intent. Keep the adopted marker until an explicit legacy `-new` establishes a fresh identity. While it exists, refuse a plain or default-path start with a message that names the adopted share and the `-share <name>` command to use.

Test empty installation, missing backup/primary combinations, staged rotation, read failures, competing create/remove, partial publication, crash before and after the marker, and a second recovery run. Test procedure termination on Windows and Linux. Describe power-loss durability separately and claim it only for filesystems and flush sequences that have been verified.

## PR 2 · One resolver for hosts, invites and join actions

Embed reviewed JSON profiles in `internal/apps/catalog/`. Require a stable ID, display name, supported edition/platform, ordered named endpoints with protocol and default port, primary endpoint, fixed local action, instructions, upstream reference and compatibility status. Validate unique IDs and endpoint names, port ranges, action/primary protocol compatibility and catalog URL paths. Include readiness instructions for the host. `potato apps` lists the catalog, and the README's compatibility table is checked against it.

| Profile | Initial endpoints | Friend's action and field evidence |
| --- | --- | --- |
| Jellyfin | TCP 8096 | Browser playback with a custom port. Verify login with an ordinary test account, library permissions, observed client address, seek and reconnect. |
| Factorio | UDP 34197 | Copy address and show Multiplayer → Connect to address. Load a large save, play and rejoin; record oversize drops and tunnel path. |
| Fika | TCP 6969 backend, UDP 25565 raid | Offer SPT launcher setup. Complete the [raid field test](../field-test.md), including the second raid. |
| Custom | Explicit ports | Display concrete endpoints with protocol labels and a copy action. |

**Resolve once.** On first use of a named profile, omitted flags retain that profile's defaults. On a named share's restart they retain recorded values. In manual mode, an omitted protocol contributes no ports. Today it contributes Fika's default, so `-tcp 6970` alone also shares UDP 25565; log when a start drops a port for that reason, and cover it in the upgrade note. An explicitly empty list clears that protocol; refuse an empty effective share. Map nonempty named overrides positionally within protocol and reject ambiguous counts with directions to custom mode. For an intentionally removed required endpoint, present generic actions. Continue supporting the legacy no-flag Fika defaults with a notice until the CLI and companion app pickers ship. Announce deprecation before removing them.

**Wire behavior.** Keep v1 and the concrete TCP/UDP lists. Emit `app=` immediately after `v=`, including `app=custom` for new manual shares. Preserve the existing `backend=` behavior for legacy/manual invites; `-backend` stays a manual-mode flag, and a named profile takes its primary from the catalog. A recognized profile never adds a port the invite omits. Validate profile IDs against `[a-z0-9][a-z0-9-]{0,31}` and display only validated identifiers. Never interpret executable paths, arbitrary URLs or launch arguments from invites.

| Invite | Result |
| --- | --- |
| Known app and endpoints match | Apply explicit friend overrides, compute the effective primary, and offer the profile action only if that primary is available and the effective endpoints still fit. |
| Custom, unknown ID or valid lists with mismatched shape | Show protocol-labeled local addresses. Skip automatic SPT edits. |
| App-tagged link with missing or unreadable port metadata | Explain what was lost. Request a fresh invite or explicit manual endpoints. Preserve parse evidence so a damaged tagged link cannot silently become a legacy Fika join. |
| Old untagged v1 link or bare address | Preserve existing port fallback, warnings and SPT behavior. An explicit SPT folder opts in; `-spt off` opts out. Older clients can ignore the new app ID and may still try SPT for a TCP link. |

Use one resolved value for confirmation, listener reservation and the final action. Preview the actual host ID, app, warnings and local endpoints; execute the action only after confirmation where required and successful reservation/connection. Test non-default binds, busy sockets, friend-side overrides, damaged links, custom ports and a non-Fika TCP join with an installed SPT launcher. Give a conflicting share's name only when ownership is known. Host-side TCP checks should report the attempted target and error; a successful tunnel ping or TCP connect alone cannot confirm application readiness.

**Browser action.** Build URLs locally from the effective loopback endpoint and a catalog path. Before enabling automatic opening for a browser/platform, verify IPv4 listener reachability, per-share browser state and correct routing after port reuse. Two hostnames resolving to one raw TCP listener do not identify which share an old tab intended. Evaluate a browser entry point that validates the expected HTTP authority, including WebSocket upgrades. Require an old tab to reach its original share or show a disconnected result after switching shares. Until this passes, offer manual connection instructions, explain the shared local endpoint, and make no browser-isolation claim. Check Jellyfin's view of local versus remote users through the host forwarder. Document the actual permissions and supported browser/version with the field result.

## PR 3 · Launch, join and disconnect

Offer **Launch Factorio** after the tunnel is ready. Store the user-selected executable locally. For a verified direct launch, pass the fixed argument `--mp-connect` and the resolved local address as separate arguments. Keep **Copy address** and **Disconnect** available. A failed launch releases this join's ports and offers Retry.

Track the directly launched process handle and a session token. Normal exit, immediate startup failure and crash all cancel that friend's join and reconnect attempts. Manual disconnect leaves the game running. Network loss while the game is running uses normal reconnect behavior. Ignore exit notifications from earlier sessions. For a launcher known to hand off, display **Connected until you disconnect** before launch until the game itself can be tracked. Elapsed time does not establish process ownership.

Test immediate exit, crash, manual disconnect/rejoin, a stale exit notification and a second friend who keeps playing. Test that an immediate crash of the tracked helper frees the local port and stops retries, and that a known launcher route exiting leaves a clearly labeled manual session. On Windows, verify the packaged companion's job and console settings: closing Potato leaves the game running and stops the tunnel. If independent launch is unavailable, offer manual launch. Qualify standalone and Steam builds separately. Dedicated-server lifetime follows the client pilot: bind the host share to the selected local server instance, preserve invitations on exit and verify closing a separate management window leaves the server share running. Browser tab lifetime and arbitrary launcher handoffs remain later work.

## PR 4 · Desktop and CLI contract

Use the same catalog resolver in both programs. Before any host/join startup, issue a side-effect-free capabilities query for CLI build, event schema, and catalog revision. Package matching binaries; report which executable needs updating when incompatible. Provide read-only `apps -json` and `shares -json` for discovery.

With `-events json`, stdout carries newline-delimited versioned events; human logs use stderr. Confirm compatibility again in the live hello. Supply effective share/target/endpoints, host ID, private invite for the Copy button, readiness, connection loss and reconnect events. Emit full guest snapshots on startup and after changes, including suppressed pending notifications. Correlate each input command with an acknowledgement ID and outcome. Emit a stable error code for startup refusals; EOF before ready surfaces a startup failure. Drain output through the last acknowledgement. Keep private invites out of diagnostic logs: in this mode the CLI omits the invite from its stderr banner, because the companion copies every stderr line into its visible log.

**Companion changes** ([PR #10](https://github.com/thevariableK/literate-octo-potato/pull/10) as reviewed at `0848093`). Its host and join screens assume Fika's ports, target and backend throughout, so this milestone reworks both screens.

- **Sessions.** Extend the companion's existing per-start counter to cover every running host and join. Allocate a fresh token before launching each CLI process. Use the token for its UI row, Stop action and log scope. Capture it when wiring the child's event stream and exit callback, and match command acknowledgements by token and command ID. A share name or host ID can group successive runs in the UI. When the friend rejoins the same host, queued callbacks from the previous run can finish only that run. Keep the handle returned at launch for process lifetime tracking. Windows guarantees PID uniqueness only during the process lifetime. [Existing runner lifecycle](https://github.com/thevariableK/literate-octo-potato/blob/084809341a3a2363867630c68a7258c5c3c70caa/cmd/potato-ui/service.go) · [Microsoft process handles and identifiers](https://learn.microsoft.com/en-us/windows/win32/procthread/process-handles-and-identifiers)
- **Shares and refusals.** List saved shares from `shares -json` and offer restart, remove and adopt. Give every startup refusal code its own response: for a share that is already running, show the session that holds it, or say it is running outside the companion; for an adopted identity, offer to start the named share; for a different app, offer a separate share; for a malformed or newer record, show the file and change nothing. Show the CLI's own message for a code the companion doesn't know. For a `needs-keep-guests` refusal, the CLI supplies the share identity, recorded and requested targets and protocol/port pairs, requested access mode and saved approvals. Mark a missing upgrade baseline as unknown. Render these details from the refusal so the host can see exactly which service would become reachable. In approval mode, show the friends who retain access. In open mode, say “Anyone with the existing invite can connect to the new destination unless you have blocked them.” This applies even with zero saved approvals because open-mode admissions are transient. Offer **Keep access and start**, **Create a separate share**, and **Cancel**. Bind confirmation to the displayed share, service change and audience; recheck under the share lock on retry and prompt again if any changed. To make that check possible, the refusal carries a digest of those details, the companion returns it as `-keep-guests=<digest>`, and the CLI recomputes it under the lock and issues a fresh refusal on a mismatch. The bare `-keep-guests` stays for a host typing the command after reading the refusal in a terminal. Cancel leaves the record and guest list untouched. [Admission and persistence rules](../../internal/access/access.go)
- **One invite preview.** `potato link`, `potato join` and the companion all present an invite. Produce the preview (validated app ID, host ID, effective endpoints, warnings, damaged-link handling) in one function beside the resolver, and render it in all three.
- **One link registration.** The CLI and the companion each carry their own `potato://` registry code and don't recognize each other's entry. Share one package that checks ownership before removal and deletes recursively.
- **Host commands.** Allow, deny and kick buttons send structured commands with acknowledgement IDs. Keep the free-text console box as an advanced control whose lines get the same IDs and acknowledgements.
- **Settings.** The companion's settings save writes only the theme and would erase any field added later. The companion owns `settings.json` and preserves unknown fields; the CLI owns app configuration such as the game executable, in its own file.
- **Order.** #10's process-lifetime, registry and invite-field fixes don't depend on the event stream and can land first. Its log-parsing fixes are replaced by events and can be skipped.

Keep the companion's process-runner seam and use recorded event streams as fixtures. Keep single-instance link handoff, which only fills in the Join screen.

Exercise two regressions through the companion controller:

1. Disconnect session A, immediately join the same host as session B, then deliver A's delayed error, acknowledgement and exit. Also invoke A's stale Stop control. B stays connected, with its own log and pending commands. Repeat with a restarted host share.
2. Change an open share's target while it has zero saved approvals and one blocked friend. Verify the prompt names both destinations and explains access for invite holders. Cancel and verify the stored files are unchanged. On confirmation, verify a fresh, unblocked client with the existing invite can join and the blocked friend stays blocked. Change the requested destination between preview and retry and verify a fresh prompt is required.

Test old, missing and incompatible development binaries before any share files change; refusal immediately after hello; approval persistence failure; final acknowledgement just before exit; and snapshot recovery after suppressed notifications. Test two shares hosted at once with a pending friend on each, an audience prompt that is declined, a theme change that preserves other settings, and that the invite never appears in the visible log. The two-machine acceptance test runs app selection, saved-share restart, invite preview, approval, the correct join action, disconnect and retry. Include an untagged Fika invite and a machine with SPT installed that joins Jellyfin.

## Release evidence and follow-ups

Record Potato and application builds, client platform, custom settings, network path, the actual user task completed, and any limitation. Promote only tested combinations. Run concurrent-host and lock checks before PR 1, browser routing and Jellyfin permissions before automatic browser opening, and Factorio map transfer and launch-route checks before promising one-click game support. Local port remapping, host-wide names or blocks, and discovery or migrating-host transports are separate work. Existing legacy keys and approvals stay usable through the documented upgrade and explicit adoption paths.

**Companion features for later.** None is needed for the milestones above.

- **Notifications for pending friends**, as a Windows toast or tray badge. Requests are visible only inside the window today.
- **Minimize to tray** while shares keep running.
- **A friends view per share:** named, allowed and blocked friends with kick, built from the guest snapshots.
- **Connection quality:** direct or relay path, traffic and UDP drop counters. The CLI already logs these; they would become optional events.
- **Field-test export:** save a session's log with invites redacted, for the compatibility records.
- **Remove potato's servers from the SPT launcher**, as a button over the existing `potato launcher remove`.
- **A companion for other platforms.** The current build is Windows-only.

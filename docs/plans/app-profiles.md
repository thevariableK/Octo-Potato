# Plan: app profiles, per-share guest lists and app-linked sessions

_Status: revised proposal (rev 3). It's based on "Supporting more games and applications" in [project-review.md](../project-review.md#supporting-more-games-and-applications), and revised after the reviews on PR #13. [Changes since rev 2](#changes-since-rev-2) and [since rev 1](#changes-since-rev-1) are listed at the end._

## Why

potato's tunnel already works for any TCP/UDP service. The rest of the tool still assumes Fika in three places:

- **Host defaults.** `potato host` with no flags shares Fika's ports, TCP 6969 and UDP 25565 (`defaultTCP` / `defaultUDP` in `cmd/potato/main.go`). Passing only `-tcp 8080` *still* shares UDP 25565, because the omitted protocol keeps its Fika default.
- **Launcher setup.** Every join that forwards TCP may try SPT launcher setup (`setupLauncher`), even when the share isn't Fika.
- **Generic instructions.** The friend is told "point the game at `127.0.0.1:<port>`", with nothing specific to the app.

Separately, approvals belong to the single host identity (`host-key.json` plus `friends.json` from `access.DefaultPath`). A friend approved for a game is therefore also approved for anything the same person shares later. **That is a security problem, independent of profiles.**

## Goals

1. **The host picks once** what they're sharing, by name for known apps or by ports for anything else, in the CLI and in the desktop companion.
2. **The friend opens the invite**, sees the app and the host ID, presses Join, and gets **one action in the app's own terms**.
3. **Each guest list belongs to exactly one share, and each share to exactly one service.** Approving a friend for one never admits them to another.
4. **One tunnel implementation and one profile resolver**, shared by the CLI and the companion (PR #10).
5. **Nothing that works today breaks** without notice: existing invites, existing key files, and older potatos reading new invites.
6. **App-linked sessions**, for one directly launched game, are a deliverable of this plan rather than an open-ended "later".

## Non-goals

- **Mapping a local port to a different remote port.** The local port still equals the host's port.
- **Apps a profile alone can't fix:** LAN-discovery-only games, migrating hosts, and negotiated endpoints such as Minecraft Bedrock's UDP gameplay. These are tracked as transport work.
- **Checking that the server is up for UDP apps.** We only report what a documented probe or a real client can confirm.
- **Launcher handoff, attaching to an already-running game, and browser sessions with auto-disconnect.** These come after phase 3 (see [Later](#later)).

## Decisions

Settled in review:

| # | Question | Decision |
|---|---|---|
| D1 | When does `potato host` with no app or ports stop defaulting to Fika? | **Only after the app-selection flow ships** in both the CLI (`-app`) and the companion. Until then it keeps working, with a notice. |
| D2 | Does `-app fika` adopt the legacy key automatically? | **No. Adoption is always explicit** (`potato share adopt`). |
| D3 | Per-share client keys for friends? | **No. Friends keep one client ID** for now. |
| D4 | How does the companion consume profiles? | **It imports `internal/apps`** for the catalog rules, and asks the running CLI for its effective share and endpoints through structured events (PR 4). It checks that the CLI is the same version. |
| D5 | Where do profile contributions live? | **In this repo**, as reviewed catalog files. |
| D6 | Can a share switch to a different app? | **No. A different app means a new share.** `-reset-guests` from rev 2 is dropped; `potato share remove` frees a name. |
| D7 | Is the `-events json` stream versioned? | **Yes, from the start**, and it opens with a hello event. |

## Design

### 1. Shares, each bound to one service (PR 1, adoption in PR 1b)

A **share** is a named, saved hosting setup: host key, friends file (approvals **and** blocks), and a `share.json` that records what it shares. Restarting the same share keeps its invite and guest list. A different share starts with an empty guest list.

**Layout** (under the potato config folder):

```
potato/
  host-key.json, .bak, friends.json     # legacy files (today's layout)
  share.json, host.lock                 # new: the legacy files' record and lock
  shares/<name>/host-key.json, .bak, friends.json, share.json, host.lock
```

**Names:**
- Allowed: `[a-z0-9][a-z0-9_-]{0,31}`.
- Uppercase is **rejected, not lowercased**: `-share Friends` fails with "share names are lowercase; did you mean `friends`?".
- Rejected: Windows reserved device names (`con`, `prn`, `aux`, `nul`, `com1`–`com9`, `lpt1`–`lpt9`), and anything with a dot, path separator or `..`.
- It's validated before any file is touched.

**Selecting a share:**
- `potato host -share <name>` picks the share.
- **With no `-share` and no `-app`, the legacy files are used**, exactly as today. This includes manual mode (`potato host -tcp 7777 -udp 7777`), so existing manual hosts keep their invite and approvals.
- After PR 2, `-app <id>` with no `-share` uses `shares/<id>/` for a **named** app. `-app custom` with no `-share` is the same as manual mode: the legacy files.
- **`-share` and `-app` can't be combined with `-key-file` or `-friends`.** Raw paths remain the scripted mode with today's behaviour, where the host manages the files and therefore the guest list. Otherwise two shares could point at one friends file.

**What `share.json` records:** the **app** and the **ports last shared**. In PR 1 the app is always `custom`, meaning "no named app". The legacy files get the same record, written on their first start after the upgrade.

**The service rule.** A share's service is its app, or its ports when the app is `custom`. On each start potato compares the request with the record:

| Recorded | Requested | Result |
|---|---|---|
| Named app | Same app, different ports | Allowed. Guests kept. The host is told that invites sent earlier list the old ports. |
| Named app | A different app, or manual ports | **Refused.** Use another `-share`. |
| `custom` | Ports all within the recorded set | Allowed. Guests kept. |
| `custom` | A port the record doesn't list | **Refused if the share has approved friends**, with their count. The host chooses another `-share`, or passes `-keep-guests` to confirm the same friends should reach the new port. With no approved friends it's allowed. |
| `custom` | A named app (PR 2) | Allowed once, binding the share to that app, if the app's ports pass the row above. This lets shares made before PR 2 become `-app fika`. |
| No record yet | Anything | Allowed, and recorded. Covers the first start after the upgrade. |

- The rule applies to the legacy files too. `potato host` on Fika's defaults followed by `potato host -tcp 8080` is refused when friends are approved, until `-keep-guests` or a named share is used. **This is a behaviour change**, called out in the release notes.
- A refusal touches no files.

**One process per share.** Nothing locks the key or friends files today, so two `potato host` runs on one identity each rewrite `friends.json` from memory and erase each other's approvals. Shares make several hosts at once the normal case.
- `potato host` takes an OS-level lock on `host.lock` (`LockFileEx` / `flock`) for the life of the process. It's released by the OS on a crash, so there is no stale-lock timeout.
- A second start of a running share is refused: "share `<name>` is already running". Different shares run side by side.
- `potato share adopt` and `potato share remove` take the same lock, so a running host can't write old approvals back.

**`potato shares`** lists saved shares: name, app, ports, host ID, number of approved friends, and whether it's running. It only reads: it doesn't call `loadOrCreateKeys`, which repairs backups and removes staging files.

**`potato share remove <name>`** deletes a share's directory after the host types the name to confirm. It's refused while the share is running. Its invites stop working.

**Pending approvals** stay runtime-only, as today. They aren't adopted or carried across restarts; friends retry automatically.

**Also in PR 1:** each share gets the existing key protocol (staging, backup, `-restore`, `-new`) unchanged, on its own directory.

**Tests:**
- a friend approved in share A is refused by share B;
- restarting a share keeps its invite and guests;
- every row of the service rule, including: after a friend is approved for custom TCP 8096, starting the share on TCP 22 is refused, and starts only with `-keep-guests`;
- the legacy layout is untouched without `-share`, apart from the new record and lock;
- name validation, including uppercase;
- `-share` with `-key-file` or `-friends` is refused;
- a second start of a running share is refused, and a different share starts;
- `potato shares` changes no file, including beside a half-finished key rotation.

#### `potato share adopt <name>` (PR 1b)

It turns the default legacy files into a named share, keeping the identity, invite, approvals and blocks. It's a separate PR: it's the riskiest crash-safety code and nothing else depends on it.

- **What's adopted:** the identity, the friends file, and the legacy `share.json` record if there is one. The app isn't guessed: the legacy key file records no ports (`hostKeys` holds only node, PSK and region). Without a record, the share's first start records its ports. After PR 2, `-app <id>` on the adopt command binds the share at once.
- **Scope:** the default legacy files only. A key at a custom `-key-file` path stays in scripted mode.

**Steps:**
1. Take the legacy lock. Refuse if `shares/<name>/` exists.
2. **Load the legacy identity through the key protocol** (`loadOrCreateKeys`, load mode, never creating one). This finishes or discards an interrupted rotation first, and stops with today's `-restore` / `-new` message if the primary is missing. Bytes are never copied from a `.bak` or `.new` file.
3. Write the **intent file** `host-key.json.adopting`, naming the target share.
4. Build `shares/.adopting-<name>/`: write the key with `commitKeys`, copy `friends.json`, write `share.json`.
5. Rename `shares/.adopting-<name>/` to `shares/<name>/`. **This is the commit point.** If the rename fails because another program has a new file open (antivirus), retry briefly, then fail with the legacy files still authoritative.
6. Rename the intent file to `host-key.json.adopted`.
7. Remove the legacy key, its `.bak`, any staging file, the friends file and the legacy record.

**Recovery**, run by `potato share adopt` and by any `potato host` start on the legacy files. Every case is decided by the intent file and whether the target exists:

| On disk | Meaning | Action |
|---|---|---|
| `.adopting`, no target share | Crashed before the commit | Roll back: delete the staging directory and the intent file. The legacy files stay in charge. |
| `.adopting`, target share exists | Crashed after the commit | Finish steps 6–7. |
| `.adopted` | Adopted | Finish step 7 if legacy files remain. Plain `potato host` is refused: "your host identity moved to share `<name>`; use `-share <name>`". |
| Target share exists, no intent file | The name is taken by an unrelated share | `adopt` is refused. No files touched. |

- The `.adopted` check applies to the default key path however it's reached, including `-key-file <default path>`.
- **Going back:** `potato host -new` without `-share` creates a fresh legacy identity and removes the marker.
- **Invariant, tested by injecting a crash after each step:** after recovery, exactly one place owns the original identity, invite, approvals and blocks. Either the legacy files (before the commit) or the share (after it). Never both, never neither.
- **More tests:** adoption with a staging file present; adoption when the primary is missing and a backup exists (refused with the `-restore` / `-new` message); plain `potato host` after adoption is refused with the share's name; `-new` clears the marker.

### 2. App profiles and invite outcomes (PR 2)

**Catalog** (D5): one JSON file per app in `internal/apps/catalog/`, embedded with `go:embed`. The schema:

```json
{
  "id": "factorio",
  "name": "Factorio",
  "edition": "PC (Steam/standalone), dedicated or hosted game",
  "endpoints": [{ "name": "game", "proto": "udp", "port": 34197 }],
  "primary": "game",
  "action": { "type": "copy-address" },
  "instructions": "In Multiplayer, choose Connect to address and paste it.",
  "docs": "https://wiki.factorio.com/Multiplayer",
  "status": "candidate"
}
```

- **IDs** match `[a-z0-9][a-z0-9-]{0,31}`.
- **Action types**, a fixed set resolved locally (never code or URLs from the invite):
  - `copy-address`;
  - `open-url` (a loopback URL built from the catalog's path; see [the join action](#the-join-action));
  - `spt-launcher`.
- **`status`:** `candidate` until a cross-network field test passes, then `tested` with the record linked.
- **Initial entries:** `jellyfin` (TCP 8096, open in the browser), `factorio` (UDP 34197, copy the address), `fika` (TCP 6969 primary, UDP 25565, SPT launcher plus the host's Force IP step), and `custom` (manual ports, copy the address).

**Resolver** (`internal/apps`): turns an app ID plus host overrides into the concrete endpoints.
- The **omitted protocol resolves to empty**, for profiles and for manual mode alike.
- **Overrides are positional.** `-tcp` replaces the profile's TCP endpoints in catalog order, and `-udp` its UDP endpoints. An override must give exactly as many ports as the profile has endpoints of that protocol. `-app jellyfin -tcp 9000` moves Jellyfin's one TCP endpoint; `-app jellyfin -tcp 9000,9001` is an error that points to manual mode.

**Host:**
- `potato host -app <id> [-tcp …] [-udp …]`: flags override the profile's ports.
- **Manual mode:** `-tcp`/`-udp` without `-app` means `-app custom`, and the omitted protocol shares **nothing**. `-tcp 8080` alone no longer also shares UDP 25565. This is a behaviour change, called out in the release notes and logged when it applies.
- **The legacy default** (D1): with no `-app`, `-tcp` or `-udp`, potato keeps sharing Fika's ports on the legacy files, and logs "assuming the Fika defaults; choose an app with `-app` (see `potato apps`)". It's removed only once the companion's app picker ships (PR 4).
- **A check for TCP profiles:** at start, potato tries each shared TCP port on the target and warns "nothing is listening on 127.0.0.1:8096 yet; start Jellyfin". It's a warning only, and reaches the person who can fix it before a friend joins. UDP isn't probed.
- **`potato apps`** lists the catalog.

**Invite:** it stays `v=1` with the concrete ports, plus `app=<id>`.
- **New shares always send `app=`**, including `app=custom` for manual shares.
- `app=` goes **right after `v=`**: `potato://join/tc…?v=1&app=factorio&tcp=&udp=34197`. The last field stays a port list, which the parser already cleans of trailing chat punctuation.
- A profile never adds ports the invite doesn't list.

**`app=` is untrusted text.** A web page can start `potato link`, and the value is shown in the confirmation prompt.
- On parse, trailing characters outside the ID charset are trimmed. What's left must match the ID pattern.
- A value that doesn't match is treated as unknown and **never printed**. Only IDs that pass the pattern are echoed.

**Fitting the invite's ports to the profile.** The friend's potato maps the invite's TCP and UDP lists onto the profile's endpoints positionally, the same way overrides work. If the counts per protocol don't match the profile, the invite is handled as `custom`.

**What the friend's potato does with each kind of invite:**

| Invite | Shown to the friend | Action when ready | SPT launcher setup |
|---|---|---|---|
| `app=<known id>`, ports fit | App name; "not yet field-tested" note if `candidate` | The profile's action | Only for `app=fika` |
| `app=<known id>`, ports don't fit | App name, "with custom ports" | Copy the address | **Never** |
| `app=custom` | "Custom app" with its ports | Copy the address | **Never** |
| `app=<unknown id>` | "An app this potato doesn't know (`<id>`); update potato for a better experience" | Copy the address | **Never** |
| `app=` that isn't a valid ID | "An app this potato doesn't know" | Copy the address | **Never** |
| Legacy v1 link without `app=` | Ports only, as today | Copy the address | **As today**, if an SPT folder is found or `-spt` is given |
| Bare `tc…` address (no ports) | Default ports, as today | Copy the address | **As today** |

- `-spt <folder>` still forces launcher setup for any invite, and `-spt off` disables it.
- **Older potatos** ignore `app=`, so they may still try SPT setup for a TCP invite. That's documented, with the advice to update.

#### The join action

It runs after the tunnel is ready.
- **`copy-address`:** prints the address and the instructions, and copies it on Windows.
- **`open-url`:**
  - from a clicked link (`potato link`), it opens the browser **only after the friend has confirmed Join**;
  - it opens only the loopback URL the local catalog builds, never anything from the invite. The URL is assembled with `url.URL`, not string concatenation, and catalog paths must start with a single `/`;
  - the confirmation prompt says beforehand that it will open "Jellyfin in your browser, **as a page served by this host**";
  - `potato join` prints the URL, and `-open-app` opens it.
  - **Browser state:** cookies aren't isolated by port, so a page at `http://127.0.0.1:<port>` shares cookies with everything else the friend uses on `127.0.0.1`, and two hosts sharing the same app share saved logins. See [open question 1](#remaining-open-questions) for a per-host address.
- **`spt-launcher`:** today's launcher setup.

**Failure messages** name the step and the person who can fix it:
- a busy local port: already reported before the tunnel starts (PR #8);
- a silent host: "offline or approval pending";
- a tunnel that's up but an app that doesn't answer (TCP apps only): the host's start-the-server instructions.

**Tests:**
- Resolver: the omitted protocol is empty for profiles and manual mode; positional overrides; a wrong override count is an error.
- Every row of the invite table above.
- `app=` parsing: trailing `.` and `)` are trimmed; a value with a newline or an escape character is never printed by `link`; `app=` sits before the port lists in every formatted invite.
- Joining a non-Fika TCP share on a machine with SPT installed leaves `LauncherSettings.json` byte-identical.
- Catalog schema validation for every entry: unique IDs matching the pattern, a known action type, the primary in the endpoints, well-formed URL paths.
- `link` shows the app and the browser note.
- The manual-mode change is logged. The TCP check warns for a closed port and stays quiet for an open one.
- A `custom` share from PR 1 binds to `-app fika` when its ports match.

### 3. App-linked sessions: one directly launched Factorio (PR 3)

**Scope:** the friend's side, one game, **launched directly by potato**.
- The friend configures the game's executable once: `potato apps set-exe factorio <path>`. It's stored in the friend's config folder and never carried in an invite.
- After the tunnel is ready, `potato join -launch` (and the companion's **Launch Factorio**) starts that executable. A clicked link never launches it without the friend's confirmation.
- **Copy address** stays available for people who start the game themselves.

**Lifetime rules:**
- The game exits normally or crashes: **only that friend's join ends**. Reconnect attempts are cancelled and the listeners released. The host and other friends keep playing.
- **The process exits within a few seconds of launch:** it's treated as a handoff to another process (Steam builds often relaunch through Steam). The tunnel stays up, the link is dropped, and potato says "connected until you disconnect".
- Manual **Disconnect** ends the tunnel and **leaves the game running**.
- The network drops while the game is open: the existing reconnect behaviour applies, and the session stays linked to the game.
- Launching fails: the reserved ports are released, with an option to **Retry**.

**Mechanism:**
- One cancellation path is shared by game exit and manual disconnect.
- Each launch gets a **session token**. An exit notification carries the token of the session that launched the process, and only cancels that session. **A late exit signal from an old process can't end a newer join.**
- On Windows the game is started in its own process group and outside any job object that kills children, so it survives potato's console window closing and a companion crash.

**Tests**, using a small helper program that exits normally, crashes, exits at once, or stays running, so they don't wait for field tests:
- normal exit ends the join;
- a crash ends the join;
- an exit within the handoff window keeps the tunnel and drops the link;
- manual disconnect leaves the helper running;
- disconnect then immediate rejoin, followed by the *old* helper exiting, leaves the new join intact;
- a network loss while the helper runs reconnects and keeps the link;
- on Windows, closing potato's console leaves the helper running.

**Then:** verify with the real Factorio launch on Windows. **Check first whether the Steam build relaunches through Steam** when its executable is started directly; if it does, the Steam case is "connected until you disconnect" until launcher handoff ships. **Dedicated-server lifetime on the host** ("share while this server is running") is a separate host-side case, scheduled after this ships.

### 4. Desktop companion milestone (PR 4, with PR #10)

The companion is the "app selection flow" D1 waits for.

- **Profiles:** it imports `internal/apps` (D4).
- **Live state:** it reads the running CLI's state through **structured events**, a new `-events json` flag on `potato host` and `potato join`. This replaces scraping log text, which #10's reviews found fragile.

**The event stream:**
- **One JSON object per line on stdout, and nothing else on stdout.** The banner, console replies and logs go to stderr when `-events json` is set.
- **Every event carries `"v":1`** (D7).
- **It opens with a hello event:** schema version, potato version and the catalog's app IDs. The companion can fall back to a `potato.exe` on `PATH`, which may be older than itself. If the versions differ, it refuses to start the share and says which file to update, rather than showing a profile the CLI would resolve differently.
- **State events:** share and app, effective endpoints, host ID, ready, lost and reconnected.
- **Friends are sent as a full list**, at start and after every change, and again whenever the CLI suppressed announcements. Pending requests are announced at most five per minute (`internal/access`), so single "pending" events alone would miss people.
- **Every stdin command gets an acknowledgement event**, including failures: an approval that couldn't be saved, an unknown or ambiguous ID. The companion keeps a friend's Allow/Deny row until the acknowledgement arrives. This fixes the "approval vanished before the CLI confirmed it" finding on #10.

**End-to-end check:**
1. On the host machine: pick Factorio in the companion, start the share, restart it, and confirm the same invite and guest list.
2. On a friend's machine: open the invite and preview the host ID, app and ports.
3. Join, approve on the host, and get **Copy address** (or **Launch Factorio** with PR 3).
4. Repeat with Jellyfin (**Open Jellyfin**) and with a legacy Fika invite (**Add to SPT Launcher**).
5. Start the companion beside an older `potato.exe` and confirm the version message.

**Then** the legacy no-flag Fika default can start printing a removal date (D1).

### Later

- Launcher handoff, and attaching to an already-running game.
- Host-side dedicated-server lifetime.
- Browser-session auto-disconnect, which needs a dedicated viewing window.
- Local-to-remote port mapping.
- Transport work for LAN discovery and negotiated endpoints.
- Telling a joined friend the host's current ports over the tunnel, so an old invite can't leave them forwarding stale ports.

## Delivery

| Step | Scope | Done when |
|---|---|---|
| PR 1 | Shares, name rules, the service rule and `-keep-guests`, the per-share lock, `potato shares`, `potato share remove` | Tests in §1 pass; legacy behaviour unchanged without `-share`, apart from the service rule |
| PR 1b | Resumable `potato share adopt` | The crash-point tests pass |
| PR 2 | Catalog and resolver, `-app`, manual mode without leftover defaults, `app=` on every new invite, the invite outcome table, join actions, the TCP check, `potato apps` | Tests in §2 pass; README "Which games work" generated from or checked against the catalog |
| PR 3 | Directly launched Factorio session, session-token cancellation, the handoff rule | Helper-process tests in §3 pass; the real Factorio launch is verified on Windows |
| PR 4 | Companion uses `internal/apps` and `-events json`; end-to-end check | The §4 check passes on two machines |
| Field tests | Jellyfin (playback and seeking, with a custom host port), Factorio (load, play, rejoin, UDP size counters during map transfer), Fika (existing checklist), and a non-Fika TCP share on a PC with SPT installed | Results in the compatibility table; profiles promoted to `tested` |

| Docs | An upgrade note for existing hosts (what changes, when to adopt, what `-keep-guests` means); what a field-test record must contain for a profile to move from `candidate` to `tested` | Shipped with PR 1 and PR 2 respectively |

PRs 1, 1b and 2 don't depend on #10. PR 1b and PR 2 each need only PR 1. PR 4 follows #10's review fixes.

## To verify before PR 2

The plan assumes these facts. Each is a short check, and a "no" changes the design, so they come before the code that depends on them.

| Check | Why it matters | If it fails |
|---|---|---|
| **Does Factorio's Steam build relaunch through Steam** when its executable is started directly? | PR 3 needs a process whose exit means "the game closed". | Steam users only get "connected until you disconnect". Pick a different pilot game for PR 3, or move launcher handoff forward. |
| **Does Jellyfin's web client play and seek through the tunnel** at `127.0.0.1:8096`, and under a `*.localhost` name? | It's the only `open-url` profile, and the test for open question 1. | Jellyfin stays `copy-address` or leaves the first catalog. |
| **Do Chrome, Edge, Firefox and Safari resolve `*.localhost` to loopback** when the listener is on `127.0.0.1` only? | Open question 1. | Keep `127.0.0.1`. |
| **Can two `potato host` processes with different identities run at once** on one machine and one relay? | Shares make this the normal case; potato has only ever run one tunnel server per machine. | A blocker for hosting two shares together. It would need fixing in the tunnel layer before PR 1 is useful. |
| **Does a Factorio map transfer fit the tunnel's UDP size limit?** Check the host's oversize-drop counter while a friend joins a large save. | A failure removes Factorio from the catalog. It's also in the field tests, but is cheap to learn now. | Choose another UDP profile for the first catalog and for PR 3. |
| **Does the share lock hold on a synced or network config folder** (OneDrive-redirected `AppData`, a network home)? | The per-share lock is what protects `friends.json`. | Fall back to refusing to start when the lock can't be taken, with a message naming the folder. |

## Remaining open questions

1. **A per-host address for `open-url`.** Opening `http://<app>-<hostid>.localhost:<port>/` instead of `http://127.0.0.1:<port>/` would give each host its own cookie and storage scope. Browsers resolve `*.localhost` to loopback without DNS. Proposal: adopt it if a check passes on Chrome, Edge, Firefox and Safari, and Jellyfin's web client works under that host name; otherwise keep `127.0.0.1` with the confirmation wording above.
2. **Should scripted mode get the service rule?** A key at a custom `-key-file` path has no record and no guard. Proposal: no. Those hosts manage their own files, and the README says so.
3. **Which ports does a restart use?** After `-share media -app jellyfin -tcp 9000`, a later `-share media` with no port flags could use the recorded 9000 or the catalog's 8096. The same arises if a catalog entry's default port changes in a later release. Proposal: **the record wins**, since the invite already sent lists those ports. `potato host` logs "using TCP 9000 from last time", and `-tcp 8096` moves it back. It follows that `-share <name>` alone restarts a saved share without repeating `-app`.
4. **Machine-readable output outside a running host.** The companion must list shares and apps, and show why a start was refused (the service rule, the lock, the adoption marker). Proposal: `potato shares -json` and `potato apps -json`; and under `-events json`, a refusal is one error event with a stable code (`share-running`, `needs-keep-guests`, `app-mismatch`, `adopted`) before a non-zero exit.
5. **Two joins that need the same local port.** A friend with invites from two hosts' Jellyfin can't join both, because the local port equals the host's. Profiles make this collision far more likely than it is today. Proposal: keep port mapping out of this plan, make the busy-port message name the other potato join that holds the port, and move local-to-remote port mapping to the top of [Later](#later).
6. **Host-wide names and blocks.** Guest lists are per share, so a friend kicked from one share can still ask to join another, and the host names the same person again in every share. Proposal: not in this plan. If it's added later, share **names and blocks** across shares but never approvals.
7. **`-open` and the service rule.** The rule counts approved friends, but an open share admits anyone with the invite. Proposal: the rule ignores `-open`. It protects saved approvals; open mode's protection is the invite itself, as today. The start banner already says anyone with the invite gets in.
8. **The handoff window in PR 3.** A game that crashes on startup looks the same as a launcher handing off. Proposal: 10 seconds, and potato says which it assumed: "Factorio closed right after starting. If it handed off to a launcher, you're still connected; otherwise press Disconnect."

## Changes since rev 2

From the third review on #13:

- **Manual mode stays on the legacy files**, and the §1/§2 contradiction about where `-tcp 7777` lives is resolved. [item 1]
- **The service rule:** a `custom` share, and the legacy files, record their ports. Sharing a new port with approved friends needs `-keep-guests`. [item 1]
- **`-share` and `-app` can't be combined with `-key-file` or `-friends`.** [item 2]
- **Adoption** no longer guesses the app, loads the identity through the key protocol, writes an intent file first, has a recovery table, and has a way back. It moved to PR 1b. [item 3, smaller points]
- **A per-share lock**, and `potato shares` shows what's running. [item 4]
- **`app=` is treated as untrusted:** an ID charset, never echoed when invalid, and placed before the port lists. [item 5]
- **Positional port mapping** between invites, overrides and profile endpoints, with a "ports don't fit" row. [item 6]
- **A `custom` share can be bound once to a named app**, so shares made before PR 2 aren't stuck. [item 7]
- **`-reset-guests` is dropped** (D6), and `potato share remove` added. This closes rev 2's first open question. [item 8]
- **The event stream** is versioned (D7), opens with a hello and a version check, owns stdout, sends friends as a full list, and acknowledges commands. This closes rev 2's second open question. [item 9]
- **The handoff rule** for a game that exits at once, and process isolation on Windows. [item 10]
- **`open-url`:** the confirmation says the page is served by the host, and a per-host address is an open question. [item 11]
- **Smaller:** a host-side TCP check, a read-only `potato shares`, uppercase share names rejected.

Added after rev 3 was posted:

- **[To verify before PR 2](#to-verify-before-pr-2):** six checks the design depends on.
- **Open questions 3–8**, each with a proposal.
- **A docs row** in the delivery table.

## Changes since rev 1

- **Shares are bound to one app:** switching apps needs a new share or `-reset-guests`. [Review on #13, item 1] _(Rev 3 drops `-reset-guests`.)_
- **Adoption** is an explicit `potato share adopt`, copies and then commits, resumes after interruption, and leaves a marker so plain `potato host` can't mint a new identity afterwards. [#13 items 2 and D2; Devin: move or copy]
- **App-linked sessions** have a concrete deliverable: one directly launched Factorio, with session tokens and helper-process tests. [#13 item 3]
- **A desktop milestone** (PR 4) with an end-to-end check and structured CLI events. [#13 item 4; #10 reviews]
- **The invite outcome table:** every new share sends `app=` (including `custom`), and unknown or custom apps never touch SPT. [#13 item 5]
- **Share name rules.** [Devin]
- **Manual mode no longer leaves Fika's UDP default behind.** [Devin]
- **The browser opens only after a confirmed Join**, from a locally built loopback URL. [Devin]
- **Decisions D1–D5 recorded.**

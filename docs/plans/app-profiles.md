# Plan: app profiles, per-share guest lists and app-linked sessions

_Status: revised proposal (rev 2). It's based on "Supporting more games and applications" in [project-review.md](../project-review.md#supporting-more-games-and-applications), and revised after the reviews on PR #13. [Changes since rev 1](#changes-since-rev-1) are listed at the end._

## Why

potato's tunnel already works for any TCP/UDP service. The rest of the tool still assumes Fika in three places:

- **Host defaults.** `potato host` with no flags shares Fika's ports, TCP 6969 and UDP 25565 (`defaultTCP` / `defaultUDP` in `cmd/potato/main.go`). Passing only `-tcp 8080` *still* shares UDP 25565, because the omitted protocol keeps its Fika default.
- **Launcher setup.** Every join that forwards TCP may try SPT launcher setup (`setupLauncher`), even when the share isn't Fika.
- **Generic instructions.** The friend is told "point the game at `127.0.0.1:<port>`", with nothing specific to the app.

Separately, approvals belong to the single host identity (`host-key.json` plus `friends.json` from `access.DefaultPath`). A friend approved for a game is therefore also approved for anything the same person shares later. **That is a security problem, independent of profiles.**

## Goals

1. **The host picks once** what they're sharing, by name for known apps or by ports for anything else, in the CLI and in the desktop companion.
2. **The friend opens the invite**, sees the app and the host ID, presses Join, and gets **one action in the app's own terms**.
3. **Each guest list belongs to exactly one share, and each share to exactly one app.** Approving a friend for one never admits them to another.
4. **One tunnel implementation and one profile resolver**, shared by the CLI and the companion (PR #10).
5. **Nothing that works today breaks** without notice: existing invites, existing key files, and older potatos reading new invites.
6. **App-linked sessions**, for one directly launched game, are a deliverable of this plan rather than an open-ended "later".

## Non-goals

- **Mapping a local port to a different remote port.** The local port still equals the host's port.
- **Apps a profile alone can't fix:** LAN-discovery-only games, migrating hosts, and negotiated endpoints such as Minecraft Bedrock's UDP gameplay. These are tracked as transport work.
- **Checking that the server is up for UDP apps.** We only report what a documented probe or a real client can confirm.
- **Launcher handoff, attaching to an already-running game, and browser sessions with auto-disconnect.** These come after phase 3 (see [Later](#later)).

## Decisions

From the open questions in rev 1, settled in review:

| # | Question | Decision |
|---|---|---|
| D1 | When does `potato host` with no app or ports stop defaulting to Fika? | **Only after the app-selection flow ships** in both the CLI (`-app`) and the companion. Until then it keeps working, with a notice. |
| D2 | Does `-app fika` adopt the legacy key automatically? | **No. Adoption is always explicit** (`potato share adopt`). |
| D3 | Per-share client keys for friends? | **No. Friends keep one client ID** for now. |
| D4 | How does the companion consume profiles? | **It imports `internal/apps`** for the catalog rules, and asks the running CLI for its effective share and endpoints through structured events (PR 4). |
| D5 | Where do profile contributions live? | **In this repo**, as reviewed catalog files. |

## Design

### 1. Shares, each bound to one app (PR 1)

A **share** is a named, saved hosting setup: host key, friends file (approvals **and** blocks), and a `share.json` that records the **app** it was created for (`custom` until PR 2) and its last ports. Restarting the same share keeps its invite and guest list. A different share starts with an empty guest list.

**Layout** (under the potato config folder):

```
potato/
  host-key.json, .bak, friends.json     # legacy files (today's layout)
  shares/<name>/host-key.json, .bak, friends.json, share.json
```

**Names:**
- Allowed: `[a-z0-9][a-z0-9_-]{0,31}` (lowercase ASCII, so comparisons are case-insensitive everywhere).
- Rejected: Windows reserved device names (`con`, `prn`, `aux`, `nul`, `com1`–`com9`, `lpt1`–`lpt9`), and anything with a dot, path separator or `..`.
- It's validated before any file is touched.

**Selecting a share:**
- `potato host -share <name>` picks the share. `-key-file` and `-friends` still override the paths for scripted setups.
- With no `-share` and no `-app`, the **legacy files** are used exactly as today, so existing invites and approvals keep working.
- After PR 2, `-app <id>` with no `-share` uses `shares/<id>/`.

**A share belongs to one app:**
- **Same app, new ports:** if `share.json` names an app and the host starts that share with the same app but different ports, the ports are updated and the guest list kept.
- **Different app:** starting the share with a different app is **refused** with a choice:
  - **New share:** `-share <other>` creates a separate share with its own guest list.
  - **`-reset-guests`:** keeps the share's name and invite identity but clears its friends file. The old file is kept as `friends.json.<old-app>.bak` for the record. A new invite is *not* forced: approvals are what gate access, and they're cleared.
- **Tests:** same app with new ports keeps the guests; a different app without the flag is refused and touches no files; `-reset-guests` clears approvals **and** blocks; a friend approved under Factorio is refused after `-reset-guests` to Jellyfin.

**`potato share adopt <name>`** turns the legacy files into a named share, copying the identity, recovery files and guest list.
- Steps:
  1. Copy `host-key.json`, `.bak` and `friends.json` into `shares/.adopting-<name>/` (using the key file protocol's atomic writes).
  2. Write `share.json` there (app `fika` if the legacy setup was Fika's defaults, else `custom`).
  3. Rename `shares/.adopting-<name>/` to `shares/<name>/`. This is the commit point.
  4. Write `host-key.json.adopted` beside the legacy files, naming the share.
  5. Remove the legacy files (the key, its `.bak`, staging and friends file).
- **The marker stays.** From step 4, plain `potato host` no longer mints a new identity: it refuses and says "your host identity moved to share `<name>`; use `-share <name>`".
- **Resuming:** running `potato share adopt <name>` again, or any `potato host` start, finishes an interrupted adoption:
  - a `.adopting-<name>` directory without the target means step 3 hasn't happened: it's discarded and adoption restarts from step 1;
  - a target share that holds the **same identity** as the legacy files means the commit happened: steps 4–5 are finished;
  - a target share that holds a **different identity** is refused, with no files touched.
- **Invariant, tested by injecting a crash after each step:** after recovery, exactly one place owns the original identity, invite, approvals and blocks. Either the legacy files (before the commit), or the share (after it). Never both, never neither.
- **Copy or move?** Copy, then remove after the commit. The legacy files are never left as a second live copy of the identity.

**Pending approvals** stay runtime-only, as today. They aren't adopted or carried across restarts; friends retry automatically.

**Also in PR 1:**
- Each share gets the existing key protocol (staging, backup, `-restore`, `-new`) unchanged, on its own directory.
- `potato shares` lists saved shares: name, app, ports, host ID, number of approved friends.
- **Tests:** a friend approved in share A is refused by share B; restarting a share keeps its invite and guests; the legacy layout is untouched without `-share`; name validation; the `-key-file`/`-friends` overrides; the adoption crash points above; plain `potato host` after adoption is refused with the share's name.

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

- **Action types**, a fixed set resolved locally (never code or URLs from the invite):
  - `copy-address`;
  - `open-url` (always `http://127.0.0.1:<port><path>`, with the path from the catalog);
  - `spt-launcher`.
- **`status`:** `candidate` until a cross-network field test passes, then `tested` with the record linked.
- **Initial entries:** `jellyfin` (TCP 8096, open in the browser), `factorio` (UDP 34197, copy the address), `fika` (TCP 6969 primary, UDP 25565, SPT launcher plus the host's Force IP step), and `custom` (manual ports, copy the address).

**Resolver** (`internal/apps`): turns an app ID plus host overrides into the concrete endpoints. The **omitted protocol resolves to empty**, for profiles and for manual mode alike.

**Host:**
- `potato host -app <id> [-tcp …] [-udp …]`: flags override the profile's ports.
- **Manual mode:** `-tcp`/`-udp` without `-app` now means `-app custom`, and the omitted protocol shares **nothing**. `-tcp 8080` alone no longer also shares UDP 25565. This is a behaviour change, called out in the release notes and logged when it applies.
- **The legacy default** (D1): with no `-app`, `-tcp` or `-udp`, potato keeps sharing Fika's ports on the legacy files, and logs "assuming the Fika defaults; choose an app with `-app` (see `potato apps`)". It's removed only once the companion's app picker ships (PR 4).
- **`potato apps`** lists the catalog.

**Invite:** it stays `v=1` with the concrete ports, plus `&app=<id>`. **New shares always send `app=`**, including `app=custom` for manual shares. A profile never adds ports the invite doesn't list.

**What the friend's potato does with each kind of invite:**

| Invite | Shown to the friend | Action when ready | SPT launcher setup |
|---|---|---|---|
| `app=<known id>` | App name; "not yet field-tested" note if `candidate` | The profile's action | Only for `app=fika` |
| `app=custom` | "Custom app" with its ports | Copy the address | **Never** |
| `app=<unknown id>` | "An app this potato doesn't know (`<id>`); update potato for a better experience" | Copy the address | **Never** |
| Legacy v1 link without `app=` | Ports only, as today | Copy the address | **As today**, if an SPT folder is found or `-spt` is given |
| Bare `tc…` address (no ports) | Default ports, as today | Copy the address | **As today** |

- `-spt <folder>` still forces launcher setup for any invite, and `-spt off` disables it.
- **Older potatos** ignore `app=`, so they may still try SPT setup for a TCP invite. That's documented, with the advice to update.

**The join action** runs after the tunnel is ready:
- **`copy-address`:** prints the address and the instructions, and copies it on Windows.
- **`open-url`:**
  - from a clicked link (`potato link`), it opens the browser **only after the friend has confirmed Join**;
  - it opens only the loopback URL the local catalog builds, never anything from the invite;
  - the confirmation prompt says beforehand that it will open "Jellyfin in your browser";
  - `potato join` prints the URL, and `-open-app` opens it.
- **`spt-launcher`:** today's launcher setup.

**Failure messages** name the step and the person who can fix it:
- a busy local port: already reported before the tunnel starts (PR #8);
- a silent host: "offline or approval pending";
- a tunnel that's up but an app that doesn't answer (TCP apps only): the host's start-the-server instructions.

**Tests:**
- Resolver: the omitted protocol is empty for profiles and manual mode; overrides work.
- Every row of the invite table above.
- Joining a non-Fika TCP share on a machine with SPT installed leaves `LauncherSettings.json` byte-identical.
- Catalog schema validation for every entry: unique IDs, a known action type, the primary in the endpoints, loopback-only URL paths.
- `link` shows the app and the browser note.
- The manual-mode change is logged.

### 3. App-linked sessions: one directly launched Factorio (PR 3)

**Scope:** the friend's side, one game, **launched directly by potato**.
- The friend configures the game's executable once: `potato apps set-exe factorio <path>`. It's stored in the friend's config folder and never carried in an invite.
- After the tunnel is ready, `potato join -launch` (and the companion's **Launch Factorio**) starts that executable.
- **Copy address** stays available for people who start the game themselves.

**Lifetime rules:**
- The game exits normally or crashes: **only that friend's join ends**. Reconnect attempts are cancelled and the listeners released. The host and other friends keep playing.
- Manual **Disconnect** ends the tunnel and **leaves the game running**.
- The network drops while the game is open: the existing reconnect behaviour applies, and the session stays linked to the game.
- Launching fails: the reserved ports are released, with an option to **Retry**.

**Mechanism:**
- One cancellation path is shared by game exit and manual disconnect.
- Each launch gets a **session token**. An exit notification carries the token of the session that launched the process, and only cancels that session. **A late exit signal from an old process can't end a newer join.**

**Tests**, using a small helper program that exits normally, crashes, or stays running, so they don't wait for field tests:
- normal exit ends the join;
- a crash ends the join;
- manual disconnect leaves the helper running;
- disconnect then immediate rejoin, followed by the *old* helper exiting, leaves the new join intact;
- two friends where one's helper exits leaves the other unaffected;
- a network loss while the helper runs reconnects and keeps the link.

**Then:** verify with the real Factorio launch on Windows. **Dedicated-server lifetime on the host** ("share while this server is running") is a separate host-side case, scheduled after this ships.

### 4. Desktop companion milestone (PR 4, with PR #10)

The companion is the "app selection flow" D1 waits for.

- **Profiles:** it imports `internal/apps` (D4).
- **Live state:** it reads the running CLI's state through **structured events**. This is a new `-events json` flag on `potato host` and `potato join` that prints one JSON object per line: share and app, effective endpoints, host ID, pending/approved/denied, ready, lost and reconnected.
  - It replaces scraping log text. #10's reviews found that scraping fragile: the parse for named friends was wrong, and approvals vanished before the CLI confirmed them.
- **End-to-end check:**
  1. On the host machine: pick Factorio in the companion, start the share, restart it, and confirm the same invite and guest list.
  2. On a friend's machine: open the invite and preview the host ID, app and ports.
  3. Join, approve on the host, and get **Copy address** (or **Launch Factorio** with PR 3).
  4. Repeat with Jellyfin (**Open Jellyfin**) and with a legacy Fika invite (**Add to SPT Launcher**).
- **Then** the legacy no-flag Fika default can start printing a removal date (D1).

### Later

- Launcher handoff, and attaching to an already-running game.
- Host-side dedicated-server lifetime.
- Browser-session auto-disconnect, which needs a dedicated viewing window.
- Local-to-remote port mapping.
- Transport work for LAN discovery and negotiated endpoints.

## Delivery

| Step | Scope | Done when |
|---|---|---|
| PR 1 | Shares bound to an app, name rules, `-reset-guests`, resumable `potato share adopt`, `potato shares` | Tests in §1 pass; legacy behaviour unchanged without `-share` |
| PR 2 | Catalog and resolver, `-app`, manual mode without leftover defaults, `app=` on every new invite, the invite outcome table, join actions, `potato apps` | Tests in §2 pass; README "Which games work" generated from or checked against the catalog |
| PR 3 | Directly launched Factorio session, session-token cancellation | Helper-process tests in §3 pass; the real Factorio launch is verified on Windows |
| PR 4 | Companion uses `internal/apps` and `-events json`; end-to-end check | The §4 check passes on two machines |
| Field tests | Jellyfin (playback and seeking, with a custom host port), Factorio (load, play, rejoin, UDP size counters during map transfer), Fika (existing checklist), and a non-Fika TCP share on a PC with SPT installed | Results in the compatibility table; profiles promoted to `tested` |

PRs 1 and 2 don't depend on #10. PR 4 follows #10's review fixes.

## Remaining open questions

1. **`-reset-guests`:** should switching a share's app also force a new invite identity, for hosts who already posted the old invite widely? Proposal: no. Approvals are cleared, and `-new` remains available.
2. **Short `-events json` schema:** version it from the start (`{"v":1,…}`)? Proposal: yes.

## Changes since rev 1

- **Shares are bound to one app:** switching apps needs a new share or `-reset-guests`. [Review on #13, item 1]
- **Adoption** is an explicit `potato share adopt`, copies and then commits, resumes after interruption, and leaves a marker so plain `potato host` can't mint a new identity afterwards. [#13 items 2 and D2; Devin: move or copy]
- **App-linked sessions** have a concrete deliverable: one directly launched Factorio, with session tokens and helper-process tests. [#13 item 3]
- **A desktop milestone** (PR 4) with an end-to-end check and structured CLI events. [#13 item 4; #10 reviews]
- **The invite outcome table:** every new share sends `app=` (including `custom`), and unknown or custom apps never touch SPT. [#13 item 5]
- **Share name rules.** [Devin]
- **Manual mode no longer leaves Fika's UDP default behind.** [Devin]
- **The browser opens only after a confirmed Join**, from a locally built loopback URL. [Devin]
- **Decisions D1–D5 recorded.**

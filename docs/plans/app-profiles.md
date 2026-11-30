# Plan: app profiles and per-share guest lists

_Status: proposal for review. Based on "Supporting more games and applications" in [project-review.md](../project-review.md#supporting-more-games-and-applications)._

## Why

potato's tunnel already works for any TCP/UDP service. The rest of the tool still assumes Fika in three places:

- **Host defaults.** `potato host` with no flags shares Fika's ports, TCP 6969 and UDP 25565 (`defaultTCP` / `defaultUDP` in `cmd/potato/main.go`).
- **Launcher setup.** Every join that forwards TCP may try SPT launcher setup (`setupLauncher` in `cmd/potato/main.go` / `spt.go`), even when the share isn't Fika.
- **Generic instructions.** The friend is told "point the game at `127.0.0.1:<port>`", with nothing specific to the app.

Separately, approvals belong to the single host identity (`host-key.json`, plus `friends.json` beside it from `access.DefaultPath`). A friend approved for a game is therefore also approved for anything else the same person shares later, such as a media server. **That is a security problem, and it's independent of profiles.**

## Goals

1. **The host picks once** what they're sharing, by name for known apps or by ports for anything else.
2. **The friend opens the invite**, sees the app and the host ID, presses Join, and gets **one action in the app's own terms**: open it in the browser, copy the server address, or add it to the SPT launcher.
3. **Each saved share has its own guest list.** Approving a friend for one share doesn't admit them to another.
4. **One tunnel implementation and one profile resolver**, shared by the CLI and any desktop companion (see PR #10).
5. **Nothing that works today breaks.** That covers existing invites, existing key files, and older potatos reading new invites.

## Non-goals (this round)

- **Launching the game, or disconnecting when it exits** ("app-linked sessions"). That's phase 3, after field tests.
- **Mapping a local port to a different remote port.** The local port still equals the host's port.
- **Apps a profile alone can't fix:** LAN-discovery-only games, migrating hosts, and negotiated endpoints such as Minecraft Bedrock's UDP gameplay. These are tracked as transport work.
- **Checking that the server is up for UDP apps.** We only report what a documented probe or a real client can confirm.

## Design

### 1. Shares, each with its own identity (PR 1)

A **share** is a named, saved hosting setup: host key, friends file, and (from PR 2) app and ports. Restarting the same share keeps its invite and approvals; a new share starts with an empty guest list.

**Layout** (under the potato config folder):

```
potato/
  host-key.json, .bak, friends.json     # legacy files (today's layout)
  shares/<name>/host-key.json, .bak, friends.json, share.json
```

**Flags:** `potato host -share <name>` picks the share, and the name must be filename-safe. `-key-file` and `-friends` still override the paths.

**Default share:**
- With no `-share` (and, after PR 2, no `-app`), the **legacy files** are used exactly as today, so existing invites and approvals keep working.
- After PR 2, `-app <id>` with no `-share` uses `shares/<id>/`, so each app gets its own guest list.

**Migration:** the legacy files are never moved automatically.
- `potato host -share <name> -adopt-legacy` moves the legacy key and friends into a named share, keeping the invite. It refuses if the share already exists.
- Open question: whether `-app fika` should adopt the legacy files automatically. See Q2.

**Recovery:** each share gets the existing key protocol (staging, backup, `-restore`, `-new`) unchanged. It only operates on a different directory.

**`potato shares`** lists saved shares: name, app, ports, host ID, number of approved friends.

**Tests:**
- One friend approved in share A is refused by share B.
- Restarting a share keeps its invite and approvals.
- The legacy layout is untouched without `-share`.
- `-adopt-legacy` keeps the invite, and refuses to overwrite an existing share.
- Bad share names are rejected.
- The `-key-file` / `-friends` overrides still work.

### 2. App profiles (PR 2)

**Catalog:** one JSON file per app in `internal/apps/catalog/`, embedded with `go:embed`, and reviewed like code. The first entries are Jellyfin, Factorio and Fika. The schema:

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

- **Action types**, a fixed set resolved locally (never code from the invite):
  - `copy-address` (copies `127.0.0.1:<port>`);
  - `open-url` (opens `http://127.0.0.1:<port><path>` in the browser);
  - `spt-launcher` (the existing launcher adapter).
- **`status`** is `candidate` until a cross-network field test passes, then `tested` with the field-test record linked. Candidates show a "not yet field-tested" note.
- **Initial entries:**

| ID | Endpoints | Action |
|---|---|---|
| `jellyfin` | TCP 8096 (UDP 7359 discovery stays off) | `open-url` (`/`) |
| `factorio` | UDP 34197 | `copy-address` |
| `fika` | TCP 6969 (backend, primary), UDP 25565 (raid) | `spt-launcher`, plus a host setup step for Force IP |

**Resolver** (`internal/apps`): turns an app ID plus host overrides into the concrete endpoints.
- A UDP-only profile resolves its TCP list to **empty**, so no Fika TCP default leaks in.
- The CLI and the companion both call it.

**Host:**
- `potato host -app factorio [-udp 34200]`: the flags override the profile's ports, and the primary endpoint follows the override where that's unambiguous.
- `-app custom`, or plain `-tcp`/`-udp`, keeps today's manual behaviour.
- **Fika defaults stay for compatibility.** `potato host` with no `-app`, `-tcp` or `-udp` keeps sharing Fika's ports, but logs that it's assuming `-app fika` and that this will become an error later. When to drop it is open (Q1).

**Invite:**
- It stays `v=1`, with the concrete ports as today, plus an optional `&app=<id>`.
- A profile never adds ports the invite doesn't list.
- An unknown or missing `app` falls back to a copyable address.
- `backend=` (PR #8) becomes the profile's primary TCP endpoint.

**Join:**
- `link` and `join` show the app name and its "not yet field-tested" note, if any.
- Once the tunnel is ready, the action runs:
  - **`open-url`:** the `link` flow opens the browser automatically, and `join` prints the URL (`-open` opens it).
  - **`copy-address`:** prints the address plus the instructions, and copies it on Windows.
  - **`spt-launcher`:** today's launcher setup.
- **SPT launcher setup runs only for `app=fika`, or for legacy invites without `app=`.** A Jellyfin share joined on a PC with SPT installed never touches `LauncherSettings.json`. `-spt` still forces it.
- Known limitation: **older potatos** ignore `app=` and may still run SPT setup for any TCP invite. Document this, and recommend everyone updates.

**Failure messages** name the step and the person who can fix it:
- a busy local port is the friend's issue (already reported early, PR #8);
- a host that's silent is "offline or approval pending" (already in place);
- a tunnel that's up but an app that doesn't answer gets the host's start-the-server instructions.

**Tests:**
- Profile resolution, including UDP-only resolving TCP to empty, and custom host ports.
- Invite round trips with `app=`: an unknown ID, a legacy bare invite, an old-style invite without `app`, and the ports-listed-wins rule.
- SPT setup skipped for a non-Fika TCP share with SPT present (the real launcher fixture stays byte-identical).
- The catalog schema validates every entry, including unique IDs, a known action type and the primary endpoint being in the endpoints list.
- The `link` prompt shows the app.

### 3. App-linked sessions (later, separate plan)

These options are out of scope here and get their own plan once Jellyfin and Factorio have passed field tests:
- **Launch Factorio / disconnect when it closes**, using a locally configured executable. The invite never carries executables.
- **Share while this server is running.**

The constraints the review lists carry over into that plan:
- **Exit handling:** a single cancellation path, scoped to the session that launched the game, so a late exit signal can't cancel a newer join.
- **Browsers and launchers:** no auto-disconnect for browsers. Closing the SPT launcher must not end a Fika join.

## Delivery

| PR | Scope | Done when |
|---|---|---|
| 1 | Shares with per-share identity and friends file, `-share`, `-adopt-legacy`, `potato shares` | Tests above pass; legacy behaviour unchanged |
| 2 | `internal/apps` catalog and resolver, `-app`, `app=` in invites, join actions, Fika behind its profile, docs | Tests above pass; README "Which games work" uses the catalog |
| — | Field tests: Jellyfin (browser playback and seeking, with a custom host port), Factorio (load a save, play, rejoin, watch the UDP size counters during map transfer), Fika (existing checklist), and a non-Fika TCP share on a PC with SPT installed | Results in the compatibility table; profiles promoted to `tested` |
| 3 | App-linked sessions | Separate plan |

The field tests need real machines on two networks. `docs/field-test.md` gets a generic section, with per-app checks taken from the review's table.

## Open questions

1. **When does `potato host` with no app or ports stop defaulting to Fika?** Proposal: warn in the next release, and make it an error in the one after.
2. **Should `-app fika` adopt the legacy key automatically**, so existing Fika hosts keep their invite with no extra step? Or should adoption always be explicit (`-adopt-legacy`)? Automatic adoption is friendlier. Explicit is clearer about which guest list is which.
3. **Should the friend's potato also keep per-share client keys?** Then hosts couldn't link one friend across shares. Proposal: no for now. The client ID only identifies the friend to hosts they choose to join.
4. **How the companion (PR #10) consumes profiles:** importing `internal/apps` directly (proposed), or reading `potato shares --json`.
5. **Where profile contributions live:** the catalog in this repo (proposed), or an external index. In-repo keeps them reviewed and offline.

# literate-octo-potato
TailCat backed multiplayer gaming

Host a small game server and let friends join with a single invite link: no port
forwarding, no accounts, no VPN drivers or admin rights. Traffic goes over a
[tailcat](https://github.com/tailscale/tailcat) tunnel (userspace WireGuard with
NAT traversal and relay fallback).

First target: SPT/Tushonka + Fika. See [docs/research.md](docs/research.md) for
the background and the design.

## Get potato (Windows)

You don't need Go. You need `potato.exe`:

- **Releases** (recommended, once a raid-tested version is tagged): download
  `potato.exe` and `potato.exe.sha256` from the
  [Releases page](https://github.com/thevariableK/literate-octo-potato/releases).
- **Latest build** (untested in a real raid): on the
  [Actions page](https://github.com/thevariableK/literate-octo-potato/actions/workflows/ci.yml),
  open the newest successful run on `main`, download the
  `potato-windows-amd64` artifact (you must be signed in to GitHub), and
  extract `potato.exe` and `potato.exe.sha256` from the zip.

Check the download before running it. In PowerShell, in the folder with both
files:

```powershell
(Get-FileHash .\potato.exe -Algorithm SHA256).Hash.ToLower()
Get-Content .\potato.exe.sha256
```

The first line must equal the first word of the second. Then put `potato.exe`
in your SPT folder (next to `SPT_Runtime`) and you're set. Windows may warn
that the file is unrecognized, because it isn't code-signed.

`potato version` prints which build you have (`ci-<commit>` for Actions
builds, the tag for releases).

Building from source instead: `go build ./cmd/potato` (Go 1.27.4 or newer,
as `go.mod` requires).

To release, tag a commit that is on `main` and passed the
[field test](docs/field-test.md), and push only that tag:
`git tag v0.1.0 && git push origin v0.1.0`. The
[release workflow](.github/workflows/release.yml) checks the commit is on
`main`, vets, tests, builds a version-stamped `potato.exe`, and publishes it
with its checksum.

## Using `potato`

**Host** (on the machine running the server, with Fika-Headless hosting raids):

```sh
potato host            # shares TCP 6969 + UDP 25565, prints potato://join/...
```

The invite stays the same across restarts. `potato host -new` revokes it and
makes a new one. The identity lives in `host-key.json` (with a `.bak` backup)
in your config folder. If `host-key.json` goes missing, potato won't guess
whether you deleted it on purpose: run `potato host -restore` to keep your
invite, or `-new` to start over.
The invite also carries the shared ports
(`potato://join/tc...?v=1&tcp=6969&udp=25565`), so friends don't have to
match custom ports.

**Approving friends.** Anyone can be sent the invite, but each new friend
waits until you let them in. The host console shows:

```
friend be83679794 wants to join. Type `allow be83679794 [name]` to let them in, or `deny be83679794`.
```

Console commands: `list`, `allow <id> [name]`, `deny <id>`, `kick <id>` (cuts
them off and blocks them; `allow` undoes it), `help`. IDs can be shortened to
any unique prefix, or replaced by the friend's name (names must be unique and
can't look like an ID). Approvals are kept in `friends.json` next to the host
key (`<name>.friends.json` for a custom `-key-file`), so friends only need
approving once. The console reads from the terminal, so run `potato host` in
one; without it, only `-open` lets new friends in. Run
`potato host -open` to skip approval and let in anyone with the invite (you can
still `kick`).

On Windows the invite is copied to your clipboard (`-copy=false` turns that
off). Treat it like a password: anyone who has it can ask to join, or, with
`-open`, simply join. The banner also shows your **host ID**; friends see the
same ID before joining.

**Friend:**

One-time setup on Windows, no admin needed:

```sh
potato install         # potato:// links now open potato
```

After that, clicking an invite link (in Discord, say) opens potato. It shows
the host ID and the ports it will open, asks `Join? [y/N]` (type `y`; a web
page can open links too, so the default is no), and connects. If something goes
wrong, the window stays open so you can read why. Without `install`, or on
other systems, paste the invite instead:

```sh
potato join "potato://join/tc..."
```

`potato uninstall` removes the link handler. If you move `potato.exe`, run
`potato install` again.

**Launcher setup.** Put `potato.exe` in your SPT folder (next to
`SPT_Runtime`), or pass `-spt <folder>`. When you join, potato then adds the
host to the SPT launcher's server list as `potato: friend <host ID>`, pointing
at your local forwarder, so you just pick it in the launcher. Some details:

- The launcher has to be **closed** while potato does this. It rewrites its
  settings file from memory, so a change made while it runs would be lost.
  On Windows, if it's open, potato waits and adds the server as soon as you
  close it. On Linux (Proton/Wine) potato can't see the launcher, so it only
  edits with an explicit `-spt <folder>`; close the launcher first.
- Each host gets its own entry; older potato entries pointing at the same
  local address are replaced, since they would now reach the new host. If
  you rename potato's entry in the launcher, potato keeps your name.
- Your other settings and servers are kept. Before its first change, potato
  saves your original file as `LauncherSettings.json.potato-backup`.
- `potato launcher remove` takes potato's servers back out
  (`-dry-run` to preview). `-spt off` skips launcher setup.

The friend's ID is printed when they connect; it is kept in `client-key.json`
in their config folder, so a host's approval sticks across sessions. Then pick
the server in the launcher (see launcher setup above), or add `127.0.0.1:6969`
by hand. On the host, set the headless client's `Force IP` to `127.0.0.1`
(`BepInEx\config\com.fika.core.cfg`, section `[Network]`, `Force IP =
127.0.0.1`) so every client reaches raids through its own forwarder; see the
[field test guide](docs/field-test.md#setup).

**Staying connected.** While joined, potato checks the link every few seconds
and logs when it changes: `direct to 1.2.3.4:5678, 18ms`, or `relayed via
<region>` while it's still looking for a direct path. If the host goes away
(offline, restarted, or they kicked you) it says so, keeps retrying, and
reconnects on its own when the host is back. Keep potato running; new game
connections go through the fresh tunnel without restarting anything.

Flags:
- `-tcp` / `-udp` take comma-separated port lists. A repeated port counts
  once, and TCP and UDP may share a number. On `join` they override the ports
  in the invite.
- `-backend` (host) says which shared TCP port is the game backend the
  launcher connects to. By default it is the **first** `-tcp` port, so put
  the backend first or pass e.g. `-tcp 8080,6969 -backend 6969`. The invite
  carries it, and `join` points the launcher entry at it.
- `join` binds all its local ports before waiting for the host, so a port
  that's already taken (a local SPT server, say) is reported right away.
- `-bind` (join) picks the local address. Anything other than loopback also
  needs `-expose`, since it lets other machines on your network use the tunnel.
- `-target` (host) is where the game server listens.
- `-v` turns on tunnel logging.

Only the shared ports are reachable through the tunnel: tailcat's packet filter
drops everything else before it reaches potato. A side effect: connecting to a
port the host doesn't share times out instead of being refused. `join` warns
when you forward ports the invite doesn't list.

**UDP packet size.** The tunnel carries UDP packets of at most 1232 bytes.
Larger ones would vanish inside it, so potato drops them itself, counts them,
and warns. Fika's default packet size (1024) fits. While joined, potato logs a
UDP summary for any minute in which packets were dropped (too big, queue
full, tunnel unavailable) or tunnel connections failed; quiet minutes log
nothing. The host logs oversized packets from its game server every 30s.

## Status

This is a spike. The forwarding has been tested end to end through a local
DERP relay and the public tailcat relay. It has **not** yet been tested in a
real Fika raid. [docs/field-test.md](docs/field-test.md) is the checklist
for that test, and its results will be recorded here. Open questions are
listed in [docs/research.md](docs/research.md#5-open-questions--things-to-test-early);
the latest review is [docs/project-review.md](docs/project-review.md).

Compatibility: _no raid results yet._

## License

MIT, see [LICENSE](LICENSE). Bundled dependencies are listed in
[THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md). potato is not affiliated with
SPT/Tushonka or Fika; respect Fika's non-commercial license.

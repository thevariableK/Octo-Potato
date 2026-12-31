# Octo-Potato
TailCat backed multiplayer gaming

![Octo-Potato overview](docs/octo-potato-promo.webp)

Host a small game server and let friends join with a single invite link: no port
forwarding, no accounts, no VPN drivers or admin rights. Traffic goes over a
[tailcat](https://github.com/tailscale/tailcat) tunnel (userspace WireGuard with
NAT traversal and relay fallback).

`potato` isn't tied to one game. The host picks the TCP and UDP ports their
server listens on. Each friend's potato opens the same ports on their own
`127.0.0.1` and carries the traffic through the tunnel, so the game just
connects to `127.0.0.1:<port>`.

The first game it was designed around is Escape from Tarkov's community
single-player stack, SPT/Tushonka with the Fika co-op mod. That game needs
extra setup, so it has [its own section](#first-test-target-spttushonka--fika).
See [docs/research.md](docs/research.md) for the background and the design.

## Get potato (Windows)

You don't need Go. You need `potato.exe`, and optionally `potato-ui.exe`, the
companion window (keep both in one folder):

- **Releases** (recommended): download `potato.exe`, `potato-ui.exe` and
  their `.sha256` files from the newest release on the
  [Releases page](https://github.com/thevariableK/Octo-Potato/releases)
  that isn't marked **Pre-release** (`v0.1.0` so far; it hasn't passed a
  [field test](docs/field-test.md) yet, see [Status](#status)).
  Pre-releases, such as `v0.1.0-rc.3`, are builds for testers to try before
  a release.
- **Latest build** (untested): on the
  [Actions page](https://github.com/thevariableK/Octo-Potato/actions/workflows/ci.yml),
  open the newest successful run on `main`, download the
  `potato-windows-amd64` artifact (you must be signed in to GitHub), and
  extract the executables and their `.sha256` files from the zip.

Check the download before running it. In PowerShell, in the folder with both
files:

```powershell
(Get-FileHash .\potato.exe -Algorithm SHA256).Hash.ToLower()
Get-Content .\potato.exe.sha256
```

The first line must equal the first word of the second; check
`potato-ui.exe` the same way. Windows may warn that
the file is unrecognized, because it isn't code-signed. `potato version`
prints which build you have (`ci-<commit>` for Actions builds, the tag for
releases); `potato version -json` adds its app catalog revision, the
schemas it speaks and newer abilities it has, which the companion checks
before it starts anything. Use `potato.exe` and `potato-ui.exe` from the
same release.

Testing a build with a friend? [docs/testers.md](docs/testers.md) is the
page to send them.

Building from source instead: `go build ./cmd/potato` (Go 1.27.4 or newer,
as `go.mod` requires). It builds on Linux too, but one-click links and
clipboard copy are Windows-only so far.

Release and CI builds first build in each program's icon and version
details. A local build works without them: the window still shows the
potato in its title bar, but Explorer, notifications, a `potato://` link and
Task Manager's details fall back to Windows' generic ones. To add them, run
these before building, from the repository's root:

```sh
go run ./scripts/winres -o cmd/potato/rsrc_windows_amd64.syso -description "Potato command line" -file potato.exe
go run ./scripts/winres -o cmd/potato-ui/rsrc_windows_amd64.syso -description Potato -file potato-ui.exe
```

Add `-version` with the same value as `-X main.version`, if you set one.
Delete the two `.syso` files after building (`rm cmd/*/rsrc_windows_*.syso`):
Go links any it finds in a package's folder into every later build, and git
ignores them, so a forgotten one goes on unnoticed with its old version.

To release, tag a commit that is on `main`, ideally one that passed the
[field test](docs/field-test.md), and push only that tag:
`git tag v0.1.1 && git push origin v0.1.1`. The
[release workflow](.github/workflows/release.yml) checks the commit is on
`main`, vets, tests, builds version-stamped `potato.exe` and `potato-ui.exe`,
checks them for private details, and publishes them with their checksums.
For testers, a tag with a hyphen (`v0.1.1-rc.1`) on any commit on `main`
publishes the same way as a pre-release, whose notes send testers to
[docs/testers.md](docs/testers.md).

## Hosting

Run potato on the machine with the game server. Either name an app potato
knows, or the ports the server listens on:

```sh
potato host -app jellyfin          # an app from `potato apps`
potato host -tcp 7777 -udp 7777    # any server, e.g. on TCP and UDP 7777
```

`potato apps` lists the apps `-app` knows, with their ports and what friends
get once connected: Jellyfin gives a browser address, Factorio and
Minecraft an address to enter, Fika an entry in the SPT launcher. Each app
is its own saved share (see below), with its own invite and guest list.
If the server uses other
ports, give them in the app's order (`-app jellyfin -tcp 8097`); for a
different set of ports, use `-app custom` or plain `-tcp`/`-udp`. A friend's
potato that doesn't know the app, or sees ports that don't fit it, shows the
plain addresses instead.

It prints an invite link (`potato://join/tc...`) to send your friends. On
Windows it's also copied to your clipboard (`-copy=false` turns that off).
Treat the invite like a password: anyone who has it can ask to join, or,
with `-open`, simply join. The banner also shows your **host ID**; friends see
the same ID before joining.

Then potato tries one connection to each shared TCP port on the target. If
one fails, it logs the address and why (for example, nothing is listening
there yet), keeps checking every 10 seconds, and logs when the port starts
accepting connections. That only shows something is listening, not that it's
the right app or that the app is ready. UDP ports can't be checked this way.

potato serves any app, so it doesn't guess what to share: the first
`potato host` (or `potato host -share <name>`) needs `-app` or `-tcp`/`-udp`
(`potato apps` lists the catalog), and refuses without them. After that, a
start without them shares what it shared last, and flags state the whole
port set again. Giving only one of
`-tcp` and `-udp` shares only that protocol. The invite carries the shared ports
(`potato://join/tc...?v=1&tcp=7777&udp=7777`), so friends don't have to
match them by hand.

The invite stays the same across restarts. `potato host -new` revokes it and
makes a new one. The identity lives in `host-key.json` (with a `.bak` backup)
in your config folder. If `host-key.json` goes missing, potato won't guess
whether you deleted it on purpose: run `potato host -restore` to keep your
invite, or `-new` to start over.

**Approving friends.** Each new friend waits until you let them in. The
host console shows:

```
friend be83679794 wants to join. Type `allow be83679794 [name]` to let them in, or `deny be83679794`.
```

Console commands: `list`, `allow <id> [name]`, `deny <id>`, `kick <id>` (cuts
them off, closes their connections to the game server, and blocks them;
`allow` undoes it), `name <id> <name>` (renames an
allowed friend, found by ID only, and lets nobody in), `help`. IDs can be
shortened to any unique prefix, or, except for `name`, replaced by the
friend's name (names must be unique and can't look like an ID). Letting
someone new or blocked in takes their whole ID (or, for a blocked friend,
their name): an ID is short, so whoever holds the invite can make a key
whose ID starts like a friend's. Approvals are kept in `friends.json` next to the host
key (`<name>.friends.json` for a custom `-key-file`), so friends only need
approving once. The console reads from the terminal, so run `potato host` in
one; without it, only `-open` lets new friends in. `potato host -open` skips
approval and lets in anyone with the invite, up to 256 guests you haven't
approved or kicked; past that, newcomers are turned away until a kick makes
room (you can still `kick`, but a kick blocks one key: someone holding the invite can come
back with another, so start a new share or take a new identity with `-new` to
shut them out).

Each friend can hold at most 256 TCP connections and 64 UDP flows open to
the game server (2048 and 1024 for everyone together), so one friend can't
use up the host's ports. A friend at the UDP limit gets a new flow in place
of one that has been quiet for a minute; anything else past a limit is
refused, and the host logs how much every 30 seconds. `deny` and `block`
close a connected friend's connections as `kick` does.

**Saved shares.** To host more than one thing, or to restart without retyping
ports, give the share a name:

```sh
potato host -share mygame -tcp 7777 -udp 7777   # first start saves the settings
potato host -share mygame                       # later starts repeat them
potato shares                                   # list shares, and which are running
potato share remove mygame                      # asks you to type the name again
potato share adopt mygame                       # move plain `potato host`'s identity into a share
```

Add `-create-only` to a first start to make sure it makes a new share: if
`mygame` already exists, potato refuses (`share-exists`) instead of starting
it. The companion window creates shares this way.

`potato share adopt <name>` moves the default identity (the one plain
`potato host` uses) into a saved share, with its invite, approved and blocked
friends and what it shares. Stop `potato host` first, and run it once on this
version so it has recorded what it shares. Afterwards start it with
`potato host -share <name>`; plain `potato host` then asks for `-new`, with
what to share, before making a fresh default identity with a new invite. If the move is
interrupted, nothing starts either identity until `potato share adopt <name>`
is run again, which finishes or undoes it. (Interrupted means potato was
stopped or crashed; a power cut mid-move isn't covered.) If the file that
records the move is damaged, neither the default identity nor any share
starts until `potato share adopt <name>` checks it: a move that never got going is cleared, and
otherwise potato says which files to delete.

Each share has its own identity (so its own invite) and its own guest list in
`shares/<name>/` in your config folder: approving a friend for one share
doesn't let them into another. Names are 1-32 lowercase letters, digits, `-`
or `_`. Flags on a later start change just those settings. Narrowing the ports
is always fine (potato reminds you to resend the invite). Pointing approved
friends at a new `-target`, or at ports they couldn't reach before, needs
`-keep-guests`; otherwise use a new share name. The same applies to an `-open`
share even with no saved approvals. A share of a known app that moves to
other ports the app can use, on the protocols it already shared, is the same
service: its friends keep access without `-keep-guests` (they need the new
invite). The refusal also prints
`-keep-guests=<digest>`, which confirms only that change: if the share or its
identity, the recorded or new service, the access mode, or any approval or
block differs when you retry, potato refuses again with a fresh digest. Only
one potato can run a given share (or the default identity) at a time.

`potato shares -json` and `potato apps -json` print the same lists as JSON
for programs such as the companion. Each starts with a `schema` number, which
changes only if a field is removed or redefined; `apps -json` also carries a
`catalog` revision that changes whenever the app catalog does. Errors are
plain text on stderr with a nonzero exit code, so check the exit code before
reading the output. The share list includes the paths of each share's files,
so keep it out of logs people might share.

`potato host -events json` and `potato join -events json` are for programs
running potato: stdout carries one JSON event per line, and everything meant
for people goes to stderr. For both, `hello` comes first (the stream's `schema`, the build and the catalog
revision). `hosting` follows once the share is up, with the share, its `app`,
`target`, `ports` and `primary` (shaped as in `shares -json`), the host ID and
the invite. `guests` is the whole guest list, sent after `hosting` and after
each change: each friend's `id`, `name` and `status` (`pending`, `allowed`,
`blocked`, or `open` for someone `-open` let in for this run). A request the
rate limit kept from being announced shows up within 30 seconds. `port`
reports each shared TCP port's check once, then again when a failing port
starts accepting; `accepting` only means something answers there, and a port
that later stops isn't reported. `stopped` comes last, with `error` null when
the host was stopped; otherwise it gives a stable `code` (empty if there is
none), the `message`, and for some codes `details`: an `audience-change`
refusal's share, key file, recorded and requested service, saved decisions
and the `digest` that `-keep-guests=<digest>` confirms; an `identity-adopted`
refusal's `share`, and `removed`, true when that share is gone; a join's
`port-busy` or `port-unavailable` refusal's `proto`, `port` and `bind`. A join sends
`joining` (host ID, app, ports, bind address and the friend's `id`), `waiting` once if the host doesn't answer at once (it
hasn't approved them yet, or is offline), `connection` events (`connected`,
then `relayed` or `direct` with the path, `lost` while it retries, and
`connecting` once a new connection answers), `forwarding` with the local
addresses, `launcher` when join deals with the SPT launcher (an SPT
invite, an older untagged invite with TCP ports, or custom ports with
`-spt <folder>`): its `state` is `added`, `updated` or `present` when the
server is in the launcher under `name` (which the friend may have
renamed), `waiting` while the launcher is open, then another `launcher`
event once potato adds it, or `manual` with a `reason` (`not-found`,
`off`, `undetectable` or `error`) when the friend adds the `address` by
hand; `quality` every 15 seconds while forwarding (the connection `state`,
the latest ping as `latencyMs`, `intervalMs`, and for each forwarded UDP
`port` the datagrams `sent` to the host, `received` from it and `dropped`
in that interval, `dialFailures` and open `flows`); and
`stopped`; its refusal codes include `invite-invalid`,
`port-busy`, `port-unavailable` and `connect-failed`. Flags potato can't parse,
and a bad `-events` value, fail before `hello` with nothing on stdout; other
problems with the command end in `stopped`. The host's console commands still
go to stdin. A program writes each as a JSON line, `{"id":"7","line":"allow
1a2b3c Alice"}`, with an ID it picks; potato runs commands in order once it is
hosting and answers each with an `ack` event carrying the same `id`, after any
`guests` list the command changed. Every 30 seconds the host also sends
`peers`: for each friend active in the last 3 minutes (a WireGuard
handshake; one who left, or stayed quiet that long, is left out), their
`id`, `path` (`direct` or `relayed`) and the `rxBytes` and `txBytes` carried
since the host first saw them this run. Neither
`quality` nor `peers` names an address. An `ack` has `error` null and the reply
people would see in `message`, the full `friend` ID the command acted on, and a
`warning` (a block that couldn't be saved lasts only until restart); or an
`error` whose `code` is `unknown-command`, `stopping` (potato stopped before
running it) or empty (no such friend, a name in use, an approval that couldn't
be saved). A command potato has read is answered before `stopped`; one
written once potato is stopping may get no answer, and a JSON line without an
`id` is ignored. A plain line still runs as typed, answered on stderr. `potato
join -events json` takes two commands the same way. `test` runs `-test`'s check
on a `-selftest` invite: a `test` event with the result comes before the `ack`,
whose error codes are `test-unavailable` (another kind of invite),
`test-running` and `not-ready`. `launch` starts the
invite's app once the ports forward (see **Starting the game for you**). Its
`ack` error codes are `launch-unset` (no program set), `launch-unavailable`
(not an app potato can start), `not-ready` (before `forwarding`),
`launch-running` (started already), `launch-settings` (`launch.json` can't be
read; `potato launch list` says why) and `launch-failed`, which also ends the
join. A `launch` event says what became of the app: `started`, `exited` (with
its exit `code`; the join then stops cleanly) or `failed` (with a `message`).
Neither names the program or other files. For both commands closing stdin
stops potato cleanly, so give it a pipe and keep it open: the null device stops
potato at once. The invite appears only in the `hosting` event, never on stderr, so
stderr can be shown in a log window, but stdout holds the invite and file
paths: never log it. On a direct connection, `connection`'s `path` (and the
matching stderr line) is the host's IP address and port. A new event or field can appear without a new `schema`,
so ignore what you don't know.

**Upgrading from an earlier potato.** Plain `potato host` keeps using
`host-key.json` and `friends.json` as before, so your invite and approvals
carry over. It now also saves what it shares in `share.json` next to them and
compares later starts against it. An identity from before this version keeps
the ports it always shared, TCP 6969 and UDP 25565 (SPT/Fika's), when started
with no flags, and plain `potato host` repeats the record from then on; flags
state the whole port set. The first start after upgrading records those ports
without asking. If that first start
uses other ports or another `-target` and you have approved friends, potato
asks for `-keep-guests` first. `-key-file`/`-friends` remain for scripts: they
skip the record, so every start gives `-tcp`/`-udp`, and you manage the guest
list yourself; they can't be combined with `-share` or `-app`.

Changes in this version:

- `-tcp` without `-udp` (or the reverse) no longer adds the default port of the
  other protocol: `potato host -tcp 7777` used to share UDP 25565 too. potato
  logs which protocol it left out. Add the flag to keep sharing it.
- Invites now name their app whenever you give the ports: from a saved share,
  and from plain `potato host -tcp ... -udp ...` (`app=custom`). A friend's
  potato then shows plain addresses and doesn't touch the SPT launcher. Plain
  `potato host` on an identity from before this version still shares Fika's
  ports with an untagged invite, as before.
- A new identity or share no longer defaults to Fika's ports: give `-app` or
  `-tcp`/`-udp` on its first start (`potato host -app fika` for Fika).
  `-key-file`/`-friends` starts, which keep no record, give `-tcp`/`-udp`
  every time (`-tcp 6969 -udp 25565` for what they used to share).
- Hosting Fika on other ports? To keep friends' launcher setup and your
  invite, move the identity into a share and bind it to Fika once:
  `potato share adopt fika`, then `potato host -app fika`. Binding keeps the
  share's recorded ports when they fit the app.

## Joining

One-time setup on Windows, no admin needed:

```sh
potato install         # potato:// links now open potato
```

After that, clicking an invite link (in Discord, say) opens potato. It shows
the host ID and the ports it will open, asks `Join? [y/N]` (type `y`; a web
page can open links too, so the default is no), and connects. If something
goes wrong, the window stays open so you can read why. Without `install`, or
on other systems, paste the invite instead:

```sh
potato join "potato://join/tc..."
```

Then point the game at `127.0.0.1` and the host's port, e.g.
`127.0.0.1:7777`, exactly as if the server ran on your own PC.

**Starting the game for you.** For an app that can be started connected to
an address (Factorio today; `potato launch` lists them), potato can start it
once the ports forward. Tell potato which program to run, once:

```sh
potato launch set factorio "C:\Games\Factorio\bin\x64\factorio.exe"
potato join -launch "potato://join/tc..."
```

potato runs that program with `--mp-connect 127.0.0.1:34197` (the forwarded
address), never anything from the invite. Closing the game, or the game
crashing, ends the join; stopping potato leaves the game running, unless
something ends every process potato started (potato says so when that's the
case). If the game
can't be started, the join stops and frees its ports. A launcher that hands
the game off to another process (Steam's, perhaps) looks to potato like the
game closing, so it ends the join: join without `-launch` and use the address
instead. This hasn't been tested with the Steam build yet. In the companion,
**Launch Factorio** on the Join screen does the same, and asks for the program
the first time.

Your ID is printed when you connect. It's kept in `client-key.json` in your
config folder, so a host's approval sticks across sessions. `potato
uninstall` removes the link handler; if you move `potato.exe`, run
`potato install` again.

**Staying connected.** While joined, potato checks the link every few seconds
and logs when it changes: `direct to 1.2.3.4:5678, 18ms`, or `relayed via
<region>` while it's still looking for a direct path. If the host goes away
(offline, restarted, or they kicked you) it says so, keeps retrying, and
reconnects on its own when the host is back. Keep potato running; new game
connections go through the fresh tunnel without restarting anything.

**Themed Windows companion.** `potato-ui` is an optional desktop window for
people who prefer not to drive the tunnel from a terminal. It keeps the CLI as
the tunnel engine: host and join actions run the `potato.exe` beside it, so
approval persistence, reconnects, launcher setup, key recovery, and packet
hardening stay in one implementation. The window adds confirmation-first link
handling, invite/address copy buttons, a visible signal log, clickable
approve/deny actions for pending friends, a Windows notification when a
friend asks to join while the window isn't in front, a tray icon that keeps
the window out of the taskbar while minimized with a share or join running,
a friends list with kick, allow and rename, a host-console command box, a
redacted field-test report to save from the log, a connection test (**Test
connection** on the host's side, **Run connection test** on the friend's), and
four themes (Ditherfield Sunset, Ember Glass, Dark Glass, Retro 95).

Build both executables into the same directory:

```sh
go build -trimpath -o dist/potato.exe ./cmd/potato
go build -tags production -trimpath -ldflags="-H windowsgui" -o dist/potato-ui.exe ./cmd/potato-ui
```

`-tags production` leaves out Wails' developer tools (the inspector and its
context menu), and `-trimpath` keeps your folders out of the executables.
CI and releases build both the same way, after building in their icon and
version details as described under [Get potato](#get-potato-windows).

Running `potato-ui` and choosing **Enable** registers `potato://` links to the
companion for the current user instead of to `potato link`; if `potato
install` holds them, the window says so and the button reads **Switch to this
window**. Running `potato install` registers the console flow again.
**Disable** only removes the companion's own registration, and `potato
uninstall` only the console's: each leaves the other's in place. Clicking a link still only fills in
the confirmation screen: joining does not start until **Join server** is
pressed. The companion uses the Microsoft WebView2 runtime, which is already
present on most current Windows 10/11 systems.

## Which games work

Any game whose players connect to a server address you can type in (or set
in a config file), over TCP and/or UDP, should work. The friend's game sees
a server on `127.0.0.1`. Games are tested one at a time; results go in the
compatibility table below.

Games that need more than that:

- **The server tells clients another address to connect to.** Fika does this
  for raids; so do many games with a "host" that advertises its own IP. The
  advertised address has to be `127.0.0.1` (or the game told to use it),
  otherwise friends try to reach the host directly.
- **LAN discovery** (broadcast/multicast "find games on my network") doesn't
  cross the tunnel. Connect by address instead.
- **Any player can host** (peer-to-peer sessions where the host changes):
  not supported yet. potato forwards to one host machine. See "Mode B" in
  [docs/research.md](docs/research.md#4-proposed-design).
- **UDP packets over 1232 bytes** can't cross the tunnel (see below).

| Game | Status |
|---|---|
| SPT/Tushonka + Fika (`fika`) | Candidate: field test pending ([checklist](docs/field-test.md#fika-raid)) |
| Jellyfin (`jellyfin`) | Candidate: field test pending ([checklist](docs/field-test.md#jellyfin-through-the-window)) |
| Factorio (`factorio`) | Candidate: a game ran between two PCs on a direct path (about 90 ms, `v0.1.0-rc.2`); not yet confirmed across networks or relayed |
| Minecraft: Java Edition (`minecraft`) | Candidate: not tried yet. All friends reach the server from `127.0.0.1`, so keep `prevent-proxy-connections` off and don't ban by IP |

Each row is an app in `potato apps` (the ID is in brackets). A candidate
becomes tested once a cross-network field test passes.

## Options

- `-tcp` / `-udp` take comma-separated port lists. A repeated port counts
  once, and TCP and UDP may share a number. On `join` they override the ports
  in the invite.
- `-backend` (host, with your own ports) says which shared TCP port is the one
  players connect to, for games with a launcher entry (see below). With `-app`,
  the app's profile says which port that is. By default it is the
  **first** `-tcp` port, so put it first or pass e.g.
  `-tcp 8080,6969 -backend 6969`. The invite carries it.
- `join` binds all its local ports before waiting for the host, so a port
  that's already taken (a local server for the same game, say) is reported
  right away.
- `-bind` (join) picks the local address. Anything other than loopback also
  needs `-expose`, since it lets other machines on your network use the tunnel.
- `-target` (host) is where the game server listens (default `127.0.0.1`).
- `-udp-stats` (join) logs a UDP summary every minute, including quiet ones.
- `-launch` (join) starts the invite's app once the ports forward, with the
  program `potato launch set` gave it. With `-events json`, a program can ask
  for the same with the `launch` command (see below).
- `-selftest` (host) shares a built-in test page and UDP echo server instead
  of a game, to check TCP, UDP and whether the path is direct or relayed
  before a real session. Its invite works only until potato exits, and it
  saves nothing: your shares, invites and approved friends stay as they are.
  You approve each friend as usual (`-open` skips that).
- `-test` (join) checks a `-selftest` invite once its ports forward: one HTTP
  request and 20 UDP packets there and back. The tunnel then stays open, so
  you can also open the test page in a browser.
- `-v` turns on tunnel logging.

Only the shared ports are reachable through the tunnel: tailcat's packet filter
drops everything else before it reaches potato. A side effect: connecting to a
port the host doesn't share times out instead of being refused. `join` warns
when you forward ports the invite doesn't list.

**UDP packet size.** The tunnel carries UDP packets of at most 1232 bytes.
Larger ones would vanish inside it, so potato drops them itself, counts them,
and warns. Many games stay well under that (Fika uses 1024). While joined,
potato logs a UDP summary for any minute in which packets were dropped (too
big, queue full, tunnel unavailable) or tunnel connections failed; quiet
minutes log nothing. The host logs oversized packets from its game server
every 30s.

## First test target: SPT/Tushonka + Fika

SPT/Tushonka is a community single-player version of Escape from Tarkov, and
Fika is its co-op mod. Its backend is TCP 6969 and raid traffic is UDP 25565:
host it with `potato host -app fika`. It needs two extra steps, and potato
automates one of them.

**Launcher setup (friend, automated).** Put `potato.exe` in your SPT folder
(next to `SPT_Runtime`), or pass `-spt <folder>`. When you join, potato adds
the host to the SPT launcher's server list as `potato: friend <host ID>`,
pointing at your local forwarder, so you just pick it in the launcher.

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
  (`-dry-run` to preview; `-json` prints the count without paths, for
  programs). `-spt off` skips launcher setup. The Windows window offers the
  same as a button on its Join screen while the launcher beside potato.exe
  holds any of potato's servers.

**Raid address (host, manual).** Fika's raid host advertises an address that
friends connect to. Run raids on Fika-Headless on the host machine and set
its `Force IP` to `127.0.0.1` (the headless client's
`BepInEx\config\com.fika.core.cfg`, section `[Network]`, `Force IP =
127.0.0.1`), so every friend reaches raids through their own forwarder. See
the [field test guide](docs/field-test.md#setup).

potato is not affiliated with SPT/Tushonka or Fika. Fika's license is
non-commercial: don't use potato to run paid or donation-funded Fika
servers.

## Status

`v0.1.0` is the first release, but no build has passed a
[field test](docs/field-test.md) yet. The forwarding has been tested end to
end through a local DERP relay and the public tailcat relay, and a Factorio
game ran through `v0.1.0-rc.2`, an earlier build, between two PCs (see the
compatibility table above). Fika and Jellyfin haven't been tried in a real
session: the field tests have their checklists, and results go in the
compatibility table. Testers start with
[docs/testers.md](docs/testers.md). Open questions are listed in
[docs/research.md](docs/research.md#5-open-questions--things-to-test-early);
the latest review is [docs/project-review.md](docs/project-review.md).

## Contributing

This repository is public, so CI refuses any change that adds a binary, a large file or a path into someone's home folder, even in an intermediate commit. Run the same check before each commit with:

```sh
git config core.hooksPath .githooks
```

## License

MIT, see [LICENSE](LICENSE). Bundled dependencies are listed in
[THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md). When you use potato with a
game or mod, its own license and terms still apply.

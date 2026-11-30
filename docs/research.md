# Research: seamless friend-hosted game servers

_Research date: 2026-11-29._

## Goal

A friend hosts, sends **one message** (link or code), and the others are in the game. Better still, everything happens in game. No port forwarding, no accounts, no admin rights or VPN drivers for the people joining.

The tool is meant for small friend-group servers of any game that uses TCP and/or UDP. This research uses **SPT/Tushonka + Fika** (co-op Escape from Tarkov) as the first, deliberately hard test case: its raid host advertises its own address, it uses both TCP and UDP, and its launcher has its own server list. Sections 1 and 5 are specific to it. The transport survey (2–3) and the core design (4) apply to any game.

---

## 1. The target: Tushonka + Fika

### What they are
- **SP-Tushonka** ([github.com/SP-Tushonka](https://github.com/SP-Tushonka), sp-tushonka.com) is SPT (Single Player Tarkov) under a new name.
  - The `sp-tarkov` org was archived in Aug 2026 after a trademark notice from BSG.
  - The code moved from `SPTarkov.*` to `SPTushonka.*`, and the same core developers continue it.
  - Current release is 4.1.6, built on C# / .NET 10.
  - The continuity is inferred from GitHub evidence; we found no official announcement.
- **Fika** ([github.com/project-fika](https://github.com/project-fika)) is the co-op mod. It has:
  - a BepInEx client plugin (v2.4.6) and a C# server mod (v2.4.2);
  - an optional **Fika-Headless** client, which acts as a dedicated raid host.
  - License: **CC BY-NC-SA 4.0**. It does not allow paid or donation-funded servers, and the docs discourage "massive public servers". Our tool must stay free and stick to small groups.

### Network topology

| Flow | Protocol / port | Endpoints |
|---|---|---|
| Backend: profiles, traders, matchmaking, `/fika/*` routes, notifications | **HTTPS + WSS, TCP 6969** (self-signed cert) | every player → server host |
| In-raid gameplay (LiteNetLib, host-authoritative) | **UDP 25565** | every player → **raid host** |
| Optional NAT punch server | UDP 6790 | raid host + clients → punch server |

**The raid host can be any player**, not only the server host.

How a client finds the raid host:
1. The raid host advertises a list of IPs to `/fika/update/sethost`. The list contains:
   - Force IP if set, otherwise its WAN IP from ipify and similar services;
   - plus **all local adapter IPs**.
2. Joining clients call `/fika/raid/gethost`.
3. They try each IP:port directly over UDP. The current plugin has **no relay**.

Where each setting lives today:
- **Server:** `user/mods/fika-server/assets/configs/fika.jsonc`. It overrides SPT's `http.json` and defaults to 0.0.0.0:6969.
- **Client (raid host only):** in-game F12 → Fika Core → Network, saved to `BepInEx/config/com.fika.core.cfg`. Options:
  - Force IP
  - Force Bind IP
  - UDP Port
  - UPnP
  - NAT Punching (needs a full-cone NAT router)
  - the public punch server `natpunch.project-fika.com:6790`, with no guaranteed uptime
- **Launcher:** `user/Launcher/LauncherSettings.json` → `Servers[{Name, IpAddress, ServerId}]`. It launches the game with `-config={'BackendUrl':'https://<ip:port>',...}`. It has no URI handler and no CLI argument for picking a server.

**Current pain points:** CGNAT, routers that can't port-forward, symmetric NAT breaking hole punching, changing local IPs, firewalls, and stale virtual adapters. The Fika wiki officially supports port forwarding and documents **Radmin VPN** as the fallback.

### Extension points
- **Server mod** (C# DLL in `SPT/user/mods/`):
  - can add HTTP or WebSocket routes;
  - can rewrite config;
  - can Harmony-patch Fika's `MatchService.SetMatchHost` to rewrite the IPs it advertises.
  - Examples: [SP-Tushonka/server-mod-examples](https://github.com/SP-Tushonka/server-mod-examples).
- **BepInEx client plugin:**
  - can read and write Fika's `ConfigEntry`s, such as `ForceIP`;
  - can patch `FikaServer`, `FikaPingingClient` and the matchmaker UI, which is where a "Join via invite" or "Copy invite" button would go.
  - The backend URL is fixed when the game launches, so switching to a different server needs a restart.
- **Launcher:** an external tool can write `LauncherSettings.json`. Forking the launcher is possible, but check its license first (NOASSERTION).

---

## 2. Existing options

| Option | What a friend needs | UDP | Path | Notes |
|---|---|---|---|---|
| **playit.gg** | Nothing: pastes an address | ✅ | Relay only | Simplest off-the-shelf option. Free tier routes via anycast, so latency may suffer; regional routing is about $3/mo. Free-tier TCP support is unclear. Raids hosted by players other than the server host still break. |
| **Tailscale** (client + node sharing) | Account + install + admin (Wintun) | ✅ | P2P → peer relay → DERP | Excellent when the path is direct. Reusable invite links. Not "one message". |
| **Headscale** | Install + admin + register with our server | ✅ | Same as Tailscale | No account limits, but we run a server. |
| **ZeroTier / NetBird / Nebula / Hamachi / Radmin** | Install + admin driver (+ account for some) | ✅ | P2P → relay | Radmin is what the Fika community uses. All of these mean installing a driver. |
| **ngrok / bore / Funnel** | Nothing | ❌ (TCP only) | Relay | Can't carry 25565/UDP. |
| **Cloudflare Tunnel/Spectrum** | WARP client, or Enterprise | Limited | Relay | Not suitable. |
| **frp / rathole** | Nothing | ✅ | Relay via our VPS | Needs a VPS; latency depends on where it is. |
| **EOS P2P / Steam GNS** | Built into the game | ✅ | P2P + relays | Would mean replacing Fika's transport. Too invasive. |

**Takeaway:** nothing existing gives "one message, no install, UDP, low latency, any player can host a raid". The off-the-shelf tools that come closest (playit, Radmin) each solve only part of it.

---

## 3. Building our own transport: candidates

These are all **userspace** (no admin rights, no TAP/Wintun driver), NAT-traversing and embeddable.

### tailcat (Go, BSD-3) — [github.com/tailscale/tailcat](https://github.com/tailscale/tailcat)
- Tailscale's data plane **without the control plane**: userspace WireGuard, magicsock hole punching, DERP fallback and gVisor netstack.
  - No tsnet, no tailnet, **no accounts**.
  - About 10k stars. Released Aug 2026; v0.8.0 came out 2026-11-22.
- **The invite is the address string** (`tc…`, about 140 bytes). It contains:
  - the server's public key;
  - a 256-bit pre-shared key, on by default;
  - the DERP region, or a custom derper hostname.
  - It is a bearer secret. `AllowClient` and per-client keys let the host restrict or kick friends.
- **UDP works in the library** (`OnUDP`, `DialUDPPort`), but the **CLI's `serve`/`forward` are TCP-only** (issue #122). So we write a small Go app on the library.
- Caveats:
  - Experimental, with no API stability promise; v0.8.0 broke the API.
  - Public DERP is rate-limited with no SLA.
  - DERP relays over TCP/TLS, which causes head-of-line jitter when the direct path fails.
  - The UDP payload cap is **1232 bytes**, which needs testing against LiteNetLib's MTU.
  - Reconnect bug after a server restart (#159).
  - Mitigations: pin the version, **self-host a `derper`**, add reconnect logic.

### iroh (Rust, MIT/Apache) — [iroh.computer](https://iroh.computer)
- Stable 1.0 API. Userspace QUIC with hole punching and relay fallback, and the relay can be self-hosted.
- Tickets work just like tailcat addresses.
- TCP maps to QUIC streams and UDP to QUIC datagrams.
- Its relay is also TCP/WebSocket, so the same caveat applies.
- n0's public relays are "not for production".

### Embedded tsnet (Go)
- Mature, with peer relays that carry UDP.
- Still needs a control server (Tailscale or Headscale) plus a pre-auth key in the invite. It gets close to the account and ephemeral-minute limits.
- More moving parts than tailcat for no clear gain here.

### WebRTC (pion) + TURN
- The only option whose **fallback relay keeps UDP semantics**. Cloudflare TURN gives 1 TB/mo free.
- Needs a signaling service. A good fallback to keep in mind if TCP-relay jitter turns out to hurt.

**Recommendation: tailcat as the transport**, which matches this repo's stated direction. It needs no accounts, runs in userspace, uses WireGuard crypto and ships an invite format out of the box. Keep the transport behind an interface so iroh or WebRTC can be swapped in if tailcat's API churn or relay behavior becomes a problem.

---

## 4. Proposed design

### The hard part: any player can host a raid
Forwarding the server host's 6969 and 25565 isn't enough on its own, because Fika clients connect **directly to whoever hosts the raid**. Two ways to handle it:

**Mode A: headless host (MVP).**
- The server host also runs Fika-Headless, so every raid is hosted on that one machine.
- The host's companion app serves TCP 6969 and UDP 25565 over tailcat.
- Each friend's companion listens on `127.0.0.1:6969` (TCP) and `127.0.0.1:25565` (UDP).
- The headless client's Force IP is set to `127.0.0.1`, so every client reaches it through its own local forwarder.

**Mode B: mesh with loopback aliases (full).**
- Windows routes all of `127.0.0.0/8` to loopback with no configuration.
- Each member of the session gets a stable alias such as `127.77.0.N`.
- Every member's companion:
  - serves its own 25565 over tailcat;
  - listens on `127.77.0.N:25565` for every other member N, forwarding to that peer.
- Our client plugin sets the raid host's **Force IP to its own alias**. Alternatively, a server mod rewrites the advertised IPs in `SetMatchHost`.
- Fika then works unchanged, whoever hosts.

### Components
1. **Companion app** (Go + tailcat; a tray app or a single exe, no install, no admin):
   - **Host mode:** start the tunnel and produce the invite.
   - **Join mode:** parse the invite, start the local forwarders, register the server in `LauncherSettings.json` as `127.0.0.1:6969`, and optionally start the launcher.
   - Register a `potato://` URI handler so the invite can be one click in Discord.
2. **Server mod** (C#):
   - exposes `/potato/invite` so the invite can be fetched or copied from inside the game;
   - optionally rewrites advertised raid IPs (Mode B).
3. **Client plugin** (BepInEx):
   - adds a "Copy invite" button to Fika's UI;
   - sets Force IP and Bind IP automatically;
   - shows the tunnel status (direct or relayed, ping).
4. **Relay:** a self-hosted `derper` on a small VPS near the group. It is optional, but gives much more predictable latency than the public relays.

### Invite UX
```
Join my Tarkov server: potato://join/tcAAEC…   (or paste the code into the app)
```
The friend clicks it, the companion app sets everything up, and they launch the game. Logging into the profile still goes through the SPT launcher. The new `webAuthenticationConfig` defaults to `spt/spt` and may need handling.

---

## 5. Open questions / things to test early
1. **Latency:** direct tailcat path vs DERP relay, with a real raid of 3–4 players. Also how often a direct path forms behind common home NATs and CGNAT.
2. **MTU:** answered (2026-11-29), pending confirmation in a real raid.
   - *Measured:* in a real tailcat tunnel, datagrams of up to 1232 bytes pass, and 1233 or more never arrive, in either direction. potato now drops oversized packets itself, counts them on both sides, and warns once.
   - *From Fika's source:* its LiteNetLib (`Fika.Core/Networking/LiteNetLib/NetConstants.cs`, `LiteNetManager.cs`) starts at `InitialMtu` = 1024, leaves `MtuDiscovery` off and `MtuOverride` at 0, and Fika doesn't change them. So raid packets should stay at or below 1024 bytes and fit.
   - *Still to check:* the counters during a real raid.
   - Use explicit `127.0.0.1`, not `localhost` (`::1` pitfall, #122).
3. Does Fika's client accept and prefer a loopback Force IP, and do the extra adapter IPs it advertises cause slow joins?
4. Does the HTTPS self-signed cert or the backend URL check anything host-specific, such as SNI?
5. **UDP flow idle timeout** (2 min by default) across menus and loading screens.
6. Licensing: keep everything free and non-commercial to respect CC BY-NC-SA.
7. Is the Tushonka rename stable? Track `SPTarkov.*` → `SPTushonka.*` namespace changes.

## 6. Suggested next steps
1. **Spike (1–2 days):** a Go program on tailcat that forwards TCP 6969 and UDP 25565 with an invite string. Run one real Fika raid in Mode A between two different networks and measure ping.
2. If the spike works, build the companion app with the URI handler and launcher-settings integration.
3. Write the server mod and client plugin for the in-game invite and automatic Force IP, then Mode B.
4. Make the transport pluggable, and only evaluate iroh or WebRTC+TURN if the relay path is unacceptable.

## Sources
- tailcat: https://github.com/tailscale/tailcat (issues #122, #159)
- Tailscale: https://tailscale.com/pricing, https://tailscale.com/kb/1084/sharing, https://tailscale.com/kb/1223/funnel, https://tailscale.com/kb/1244/tsnet
- Fika wiki:
  - https://wiki.project-fika.com/faqandguides/advanced-how-fika-establishes-raid-connections
  - https://wiki.project-fika.com/fika-configuration/client
  - https://wiki.project-fika.com/advanced-features/nat-punching
  - https://project-fika.gitbook.io/wiki/hosting-a-fika-server/host-using-port-forwarding
  - https://wiki.project-fika.com/hosting-a-fika-server/host-using-a-vpn
- Tushonka: https://github.com/SP-Tushonka (launcher `GameHelper.cs`, server-mod-examples)
- Rename context: GamesRadar / MassivelyOP / Insider Gaming coverage, Aug 2026
- iroh: https://iroh.computer/blog/v1, https://docs.iroh.computer/iroh-services/relays/public
- playit.gg: https://playit.gg/support/playit-premium/
- Cloudflare TURN: https://developers.cloudflare.com/realtime/pricing/
- Overview: https://github.com/anderspitman/awesome-tunneling

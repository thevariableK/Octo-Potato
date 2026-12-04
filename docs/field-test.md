# Field test: a Fika raid over potato

This is the checklist for potato's **first test target**, SPT/Tushonka with Fika. Other games get their own field test when they're tried. The same shape works for them: two networks, play a session, idle, play again, and record the path and drops.

The automated tests show the tunnel forwards TCP and UDP and that approval, reconnects and launcher setup work. They don't show that **friends can actually play a raid** across two home networks. This checklist does, and its results go in the README's compatibility table. See [project-review.md](project-review.md#run-a-raid-across-two-home-networks).

## Setup

You need two PCs on **different networks**, for example one at home and one at a friend's or on a phone hotspot. Both use the same `potato.exe` ([README](../README.md#get-potato-windows)).

**Host PC** (runs the SPT server and Fika-Headless):

1. Start the SPT server with the Fika server mod, then Fika-Headless.
2. Set the headless client's raid address. In the **headless client's** BepInEx config, `BepInEx\config\com.fika.core.cfg` (the copy belonging to the headless install), section `[Network]`, set:
   ```ini
   Force IP = 127.0.0.1
   ```
   The headless client then advertises 127.0.0.1 first. Each friend's potato listens there and forwards to the host. Don't confuse this with the headless *launch script's* `forceIp`, which sets the backend URL the headless client starts with, not the raid address.
   - Source: Fika's [`FikaConfig.cs`](https://github.com/project-fika/Fika-Plugin/blob/main/Fika.Core/FikaConfig.cs) (`Network` / `Force IP`), and the Fika wiki's [raid connection guide](https://github.com/project-fika/gitbook-wiki/blob/main/faqandguides/advanced-how-fika-establishes-raid-connections.md).
3. Run `potato host -app fika` and send the friend the invite. Approve them in the console when asked (`allow <id>`).

**Friend PC:**

1. Put `potato.exe` in the SPT folder.
2. Close the SPT launcher. For the test, join from a terminal rather than by clicking the link, so potato logs a UDP summary every minute (step 5 relies on it):
   ```powershell
   .\potato.exe join -udp-stats "potato://join/..."
   ```
3. Open the launcher, pick `potato: friend <host ID>`, and log in.

Both potato windows start with a `potato <version>` line, and `potato version` prints it too. Use it for the "potato version" row below.

## Record

Copy this table into the results and fill it in.

| Item | Value |
|---|---|
| Date, testers | |
| potato version (`potato version`) | |
| SPT/Tushonka version | |
| Fika plugin / server / headless versions | |
| Host network type (home router, CGNAT, …) | |
| Friend network type | |
| Launcher address used | e.g. `127.0.0.1:6969` |
| Path at connection (`connection: …` line) | direct / relayed |
| Path at raid entry | |
| Path at any stall | |
| Latency reported by potato | |
| Join duration (click → in raid) | |
| Drop summaries, friend (`udp …` lines) | |
| Oversize lines, host | |

## Steps

Note the first step that fails, and copy the relevant lines from both potato windows.

1. **Log in.** The friend logs in through the launcher entry.
2. **Join a raid.** The headless client hosts it; the friend loads in.
   - If login works but joining stalls, look in the friend's `Player.log` for the first address Fika tried. It should be `127.0.0.1:<UDP port>`, where the friend's potato listens.
   - Then check that the headless client accepts traffic on the host's UDP port.
3. **Play and extract**, with at least a few minutes in raid.
4. **Short menu pause.** Wait about 2 minutes in the menus, then join a second raid.
5. **Long menu pause.** Wait at least **16 minutes** in the menus (potato's UDP idle timeout is 15 minutes on both ends), then join another raid.
   - This only counts as an idle-expiry test if the UDP flow was quiet throughout. With `-udp-stats`, the friend's potato logs every minute: quiet minutes read `udp 25565, last minute: idle (no packets either way)`, and minutes with traffic show `sent N, received M`.
   - Count it as an expiry test only if every minute of the pause was idle. If any minute shows traffic (e.g. Fika keepalives), record a "menu resume" result instead.
6. **Relayed path**, if you can get one, for example with one side on a strict NAT or mobile hotspot. Repeat steps 1–3. If you never saw `relayed via …` during play, mark the relayed path **untested**.
7. **Host restart** (optional). Restart `potato host` between raids. The friend's potato should log `lost` and then `reconnected`, and the next raid should join without restarting anything.

## Interpreting results

- **Direct vs relayed:** tailcat starts on its relay (DERP) and may switch to a direct path later. A relayed line at startup alone doesn't classify the raid; use the path recorded *during* play.
- **`dropped … too big`:** a packet over 1232 bytes. Fika's default (1024) should never cause this, so if it appears, record the Fika settings.
- **`tunnel unavailable` / `lost`:** the host went away or the path broke. Note what happened on the host at that moment.
